// Package clienthelper implements the "phlox-gw client" subcommands, which
// connect coding agents installed on a user's machine to a Phlox-GW gateway.
//
// The helper never edits an agent's own configuration. It keeps one profile
// of its own (gateway address, API key, route) and starts each agent with
// the settings it needs for that one run: environment variables, command-line
// overrides, or a configuration file the helper owns.
package clienthelper

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const (
	// KeyEnv is the environment variable agents read the gateway API key
	// from, and the one the helper falls back to when the profile holds none.
	KeyEnv = "PHLOX_GW_API_KEY"
	// DirEnv overrides where the helper keeps its files.
	DirEnv = "PHLOX_GW_CLIENT_DIR"

	profileFile = "client.json"
	backupFile  = "client.json.bak"
)

// Profile is what the helper remembers between runs.
type Profile struct {
	GatewayURL string `json:"gateway_url"`
	// APIKey is empty when the user chose not to store it; the key then
	// comes from the PHLOX_GW_API_KEY environment variable.
	APIKey string `json:"api_key,omitempty"`
	// Model is the gateway route agents use by default.
	Model string `json:"model"`
	// Models are the routes the key could call when the profile was written.
	Models    []Model   `json:"models,omitempty"`
	UpdatedAt time.Time `json:"updated_at"`
}

// Model is one gateway route as the gateway's model list describes it.
type Model struct {
	ID string `json:"id"`
	// Name is the route's display name, when the gateway reports one.
	Name string `json:"name,omitempty"`
	// ContextWindow is in tokens; 0 means the gateway has none on record.
	ContextWindow int    `json:"context_window,omitempty"`
	Blocked       bool   `json:"blocked,omitempty"`
	BlockedReason string `json:"blocked_reason,omitempty"`
}

// ErrNoProfile reports that "phlox-gw client configure" has not been run.
var ErrNoProfile = errors.New(`no client profile found; run "phlox-gw client configure" first`)

// model returns the profile's record of a route.
func (p Profile) model(id string) (Model, bool) {
	for _, m := range p.Models {
		if m.ID == id {
			return m, true
		}
	}
	return Model{}, false
}

// normalizeGatewayURL validates a gateway address and strips what a pasted
// address often carries: surrounding space, a trailing slash, and an API path.
func normalizeGatewayURL(raw string) (string, error) {
	value := strings.TrimRight(strings.TrimSpace(raw), "/")
	if value == "" {
		return "", errors.New("the gateway address is required")
	}
	for _, suffix := range []string{"/anthropic/v1", "/anthropic", "/v1"} {
		value = strings.TrimSuffix(value, suffix)
	}
	parsed, err := url.Parse(value)
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" {
		return "", fmt.Errorf("%q is not a gateway address; use a URL such as https://gateway.example.com", raw)
	}
	if parsed.RawQuery != "" || parsed.Fragment != "" || parsed.User != nil {
		return "", fmt.Errorf("%q must not contain a query, fragment, or credentials", raw)
	}
	return strings.TrimRight(parsed.String(), "/"), nil
}

// isLocalURL reports whether a gateway address points at this machine, where
// plain HTTP does not expose the API key to a network.
func isLocalURL(gatewayURL string) bool {
	parsed, err := url.Parse(gatewayURL)
	if err != nil {
		return false
	}
	host := parsed.Hostname()
	return host == "localhost" || host == "127.0.0.1" || host == "::1" || strings.HasSuffix(host, ".localhost")
}

// redactKey shortens an API key to a recognizable prefix.
func redactKey(key string) string {
	if key == "" {
		return "(none)"
	}
	if len(key) <= 12 {
		return "****"
	}
	return key[:12] + "…"
}

func profilePath(dir string) string { return filepath.Join(dir, profileFile) }
func backupPath(dir string) string  { return filepath.Join(dir, backupFile) }

// loadProfile reads the profile from dir.
func loadProfile(dir string) (Profile, error) {
	data, err := os.ReadFile(profilePath(dir))
	if errors.Is(err, os.ErrNotExist) {
		return Profile{}, ErrNoProfile
	}
	if err != nil {
		return Profile{}, err
	}
	var p Profile
	if err := json.Unmarshal(data, &p); err != nil {
		return Profile{}, fmt.Errorf("%s is not valid JSON (%v); run \"phlox-gw client configure\" to rewrite it", profilePath(dir), err)
	}
	return p, nil
}

// saveProfile writes the profile so that only the user can read it. An
// existing profile is kept as a backup first.
func saveProfile(dir string, p Profile) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	if previous, err := os.ReadFile(profilePath(dir)); err == nil {
		if err := writePrivateFile(backupPath(dir), previous); err != nil {
			return fmt.Errorf("back up the existing profile: %w", err)
		}
	}
	data, err := json.MarshalIndent(p, "", "  ")
	if err != nil {
		return err
	}
	return writePrivateFile(profilePath(dir), append(data, '\n'))
}

// writePrivateFile replaces path atomically with data, readable by the user
// only. The file is written beside its destination and renamed into place, so
// a reader never sees it half written.
func writePrivateFile(path string, data []byte) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmpName, path)
}
