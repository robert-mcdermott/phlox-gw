package httpapi

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	urlpkg "net/url"
	"regexp"
	"strings"
	"sync"
	"time"

	"golang.org/x/oauth2"
	"golang.org/x/oauth2/google"

	phloxgw "github.com/robert-mcdermott/phlox-gw"
	"github.com/robert-mcdermott/phlox-gw/internal/store"
)

// Google Vertex AI is served by two provider types that differ only in the
// wire protocol of the models behind them:
//
//   - "vertex" calls Vertex AI's OpenAI-compatible endpoint, which serves
//     Gemini and other publisher models.
//   - "vertex-anthropic" calls Claude models through rawPredict and
//     streamRawPredict, which carry the Anthropic Messages protocol.
//
// Both authenticate with a short-lived OAuth access token instead of an API
// key. The token comes from a service-account key stored with the provider,
// or from Application Default Credentials in the gateway's environment.
const (
	// vertexAnthropicVersion is the anthropic_version value Vertex AI expects
	// in the request body in place of the anthropic-version header.
	vertexAnthropicVersion = "vertex-2023-10-16"
	vertexOAuthScope       = "https://www.googleapis.com/auth/cloud-platform"
	defaultVertexLocation  = "global"

	vertexAuthADC            = "adc"
	vertexAuthServiceAccount = "service_account"

	// vertexTokenTimeout bounds one token exchange. Tokens are cached and
	// refreshed shortly before they expire, so this is paid about once an
	// hour per provider.
	vertexTokenTimeout = 30 * time.Second
)

var (
	vertexLocationPattern = regexp.MustCompile(`^[a-z][a-z0-9-]*$`)
	vertexProjectPattern  = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9.:_-]*$`)
)

func isVertexProvider(p store.Provider) bool {
	return p.Type == "vertex" || p.Type == "vertex-anthropic"
}

// vertexHost returns the API host for a location. The global location and the
// "us" and "eu" multi-regions have their own hosts; every other location is a
// region with a region-prefixed host.
func vertexHost(location string) string {
	switch location {
	case "global":
		return "aiplatform.googleapis.com"
	case "us", "eu":
		return "aiplatform." + location + ".rep.googleapis.com"
	default:
		return location + "-aiplatform.googleapis.com"
	}
}

// vertexLocationRoot returns the URL prefix shared by every call to one
// project and location. A provider's base URL, when set, replaces the public
// host, for example to reach Vertex AI through Private Service Connect.
func vertexLocationRoot(p store.Provider) string {
	location := p.GCPLocation
	if location == "" {
		location = defaultVertexLocation
	}
	base := strings.TrimRight(strings.TrimSpace(p.BaseURL), "/")
	if base == "" {
		base = "https://" + vertexHost(location)
	}
	return base + "/v1/projects/" + urlpkg.PathEscape(p.GCPProject) + "/locations/" + urlpkg.PathEscape(location)
}

func vertexOpenAIEndpoint(p store.Provider, operation string) string {
	return vertexLocationRoot(p) + "/endpoints/openapi/" + operation
}

// vertexAnthropicEndpoint returns the URL for a Claude model. The model is
// named in the URL, and streaming uses a different method than a plain call.
func vertexAnthropicEndpoint(p store.Provider, upstreamModel string, stream bool) string {
	method := "rawPredict"
	if stream {
		method = "streamRawPredict"
	}
	return vertexLocationRoot(p) + "/publishers/anthropic/models/" + urlpkg.PathEscape(upstreamModel) + ":" + method
}

func vertexAnthropicCountTokensEndpoint(p store.Provider) string {
	return vertexLocationRoot(p) + "/publishers/anthropic/models/count-tokens:rawPredict"
}

// openAIUpstreamModel returns the model name to put in an OpenAI-protocol
// request body. Vertex AI names models as publisher/model, so a bare Gemini
// name gets the google publisher.
func openAIUpstreamModel(p store.Provider, modelID string) string {
	if p.Type == "vertex" && !strings.Contains(modelID, "/") {
		return "google/" + modelID
	}
	return modelID
}

// setAnthropicUpstreamModel writes the upstream model into an Anthropic
// Messages request body the way the provider expects it. Vertex AI takes the
// model from the URL and requires the API version in the body.
func setAnthropicUpstreamModel(p store.Provider, raw map[string]any, modelID string) {
	if p.Type != "vertex-anthropic" {
		raw["model"] = modelID
		return
	}
	delete(raw, "model")
	if version, _ := raw["anthropic_version"].(string); version == "" {
		raw["anthropic_version"] = vertexAnthropicVersion
	}
}

// upstreamUserAgent identifies the gateway and its version to providers.
var upstreamUserAgent = "Phlox-GW/" + strings.TrimPrefix(phloxgw.Version(), "v")

// sendUpstream adds the provider's credentials to a request and sends it. A
// failure to obtain credentials is returned like a failure to connect, so
// callers report it and routing can fail over to another provider.
func (s *Server) sendUpstream(req *http.Request, p store.Provider) (*http.Response, error) {
	req.Header.Set("User-Agent", upstreamUserAgent)
	switch {
	case isVertexProvider(p):
		token, err := s.vertexAccessToken(p)
		if err != nil {
			return nil, err
		}
		req.Header.Set("Authorization", "Bearer "+token)
		// Vertex AI takes the Anthropic API version from the request body.
		req.Header.Del("anthropic-version")
	case providerProtocol(p) == "anthropic":
		setAnthropicAuthHeader(req, p)
	default:
		setOpenAIAuthHeader(req, p)
	}
	return s.httpClient.Do(req)
}

// vertexTokenCache keeps one token source per provider. A token source caches
// its access token and exchanges credentials for a new one only when the old
// one is about to expire.
type vertexTokenCache struct {
	mu      sync.Mutex
	entries map[string]vertexTokenEntry
}

type vertexTokenEntry struct {
	fingerprint string
	source      oauth2.TokenSource
}

func (s *Server) vertexAccessToken(p store.Provider) (string, error) {
	source, err := s.vertexTokenSource(p)
	if err != nil {
		return "", fmt.Errorf("Vertex AI credentials for provider %s: %w", p.ID, err)
	}
	token, err := source.Token()
	if err != nil {
		return "", fmt.Errorf("Vertex AI access token for provider %s: %w", p.ID, err)
	}
	if token.AccessToken == "" {
		return "", fmt.Errorf("Vertex AI access token for provider %s: the token endpoint returned no access token", p.ID)
	}
	return token.AccessToken, nil
}

func (s *Server) vertexTokenSource(p store.Provider) (oauth2.TokenSource, error) {
	method := p.GCPAuthMethod
	if method == "" {
		method = vertexAuthADC
	}
	sum := sha256.Sum256([]byte(method + "\x00" + p.GCPCredentialsJSON))
	fingerprint := hex.EncodeToString(sum[:])

	s.vertexTokens.mu.Lock()
	defer s.vertexTokens.mu.Unlock()
	if entry, ok := s.vertexTokens.entries[p.ID]; ok && entry.fingerprint == fingerprint {
		return entry.source, nil
	}

	// Token exchanges outlive the request that triggers them, so they run on
	// their own context and client instead of the request's.
	ctx := context.WithValue(context.Background(), oauth2.HTTPClient, &http.Client{
		Transport: s.httpClient.Transport,
		Timeout:   vertexTokenTimeout,
	})
	var source oauth2.TokenSource
	switch method {
	case vertexAuthServiceAccount:
		if strings.TrimSpace(p.GCPCredentialsJSON) == "" {
			return nil, errors.New("no service-account key is stored; enter one in Admin -> Providers")
		}
		// JWTConfigFromJSON accepts service-account keys only. Other
		// credential file types can name arbitrary URLs for the gateway to
		// call and are not accepted from the dashboard.
		conf, err := google.JWTConfigFromJSON([]byte(p.GCPCredentialsJSON), vertexOAuthScope)
		if err != nil {
			return nil, err
		}
		source = conf.TokenSource(ctx)
	case vertexAuthADC:
		creds, err := google.FindDefaultCredentials(ctx, vertexOAuthScope)
		if err != nil {
			// Not cached, so credentials that appear later are picked up.
			return nil, err
		}
		source = creds.TokenSource
	default:
		return nil, fmt.Errorf("unknown authentication method %q", method)
	}
	if s.vertexTokens.entries == nil {
		s.vertexTokens.entries = map[string]vertexTokenEntry{}
	}
	s.vertexTokens.entries[p.ID] = vertexTokenEntry{fingerprint: fingerprint, source: source}
	return source, nil
}

// serviceAccountKey holds the fields of a Google service-account key file the
// gateway reads directly.
type serviceAccountKey struct {
	Type        string `json:"type"`
	ProjectID   string `json:"project_id"`
	ClientEmail string `json:"client_email"`
	PrivateKey  string `json:"private_key"`
}

// parseServiceAccountKey checks that text is a usable service-account key.
func parseServiceAccountKey(text string) (serviceAccountKey, error) {
	var key serviceAccountKey
	if err := json.Unmarshal([]byte(text), &key); err != nil {
		return key, errors.New("the service-account key is not valid JSON; paste the whole key file")
	}
	if key.Type != "service_account" {
		return key, errors.New(`the key file's "type" must be "service_account"`)
	}
	if key.ClientEmail == "" || key.PrivateKey == "" {
		return key, errors.New("the service-account key is missing client_email or private_key")
	}
	if _, err := google.JWTConfigFromJSON([]byte(text), vertexOAuthScope); err != nil {
		return key, fmt.Errorf("the service-account key cannot be used: %w", err)
	}
	return key, nil
}

// normalizeVertexProvider validates and fills in the Vertex AI settings of a
// provider. It returns a message describing the first problem, or "".
func normalizeVertexProvider(p *store.Provider, secrets *store.ProviderSecretUpdate, isCreate bool) string {
	// Vertex AI authenticates with Google Cloud credentials, not an API key.
	p.APIKey = ""
	p.APIKeyEnv = ""
	secrets.APIKey = true

	if p.GCPAuthMethod == "" {
		p.GCPAuthMethod = vertexAuthADC
	}
	switch p.GCPAuthMethod {
	case vertexAuthADC:
		p.GCPCredentialsJSON = ""
		secrets.GCPCredentials = true
	case vertexAuthServiceAccount:
		if p.GCPCredentialsJSON == "" {
			if isCreate {
				return "gcp_credentials_json is required for service-account auth"
			}
			// Blank on an update keeps the stored key.
			secrets.GCPCredentials = false
			break
		}
		key, err := parseServiceAccountKey(p.GCPCredentialsJSON)
		if err != nil {
			return err.Error()
		}
		if p.GCPProject == "" {
			p.GCPProject = key.ProjectID
		}
		secrets.GCPCredentials = true
	default:
		return "gcp_auth_method must be adc or service_account"
	}

	if p.GCPProject == "" {
		return "gcp_project is required for Vertex AI providers"
	}
	if !vertexProjectPattern.MatchString(p.GCPProject) {
		return "gcp_project is not a valid Google Cloud project ID"
	}
	if p.GCPLocation == "" {
		p.GCPLocation = defaultVertexLocation
	}
	if !vertexLocationPattern.MatchString(p.GCPLocation) {
		return "gcp_location must be a location such as global, us, or us-east5"
	}
	if p.BaseURL != "" {
		parsed, err := urlpkg.Parse(p.BaseURL)
		if err != nil || (parsed.Scheme != "https" && parsed.Scheme != "http") || parsed.Host == "" {
			return "base_url must be an http or https URL, or blank to use the standard Vertex AI endpoint"
		}
	}
	return ""
}
