package store

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/robert-mcdermott/phlox-gw/internal/secrets"
)

func secretTestKey(fill byte) []byte {
	key := make([]byte, secrets.KeySize)
	for i := range key {
		key[i] = fill
	}
	return key
}

func secretTestBox(t *testing.T, current byte, previous ...byte) *secrets.Box {
	t.Helper()
	var older [][]byte
	for _, fill := range previous {
		older = append(older, secretTestKey(fill))
	}
	box, err := secrets.New(secretTestKey(current), older...)
	if err != nil {
		t.Fatalf("secrets.New: %v", err)
	}
	return box
}

func openSecretTestStore(t *testing.T) *Store {
	t.Helper()
	s, err := Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

func secretTestProvider(id string) Provider {
	return Provider{
		ID: id, Name: id, Type: "bedrock", Enabled: true,
		APIKey:             "sk-" + id + "-api-key",
		AWSAccessKeyID:     "AKIAEXAMPLE",
		AWSSecretAccessKey: id + "-aws-secret",
		AWSSessionToken:    id + "-session-token",
		BedrockAPIKey:      id + "-bedrock-key",
		GCPCredentialsJSON: `{"type":"service_account","private_key":"` + id + `-gcp-private-key"}`,
	}
}

// rawProviderSecrets reads the credential columns exactly as stored.
func rawProviderSecrets(t *testing.T, s *Store, id string) map[string]string {
	t.Helper()
	var apiKey, awsSecret, sessionToken, bedrockKey, gcpCredentials string
	err := s.queryRow(context.Background(), `SELECT api_key, aws_secret_access_key, aws_session_token, bedrock_api_key, gcp_credentials_json FROM providers WHERE id = ?`, id).
		Scan(&apiKey, &awsSecret, &sessionToken, &bedrockKey, &gcpCredentials)
	if err != nil {
		t.Fatalf("raw provider read: %v", err)
	}
	return map[string]string{"api_key": apiKey, "aws_secret_access_key": awsSecret, "aws_session_token": sessionToken, "bedrock_api_key": bedrockKey, "gcp_credentials_json": gcpCredentials}
}

func assertProviderSecrets(t *testing.T, got, want Provider) {
	t.Helper()
	if got.APIKey != want.APIKey || got.AWSSecretAccessKey != want.AWSSecretAccessKey || got.AWSSessionToken != want.AWSSessionToken || got.BedrockAPIKey != want.BedrockAPIKey || got.GCPCredentialsJSON != want.GCPCredentialsJSON {
		t.Fatalf("decrypted credentials do not match what was saved for provider %s", want.ID)
	}
}

func TestProviderCredentialsAreEncryptedAtRest(t *testing.T) {
	ctx := context.Background()
	s := openSecretTestStore(t)
	s.SetSecretBox(secretTestBox(t, 1))
	want := secretTestProvider("p1")
	if err := s.CreateProvider(ctx, want); err != nil {
		t.Fatalf("CreateProvider: %v", err)
	}

	for column, stored := range rawProviderSecrets(t, s, "p1") {
		if !secrets.IsSealed(stored) {
			t.Fatalf("%s is stored unencrypted", column)
		}
		if strings.Contains(stored, "p1-") || strings.Contains(stored, "sk-p1") {
			t.Fatalf("%s ciphertext contains the plaintext", column)
		}
	}

	got, err := s.GetProvider(ctx, "p1")
	if err != nil {
		t.Fatalf("GetProvider: %v", err)
	}
	assertProviderSecrets(t, got, want)
	if got.AWSAccessKeyID != "AKIAEXAMPLE" {
		t.Fatalf("non-secret access key id changed: %q", got.AWSAccessKeyID)
	}
	listed, err := s.ListProviders(ctx)
	if err != nil {
		t.Fatalf("ListProviders: %v", err)
	}
	for _, p := range listed {
		if p.ID == "p1" {
			assertProviderSecrets(t, p, want)
		}
	}

	if err := s.CreateModel(ctx, Model{ID: "m1", ProviderID: "p1", ModelID: "up", Route: "p1/up", Enabled: true}); err != nil {
		t.Fatalf("CreateModel: %v", err)
	}
	route, err := s.ResolveModel(ctx, "p1/up")
	if err != nil {
		t.Fatalf("ResolveModel: %v", err)
	}
	assertProviderSecrets(t, route.Provider, want)
	byID, err := s.ResolveModelByID(ctx, "m1", true)
	if err != nil {
		t.Fatalf("ResolveModelByID: %v", err)
	}
	assertProviderSecrets(t, byID.Provider, want)
}

func TestUpdateProviderEncryptsOnlyTheSecretsItReplaces(t *testing.T) {
	ctx := context.Background()
	s := openSecretTestStore(t)
	s.SetSecretBox(secretTestBox(t, 1))
	original := secretTestProvider("p1")
	if err := s.CreateProvider(ctx, original); err != nil {
		t.Fatalf("CreateProvider: %v", err)
	}
	before := rawProviderSecrets(t, s, "p1")

	update := original
	update.Name = "renamed"
	update.APIKey = "sk-rotated"
	update.AWSSecretAccessKey = "ignored-because-not-flagged"
	if err := s.UpdateProvider(ctx, update, ProviderSecretUpdate{APIKey: true}); err != nil {
		t.Fatalf("UpdateProvider: %v", err)
	}

	after := rawProviderSecrets(t, s, "p1")
	if !secrets.IsSealed(after["api_key"]) || after["api_key"] == before["api_key"] {
		t.Fatal("replaced API key was not re-encrypted")
	}
	if after["aws_secret_access_key"] != before["aws_secret_access_key"] || after["bedrock_api_key"] != before["bedrock_api_key"] {
		t.Fatal("credentials that were not replaced must keep their stored value")
	}
	got, err := s.GetProvider(ctx, "p1")
	if err != nil {
		t.Fatalf("GetProvider: %v", err)
	}
	if got.APIKey != "sk-rotated" || got.AWSSecretAccessKey != original.AWSSecretAccessKey || got.Name != "renamed" {
		t.Fatalf("unexpected provider after update: name=%q", got.Name)
	}
}

func TestProtectStoredSecretsEncryptsExistingPlaintext(t *testing.T) {
	ctx := context.Background()
	s := openSecretTestStore(t)
	want := secretTestProvider("legacy")
	// Written before encryption was enabled, as an upgraded database would be.
	if err := s.CreateProvider(ctx, want); err != nil {
		t.Fatalf("CreateProvider: %v", err)
	}
	if err := s.CreateProvider(ctx, Provider{ID: "nokeys", Name: "nokeys", Type: "openai", APIKeyEnv: "OPENAI_API_KEY", Enabled: true}); err != nil {
		t.Fatalf("CreateProvider: %v", err)
	}
	if raw := rawProviderSecrets(t, s, "legacy"); raw["api_key"] != want.APIKey {
		t.Fatal("test setup expected a plaintext credential")
	}

	s.SetSecretBox(secretTestBox(t, 1))
	// Plaintext rows stay readable until the protection pass runs.
	got, err := s.GetProvider(ctx, "legacy")
	if err != nil {
		t.Fatalf("GetProvider before protection: %v", err)
	}
	assertProviderSecrets(t, got, want)

	result, err := s.ProtectStoredSecrets(ctx, false)
	if err != nil {
		t.Fatalf("ProtectStoredSecrets: %v", err)
	}
	if result.Encrypted != 5 || result.Rekeyed != 0 || len(result.Discarded) != 0 {
		t.Fatalf("result = %#v, want 5 encrypted", result)
	}
	for column, stored := range rawProviderSecrets(t, s, "legacy") {
		if !secrets.IsSealed(stored) {
			t.Fatalf("%s is still plaintext after protection", column)
		}
	}
	for column, stored := range rawProviderSecrets(t, s, "nokeys") {
		if stored != "" {
			t.Fatalf("empty %s should stay empty, got %q", column, stored)
		}
	}
	got, err = s.GetProvider(ctx, "legacy")
	if err != nil {
		t.Fatalf("GetProvider after protection: %v", err)
	}
	assertProviderSecrets(t, got, want)

	again, err := s.ProtectStoredSecrets(ctx, false)
	if err != nil {
		t.Fatalf("second ProtectStoredSecrets: %v", err)
	}
	if again.Encrypted != 0 || again.Rekeyed != 0 {
		t.Fatalf("second pass changed values: %#v", again)
	}
}

func TestProtectStoredSecretsRotatesKeys(t *testing.T) {
	ctx := context.Background()
	s := openSecretTestStore(t)
	s.SetSecretBox(secretTestBox(t, 1))
	want := secretTestProvider("p1")
	if err := s.CreateProvider(ctx, want); err != nil {
		t.Fatalf("CreateProvider: %v", err)
	}

	s.SetSecretBox(secretTestBox(t, 2, 1))
	result, err := s.ProtectStoredSecrets(ctx, false)
	if err != nil {
		t.Fatalf("ProtectStoredSecrets: %v", err)
	}
	if result.Rekeyed != 5 || result.Encrypted != 0 {
		t.Fatalf("result = %#v, want 5 rekeyed", result)
	}

	// The previous key is no longer needed.
	s.SetSecretBox(secretTestBox(t, 2))
	got, err := s.GetProvider(ctx, "p1")
	if err != nil {
		t.Fatalf("GetProvider with the new key only: %v", err)
	}
	assertProviderSecrets(t, got, want)
}

func TestProtectStoredSecretsFailsOnWrongKeyWithoutLeakingValues(t *testing.T) {
	ctx := context.Background()
	s := openSecretTestStore(t)
	s.SetSecretBox(secretTestBox(t, 1))
	if err := s.CreateProvider(ctx, secretTestProvider("p1")); err != nil {
		t.Fatalf("CreateProvider: %v", err)
	}
	before := rawProviderSecrets(t, s, "p1")

	s.SetSecretBox(secretTestBox(t, 9))
	_, err := s.ProtectStoredSecrets(ctx, false)

	if !errors.Is(err, secrets.ErrUnknownKey) {
		t.Fatalf("err = %v, want ErrUnknownKey", err)
	}
	if !strings.Contains(err.Error(), "p1") {
		t.Fatalf("error should name the provider: %v", err)
	}
	for _, stored := range before {
		if strings.Contains(err.Error(), stored) {
			t.Fatalf("error leaked a stored value: %v", err)
		}
	}
	if after := rawProviderSecrets(t, s, "p1"); after["api_key"] != before["api_key"] {
		t.Fatal("a failed protection pass must not change stored values")
	}
	if _, err := s.GetProvider(ctx, "p1"); !errors.Is(err, secrets.ErrUnknownKey) {
		t.Fatalf("GetProvider with the wrong key: %v", err)
	}
}

func TestProtectStoredSecretsCanDiscardUnreadableCredentials(t *testing.T) {
	ctx := context.Background()
	s := openSecretTestStore(t)
	s.SetSecretBox(secretTestBox(t, 1))
	if err := s.CreateProvider(ctx, secretTestProvider("p1")); err != nil {
		t.Fatalf("CreateProvider: %v", err)
	}

	s.SetSecretBox(secretTestBox(t, 9))
	result, err := s.ProtectStoredSecrets(ctx, true)
	if err != nil {
		t.Fatalf("ProtectStoredSecrets: %v", err)
	}
	if len(result.Discarded) != 5 {
		t.Fatalf("discarded = %v, want all five credentials", result.Discarded)
	}
	got, err := s.GetProvider(ctx, "p1")
	if err != nil {
		t.Fatalf("GetProvider after discard: %v", err)
	}
	if got.APIKey != "" || got.AWSSecretAccessKey != "" || got.AWSSessionToken != "" || got.BedrockAPIKey != "" {
		t.Fatal("unreadable credentials were not cleared")
	}
	if got.AWSAccessKeyID != "AKIAEXAMPLE" || got.Name != "p1" {
		t.Fatal("discarding credentials must not change other provider fields")
	}
}

func TestSealedCredentialCannotBeMovedToAnotherProvider(t *testing.T) {
	ctx := context.Background()
	s := openSecretTestStore(t)
	s.SetSecretBox(secretTestBox(t, 1))
	for _, id := range []string{"p1", "p2"} {
		if err := s.CreateProvider(ctx, secretTestProvider(id)); err != nil {
			t.Fatalf("CreateProvider: %v", err)
		}
	}
	stolen := rawProviderSecrets(t, s, "p1")["api_key"]
	if _, err := s.exec(ctx, `UPDATE providers SET api_key = ? WHERE id = ?`, stolen, "p2"); err != nil {
		t.Fatalf("swap: %v", err)
	}

	if _, err := s.GetProvider(ctx, "p2"); err == nil {
		t.Fatal("a credential copied from another provider must not decrypt")
	}
}

func TestEncryptedCredentialsRequireAKey(t *testing.T) {
	ctx := context.Background()
	s := openSecretTestStore(t)
	s.SetSecretBox(secretTestBox(t, 1))
	if err := s.CreateProvider(ctx, secretTestProvider("p1")); err != nil {
		t.Fatalf("CreateProvider: %v", err)
	}

	s.SetSecretBox(nil)

	if _, err := s.GetProvider(ctx, "p1"); !errors.Is(err, secrets.ErrNoKey) {
		t.Fatalf("GetProvider without a key: %v, want ErrNoKey", err)
	}
	if _, err := s.ProtectStoredSecrets(ctx, false); err == nil {
		t.Fatal("ProtectStoredSecrets without a key must fail")
	}
}
