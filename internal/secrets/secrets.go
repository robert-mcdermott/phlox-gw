// Package secrets encrypts provider credentials before they are written to
// the database, so a copy of the database alone does not expose them.
//
// Values are sealed with AES-256-GCM under a 32-byte key that lives outside
// the database. Each sealed value records which key sealed it, which lets a
// key be rotated: the new key seals, and previous keys can still open.
package secrets

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

const (
	// KeySize is the required key length in bytes.
	KeySize = 32

	envelopePrefix = "pgwenc:v1:"
	keyIDContext   = "phlox-gw secrets key id\x00"
)

// ErrUnknownKey means a sealed value was written with a key that is not
// configured as the current key or a previous key.
var ErrUnknownKey = errors.New("sealed with a secrets key that is not configured")

// ErrNoKey means a sealed value was found but no secrets key is configured.
var ErrNoKey = errors.New("value is encrypted but no secrets key is configured")

// Box seals and opens stored credentials.
type Box struct {
	current string
	keys    map[string]cipher.AEAD
}

// New builds a Box that seals with current and can also open values sealed
// with any of the previous keys.
func New(current []byte, previous ...[]byte) (*Box, error) {
	box := &Box{keys: map[string]cipher.AEAD{}}
	id, err := box.add(current)
	if err != nil {
		return nil, fmt.Errorf("secrets key: %w", err)
	}
	box.current = id
	for _, key := range previous {
		if _, err := box.add(key); err != nil {
			return nil, fmt.Errorf("previous secrets key: %w", err)
		}
	}
	return box, nil
}

func (b *Box) add(key []byte) (string, error) {
	if len(key) != KeySize {
		return "", fmt.Errorf("must be %d bytes, got %d", KeySize, len(key))
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return "", err
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return "", err
	}
	id := KeyID(key)
	b.keys[id] = aead
	return id, nil
}

// KeyID returns a short, non-secret identifier for a key. It appears in
// sealed values and logs so operators can tell which key is in use.
func KeyID(key []byte) string {
	sum := sha256.Sum256(append([]byte(keyIDContext), key...))
	return hex.EncodeToString(sum[:6])
}

// CurrentKeyID returns the identifier of the key used to seal new values.
func (b *Box) CurrentKeyID() string {
	return b.current
}

// IsSealed reports whether a stored value is an encrypted envelope.
func IsSealed(stored string) bool {
	return strings.HasPrefix(stored, envelopePrefix)
}

// Seal encrypts plaintext. The context binds the result to where it is
// stored, so a sealed value copied to another row or column fails to open.
// An empty plaintext stays empty.
func (b *Box) Seal(plaintext, context string) (string, error) {
	if plaintext == "" {
		return "", nil
	}
	aead := b.keys[b.current]
	nonce := make([]byte, aead.NonceSize())
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return "", err
	}
	sealed := aead.Seal(nonce, nonce, []byte(plaintext), []byte(context))
	return envelopePrefix + b.current + ":" + base64.RawURLEncoding.EncodeToString(sealed), nil
}

// Open decrypts a stored value. A value that is not an envelope is returned
// unchanged, which is how credentials written before encryption was enabled
// are read.
func (b *Box) Open(stored, context string) (string, error) {
	if !IsSealed(stored) {
		return stored, nil
	}
	keyID, payload, ok := strings.Cut(strings.TrimPrefix(stored, envelopePrefix), ":")
	if !ok {
		return "", errors.New("malformed encrypted value")
	}
	aead, found := b.keys[keyID]
	if !found {
		return "", fmt.Errorf("%w (key id %s)", ErrUnknownKey, keyID)
	}
	raw, err := base64.RawURLEncoding.DecodeString(payload)
	if err != nil || len(raw) < aead.NonceSize() {
		return "", errors.New("malformed encrypted value")
	}
	plaintext, err := aead.Open(nil, raw[:aead.NonceSize()], raw[aead.NonceSize():], []byte(context))
	if err != nil {
		return "", errors.New("encrypted value failed authentication")
	}
	return string(plaintext), nil
}

// NeedsSeal reports whether a stored value should be rewritten: it is either
// still plaintext or sealed with a key other than the current one.
func (b *Box) NeedsSeal(stored string) bool {
	if stored == "" {
		return false
	}
	if !IsSealed(stored) {
		return true
	}
	keyID, _, _ := strings.Cut(strings.TrimPrefix(stored, envelopePrefix), ":")
	return keyID != b.current
}

// ParseKey decodes a key written as base64 (standard or URL alphabet, with
// or without padding) or as 64 hexadecimal characters.
func ParseKey(text string) ([]byte, error) {
	text = strings.TrimSpace(text)
	if text == "" {
		return nil, errors.New("key is empty")
	}
	if len(text) == hex.EncodedLen(KeySize) {
		if key, err := hex.DecodeString(text); err == nil {
			return key, nil
		}
	}
	for _, encoding := range []*base64.Encoding{base64.StdEncoding, base64.RawStdEncoding, base64.URLEncoding, base64.RawURLEncoding} {
		if key, err := encoding.DecodeString(text); err == nil && len(key) == KeySize {
			return key, nil
		}
	}
	return nil, fmt.Errorf("key must be %d bytes encoded as base64 or hex", KeySize)
}

// GenerateKey returns a new random key.
func GenerateKey() ([]byte, error) {
	key := make([]byte, KeySize)
	if _, err := io.ReadFull(rand.Reader, key); err != nil {
		return nil, err
	}
	return key, nil
}

// LoadKeyFile reads a key file written by CreateKeyFile or by an operator.
func LoadKeyFile(path string) ([]byte, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	key, err := ParseKey(string(data))
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return key, nil
}

// CreateKeyFile writes a new random key to path, readable only by the owner.
// It fails if the file already exists so two processes cannot each create a
// different key.
func CreateKeyFile(path string) ([]byte, error) {
	key, err := GenerateKey()
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return nil, err
	}
	if _, err := f.WriteString(base64.StdEncoding.EncodeToString(key) + "\n"); err != nil {
		f.Close()
		os.Remove(path)
		return nil, err
	}
	if err := f.Close(); err != nil {
		os.Remove(path)
		return nil, err
	}
	return key, nil
}

// Options selects where the secrets key comes from.
type Options struct {
	// Key is the key itself, as accepted by ParseKey. It takes precedence.
	Key string
	// KeyFile is the path of a key file, used when Key is empty.
	KeyFile string
	// PreviousKeys are older keys that may still have sealed stored values.
	PreviousKeys []string
	// AllowCreate lets a missing key file be generated. It must be false
	// when several gateway nodes share one database, because each node
	// would otherwise generate a different key.
	AllowCreate bool
}

// Source describes where the active key came from, for startup logging.
type Source struct {
	Kind    string // "env", "file", or "generated"
	KeyFile string
}

// Resolve loads or creates the secrets key described by opts.
func Resolve(opts Options) (*Box, Source, error) {
	var previous [][]byte
	for i, text := range opts.PreviousKeys {
		key, err := ParseKey(text)
		if err != nil {
			return nil, Source{}, fmt.Errorf("PHLOX_GW_SECRETS_KEY_PREVIOUS entry %d: %w", i+1, err)
		}
		previous = append(previous, key)
	}

	var current []byte
	var source Source
	switch {
	case strings.TrimSpace(opts.Key) != "":
		key, err := ParseKey(opts.Key)
		if err != nil {
			return nil, Source{}, fmt.Errorf("PHLOX_GW_SECRETS_KEY: %w", err)
		}
		current, source = key, Source{Kind: "env"}
	case strings.TrimSpace(opts.KeyFile) == "":
		return nil, Source{}, errors.New("no secrets key or key file is configured")
	default:
		key, err := LoadKeyFile(opts.KeyFile)
		switch {
		case err == nil:
			current, source = key, Source{Kind: "file", KeyFile: opts.KeyFile}
		case !errors.Is(err, os.ErrNotExist):
			return nil, Source{}, fmt.Errorf("PHLOX_GW_SECRETS_KEY_FILE: %w", err)
		case !opts.AllowCreate:
			return nil, Source{}, fmt.Errorf("secrets key file %s does not exist; set PHLOX_GW_SECRETS_KEY or provide the same key file to every node", opts.KeyFile)
		default:
			key, err := CreateKeyFile(opts.KeyFile)
			if errors.Is(err, os.ErrExist) {
				// Another process created it between the read and the write.
				key, err = LoadKeyFile(opts.KeyFile)
			}
			if err != nil {
				return nil, Source{}, fmt.Errorf("create secrets key file: %w", err)
			}
			current, source = key, Source{Kind: "generated", KeyFile: opts.KeyFile}
		}
	}

	box, err := New(current, previous...)
	if err != nil {
		return nil, Source{}, err
	}
	return box, source, nil
}
