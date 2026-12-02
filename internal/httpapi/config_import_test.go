package httpapi

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/robert-mcdermott/phlox-gw/internal/config"
	"github.com/robert-mcdermott/phlox-gw/internal/store"
)

// v020ExportPublicKey is the signing key of the v0.2.0 gateway that produced
// testdata/config-export-v0.2.0.json.
const v020ExportPublicKey = "5o/OpRBSrh3Dp+4bY31QWQfh2D5kxQbZOEOzpO0bmyo="

type importGateway struct {
	handler http.Handler
	store   *store.Store
	token   string
	dataDir string
}

// newImportGateway builds a gateway with the seed configuration and its own
// signing key, trusting the given public keys for configuration imports.
func newImportGateway(t *testing.T, trustedKeys ...string) importGateway {
	t.Helper()
	dataDir := t.TempDir()
	st, err := store.Open(filepath.Join(dataDir, "test.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { st.Close() })
	if err := st.EnsureSeedData("admin-hash"); err != nil {
		t.Fatalf("EnsureSeedData: %v", err)
	}
	admin, err := st.GetUserByUsername(context.Background(), "admin")
	if err != nil {
		t.Fatalf("GetUserByUsername: %v", err)
	}
	trusted, err := config.ParseConfigTrustedKeys(trustedKeys)
	if err != nil {
		t.Fatalf("ParseConfigTrustedKeys: %v", err)
	}
	handler, err := New(Options{
		Config: config.Config{SessionSecret: "test-secret", DataDir: dataDir, ConfigTrustedKeys: trusted},
		Store:  st,
		Frontend: fstest.MapFS{
			"frontend/dist/index.html": &fstest.MapFile{Data: []byte("<html></html>")},
		},
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	return importGateway{handler: handler, store: st, token: sessionToken(t, admin), dataDir: dataDir}
}

func (g importGateway) export(t *testing.T) []byte {
	t.Helper()
	resp := jsonRequest(t, g.handler, http.MethodGet, "/api/admin/config/export", g.token, nil)
	if resp.Code != http.StatusOK {
		t.Fatalf("export status = %d body = %s", resp.Code, resp.Body.String())
	}
	return resp.Body.Bytes()
}

func (g importGateway) publicKey(t *testing.T) string {
	t.Helper()
	resp := jsonRequest(t, g.handler, http.MethodGet, "/api/admin/config/signing-key", g.token, nil)
	var info struct {
		PublicKey string `json:"public_key"`
	}
	decodeRecorder(t, resp, &info)
	if info.PublicKey == "" {
		t.Fatalf("signing key response = %s", resp.Body.String())
	}
	return info.PublicKey
}

// post sends an export to an import endpoint as the admin.
func (g importGateway) post(t *testing.T, path string, bundle []byte) (int, configImportResponse, string) {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, path, bytes.NewReader(bundle))
	req.Header.Set("Authorization", "Bearer "+g.token)
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	g.handler.ServeHTTP(rec, req)
	var decoded configImportResponse
	_ = json.Unmarshal(rec.Body.Bytes(), &decoded)
	return rec.Code, decoded, rec.Body.String()
}

// snapshot captures the importable configuration without timestamps.
func (g importGateway) snapshot(t *testing.T) string {
	t.Helper()
	var bundle signedAdminConfigExport
	if err := json.Unmarshal(g.export(t), &bundle); err != nil {
		t.Fatalf("Unmarshal: %v", err)
	}
	body, err := json.Marshal(bundle.Payload)
	if err != nil {
		t.Fatalf("Marshal: %v", err)
	}
	return string(body)
}

// signTestBundle signs a payload the way an export is signed.
func signTestBundle(t *testing.T, privateKey ed25519.PrivateKey, payload adminConfigExportPayload) []byte {
	t.Helper()
	publicKey := privateKey.Public().(ed25519.PublicKey)
	bundle := signedAdminConfigExport{Version: adminConfigExportVersion, Kind: adminConfigExportKind, GeneratedAt: time.Now().UTC(), Payload: payload}
	signed, err := json.Marshal(bundle.signedContent())
	if err != nil {
		t.Fatalf("Marshal: %v", err)
	}
	bundle.Signature = adminConfigSignature{
		Algorithm: adminConfigSigningAlgorithm,
		KeyID:     adminConfigKeyID(publicKey),
		PublicKey: base64.StdEncoding.EncodeToString(publicKey),
		Value:     base64.StdEncoding.EncodeToString(ed25519.Sign(privateKey, signed)),
	}
	body, err := json.Marshal(bundle)
	if err != nil {
		t.Fatalf("Marshal: %v", err)
	}
	return body
}

func newTestSigner(t *testing.T) (ed25519.PrivateKey, string) {
	t.Helper()
	publicKey, privateKey, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey: %v", err)
	}
	return privateKey, base64.StdEncoding.EncodeToString(publicKey)
}

func emptyTestPayload() adminConfigExportPayload {
	return adminConfigExportPayload{
		SchemaVersion: adminConfigExportSchema,
		Providers:     []adminProviderConfigExport{},
		Models:        []adminModelConfigExport{},
		Budgets:       []adminBudgetConfigExport{},
		RateLimits:    []adminRateLimitConfigExport{},
	}
}

// configureSource gives a gateway configuration worth moving: a provider with
// a stored key, a priced model with routing policy, a budget, a rate limit,
// and a guardrail policy.
func configureSource(t *testing.T, st *store.Store) {
	t.Helper()
	ctx := context.Background()
	price := 0.3
	if err := st.CreateProvider(ctx, store.Provider{ID: "prod-openai", Name: "Production OpenAI", Type: "openai", BaseURL: "https://api.openai.com/v1", APIKey: "sk-stored-direct-key", Enabled: true}); err != nil {
		t.Fatalf("CreateProvider: %v", err)
	}
	if err := st.CreateProvider(ctx, store.Provider{ID: "env-anthropic", Name: "Anthropic via env", Type: "anthropic", BaseURL: "https://api.anthropic.com", APIKeyEnv: "PHLOX_TEST_UNSET_ANTHROPIC_KEY", Enabled: true}); err != nil {
		t.Fatalf("CreateProvider: %v", err)
	}
	if err := st.CreateModel(ctx, store.Model{
		ID: "model_prod_chat", ProviderID: "prod-openai", ModelID: "gpt-5.5", Route: "chat/default", DisplayName: "Default chat",
		InputCostPerMillion: 1.25, OutputCostPerMillion: 10, CacheReadCostPerMillion: &price, ContextWindow: 400000,
		SupportsStreaming: true, Enabled: true, FallbackRoutes: "local-ollama/llama3.1:8b", RetryAttempts: 2, RequestTimeoutMS: 45000, HealthRoutingEnabled: true,
	}); err != nil {
		t.Fatalf("CreateModel: %v", err)
	}
	if err := st.CreateBudget(ctx, store.Budget{ID: "budget_research", ScopeType: "department", ScopeValue: "Research", LimitUSD: 250, WarnPct: 80, IsActive: true}); err != nil {
		t.Fatalf("CreateBudget: %v", err)
	}
	if err := st.CreateRateLimit(ctx, store.RateLimit{ID: "limit_chat", ScopeType: "model", ScopeValue: "chat/default", RPMLimit: 120, TPMLimit: 200000, IsActive: true}); err != nil {
		t.Fatalf("CreateRateLimit: %v", err)
	}
	if _, err := st.UpdateGuardrailPolicy(ctx, store.GuardrailPolicy{
		Enabled: true, InputAction: "redact", OutputAction: "block", DetectEmail: true, DetectSSN: true, DetectAPIKey: true,
		RedactionText:  "[REDACTED]",
		CustomPatterns: []store.GuardrailCustomPattern{{ID: "employee-id", Name: "Employee ID", Pattern: `EMP-[0-9]{6}`, Action: "redact", RedactionText: "[EMPLOYEE]", Enabled: true}},
	}); err != nil {
		t.Fatalf("UpdateGuardrailPolicy: %v", err)
	}
}

func changeFor(response configImportResponse, section, key string) (configImportChange, bool) {
	for _, change := range response.Changes {
		if change.Section == section && change.Key == key {
			return change, true
		}
	}
	return configImportChange{}, false
}

func TestConfigImportRestoresAnExportedConfiguration(t *testing.T) {
	ctx := context.Background()
	gw := newImportGateway(t)
	configureSource(t, gw.store)
	exported := gw.export(t)
	original := gw.snapshot(t)

	// Re-importing an export into an unchanged gateway changes nothing.
	status, plan, body := gw.post(t, "/api/admin/config/import/preview?mode=replace", exported)
	if status != http.StatusOK {
		t.Fatalf("preview status = %d body = %s", status, body)
	}
	if len(plan.Changes) != 0 || plan.Applied {
		t.Fatalf("an unchanged configuration planned changes: %+v", plan.Changes)
	}
	if plan.Bundle.SignedBy != "this gateway" {
		t.Fatalf("signed_by = %q", plan.Bundle.SignedBy)
	}

	// Drift the configuration every way an import can repair.
	model, err := gw.store.ResolveModel(ctx, "chat/default")
	if err != nil {
		t.Fatalf("ResolveModel: %v", err)
	}
	drifted := model.Model
	drifted.InputCostPerMillion = 99
	drifted.Enabled = false
	if err := gw.store.UpdateModel(ctx, drifted); err != nil {
		t.Fatalf("UpdateModel: %v", err)
	}
	if err := gw.store.DeleteProvider(ctx, "env-anthropic"); err != nil {
		t.Fatalf("DeleteProvider: %v", err)
	}
	if err := gw.store.CreateProvider(ctx, store.Provider{ID: "stray", Name: "Stray", Type: "openai", BaseURL: "https://stray.example/v1", Enabled: true}); err != nil {
		t.Fatalf("CreateProvider: %v", err)
	}
	if err := gw.store.CreateModel(ctx, store.Model{ID: "model_stray", ProviderID: "stray", ModelID: "m", Route: "stray/m", Enabled: true, HealthRoutingEnabled: true}); err != nil {
		t.Fatalf("CreateModel: %v", err)
	}
	if err := gw.store.DeleteBudget(ctx, "budget_research"); err != nil {
		t.Fatalf("DeleteBudget: %v", err)
	}
	if err := gw.store.CreateRateLimit(ctx, store.RateLimit{ID: "limit_stray", ScopeType: "provider", ScopeValue: "stray", RPMLimit: 5, IsActive: true}); err != nil {
		t.Fatalf("CreateRateLimit: %v", err)
	}
	policy, _ := gw.store.GetGuardrailPolicy(ctx)
	policy.OutputAction = "off"
	if _, err := gw.store.UpdateGuardrailPolicy(ctx, policy); err != nil {
		t.Fatalf("UpdateGuardrailPolicy: %v", err)
	}

	// Merge adds and updates but removes nothing.
	status, merge, body := gw.post(t, "/api/admin/config/import/preview?mode=merge", exported)
	if status != http.StatusOK {
		t.Fatalf("merge preview status = %d body = %s", status, body)
	}
	for _, change := range merge.Changes {
		if change.Action == "delete" {
			t.Fatalf("merge planned a deletion: %+v", change)
		}
	}
	if change, ok := changeFor(merge, "models", "chat/default"); !ok || change.Action != "update" || change.Detail != "enabled, input_cost_per_million" {
		t.Fatalf("model change = %+v", change)
	}
	if change, ok := changeFor(merge, "providers", "env-anthropic"); !ok || change.Action != "create" {
		t.Fatalf("provider change = %+v", change)
	}
	if change, ok := changeFor(merge, "guardrails", "policy"); !ok || change.Detail != "output_action" {
		t.Fatalf("guardrail change = %+v", change)
	}
	if gw.snapshot(t) == original {
		t.Fatal("a preview changed the configuration")
	}

	// Replace also removes what the export does not contain.
	status, replace, body := gw.post(t, "/api/admin/config/import/preview?mode=replace", exported)
	if status != http.StatusOK {
		t.Fatalf("replace preview status = %d body = %s", status, body)
	}
	for _, want := range [][2]string{{"providers", "stray"}, {"models", "stray/m"}, {"rate_limits", "provider stray"}} {
		if change, ok := changeFor(replace, want[0], want[1]); !ok || change.Action != "delete" {
			t.Fatalf("replace did not plan to delete %s %s: %+v", want[0], want[1], replace.Changes)
		}
	}
	if replace.Summary["providers"] != (configImportCount{Create: 1, Delete: 1, Unchanged: 5}) {
		t.Fatalf("provider summary = %+v", replace.Summary["providers"])
	}

	// A plan that no longer matches the preview is refused.
	status, _, body = gw.post(t, "/api/admin/config/import?mode=replace&plan_digest="+merge.PlanDigest, exported)
	if status != http.StatusConflict {
		t.Fatalf("stale digest status = %d body = %s", status, body)
	}
	if gw.snapshot(t) == original {
		t.Fatal("a refused import changed the configuration")
	}

	status, applied, body := gw.post(t, "/api/admin/config/import?mode=replace&plan_digest="+replace.PlanDigest, exported)
	if status != http.StatusOK || !applied.Applied {
		t.Fatalf("apply status = %d body = %s", status, body)
	}
	if got := gw.snapshot(t); got != original {
		t.Fatalf("configuration after restore differs from the export\n got: %s\nwant: %s", got, original)
	}
	// The stored key of a provider that already existed is kept.
	provider, err := gw.store.GetProvider(ctx, "prod-openai")
	if err != nil || provider.APIKey != "sk-stored-direct-key" || !provider.Enabled {
		t.Fatalf("provider after restore = %+v err = %v", provider, err)
	}

	logs, err := gw.store.ListAuditLogs(ctx, 10)
	if err != nil {
		t.Fatalf("ListAuditLogs: %v", err)
	}
	found := false
	for _, entry := range logs {
		if entry.Action == "config.import" {
			found = true
		}
	}
	if !found {
		t.Fatalf("the import was not written to the audit log: %+v", logs)
	}

	// Importing again is a no-op.
	status, again, _ := gw.post(t, "/api/admin/config/import?mode=replace", exported)
	if status != http.StatusOK || len(again.Changes) != 0 {
		t.Fatalf("second import status = %d changes = %+v", status, again.Changes)
	}
}

func TestConfigImportPromotesBetweenGateways(t *testing.T) {
	ctx := context.Background()
	source := newImportGateway(t)
	configureSource(t, source.store)
	exported := source.export(t)

	// A gateway that has not been told to trust the source refuses its export.
	untrusting := newImportGateway(t)
	before := untrusting.snapshot(t)
	status, _, body := untrusting.post(t, "/api/admin/config/import?mode=merge", exported)
	if status != http.StatusBadRequest || !strings.Contains(body, "does not trust") || !strings.Contains(body, "PHLOX_GW_CONFIG_TRUSTED_KEYS") {
		t.Fatalf("untrusted import status = %d body = %s", status, body)
	}
	if strings.Contains(body, source.publicKey(t)) {
		t.Fatalf("the refusal handed back the key from the file itself: %s", body)
	}
	if untrusting.snapshot(t) != before {
		t.Fatal("a refused import changed the configuration")
	}

	target := newImportGateway(t, source.publicKey(t))
	status, applied, body := target.post(t, "/api/admin/config/import?mode=merge", exported)
	if status != http.StatusOK || !applied.Applied {
		t.Fatalf("promotion status = %d body = %s", status, body)
	}
	if applied.Bundle.SignedBy != "trusted key" {
		t.Fatalf("signed_by = %q", applied.Bundle.SignedBy)
	}

	// The provider whose key was stored on the source arrives without it, so
	// it is disabled until the key is entered.
	provider, err := target.store.GetProvider(ctx, "prod-openai")
	if err != nil {
		t.Fatalf("GetProvider: %v", err)
	}
	if provider.Enabled || provider.APIKey != "" {
		t.Fatalf("provider without its key was left enabled: %+v", provider)
	}
	warnings := strings.Join(applied.Warnings, "\n")
	if !strings.Contains(warnings, `Provider "prod-openai" is imported disabled`) {
		t.Fatalf("warnings do not explain the disabled provider: %s", warnings)
	}
	if !strings.Contains(warnings, "PHLOX_TEST_UNSET_ANTHROPIC_KEY") {
		t.Fatalf("warnings do not mention the unset key variable: %s", warnings)
	}
	envProvider, _ := target.store.GetProvider(ctx, "env-anthropic")
	if !envProvider.Enabled {
		t.Fatal("a provider that reads its key from the environment was disabled")
	}

	route, err := target.store.ResolveModelByID(ctx, "model_prod_chat", false)
	if err != nil {
		t.Fatalf("ResolveModelByID: %v", err)
	}
	if route.Model.Route != "chat/default" || route.Model.InputCostPerMillion != 1.25 || route.Model.CacheReadCostPerMillion == nil || *route.Model.CacheReadCostPerMillion != 0.3 {
		t.Fatalf("promoted model = %+v", route.Model)
	}
	guardrails, _ := target.store.GetGuardrailPolicy(ctx)
	if !guardrails.Enabled || guardrails.OutputAction != "block" || len(guardrails.CustomPatterns) != 1 {
		t.Fatalf("promoted guardrails = %+v", guardrails)
	}

	// Once the key is entered and the provider enabled, a later promotion
	// keeps both.
	provider.APIKey = "sk-entered-on-target"
	provider.Enabled = true
	if err := target.store.UpdateProvider(ctx, provider, store.ProviderSecretUpdate{APIKey: true}); err != nil {
		t.Fatalf("UpdateProvider: %v", err)
	}
	status, again, body := target.post(t, "/api/admin/config/import?mode=merge", exported)
	if status != http.StatusOK || len(again.Changes) != 0 {
		t.Fatalf("second promotion status = %d body = %s", status, body)
	}
	provider, _ = target.store.GetProvider(ctx, "prod-openai")
	if provider.APIKey != "sk-entered-on-target" || !provider.Enabled {
		t.Fatalf("a later promotion disturbed the entered key: %+v", provider)
	}
}

func TestConfigImportRejectsChangedOrForgedExports(t *testing.T) {
	gw := newImportGateway(t)
	configureSource(t, gw.store)
	exported := gw.export(t)
	before := gw.snapshot(t)

	tampered := bytes.Replace(exported, []byte(`"input_cost_per_million":1.25`), []byte(`"input_cost_per_million":0.01`), 1)
	if bytes.Equal(tampered, exported) {
		t.Fatal("the test did not change the export")
	}
	status, _, body := gw.post(t, "/api/admin/config/import?mode=merge", tampered)
	if status != http.StatusBadRequest || !strings.Contains(body, "changed after it was exported") {
		t.Fatalf("tampered import status = %d body = %s", status, body)
	}

	// An attacker who edits the file and signs it again with their own key
	// produces a valid signature from a key nobody trusts.
	var bundle signedAdminConfigExport
	if err := json.Unmarshal(exported, &bundle); err != nil {
		t.Fatalf("Unmarshal: %v", err)
	}
	attacker, _ := newTestSigner(t)
	bundle.Payload.Models[0].InputCostPerMillion = 0.01
	status, _, body = gw.post(t, "/api/admin/config/import?mode=merge", signTestBundle(t, attacker, bundle.Payload))
	if status != http.StatusBadRequest || !strings.Contains(body, "does not trust") {
		t.Fatalf("forged import status = %d body = %s", status, body)
	}

	// Claiming a trusted key's ID without holding the key does not help.
	forged := signedAdminConfigExport{}
	_ = json.Unmarshal(signTestBundle(t, attacker, bundle.Payload), &forged)
	forged.Signature.PublicKey = gw.publicKey(t)
	forgedBody, _ := json.Marshal(forged)
	status, _, body = gw.post(t, "/api/admin/config/import?mode=merge", forgedBody)
	if status != http.StatusBadRequest || !strings.Contains(body, "changed after it was exported") {
		t.Fatalf("substituted key status = %d body = %s", status, body)
	}

	for name, file := range map[string]string{
		"not json":          "not json",
		"some other json":   `{"hello":"world"}`,
		"unknown setting":   strings.Replace(string(exported), `"payload":{`, `"payload":{"teams":[],`, 1),
		"unsupported kind":  strings.Replace(string(exported), adminConfigExportKind, "something.else", 1),
		"newer schema":      strings.Replace(string(exported), `"schema_version":1`, `"schema_version":2`, 1),
		"missing signature": strings.Replace(string(exported), bundle.Signature.Value, "", 1),
	} {
		if status, _, body := gw.post(t, "/api/admin/config/import?mode=merge", []byte(file)); status != http.StatusBadRequest {
			t.Errorf("%s: status = %d body = %s", name, status, body)
		}
	}
	if status, _, body := gw.post(t, "/api/admin/config/import?mode=overwrite", exported); status != http.StatusBadRequest {
		t.Errorf("unknown mode: status = %d body = %s", status, body)
	}
	if gw.snapshot(t) != before {
		t.Fatal("a rejected import changed the configuration")
	}
}

func TestConfigImportRequiresAnAdministrator(t *testing.T) {
	gw := newImportGateway(t)
	exported := gw.export(t)
	user := store.User{ID: "user_plain", Username: "plain", Department: "AI", Role: "user", PasswordHash: "unused", AuthProvider: "local", IsActive: true}
	if err := gw.store.CreateUser(context.Background(), user); err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	gw.token = sessionToken(t, user)
	for _, path := range []string{"/api/admin/config/import", "/api/admin/config/import/preview"} {
		if status, _, body := gw.post(t, path, exported); status != http.StatusForbidden {
			t.Errorf("%s as a non-admin: status = %d body = %s", path, status, body)
		}
	}
	gw.token = ""
	if status, _, _ := gw.post(t, "/api/admin/config/import", exported); status != http.StatusUnauthorized {
		t.Errorf("unauthenticated import status = %d", status)
	}
}

func TestConfigImportReportsProblemsWithoutImportingAnything(t *testing.T) {
	signer, trusted := newTestSigner(t)
	gw := newImportGateway(t, trusted)
	before := gw.snapshot(t)

	payload := emptyTestPayload()
	payload.Providers = []adminProviderConfigExport{
		{ID: "good", Name: "Good", Type: "openai", BaseURL: "https://good.example/v1", Enabled: true, SecretSource: "none"},
		{ID: "no-url", Name: "No URL", Type: "openai", Enabled: true, SecretSource: "none"},
		{ID: "odd", Name: "Odd", Type: "mainframe", BaseURL: "https://odd.example", SecretSource: "none"},
		{ID: "good", Name: "Good again", Type: "openai", BaseURL: "https://good.example/v1", SecretSource: "none"},
	}
	payload.Models = []adminModelConfigExport{
		{ID: "m1", ProviderID: "good", ModelID: "a", Route: "a", HealthRoutingEnabled: true},
		{ID: "m2", ProviderID: "missing", ModelID: "b", Route: "b", HealthRoutingEnabled: true},
		{ID: "m3", ProviderID: "good", ModelID: "c", Route: "c", InputCostPerMillion: -1},
		// In replace mode the seeded providers are removed, so a model
		// cannot stay attached to one.
		{ID: "m4", ProviderID: "local-ollama", ModelID: "d", Route: "d"},
	}
	payload.Budgets = []adminBudgetConfigExport{{ID: "b1", ScopeType: "team", ScopeValue: "x", LimitUSD: 5}}
	payload.RateLimits = []adminRateLimitConfigExport{{ID: "l1", ScopeType: "model", ScopeValue: "a"}}
	payload.Guardrails = adminGuardrailConfigExport{ID: "default", InputAction: "redact", OutputAction: "shout"}

	req := httptest.NewRequest(http.MethodPost, "/api/admin/config/import?mode=replace", bytes.NewReader(signTestBundle(t, signer, payload)))
	req.Header.Set("Authorization", "Bearer "+gw.token)
	rec := httptest.NewRecorder()
	gw.handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("status = %d body = %s", rec.Code, rec.Body.String())
	}
	var failure struct {
		Error struct {
			Problems []string `json:"problems"`
		} `json:"error"`
	}
	decodeRecorder(t, rec, &failure)
	problems := strings.Join(failure.Error.Problems, "\n")
	for _, want := range []string{
		`provider "no-url": base_url is required`,
		`provider "odd": provider type must be`,
		`provider "good" appears more than once`,
		`model "b" belongs to provider "missing"`,
		`model "c": model prices cannot be negative`,
		`model "d" belongs to provider "local-ollama"`,
		`budget "team x": scope_type must be user or department`,
		`rate limit "model a": at least one rate limit must be positive`,
		`guardrail policy: guardrail actions must be off, redact, or block`,
	} {
		if !strings.Contains(problems, want) {
			t.Errorf("problems do not include %q:\n%s", want, problems)
		}
	}
	if gw.snapshot(t) != before {
		t.Fatal("an import with problems changed the configuration")
	}
}

func TestConfigImportWarnsAboutReferencesThatDoNotResolve(t *testing.T) {
	signer, trusted := newTestSigner(t)
	gw := newImportGateway(t, trusted)

	payload := emptyTestPayload()
	payload.Providers = []adminProviderConfigExport{
		{ID: "vertex-claude", Name: "Vertex Claude", Type: "vertex-anthropic", GCPProject: "proj", GCPLocation: "global", GCPAuthMethod: "service_account", Enabled: true, SecretSource: "gcp-service-account-redacted"},
		{ID: "bedrock-api", Name: "Bedrock API key", Type: "bedrock", AWSRegion: "us-east-1", AWSAuthMethod: "api_key", Enabled: true, SecretSource: "bedrock-api-key-redacted"},
		{ID: "vertex-adc", Name: "Vertex ADC", Type: "vertex", GCPProject: "proj", GCPLocation: "us-central1", GCPAuthMethod: "adc", Enabled: true, SecretSource: "gcp-application-default"},
	}
	payload.Models = []adminModelConfigExport{{ID: "m1", ProviderID: "vertex-adc", ModelID: "gemini-3.5-flash", Route: "gemini", Enabled: true,
		FallbackRoutes: "nowhere/model", WeightedRoutes: "local-ollama/llama3.1:8b 1\nalso/missing 2", HealthRoutingEnabled: true}}
	payload.Budgets = []adminBudgetConfigExport{{ID: "b1", ScopeType: "user", ScopeValue: "user_from_elsewhere", LimitUSD: 5, WarnPct: 90, IsActive: true}}
	payload.RateLimits = []adminRateLimitConfigExport{
		{ID: "l1", ScopeType: "provider", ScopeValue: "gone", RPMLimit: 1, IsActive: true},
		{ID: "l2", ScopeType: "model", ScopeValue: "gemini", RPMLimit: 1, IsActive: true},
		{ID: "l3", ScopeType: "user", ScopeValue: "user_admin", RPMLimit: 1, IsActive: true},
	}

	status, applied, body := gw.post(t, "/api/admin/config/import?mode=merge", signTestBundle(t, signer, payload))
	if status != http.StatusOK {
		t.Fatalf("status = %d body = %s", status, body)
	}
	warnings := strings.Join(applied.Warnings, "\n")
	for _, want := range []string{
		`Provider "vertex-claude" is imported disabled: its service-account key`,
		`Provider "bedrock-api" is imported disabled: its Bedrock API key`,
		`user budget for "user_from_elsewhere"`,
		`provider rate limit for "gone"`,
		`Model "gemini" routes to nowhere/model, also/missing`,
	} {
		if !strings.Contains(warnings, want) {
			t.Errorf("warnings do not include %q:\n%s", want, warnings)
		}
	}
	for _, unwanted := range []string{"vertex-adc", `model rate limit for "gemini"`, "user_admin"} {
		if strings.Contains(warnings, unwanted) {
			t.Errorf("unexpected warning about %q:\n%s", unwanted, warnings)
		}
	}
	ctx := context.Background()
	for id, wantEnabled := range map[string]bool{"vertex-claude": false, "bedrock-api": false, "vertex-adc": true} {
		p, err := gw.store.GetProvider(ctx, id)
		if err != nil || p.Enabled != wantEnabled {
			t.Errorf("provider %s enabled = %v err = %v, want %v", id, p.Enabled, err, wantEnabled)
		}
	}
	vertex, _ := gw.store.GetProvider(ctx, "vertex-adc")
	if vertex.GCPProject != "proj" || vertex.GCPLocation != "us-central1" || vertex.GCPAuthMethod != "adc" {
		t.Fatalf("Vertex AI settings were not imported: %+v", vertex)
	}
}

func TestConfigImportReusesModelAndScopeIDsOnlyWhenFree(t *testing.T) {
	ctx := context.Background()
	signer, trusted := newTestSigner(t)
	gw := newImportGateway(t, trusted)
	if err := gw.store.CreateBudget(ctx, store.Budget{ID: "budget_taken", ScopeType: "department", ScopeValue: "Sales", LimitUSD: 1, WarnPct: 90, IsActive: true}); err != nil {
		t.Fatalf("CreateBudget: %v", err)
	}

	payload := emptyTestPayload()
	// The export's model ID belongs to a different route on this gateway,
	// and its budget ID to a different scope.
	payload.Models = []adminModelConfigExport{
		{ID: "model_local_ollama_llama", ProviderID: "local-ollama", ModelID: "qwen3", Route: "local/qwen3", Enabled: true, HealthRoutingEnabled: true},
		{ID: "model_fresh", ProviderID: "local-ollama", ModelID: "phi5", Route: "local/phi5", Enabled: true, HealthRoutingEnabled: true},
	}
	payload.Budgets = []adminBudgetConfigExport{{ID: "budget_taken", ScopeType: "department", ScopeValue: "Research", LimitUSD: 9, WarnPct: 90, IsActive: true}}

	status, _, body := gw.post(t, "/api/admin/config/import?mode=merge", signTestBundle(t, signer, payload))
	if status != http.StatusOK {
		t.Fatalf("status = %d body = %s", status, body)
	}
	existing, err := gw.store.ResolveModelByID(ctx, "model_local_ollama_llama", false)
	if err != nil || existing.Model.Route != "local-ollama/llama3.1:8b" {
		t.Fatalf("the existing model was overwritten: %+v err = %v", existing.Model, err)
	}
	created, err := gw.store.ResolveModel(ctx, "local/qwen3")
	if err != nil || created.Model.ID == "model_local_ollama_llama" || created.Model.ID == "" {
		t.Fatalf("created model = %+v err = %v", created.Model, err)
	}
	if fresh, err := gw.store.ResolveModelByID(ctx, "model_fresh", false); err != nil || fresh.Model.Route != "local/phi5" {
		t.Fatalf("a free model ID was not kept: %+v err = %v", fresh.Model, err)
	}
	budgets, _ := gw.store.ListBudgets(ctx)
	scopes := map[string]string{}
	for _, b := range budgets {
		scopes[b.ScopeValue] = b.ID
	}
	if scopes["Sales"] != "budget_taken" || scopes["Research"] == "" || scopes["Research"] == "budget_taken" {
		t.Fatalf("budgets after import = %v", scopes)
	}
}

// An export made by the released v0.2.0 gateway must keep verifying, because
// the signature is checked against the export re-encoded with today's types.
func TestConfigImportAcceptsAnExportMadeByV020(t *testing.T) {
	exported, err := os.ReadFile(filepath.Join("testdata", "config-export-v0.2.0.json"))
	if err != nil {
		t.Fatalf("ReadFile: %v", err)
	}
	gw := newImportGateway(t, v020ExportPublicKey)

	// The export predates access key IDs in exports, so the Bedrock provider
	// that uses access keys cannot be created from it.
	status, _, body := gw.post(t, "/api/admin/config/import/preview?mode=merge", exported)
	if status != http.StatusUnprocessableEntity || !strings.Contains(body, `provider \"bedrock-keys\" uses AWS access keys`) {
		t.Fatalf("preview status = %d body = %s", status, body)
	}

	// With the provider created by hand, as the message says, it imports.
	ctx := context.Background()
	if err := gw.store.CreateProvider(ctx, store.Provider{ID: "bedrock-keys", Name: "Bedrock", Type: "bedrock", AWSRegion: "us-east-1", AWSAuthMethod: "keys", AWSAccessKeyID: "AKIAENTERED", AWSSecretAccessKey: "entered-secret", Enabled: true}); err != nil {
		t.Fatalf("CreateProvider: %v", err)
	}
	status, applied, body := gw.post(t, "/api/admin/config/import?mode=merge", exported)
	if status != http.StatusOK || !applied.Applied {
		t.Fatalf("import status = %d body = %s", status, body)
	}
	bedrock, _ := gw.store.GetProvider(ctx, "bedrock-keys")
	if bedrock.AWSRegion != "us-west-2" || bedrock.AWSAccessKeyID != "AKIAENTERED" || bedrock.AWSSecretAccessKey != "entered-secret" || !bedrock.Enabled {
		t.Fatalf("Bedrock provider after import = %+v", bedrock)
	}
	foundry, err := gw.store.GetProvider(ctx, "foundry")
	if err != nil || foundry.Name != "Foundry <Claude> & co" || foundry.BetaHeaderPrefixes != "interleaved-thinking-\ncontext-1m-" {
		t.Fatalf("Foundry provider after import = %+v err = %v", foundry, err)
	}
	route, err := gw.store.ResolveModel(ctx, "claude/sonnet")
	if err != nil || route.Model.WeightedRoutes != "chat/default 3" || route.Model.HealthRoutingEnabled {
		t.Fatalf("model after import = %+v err = %v", route.Model, err)
	}
}

func TestParseConfigTrustedKeys(t *testing.T) {
	_, valid := newTestSigner(t)
	keys, err := config.ParseConfigTrustedKeys([]string{valid})
	if err != nil || len(keys) != 1 {
		t.Fatalf("keys = %v err = %v", keys, err)
	}
	for _, bad := range []string{"not base64!", base64.StdEncoding.EncodeToString([]byte("too short")), "ed25519:abcdef"} {
		if _, err := config.ParseConfigTrustedKeys([]string{bad}); err == nil {
			t.Errorf("ParseConfigTrustedKeys(%q) accepted an invalid key", bad)
		}
	}
}
