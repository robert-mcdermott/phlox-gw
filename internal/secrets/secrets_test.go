package secrets

import (
	"encoding/base64"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func testKey(fill byte) []byte {
	key := make([]byte, KeySize)
	for i := range key {
		key[i] = fill
	}
	return key
}

func mustBox(t *testing.T, current []byte, previous ...[]byte) *Box {
	t.Helper()
	box, err := New(current, previous...)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	return box
}

func TestSealOpenRoundTrip(t *testing.T) {
	box := mustBox(t, testKey(1))

	sealed, err := box.Seal("sk-upstream-secret", "providers/openai/api_key")
	if err != nil {
		t.Fatalf("Seal: %v", err)
	}
	if !IsSealed(sealed) || strings.Contains(sealed, "sk-upstream-secret") {
		t.Fatalf("sealed value exposes the plaintext or is not an envelope: %q", sealed)
	}
	opened, err := box.Open(sealed, "providers/openai/api_key")
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	if opened != "sk-upstream-secret" {
		t.Fatalf("opened = %q", opened)
	}
}

func TestSealUsesFreshNonce(t *testing.T) {
	box := mustBox(t, testKey(1))

	first, _ := box.Seal("same", "ctx")
	second, _ := box.Seal("same", "ctx")

	if first == second {
		t.Fatal("sealing the same value twice produced identical output")
	}
}

func TestEmptyValueStaysEmpty(t *testing.T) {
	box := mustBox(t, testKey(1))

	sealed, err := box.Seal("", "ctx")
	if err != nil || sealed != "" {
		t.Fatalf("Seal(\"\") = %q, %v", sealed, err)
	}
	if box.NeedsSeal("") {
		t.Fatal("an empty value should not need sealing")
	}
}

func TestOpenReturnsLegacyPlaintextUnchanged(t *testing.T) {
	box := mustBox(t, testKey(1))

	opened, err := box.Open("plain-legacy-key", "ctx")
	if err != nil || opened != "plain-legacy-key" {
		t.Fatalf("Open(plaintext) = %q, %v", opened, err)
	}
	if !box.NeedsSeal("plain-legacy-key") {
		t.Fatal("a plaintext value should need sealing")
	}
}

func TestOpenRejectsWrongContext(t *testing.T) {
	box := mustBox(t, testKey(1))
	sealed, _ := box.Seal("secret", "providers/a/api_key")

	if _, err := box.Open(sealed, "providers/b/api_key"); err == nil {
		t.Fatal("a value moved to another provider must not open")
	}
}

func TestOpenRejectsTampering(t *testing.T) {
	box := mustBox(t, testKey(1))
	sealed, _ := box.Seal("secret", "ctx")
	prefix, payload := sealed[:strings.LastIndex(sealed, ":")+1], sealed[strings.LastIndex(sealed, ":")+1:]
	raw, _ := base64.RawURLEncoding.DecodeString(payload)
	raw[len(raw)-1] ^= 0x01

	if _, err := box.Open(prefix+base64.RawURLEncoding.EncodeToString(raw), "ctx"); err == nil {
		t.Fatal("a modified ciphertext must not open")
	}
	for _, malformed := range []string{envelopePrefix, envelopePrefix + "nokeyid", prefix + "!!!", prefix + "AA"} {
		if _, err := box.Open(malformed, "ctx"); err == nil {
			t.Fatalf("malformed envelope %q must not open", malformed)
		}
	}
}

func TestOpenWithUnknownKeyReportsIt(t *testing.T) {
	sealed, _ := mustBox(t, testKey(1)).Seal("hunter2-value", "ctx")

	_, err := mustBox(t, testKey(2)).Open(sealed, "ctx")

	if !errors.Is(err, ErrUnknownKey) {
		t.Fatalf("err = %v, want ErrUnknownKey", err)
	}
	if !strings.Contains(err.Error(), KeyID(testKey(1))) {
		t.Fatalf("error should name the key id that sealed the value: %v", err)
	}
	if strings.Contains(err.Error(), "hunter2-value") {
		t.Fatalf("error must not include the value: %v", err)
	}
}

func TestKeyRotationOpensOldAndResealsWithNew(t *testing.T) {
	oldBox := mustBox(t, testKey(1))
	sealedOld, _ := oldBox.Seal("secret", "ctx")
	rotated := mustBox(t, testKey(2), testKey(1))

	if !rotated.NeedsSeal(sealedOld) {
		t.Fatal("a value sealed with a previous key should need resealing")
	}
	opened, err := rotated.Open(sealedOld, "ctx")
	if err != nil || opened != "secret" {
		t.Fatalf("Open with previous key = %q, %v", opened, err)
	}
	resealed, _ := rotated.Seal(opened, "ctx")
	if rotated.NeedsSeal(resealed) {
		t.Fatal("a value sealed with the current key should not need resealing")
	}
	// Once the previous key is dropped, only the resealed value opens.
	newOnly := mustBox(t, testKey(2))
	if _, err := newOnly.Open(resealed, "ctx"); err != nil {
		t.Fatalf("Open resealed value: %v", err)
	}
	if _, err := newOnly.Open(sealedOld, "ctx"); !errors.Is(err, ErrUnknownKey) {
		t.Fatalf("old value after dropping the previous key: %v", err)
	}
}

func TestNewRejectsWrongKeyLength(t *testing.T) {
	if _, err := New(make([]byte, 16)); err == nil {
		t.Fatal("a 16-byte key must be rejected")
	}
	if _, err := New(testKey(1), make([]byte, 31)); err == nil {
		t.Fatal("a short previous key must be rejected")
	}
}

func TestParseKeyAcceptsBase64AndHex(t *testing.T) {
	key := testKey(7)
	for name, text := range map[string]string{
		"std base64":     base64.StdEncoding.EncodeToString(key),
		"raw std base64": base64.RawStdEncoding.EncodeToString(key),
		"url base64":     base64.URLEncoding.EncodeToString(key),
		"raw url base64": base64.RawURLEncoding.EncodeToString(key),
		"hex":            hex.EncodeToString(key),
		"padded text":    "  " + base64.StdEncoding.EncodeToString(key) + "\n",
	} {
		got, err := ParseKey(text)
		if err != nil || string(got) != string(key) {
			t.Fatalf("%s: ParseKey = %x, %v", name, got, err)
		}
	}
	for _, bad := range []string{"", "short", base64.StdEncoding.EncodeToString(make([]byte, 16)), strings.Repeat("z", 64)} {
		if _, err := ParseKey(bad); err == nil {
			t.Fatalf("ParseKey(%q) returned no error", bad)
		}
	}
}

func TestResolveCreatesAndReusesKeyFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "nested", "secrets.key")

	first, source, err := Resolve(Options{KeyFile: path, AllowCreate: true})
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	if source.Kind != "generated" || source.KeyFile != path {
		t.Fatalf("source = %#v", source)
	}
	if runtime.GOOS != "windows" {
		info, err := os.Stat(path)
		if err != nil {
			t.Fatalf("Stat: %v", err)
		}
		if perm := info.Mode().Perm(); perm != 0o600 {
			t.Fatalf("key file mode = %o, want 600", perm)
		}
	}

	second, source, err := Resolve(Options{KeyFile: path, AllowCreate: true})
	if err != nil {
		t.Fatalf("Resolve again: %v", err)
	}
	if source.Kind != "file" {
		t.Fatalf("second source = %#v", source)
	}
	if first.CurrentKeyID() != second.CurrentKeyID() {
		t.Fatal("the key file was not reused")
	}
}

func TestResolveRefusesToCreateWhenNotAllowed(t *testing.T) {
	path := filepath.Join(t.TempDir(), "secrets.key")

	_, _, err := Resolve(Options{KeyFile: path, AllowCreate: false})

	if err == nil || !strings.Contains(err.Error(), "PHLOX_GW_SECRETS_KEY") {
		t.Fatalf("err = %v, want guidance naming PHLOX_GW_SECRETS_KEY", err)
	}
	if _, statErr := os.Stat(path); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatal("no key file should have been created")
	}
}

func TestResolvePrefersExplicitKeyAndLoadsPrevious(t *testing.T) {
	current := base64.StdEncoding.EncodeToString(testKey(2))
	previous := hex.EncodeToString(testKey(1))
	sealedOld, _ := mustBox(t, testKey(1)).Seal("secret", "ctx")

	box, source, err := Resolve(Options{Key: current, KeyFile: filepath.Join(t.TempDir(), "unused.key"), PreviousKeys: []string{previous}})
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	if source.Kind != "env" {
		t.Fatalf("source = %#v", source)
	}
	if box.CurrentKeyID() != KeyID(testKey(2)) {
		t.Fatal("the explicit key was not used as the current key")
	}
	if opened, err := box.Open(sealedOld, "ctx"); err != nil || opened != "secret" {
		t.Fatalf("previous key did not open the old value: %q, %v", opened, err)
	}
}

func TestResolveRejectsInvalidKeys(t *testing.T) {
	if _, _, err := Resolve(Options{Key: "not-a-key"}); err == nil || !strings.Contains(err.Error(), "PHLOX_GW_SECRETS_KEY") {
		t.Fatalf("invalid key err = %v", err)
	}
	good := base64.StdEncoding.EncodeToString(testKey(2))
	if _, _, err := Resolve(Options{Key: good, PreviousKeys: []string{"bad"}}); err == nil || !strings.Contains(err.Error(), "PHLOX_GW_SECRETS_KEY_PREVIOUS") {
		t.Fatalf("invalid previous key err = %v", err)
	}
	path := filepath.Join(t.TempDir(), "corrupt.key")
	if err := os.WriteFile(path, []byte("garbage"), 0o600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	if _, _, err := Resolve(Options{KeyFile: path, AllowCreate: true}); err == nil {
		t.Fatal("a corrupt key file must be rejected, not overwritten")
	}
	if _, _, err := Resolve(Options{}); err == nil {
		t.Fatal("no key and no key file must be rejected")
	}
}
