package httpapi

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"reflect"
	"sort"
	"strings"
	"time"

	"github.com/robert-mcdermott/phlox-gw/internal/auth"
	"github.com/robert-mcdermott/phlox-gw/internal/store"
)

// A signed configuration export can be imported into the gateway that made
// it, to restore it, or into another gateway, to promote configuration from
// one environment to the next.
//
// An import is accepted only when the export was signed by this gateway's own
// signing key or by a key listed in PHLOX_GW_CONFIG_TRUSTED_KEYS. The public
// key embedded in an export proves nothing by itself, since anyone can sign a
// file with a key of their own, so it is used only to look the signer up.
//
// The signature is checked against the export re-encoded from its parsed
// form. That makes verification independent of whitespace, and it means the
// export types in config_export.go define the signed form: a field added to
// them must be omitted when empty, or exports made by earlier versions stop
// verifying.

const (
	configImportModeMerge   = "merge"
	configImportModeReplace = "replace"

	// maxConfigImportBytes bounds an uploaded export. A real one is a few
	// kilobytes per provider and model.
	maxConfigImportBytes = 8 << 20
)

type configImportResponse struct {
	Applied    bool                         `json:"applied"`
	Mode       string                       `json:"mode"`
	PlanDigest string                       `json:"plan_digest"`
	Bundle     configImportBundleInfo       `json:"bundle"`
	Summary    map[string]configImportCount `json:"summary"`
	Changes    []configImportChange         `json:"changes"`
	Warnings   []string                     `json:"warnings"`
}

type configImportBundleInfo struct {
	GeneratedAt time.Time `json:"generated_at"`
	KeyID       string    `json:"key_id"`
	// SignedBy is "this gateway" or "trusted key".
	SignedBy string `json:"signed_by"`
}

type configImportCount struct {
	Create    int `json:"create"`
	Update    int `json:"update"`
	Delete    int `json:"delete"`
	Unchanged int `json:"unchanged"`
}

type configImportChange struct {
	Section string `json:"section"`
	Action  string `json:"action"`
	Key     string `json:"key"`
	Detail  string `json:"detail,omitempty"`
}

// configImportPlan is what an import would do: the changes to store, and the
// description of them shown to the administrator.
type configImportPlan struct {
	changes  store.ConfigChangeSet
	summary  map[string]configImportCount
	listed   []configImportChange
	warnings []string
	problems []string
}

func (p *configImportPlan) record(section, action, key, detail string) {
	count := p.summary[section]
	switch action {
	case "create":
		count.Create++
	case "update":
		count.Update++
	case "delete":
		count.Delete++
	default:
		count.Unchanged++
		p.summary[section] = count
		return
	}
	p.summary[section] = count
	p.listed = append(p.listed, configImportChange{Section: section, Action: action, Key: key, Detail: detail})
}

func (p *configImportPlan) problem(format string, args ...any) {
	p.problems = append(p.problems, fmt.Sprintf(format, args...))
}

func (p *configImportPlan) warn(format string, args ...any) {
	p.warnings = append(p.warnings, fmt.Sprintf(format, args...))
}

func (s *Server) adminConfigSigningKeyInfo(w http.ResponseWriter, r *http.Request, _ store.User) {
	key, err := s.adminConfigSigningKey()
	if err != nil {
		respondError(w, http.StatusInternalServerError, err.Error())
		return
	}
	trusted := make([]string, 0, len(s.cfg.ConfigTrustedKeys))
	for _, publicKey := range s.cfg.ConfigTrustedKeys {
		trusted = append(trusted, adminConfigKeyID(publicKey))
	}
	respondJSON(w, http.StatusOK, map[string]any{
		"algorithm":       adminConfigSigningAlgorithm,
		"key_id":          key.KeyID,
		"public_key":      base64.StdEncoding.EncodeToString(key.PublicKey),
		"trusted_key_ids": trusted,
	})
}

func (s *Server) adminConfigImportPreview(w http.ResponseWriter, r *http.Request, _ store.User) {
	response, _, ok := s.prepareConfigImport(w, r)
	if !ok {
		return
	}
	respondJSON(w, http.StatusOK, response)
}

func (s *Server) adminConfigImport(w http.ResponseWriter, r *http.Request, admin store.User) {
	response, plan, ok := s.prepareConfigImport(w, r)
	if !ok {
		return
	}
	if expected := strings.TrimSpace(r.URL.Query().Get("plan_digest")); expected != "" && expected != response.PlanDigest {
		respondError(w, http.StatusConflict, "the configuration changed after the import was previewed; preview it again before applying")
		return
	}
	if err := s.store.ApplyConfigChangeSet(r.Context(), plan.changes); err != nil {
		if errors.Is(err, store.ErrConflict) || errors.Is(err, store.ErrNotFound) {
			respondError(w, http.StatusConflict, "nothing was imported: the configuration changed while the import was being applied ("+err.Error()+"); preview it again")
			return
		}
		respondError(w, http.StatusInternalServerError, "nothing was imported: "+err.Error())
		return
	}
	response.Applied = true
	details := map[string]any{
		"mode":         response.Mode,
		"key_id":       response.Bundle.KeyID,
		"signed_by":    response.Bundle.SignedBy,
		"generated_at": response.Bundle.GeneratedAt.Format(time.RFC3339),
		"warnings":     len(response.Warnings),
	}
	for section, count := range response.Summary {
		details[section] = fmt.Sprintf("%d created, %d updated, %d deleted", count.Create, count.Update, count.Delete)
	}
	s.audit(r, admin, "config.import", "configuration", "admin_config", "Signed admin configuration import", details)
	respondJSON(w, http.StatusOK, response)
}

// prepareConfigImport reads an uploaded export, verifies it, and works out
// what importing it would change. It writes the error response itself.
func (s *Server) prepareConfigImport(w http.ResponseWriter, r *http.Request) (configImportResponse, configImportPlan, bool) {
	mode := strings.TrimSpace(r.URL.Query().Get("mode"))
	if mode == "" {
		mode = configImportModeMerge
	}
	if mode != configImportModeMerge && mode != configImportModeReplace {
		respondError(w, http.StatusBadRequest, "mode must be merge or replace")
		return configImportResponse{}, configImportPlan{}, false
	}
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxConfigImportBytes))
	if err != nil {
		respondError(w, http.StatusRequestEntityTooLarge, "the configuration file is too large")
		return configImportResponse{}, configImportPlan{}, false
	}
	bundle, signedBy, err := s.verifyConfigBundle(raw)
	if err != nil {
		respondError(w, http.StatusBadRequest, err.Error())
		return configImportResponse{}, configImportPlan{}, false
	}
	plan, err := s.planConfigImport(r.Context(), bundle.Payload, mode)
	if err != nil {
		respondError(w, http.StatusInternalServerError, err.Error())
		return configImportResponse{}, configImportPlan{}, false
	}
	if len(plan.problems) > 0 {
		respondJSON(w, http.StatusUnprocessableEntity, map[string]any{"error": map[string]any{
			"message":  "the configuration cannot be imported: " + strings.Join(plan.problems, "; "),
			"problems": plan.problems,
		}})
		return configImportResponse{}, configImportPlan{}, false
	}
	if plan.listed == nil {
		plan.listed = []configImportChange{}
	}
	if plan.warnings == nil {
		plan.warnings = []string{}
	}
	response := configImportResponse{
		Mode:     mode,
		Bundle:   configImportBundleInfo{GeneratedAt: bundle.GeneratedAt, KeyID: bundle.Signature.KeyID, SignedBy: signedBy},
		Summary:  plan.summary,
		Changes:  plan.listed,
		Warnings: plan.warnings,
	}
	response.PlanDigest = configImportPlanDigest(mode, bundle.Signature.Value, plan.listed)
	return response, plan, true
}

// configImportPlanDigest identifies a plan, so that applying an import can
// be refused when it would no longer do what the preview showed.
func configImportPlanDigest(mode, signature string, changes []configImportChange) string {
	body, _ := json.Marshal(struct {
		Mode      string               `json:"mode"`
		Signature string               `json:"signature"`
		Changes   []configImportChange `json:"changes"`
	}{mode, signature, changes})
	sum := sha256.Sum256(body)
	return hex.EncodeToString(sum[:])
}

// verifyConfigBundle parses an export and checks that it was signed by a key
// this gateway trusts and has not been changed since. It reports who signed
// it: "this gateway" or "trusted key".
func (s *Server) verifyConfigBundle(raw []byte) (signedAdminConfigExport, string, error) {
	var bundle signedAdminConfigExport
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&bundle); err != nil {
		if strings.Contains(err.Error(), "unknown field") {
			return bundle, "", fmt.Errorf("the file has settings this version of Phlox-GW does not know (%v); it may come from a newer version", err)
		}
		return bundle, "", errors.New("the file is not a Phlox-GW configuration export: " + err.Error())
	}
	if bundle.Kind != adminConfigExportKind {
		return bundle, "", errors.New("the file is not a Phlox-GW configuration export")
	}
	if bundle.Version != adminConfigExportVersion || bundle.Payload.SchemaVersion < 1 || bundle.Payload.SchemaVersion > adminConfigExportSchema {
		return bundle, "", errors.New("the export uses a format this version of Phlox-GW does not support; it may come from a newer version")
	}
	if bundle.Signature.Algorithm != adminConfigSigningAlgorithm {
		return bundle, "", errors.New("the export is not signed with a supported algorithm")
	}
	publicKey, err := base64.StdEncoding.DecodeString(bundle.Signature.PublicKey)
	if err != nil || len(publicKey) != ed25519.PublicKeySize {
		return bundle, "", errors.New("the export's signature is malformed")
	}
	signature, err := base64.StdEncoding.DecodeString(bundle.Signature.Value)
	if err != nil || len(signature) != ed25519.SignatureSize {
		return bundle, "", errors.New("the export's signature is malformed")
	}

	signedBy := ""
	own, err := s.adminConfigSigningKey()
	if err != nil {
		return bundle, "", err
	}
	if own.PublicKey.Equal(ed25519.PublicKey(publicKey)) {
		signedBy = "this gateway"
	} else {
		for _, trusted := range s.cfg.ConfigTrustedKeys {
			if trusted.Equal(ed25519.PublicKey(publicKey)) {
				signedBy = "trusted key"
				break
			}
		}
	}
	if signedBy == "" {
		return bundle, "", fmt.Errorf("the export was signed by a key this gateway does not trust (key ID %s). "+
			"To accept exports from the gateway that made it, copy that gateway's public key from its Admin -> Configuration page "+
			"into PHLOX_GW_CONFIG_TRUSTED_KEYS on this gateway and restart it", adminConfigKeyID(publicKey))
	}

	signed, err := json.Marshal(bundle.signedContent())
	if err != nil {
		return bundle, "", err
	}
	if !ed25519.Verify(publicKey, signed, signature) {
		return bundle, "", errors.New("the export's signature does not match its contents; the file was changed after it was exported")
	}
	return bundle, signedBy, nil
}

// planConfigImport compares an export with the stored configuration. In merge
// mode it adds and updates; in replace mode it also removes providers,
// models, budgets, and rate limits that the export does not contain.
func (s *Server) planConfigImport(ctx context.Context, payload adminConfigExportPayload, mode string) (configImportPlan, error) {
	plan := configImportPlan{summary: map[string]configImportCount{
		"providers": {}, "models": {}, "budgets": {}, "rate_limits": {}, "guardrails": {},
	}}
	replace := mode == configImportModeReplace

	providers, err := s.store.ListProviders(ctx)
	if err != nil {
		return plan, err
	}
	models, err := s.store.ListModels(ctx, true)
	if err != nil {
		return plan, err
	}
	budgets, err := s.store.ListBudgets(ctx)
	if err != nil {
		return plan, err
	}
	rateLimits, err := s.store.ListRateLimits(ctx)
	if err != nil {
		return plan, err
	}
	guardrails, err := s.store.GetGuardrailPolicy(ctx)
	if err != nil {
		return plan, err
	}
	users, err := s.store.ListUsers(ctx)
	if err != nil {
		return plan, err
	}

	providersAfter := planProviderImport(&plan, payload.Providers, providers, replace)
	routesAfter, err := planModelImport(&plan, payload.Models, models, providersAfter, replace)
	if err != nil {
		return plan, err
	}
	if err := planBudgetImport(&plan, payload.Budgets, budgets, replace); err != nil {
		return plan, err
	}
	if err := planRateLimitImport(&plan, payload.RateLimits, rateLimits, replace); err != nil {
		return plan, err
	}
	planGuardrailImport(&plan, payload.Guardrails, guardrails)
	warnAboutImportReferences(&plan, payload, providersAfter, routesAfter, users)
	return plan, nil
}

// planProviderImport plans the provider changes and returns the IDs of the
// providers that will exist afterwards.
func planProviderImport(plan *configImportPlan, incoming []adminProviderConfigExport, existing []store.Provider, replace bool) map[string]bool {
	existingByID := make(map[string]store.Provider, len(existing))
	for _, p := range existing {
		existingByID[p.ID] = p
	}
	after := map[string]bool{}
	if !replace {
		for id := range existingByID {
			after[id] = true
		}
	}
	seen := map[string]bool{}
	for _, item := range incoming {
		id := strings.TrimSpace(item.ID)
		if seen[id] {
			plan.problem("provider %q appears more than once", id)
			continue
		}
		seen[id] = true
		current, exists := existingByID[id]

		input := providerInput{
			ID: id, Name: item.Name, Type: item.Type, BaseURL: item.BaseURL, APIKeyEnv: item.APIKeyEnv,
			AzureAPIVersion: item.AzureAPIVersion, BetaHeaderPrefixes: item.BetaPrefixes, ResponsesAPI: item.ResponsesAPI,
			AWSRegion: item.AWSRegion, AWSAuthMethod: item.AWSAuthMethod, AWSAccessKeyID: item.AWSAccessKeyID,
			GCPProject: item.GCPProject, GCPLocation: item.GCPLocation, GCPAuthMethod: item.GCPAuthMethod,
			Enabled: item.Enabled,
		}
		if input.Type == "bedrock" && input.AWSAuthMethod == "keys" && input.AWSAccessKeyID == "" {
			// Exports made before v0.3.0 do not carry the access key ID.
			if exists && current.Type == "bedrock" {
				input.AWSAccessKeyID = current.AWSAccessKeyID
			}
			if input.AWSAccessKeyID == "" {
				plan.problem("provider %q uses AWS access keys, but the export does not include its access key ID; create the provider in Admin -> Providers first, then import again", id)
				continue
			}
		}
		// Validated as an update: an export never carries credentials, so
		// none can be required here. What is missing is reported below.
		normalized, secrets, err := normalizeProviderInput(input, false)
		if err != nil {
			plan.problem("provider %q: %v", id, err)
			continue
		}

		result := normalized
		if exists {
			result = providerAfterUpdate(current, normalized, secrets)
		}
		if missing := missingProviderCredential(result, item.SecretSource); missing != "" {
			if result.Enabled {
				plan.warn("Provider %q is imported disabled: its %s is not part of an export. Enter it in Admin -> Providers, then enable the provider.", id, missing)
			}
			result.Enabled = false
			normalized.Enabled = false
		}
		after[id] = true

		var changed []string
		if exists {
			changed = changedFields(exportProviders([]store.Provider{current})[0], exportProviders([]store.Provider{result})[0])
			if len(changed) == 0 {
				plan.record("providers", "unchanged", id, "")
				continue
			}
		}
		if result.Enabled && result.APIKeyEnv != "" && result.APIKey == "" && os.Getenv(result.APIKeyEnv) == "" {
			plan.warn("Provider %q reads its API key from the environment variable %s, which is not set on this gateway.", id, result.APIKeyEnv)
		}
		if !exists {
			plan.changes.CreateProviders = append(plan.changes.CreateProviders, normalized)
			plan.record("providers", "create", id, "")
			continue
		}
		plan.changes.UpdateProviders = append(plan.changes.UpdateProviders, store.ProviderChange{Provider: normalized, Secrets: secrets})
		plan.record("providers", "update", id, strings.Join(changed, ", "))
	}
	if replace {
		for _, p := range existing {
			if !seen[p.ID] {
				plan.changes.DeleteProviderIDs = append(plan.changes.DeleteProviderIDs, p.ID)
				plan.record("providers", "delete", p.ID, "")
			}
		}
	}
	return after
}

// providerAfterUpdate returns what a stored provider will hold once an update
// is written: the submitted settings, and the stored credentials except the
// ones the update overwrites.
func providerAfterUpdate(current, update store.Provider, secrets store.ProviderSecretUpdate) store.Provider {
	result := update
	result.APIKey = current.APIKey
	result.AWSSecretAccessKey = current.AWSSecretAccessKey
	result.AWSSessionToken = current.AWSSessionToken
	result.BedrockAPIKey = current.BedrockAPIKey
	result.GCPCredentialsJSON = current.GCPCredentialsJSON
	if secrets.APIKey {
		result.APIKey = update.APIKey
	}
	if secrets.AWSCredentials {
		result.AWSSecretAccessKey = update.AWSSecretAccessKey
		result.AWSSessionToken = update.AWSSessionToken
	}
	if secrets.BedrockAPIKey {
		result.BedrockAPIKey = update.BedrockAPIKey
	}
	if secrets.GCPCredentials {
		result.GCPCredentialsJSON = update.GCPCredentialsJSON
	}
	return result
}

// missingProviderCredential names the stored credential a provider needs and
// does not have, or returns "". secretSource is what the export recorded
// about where the source gateway kept the credential.
func missingProviderCredential(p store.Provider, secretSource string) string {
	switch {
	case p.Type == "bedrock" && p.AWSAuthMethod == "keys" && p.AWSSecretAccessKey == "":
		return "AWS secret access key"
	case p.Type == "bedrock" && p.AWSAuthMethod == "api_key" && p.BedrockAPIKey == "":
		return "Bedrock API key"
	case isVertexProvider(p) && p.GCPAuthMethod == vertexAuthServiceAccount && p.GCPCredentialsJSON == "":
		return "service-account key"
	case secretSource == "direct-redacted" && p.APIKey == "" && p.APIKeyEnv == "":
		return "API key"
	}
	return ""
}

// planModelImport plans the model changes and returns the routes that will
// exist afterwards. Models are matched by route, which is what clients call.
func planModelImport(plan *configImportPlan, incoming []adminModelConfigExport, existing []store.Model, providersAfter map[string]bool, replace bool) (map[string]bool, error) {
	existingByRoute := make(map[string]store.Model, len(existing))
	for _, m := range existing {
		existingByRoute[m.Route] = m
	}
	incomingRoutes := map[string]bool{}
	for _, item := range incoming {
		incomingRoutes[strings.TrimSpace(item.Route)] = true
	}
	// IDs that stay in use: models that are kept, plus the ones created here.
	usedIDs := map[string]bool{}
	after := map[string]bool{}
	for _, m := range existing {
		if !replace || incomingRoutes[m.Route] {
			usedIDs[m.ID] = true
			after[m.Route] = true
		}
	}
	seen := map[string]bool{}
	for _, item := range incoming {
		healthRouting := item.HealthRoutingEnabled
		m, err := normalizeModelInput(modelInput{
			ID: item.ID, ProviderID: item.ProviderID, ModelID: item.ModelID, Route: item.Route, DisplayName: item.DisplayName,
			InputCostPerMillion: item.InputCostPerMillion, OutputCostPerMillion: item.OutputCostPerMillion,
			CacheReadCostPerMillion: item.CacheReadCostPerMillion, CacheWriteCostPerMillion: item.CacheWriteCostPerMillion,
			ContextWindow: item.ContextWindow, SupportsStreaming: item.SupportsStreaming, Enabled: item.Enabled,
			FallbackRoutes: item.FallbackRoutes, WeightedRoutes: item.WeightedRoutes,
			RetryAttempts: item.RetryAttempts, RequestTimeoutMS: item.RequestTimeoutMS, HealthRoutingEnabled: &healthRouting,
		})
		if err != nil {
			plan.problem("model %q: %v", item.Route, err)
			continue
		}
		if seen[m.Route] {
			plan.problem("model route %q appears more than once", m.Route)
			continue
		}
		seen[m.Route] = true
		if !providersAfter[m.ProviderID] {
			plan.problem("model %q belongs to provider %q, which is not in the export or on this gateway", m.Route, m.ProviderID)
			continue
		}
		after[m.Route] = true

		if current, exists := existingByRoute[m.Route]; exists {
			m.ID = current.ID
			changed := changedFields(exportModels([]store.Model{current})[0], exportModels([]store.Model{m})[0])
			if len(changed) == 0 {
				plan.record("models", "unchanged", m.Route, "")
				continue
			}
			plan.changes.UpdateModels = append(plan.changes.UpdateModels, m)
			plan.record("models", "update", m.Route, strings.Join(changed, ", "))
			continue
		}
		if m.ID == "" || usedIDs[m.ID] {
			if m.ID, err = auth.RandomID("model"); err != nil {
				return nil, err
			}
		}
		usedIDs[m.ID] = true
		plan.changes.CreateModels = append(plan.changes.CreateModels, m)
		plan.record("models", "create", m.Route, "")
	}
	if replace {
		for _, m := range existing {
			if !seen[m.Route] {
				plan.changes.DeleteModelIDs = append(plan.changes.DeleteModelIDs, m.ID)
				plan.record("models", "delete", m.Route, "")
			}
		}
	}
	return after, nil
}

func scopeKey(scopeType, scopeValue string) string {
	return scopeType + " " + scopeValue
}

// planBudgetImport plans the budget changes. Budgets are matched by scope.
func planBudgetImport(plan *configImportPlan, incoming []adminBudgetConfigExport, existing []store.Budget, replace bool) error {
	existingByScope := make(map[string]store.Budget, len(existing))
	for _, b := range existing {
		existingByScope[scopeKey(b.ScopeType, b.ScopeValue)] = b
	}
	incomingScopes := map[string]bool{}
	for _, item := range incoming {
		incomingScopes[scopeKey(item.ScopeType, item.ScopeValue)] = true
	}
	usedIDs := map[string]bool{}
	for _, b := range existing {
		if !replace || incomingScopes[scopeKey(b.ScopeType, b.ScopeValue)] {
			usedIDs[b.ID] = true
		}
	}
	seen := map[string]bool{}
	for _, item := range incoming {
		b, err := normalizeBudget(store.Budget{ID: strings.TrimSpace(item.ID), ScopeType: item.ScopeType, ScopeValue: item.ScopeValue, LimitUSD: item.LimitUSD, WarnPct: item.WarnPct, IsActive: item.IsActive})
		key := scopeKey(item.ScopeType, item.ScopeValue)
		if err != nil {
			plan.problem("budget %q: %v", key, err)
			continue
		}
		if seen[key] {
			plan.problem("budget %q appears more than once", key)
			continue
		}
		seen[key] = true
		if current, exists := existingByScope[key]; exists {
			b.ID = current.ID
			changed := changedFields(exportBudgets([]store.Budget{current})[0], exportBudgets([]store.Budget{b})[0])
			if len(changed) == 0 {
				plan.record("budgets", "unchanged", key, "")
				continue
			}
			plan.changes.UpdateBudgets = append(plan.changes.UpdateBudgets, b)
			plan.record("budgets", "update", key, strings.Join(changed, ", "))
			continue
		}
		if b.ID == "" || usedIDs[b.ID] {
			if b.ID, err = auth.RandomID("budget"); err != nil {
				return err
			}
		}
		usedIDs[b.ID] = true
		plan.changes.CreateBudgets = append(plan.changes.CreateBudgets, b)
		plan.record("budgets", "create", key, "")
	}
	if replace {
		for _, b := range existing {
			if key := scopeKey(b.ScopeType, b.ScopeValue); !seen[key] {
				plan.changes.DeleteBudgetIDs = append(plan.changes.DeleteBudgetIDs, b.ID)
				plan.record("budgets", "delete", key, "")
			}
		}
	}
	return nil
}

// planRateLimitImport plans the rate limit changes, matched by scope.
func planRateLimitImport(plan *configImportPlan, incoming []adminRateLimitConfigExport, existing []store.RateLimit, replace bool) error {
	existingByScope := make(map[string]store.RateLimit, len(existing))
	for _, rl := range existing {
		existingByScope[scopeKey(rl.ScopeType, rl.ScopeValue)] = rl
	}
	incomingScopes := map[string]bool{}
	for _, item := range incoming {
		incomingScopes[scopeKey(strings.TrimSpace(item.ScopeType), strings.TrimSpace(item.ScopeValue))] = true
	}
	usedIDs := map[string]bool{}
	for _, rl := range existing {
		if !replace || incomingScopes[scopeKey(rl.ScopeType, rl.ScopeValue)] {
			usedIDs[rl.ID] = true
		}
	}
	seen := map[string]bool{}
	for _, item := range incoming {
		rl, err := normalizeRateLimit(store.RateLimit{ID: strings.TrimSpace(item.ID), ScopeType: item.ScopeType, ScopeValue: item.ScopeValue, RPMLimit: item.RPMLimit, TPMLimit: item.TPMLimit, IsActive: item.IsActive})
		if err != nil {
			plan.problem("rate limit %q: %v", scopeKey(item.ScopeType, item.ScopeValue), err)
			continue
		}
		key := scopeKey(rl.ScopeType, rl.ScopeValue)
		if seen[key] {
			plan.problem("rate limit %q appears more than once", key)
			continue
		}
		seen[key] = true
		if current, exists := existingByScope[key]; exists {
			rl.ID = current.ID
			changed := changedFields(exportRateLimits([]store.RateLimit{current})[0], exportRateLimits([]store.RateLimit{rl})[0])
			if len(changed) == 0 {
				plan.record("rate_limits", "unchanged", key, "")
				continue
			}
			plan.changes.UpdateRateLimits = append(plan.changes.UpdateRateLimits, rl)
			plan.record("rate_limits", "update", key, strings.Join(changed, ", "))
			continue
		}
		if rl.ID == "" || usedIDs[rl.ID] {
			if rl.ID, err = auth.RandomID("limit"); err != nil {
				return err
			}
		}
		usedIDs[rl.ID] = true
		plan.changes.CreateRateLimits = append(plan.changes.CreateRateLimits, rl)
		plan.record("rate_limits", "create", key, "")
	}
	if replace {
		for _, rl := range existing {
			if key := scopeKey(rl.ScopeType, rl.ScopeValue); !seen[key] {
				plan.changes.DeleteRateLimitIDs = append(plan.changes.DeleteRateLimitIDs, rl.ID)
				plan.record("rate_limits", "delete", key, "")
			}
		}
	}
	return nil
}

// planGuardrailImport plans the guardrail policy change. There is one
// policy, so it is replaced as a whole in both modes.
func planGuardrailImport(plan *configImportPlan, incoming adminGuardrailConfigExport, current store.GuardrailPolicy) {
	if incoming.ID == "" && incoming.InputAction == "" && incoming.OutputAction == "" {
		// The export has no guardrail section.
		return
	}
	patterns := make([]store.GuardrailCustomPattern, 0, len(incoming.CustomPatterns))
	for _, pattern := range incoming.CustomPatterns {
		patterns = append(patterns, store.GuardrailCustomPattern{
			ID: pattern.ID, Name: pattern.Name, Pattern: pattern.Pattern, Action: pattern.Action,
			RedactionText: pattern.RedactionText, Enabled: pattern.Enabled,
		})
	}
	policy, err := normalizeGuardrailPolicyInput(store.GuardrailPolicy{
		ID: "default", Enabled: incoming.Enabled, InputAction: incoming.InputAction, OutputAction: incoming.OutputAction,
		DetectEmail: incoming.DetectEmail, DetectPhone: incoming.DetectPhone, DetectSSN: incoming.DetectSSN,
		DetectCreditCard: incoming.DetectCreditCard, DetectAPIKey: incoming.DetectAPIKey,
		CustomPatterns: patterns, RedactionText: incoming.RedactionText, StreamingBlockMode: incoming.StreamingBlockMode,
	})
	if err != nil {
		plan.problem("guardrail policy: %v", err)
		return
	}
	changed := changedFields(exportGuardrails(current), exportGuardrails(policy))
	if len(changed) == 0 {
		plan.record("guardrails", "unchanged", "policy", "")
		return
	}
	plan.changes.Guardrails = &policy
	plan.record("guardrails", "update", "policy", strings.Join(changed, ", "))
}

// warnAboutImportReferences reports settings in an export that point at
// something the gateway will not have after the import. They are imported
// anyway, because they are harmless and often become valid later.
func warnAboutImportReferences(plan *configImportPlan, payload adminConfigExportPayload, providersAfter, routesAfter map[string]bool, users []store.User) {
	userIDs := make(map[string]bool, len(users))
	for _, u := range users {
		userIDs[u.ID] = true
	}
	for _, b := range payload.Budgets {
		if b.ScopeType == "user" && !userIDs[b.ScopeValue] {
			plan.warn("The user budget for %q applies to a user ID that does not exist on this gateway, so it has no effect. User IDs differ between gateways; set user budgets on each one.", b.ScopeValue)
		}
	}
	for _, rl := range payload.RateLimits {
		value := strings.TrimSpace(rl.ScopeValue)
		switch strings.TrimSpace(rl.ScopeType) {
		case "user":
			if !userIDs[value] {
				plan.warn("The user rate limit for %q applies to a user ID that does not exist on this gateway, so it has no effect.", value)
			}
		case "provider":
			if !providersAfter[value] {
				plan.warn("The provider rate limit for %q applies to a provider this gateway will not have.", value)
			}
		case "model":
			if !routesAfter[value] {
				plan.warn("The model rate limit for %q applies to a route this gateway will not have.", value)
			}
		}
	}
	for _, m := range payload.Models {
		var missing []string
		for _, route := range splitRouteList(m.FallbackRoutes) {
			if !routesAfter[route] {
				missing = append(missing, route)
			}
		}
		if weighted, err := parseWeightedRoutes(m.WeightedRoutes); err == nil {
			for _, entry := range weighted {
				if !routesAfter[entry.Route] {
					missing = append(missing, entry.Route)
				}
			}
		}
		if len(missing) > 0 {
			plan.warn("Model %q routes to %s, which this gateway will not have.", m.Route, strings.Join(missing, ", "))
		}
	}
}

// changedFields lists the JSON fields that differ between two values of the
// same export type, ignoring the row ID, which is local to each gateway.
func changedFields(before, after any) []string {
	toMap := func(value any) map[string]any {
		body, _ := json.Marshal(value)
		var decoded map[string]any
		_ = json.Unmarshal(body, &decoded)
		return decoded
	}
	left, right := toMap(before), toMap(after)
	names := map[string]bool{}
	for name := range left {
		names[name] = true
	}
	for name := range right {
		names[name] = true
	}
	var changed []string
	for name := range names {
		if name == "id" {
			continue
		}
		if !reflect.DeepEqual(left[name], right[name]) {
			changed = append(changed, name)
		}
	}
	sort.Strings(changed)
	return changed
}
