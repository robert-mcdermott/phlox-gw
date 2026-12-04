package httpapi

import (
	"errors"
	"net/http"
	urlpkg "net/url"
	"os"
	"strings"

	"github.com/robert-mcdermott/phlox-gw/internal/store"
)

func (s *Server) providers(w http.ResponseWriter, r *http.Request, _ store.User) {
	providers, err := s.store.ListProviders(r.Context())
	if err != nil {
		respondError(w, http.StatusInternalServerError, err.Error())
		return
	}
	for i := range providers {
		if providers[i].APIKey != "" {
			providers[i].APIKeyEnv = providers[i].APIKeyEnv + secretMarker(providers[i].APIKeyEnv)
		}
		providers[i].HasAWSSecret = providers[i].AWSSecretAccessKey != ""
		providers[i].HasBedrockAPIKey = providers[i].BedrockAPIKey != ""
		providers[i].HasGCPCredentials = providers[i].GCPCredentialsJSON != ""
	}
	respondJSON(w, http.StatusOK, providers)
}

func (s *Server) createProvider(w http.ResponseWriter, r *http.Request, admin store.User) {
	p, secrets, ok := s.providerFromRequest(w, r, "")
	if !ok {
		return
	}
	if err := s.store.CreateProvider(r.Context(), p); err != nil {
		if errors.Is(err, store.ErrConflict) {
			respondError(w, http.StatusConflict, "provider id already exists")
			return
		}
		respondError(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.audit(r, admin, "provider.create", "provider", p.ID, p.Name, providerAuditDetails(p, secrets))
	respondJSON(w, http.StatusCreated, p)
}

func (s *Server) updateProvider(w http.ResponseWriter, r *http.Request, admin store.User) {
	p, secrets, ok := s.providerFromRequest(w, r, r.PathValue("id"))
	if !ok {
		return
	}
	if err := s.store.UpdateProvider(r.Context(), p, secrets); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			respondError(w, http.StatusNotFound, "provider not found")
			return
		}
		respondError(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.audit(r, admin, "provider.update", "provider", p.ID, p.Name, providerAuditDetails(p, secrets))
	respondJSON(w, http.StatusOK, p)
}

func (s *Server) deleteProvider(w http.ResponseWriter, r *http.Request, admin store.User) {
	id := r.PathValue("id")
	if err := s.store.DeleteProvider(r.Context(), id); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			respondError(w, http.StatusNotFound, "provider not found")
			return
		}
		respondError(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.audit(r, admin, "provider.delete", "provider", id, id, nil)
	w.WriteHeader(http.StatusNoContent)
}

// providerInput is a provider as an administrator submits it, from the
// dashboard or a configuration import.
type providerInput struct {
	ID                 string `json:"id"`
	Name               string `json:"name"`
	Type               string `json:"type"`
	BaseURL            string `json:"base_url"`
	APIKey             string `json:"api_key"`
	APIKeyEnv          string `json:"api_key_env"`
	AzureAPIVersion    string `json:"azure_api_version"`
	BetaHeaderPrefixes string `json:"beta_header_prefixes"`
	ResponsesAPI       string `json:"responses_api"`
	AWSRegion          string `json:"aws_region"`
	AWSAuthMethod      string `json:"aws_auth_method"`
	AWSAccessKeyID     string `json:"aws_access_key_id"`
	AWSSecretAccessKey string `json:"aws_secret_access_key"`
	AWSSessionToken    string `json:"aws_session_token"`
	BedrockAPIKey      string `json:"bedrock_api_key"`
	GCPProject         string `json:"gcp_project"`
	GCPLocation        string `json:"gcp_location"`
	GCPAuthMethod      string `json:"gcp_auth_method"`
	GCPCredentialsJSON string `json:"gcp_credentials_json"`
	Enabled            bool   `json:"enabled"`
}

func (s *Server) providerFromRequest(w http.ResponseWriter, r *http.Request, pathID string) (store.Provider, store.ProviderSecretUpdate, bool) {
	var req providerInput
	if !decodeJSON(w, r, &req) {
		return store.Provider{}, store.ProviderSecretUpdate{}, false
	}
	isCreate := pathID == ""
	if pathID != "" {
		req.ID = pathID
	}
	p, secrets, err := normalizeProviderInput(req, isCreate)
	if err != nil {
		respondError(w, http.StatusBadRequest, err.Error())
		return store.Provider{}, store.ProviderSecretUpdate{}, false
	}
	return p, secrets, true
}

// normalizeProviderInput validates a submitted provider and returns the
// record to store, along with which stored credentials the write replaces.
// Settings that do not apply to the provider's type are cleared, so stale
// credentials do not linger after a provider changes type. On an update, a
// credential left blank keeps its stored value.
func normalizeProviderInput(req providerInput, isCreate bool) (store.Provider, store.ProviderSecretUpdate, error) {
	fail := func(message string) (store.Provider, store.ProviderSecretUpdate, error) {
		return store.Provider{}, store.ProviderSecretUpdate{}, errors.New(message)
	}
	id := strings.TrimSpace(req.ID)
	if id == "" || strings.TrimSpace(req.Name) == "" {
		return fail("provider id and name are required")
	}
	switch req.Type {
	case "openai", "anthropic", "azure-openai", "azure-anthropic", "google", "bedrock", "vertex", "vertex-anthropic":
	default:
		return fail("provider type must be openai, anthropic, azure-openai, azure-anthropic, google, bedrock, vertex, or vertex-anthropic")
	}
	if req.Type == "google" && strings.TrimSpace(req.BaseURL) == "" {
		// The Gemini API has a fixed public endpoint; a blank base URL means
		// the standard OpenAI-compatible surface.
		req.BaseURL = defaultGoogleBaseURL
	}
	p := store.Provider{
		ID:                 id,
		Name:               strings.TrimSpace(req.Name),
		Type:               req.Type,
		BaseURL:            strings.TrimRight(strings.TrimSpace(req.BaseURL), "/"),
		APIKey:             req.APIKey,
		APIKeyEnv:          strings.TrimSpace(req.APIKeyEnv),
		AzureAPIVersion:    strings.TrimSpace(req.AzureAPIVersion),
		BetaHeaderPrefixes: normalizeBetaPrefixes(req.BetaHeaderPrefixes),
		ResponsesAPI:       strings.ToLower(strings.TrimSpace(req.ResponsesAPI)),
		AWSRegion:          strings.TrimSpace(req.AWSRegion),
		AWSAuthMethod:      strings.TrimSpace(req.AWSAuthMethod),
		AWSAccessKeyID:     strings.TrimSpace(req.AWSAccessKeyID),
		AWSSecretAccessKey: strings.TrimSpace(req.AWSSecretAccessKey),
		AWSSessionToken:    strings.TrimSpace(req.AWSSessionToken),
		BedrockAPIKey:      strings.TrimSpace(req.BedrockAPIKey),
		GCPProject:         strings.TrimSpace(req.GCPProject),
		GCPLocation:        strings.ToLower(strings.TrimSpace(req.GCPLocation)),
		GCPAuthMethod:      strings.TrimSpace(req.GCPAuthMethod),
		GCPCredentialsJSON: strings.TrimSpace(req.GCPCredentialsJSON),
		Enabled:            req.Enabled,
	}
	if p.Type != "bedrock" && !isVertexProvider(p) && p.BaseURL == "" {
		return fail("base_url is required for this provider type")
	}
	if p.Type != "azure-openai" {
		// api-version only applies to Azure OpenAI deployment endpoints.
		p.AzureAPIVersion = ""
	}
	if providerProtocol(p) != "anthropic" {
		// Beta header filtering only applies to Anthropic-protocol upstreams.
		p.BetaHeaderPrefixes = ""
	}
	switch p.ResponsesAPI {
	case "", "translate":
		p.ResponsesAPI = ""
	case "native":
	default:
		return fail("responses_api must be native or translate")
	}
	if !providerCanServeResponses(p) {
		// Only OpenAI-protocol providers can have a Responses API of their own.
		p.ResponsesAPI = ""
	}
	secrets := store.ProviderSecretUpdate{APIKey: strings.TrimSpace(req.APIKey) != ""}
	if isCreate && !secrets.APIKey {
		p.APIKey = ""
	}
	if p.Type != "bedrock" {
		p.AWSRegion = ""
		p.AWSAuthMethod = ""
		p.AWSAccessKeyID = ""
		p.AWSSecretAccessKey = ""
		p.AWSSessionToken = ""
		p.BedrockAPIKey = ""
		secrets.AWSCredentials = true
		secrets.BedrockAPIKey = true
	}
	if !isVertexProvider(p) {
		p.GCPProject = ""
		p.GCPLocation = ""
		p.GCPAuthMethod = ""
		p.GCPCredentialsJSON = ""
		secrets.GCPCredentials = true
	}
	var problem string
	switch {
	case p.Type == "bedrock":
		problem = normalizeBedrockProvider(&p, &secrets, isCreate)
	case isVertexProvider(p):
		problem = normalizeVertexProvider(&p, &secrets, isCreate)
	}
	if problem != "" {
		return fail(problem)
	}
	return p, secrets, nil
}

// normalizeBedrockProvider validates and fills in the AWS settings of a
// Bedrock provider. It returns a message describing the first problem, or "".
func normalizeBedrockProvider(p *store.Provider, secrets *store.ProviderSecretUpdate, isCreate bool) string {
	// Bedrock providers authenticate via AWS, not a base URL or bearer env var.
	p.BaseURL = ""
	p.APIKey = ""
	p.APIKeyEnv = ""
	secrets.APIKey = true
	if p.AWSAuthMethod == "" {
		p.AWSAuthMethod = "chain"
	}
	switch p.AWSAuthMethod {
	case "chain":
		p.AWSAccessKeyID = ""
		p.AWSSecretAccessKey = ""
		p.AWSSessionToken = ""
		p.BedrockAPIKey = ""
		secrets.AWSCredentials = true
		secrets.BedrockAPIKey = true
	case "keys":
		if p.AWSAccessKeyID == "" {
			return "aws_access_key_id is required for access-key auth"
		}
		if isCreate && p.AWSSecretAccessKey == "" {
			return "aws_secret_access_key is required for access-key auth"
		}
		secrets.AWSCredentials = p.AWSSecretAccessKey != ""
		p.BedrockAPIKey = ""
		secrets.BedrockAPIKey = true
	case "api_key":
		if isCreate && p.BedrockAPIKey == "" {
			return "bedrock_api_key is required for API-key auth"
		}
		secrets.BedrockAPIKey = p.BedrockAPIKey != ""
		p.AWSAccessKeyID = ""
		p.AWSSecretAccessKey = ""
		p.AWSSessionToken = ""
		secrets.AWSCredentials = true
	default:
		return "aws_auth_method must be chain, keys, or api_key"
	}
	return ""
}

func providerAuditDetails(p store.Provider, secrets store.ProviderSecretUpdate) map[string]any {
	return map[string]any{
		"id":                      p.ID,
		"name":                    p.Name,
		"type":                    p.Type,
		"base_url":                p.BaseURL,
		"api_key_env":             p.APIKeyEnv,
		"azure_api_version":       p.AzureAPIVersion,
		"beta_header_prefixes":    p.BetaHeaderPrefixes,
		"responses_api":           p.ResponsesAPI,
		"direct_secret_updated":   secrets.APIKey,
		"aws_region":              p.AWSRegion,
		"aws_auth_method":         p.AWSAuthMethod,
		"aws_credentials_updated": secrets.AWSCredentials,
		"bedrock_api_key_updated": secrets.BedrockAPIKey,
		"gcp_project":             p.GCPProject,
		"gcp_location":            p.GCPLocation,
		"gcp_auth_method":         p.GCPAuthMethod,
		"gcp_credentials_updated": secrets.GCPCredentials,
		"enabled":                 p.Enabled,
	}
}

// defaultAzureAPIVersion is the Azure OpenAI data-plane api-version used when
// a provider does not pin one. 2024-10-21 is the latest GA version.
const defaultAzureAPIVersion = "2024-10-21"

// defaultGoogleBaseURL is the Gemini API's OpenAI-compatible surface. Google
// maintains this compatibility layer for the Gemini Developer API (AI Studio
// keys), covering chat completions, streaming, and tool calls with standard
// Bearer authentication.
const defaultGoogleBaseURL = "https://generativelanguage.googleapis.com/v1beta/openai"

// providerProtocol maps a provider type to the wire protocol it speaks.
// Azure OpenAI deployments and the Gemini API's OpenAI-compatible surface
// speak the OpenAI chat-completions protocol; Claude deployments in Azure AI
// Foundry speak the Anthropic Messages protocol. These types differ only in
// endpoint shape and auth headers. Vertex AI likewise serves both protocols:
// publisher models through an OpenAI-compatible endpoint and Claude through
// the Anthropic Messages protocol.
func providerProtocol(p store.Provider) string {
	switch p.Type {
	case "azure-openai", "google", "vertex":
		return "openai"
	case "azure-anthropic", "vertex-anthropic":
		return "anthropic"
	default:
		return p.Type
	}
}

// ensureStreamUsageOption asks the upstream to include usage in the final
// stream chunk on providers that support but do not default to it, so
// streamed requests are billed from real token counts instead of estimates.
func ensureStreamUsageOption(p store.Provider, raw map[string]any) {
	if p.Type != "google" && p.Type != "vertex" {
		return
	}
	if stream, _ := raw["stream"].(bool); !stream {
		return
	}
	if _, ok := raw["stream_options"]; ok {
		return
	}
	raw["stream_options"] = map[string]any{"include_usage": true}
}

func azureAPIVersion(p store.Provider) string {
	if v := strings.TrimSpace(p.AzureAPIVersion); v != "" {
		return v
	}
	return defaultAzureAPIVersion
}

// openAIChatEndpoint returns the upstream chat-completions URL for an
// OpenAI-protocol provider. Azure OpenAI routes through per-deployment paths
// (the upstream model id is the deployment name) with a required api-version
// query parameter.
func openAIChatEndpoint(p store.Provider, upstreamModel string) string {
	base := strings.TrimRight(p.BaseURL, "/")
	if p.Type == "azure-openai" {
		return base + "/openai/deployments/" + urlpkg.PathEscape(upstreamModel) + "/chat/completions?api-version=" + urlpkg.QueryEscape(azureAPIVersion(p))
	}
	if p.Type == "vertex" {
		return vertexOpenAIEndpoint(p, "chat/completions")
	}
	return base + "/chat/completions"
}

func openAIEmbeddingsEndpoint(p store.Provider, upstreamModel string) string {
	base := strings.TrimRight(p.BaseURL, "/")
	if p.Type == "azure-openai" {
		return base + "/openai/deployments/" + urlpkg.PathEscape(upstreamModel) + "/embeddings?api-version=" + urlpkg.QueryEscape(azureAPIVersion(p))
	}
	return base + "/embeddings"
}

// anthropicMessagesEndpoint returns the upstream Messages URL for a route on
// an Anthropic-protocol provider. Vertex AI names the model in the URL and
// uses a separate method for streaming.
func anthropicMessagesEndpoint(route store.RoutedModel, stream bool) string {
	if route.Provider.Type == "vertex-anthropic" {
		return vertexAnthropicEndpoint(route.Provider, route.Model.ModelID, stream)
	}
	return strings.TrimRight(route.Provider.BaseURL, "/") + "/v1/messages"
}

func anthropicCountTokensEndpoint(p store.Provider) string {
	if p.Type == "vertex-anthropic" {
		return vertexAnthropicCountTokensEndpoint(p)
	}
	return strings.TrimRight(p.BaseURL, "/") + "/v1/messages/count_tokens"
}

func setOpenAIAuthHeader(req *http.Request, p store.Provider) {
	apiKey := providerAPIKey(p)
	if apiKey == "" {
		return
	}
	if p.Type == "azure-openai" {
		req.Header.Set("api-key", apiKey)
		return
	}
	req.Header.Set("Authorization", "Bearer "+apiKey)
}

func setAnthropicAuthHeader(req *http.Request, p store.Provider) {
	apiKey := providerAPIKey(p)
	if apiKey == "" {
		return
	}
	req.Header.Set("x-api-key", apiKey)
	if p.Type == "azure-anthropic" {
		// Azure AI Foundry accepts the Anthropic-style x-api-key header, but
		// some gateway configurations only honor Azure's api-key header, so
		// send both.
		req.Header.Set("api-key", apiKey)
	}
}

func providerAPIKey(p store.Provider) string {
	if p.APIKeyEnv != "" {
		if value := os.Getenv(p.APIKeyEnv); value != "" {
			return value
		}
	}
	return p.APIKey
}
