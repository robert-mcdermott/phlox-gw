package clienthelper

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"time"
)

const testKey = "pgw-sk-test-0123456789abcdef"

// fakeGateway answers the endpoints the helper calls.
type fakeGateway struct {
	*httptest.Server
	models       []map[string]any
	chatStatus   int
	chatRequests int
}

func newFakeGateway(t *testing.T) *fakeGateway {
	t.Helper()
	g := &fakeGateway{
		chatStatus: http.StatusOK,
		models: []map[string]any{
			{"id": "coding/default", "phlox_display_name": "Coding", "phlox_context_window": 128000},
			{"id": "chat/fast", "phlox_display_name": "Fast chat"},
			{"id": "restricted/model", "phlox_blocked": true, "phlox_blocked_reason": "API key is not allowed to use this model"},
		},
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/health", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"name": "phlox-gw", "status": "ok", "version": "v9.9.9"})
	})
	authorized := func(w http.ResponseWriter, r *http.Request) bool {
		if r.Header.Get("Authorization") == "Bearer "+testKey {
			return true
		}
		w.WriteHeader(http.StatusUnauthorized)
		_ = json.NewEncoder(w).Encode(map[string]any{"error": map[string]any{"message": "invalid API key"}})
		return false
	}
	mux.HandleFunc("GET /v1/models", func(w http.ResponseWriter, r *http.Request) {
		if authorized(w, r) {
			_ = json.NewEncoder(w).Encode(map[string]any{"object": "list", "data": g.models})
		}
	})
	mux.HandleFunc("POST /v1/chat/completions", func(w http.ResponseWriter, r *http.Request) {
		if !authorized(w, r) {
			return
		}
		g.chatRequests++
		w.WriteHeader(g.chatStatus)
		if g.chatStatus != http.StatusOK {
			_ = json.NewEncoder(w).Encode(map[string]any{"error": map[string]any{"message": "provider unavailable"}})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"choices": []any{}})
	})
	g.Server = httptest.NewServer(mux)
	t.Cleanup(g.Close)
	return g
}

// execCall records how an agent would have been started.
type execCall struct {
	path string
	args []string
	env  map[string]string
}

// testRuntime is a Runtime with no terminal, no real programs, and its files
// in a temporary directory.
type testRuntime struct {
	*Runtime
	out, errOut *bytes.Buffer
	env         map[string]string
	installed   map[string]string // binary name -> --version output
	execs       []execCall
	exitCode    int
}

func newTestRuntime(t *testing.T) *testRuntime {
	t.Helper()
	tr := &testRuntime{
		out:    &bytes.Buffer{},
		errOut: &bytes.Buffer{},
		env:    map[string]string{},
		installed: map[string]string{
			"claude":   "2.1.336 (Claude Code)",
			"codex":    "codex-cli 0.172.0",
			"opencode": "1.19.6",
		},
	}
	base := t.TempDir()
	tr.Runtime = &Runtime{
		Stdin:  strings.NewReader(""),
		Stdout: tr.out,
		Stderr: tr.errOut,
		Getenv: func(name string) string { return tr.env[name] },
		Environ: func() []string {
			var entries []string
			for name, value := range tr.env {
				entries = append(entries, name+"="+value)
			}
			return entries
		},
		Dir:        filepath.Join(base, "helper"),
		HomeDir:    filepath.Join(base, "home"),
		WorkDir:    filepath.Join(base, "work"),
		HTTPClient: &http.Client{},
		LookPath: func(name string) (string, error) {
			if _, ok := tr.installed[name]; ok {
				return "/opt/bin/" + name, nil
			}
			return "", errors.New("not found")
		},
		Output: func(_ context.Context, path string, _ ...string) (string, error) {
			return tr.installed[filepath.Base(path)], nil
		},
		Exec: func(path string, args []string, env []string) (int, error) {
			call := execCall{path: path, args: args, env: map[string]string{}}
			for _, entry := range env {
				name, value, _ := strings.Cut(entry, "=")
				call.env[name] = value
			}
			tr.execs = append(tr.execs, call)
			return tr.exitCode, nil
		},
		Interactive: func() bool { return false },
		ReadSecret:  func() (string, error) { return "", errors.New("no terminal") },
		Now:         func() time.Time { return time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC) },
	}
	return tr
}

// run executes "phlox-gw client" with args and returns the exit code.
func (tr *testRuntime) run(args ...string) int {
	tr.out.Reset()
	tr.errOut.Reset()
	tr.Runtime.lines = nil
	return Main(args, tr.Runtime)
}

func (tr *testRuntime) stdin(text string) { tr.Runtime.Stdin = strings.NewReader(text) }

// configure saves a profile for the fake gateway and fails the test if it cannot.
func (tr *testRuntime) configure(t *testing.T, g *fakeGateway, extra ...string) {
	t.Helper()
	tr.stdin(testKey + "\n")
	args := append([]string{"configure", "--url", g.URL, "--key-stdin", "--model", "coding/default"}, extra...)
	if code := tr.run(args...); code != 0 {
		t.Fatalf("configure exit = %d\nstdout: %s\nstderr: %s", code, tr.out, tr.errOut)
	}
}

func TestNormalizeGatewayURL(t *testing.T) {
	valid := map[string]string{
		"https://gw.example.com":               "https://gw.example.com",
		"  https://gw.example.com/  ":          "https://gw.example.com",
		"https://gw.example.com/v1":            "https://gw.example.com",
		"https://gw.example.com/anthropic":     "https://gw.example.com",
		"https://gw.example.com/anthropic/v1/": "https://gw.example.com",
		"http://127.0.0.1:8080":                "http://127.0.0.1:8080",
		"https://example.com/llm/v1":           "https://example.com/llm",
	}
	for input, want := range valid {
		got, err := normalizeGatewayURL(input)
		if err != nil || got != want {
			t.Errorf("normalizeGatewayURL(%q) = %q, %v; want %q", input, got, err, want)
		}
	}
	for _, input := range []string{"", "gw.example.com", "ftp://gw.example.com", "https://", "https://user:pw@gw.example.com", "https://gw.example.com?x=1", "https://gw.example.com#frag"} {
		if got, err := normalizeGatewayURL(input); err == nil {
			t.Errorf("normalizeGatewayURL(%q) = %q; want an error", input, got)
		}
	}
}

func TestIsLocalURL(t *testing.T) {
	for address, want := range map[string]bool{
		"http://localhost:8080":      true,
		"http://127.0.0.1:8080":      true,
		"http://[::1]:8080":          true,
		"http://gw.localhost":        true,
		"http://gw.example.com":      false,
		"http://10.0.0.5:8080":       false,
		"http://localhost.evil.test": false,
	} {
		if got := isLocalURL(address); got != want {
			t.Errorf("isLocalURL(%q) = %v; want %v", address, got, want)
		}
	}
}

func TestConfigureSavesAPrivateProfile(t *testing.T) {
	g := newFakeGateway(t)
	tr := newTestRuntime(t)
	// A pasted address often carries the API path; it is stripped.
	tr.stdin(testKey + "\n")
	if code := tr.run("configure", "--url", g.URL+"/v1/", "--key-stdin", "--model", "coding/default"); code != 0 {
		t.Fatalf("exit = %d\nstdout: %s\nstderr: %s", code, tr.out, tr.errOut)
	}
	profile, err := loadProfile(tr.Dir)
	if err != nil {
		t.Fatalf("loadProfile: %v", err)
	}
	if profile.GatewayURL != g.URL || profile.APIKey != testKey || profile.Model != "coding/default" {
		t.Fatalf("unexpected profile: %+v", profile)
	}
	// Blocked routes are left out and the rest are sorted.
	wantModels := []Model{{ID: "chat/fast", Name: "Fast chat"}, {ID: "coding/default", Name: "Coding", ContextWindow: 128000}}
	if !reflect.DeepEqual(profile.Models, wantModels) {
		t.Fatalf("models = %+v; want %+v", profile.Models, wantModels)
	}
	if strings.Contains(tr.out.String(), testKey) {
		t.Fatalf("configure printed the whole API key:\n%s", tr.out)
	}
	if runtime.GOOS != "windows" {
		for _, path := range []string{tr.Dir, profilePath(tr.Dir)} {
			info, err := os.Stat(path)
			if err != nil {
				t.Fatalf("Stat: %v", err)
			}
			if info.Mode().Perm()&0o077 != 0 {
				t.Errorf("%s has mode %04o; want no access for other accounts", path, info.Mode().Perm())
			}
		}
	}

	// Saving again keeps the previous profile as a backup.
	tr.stdin(testKey + "\n")
	if code := tr.run("configure", "--url", g.URL, "--key-stdin", "--model", "chat/fast"); code != 0 {
		t.Fatalf("second configure exit = %d: %s", code, tr.errOut)
	}
	backup, err := os.ReadFile(backupPath(tr.Dir))
	if err != nil {
		t.Fatalf("backup: %v", err)
	}
	if !strings.Contains(string(backup), `"model": "coding/default"`) {
		t.Fatalf("backup does not hold the previous profile:\n%s", backup)
	}
	if profile, _ = loadProfile(tr.Dir); profile.Model != "chat/fast" {
		t.Fatalf("model after second configure = %q", profile.Model)
	}
}

func TestConfigureAsksOnATerminal(t *testing.T) {
	g := newFakeGateway(t)
	tr := newTestRuntime(t)
	tr.Interactive = func() bool { return true }
	tr.ReadSecret = func() (string, error) { return testKey, nil }
	// The address, then a route that is not listed, then route number 2.
	tr.stdin(g.URL + "\nnope\n2\n")
	if code := tr.run("configure"); code != 0 {
		t.Fatalf("exit = %d\nstdout: %s\nstderr: %s", code, tr.out, tr.errOut)
	}
	profile, err := loadProfile(tr.Dir)
	if err != nil {
		t.Fatalf("loadProfile: %v", err)
	}
	if profile.GatewayURL != g.URL || profile.APIKey != testKey || profile.Model != "coding/default" {
		t.Fatalf("unexpected profile: %+v", profile)
	}
	if !strings.Contains(tr.out.String(), `"nope" is not one of the routes listed`) {
		t.Fatalf("expected the bad answer to be rejected:\n%s", tr.out)
	}

	// Run again: Enter keeps the address, the key, and the route.
	tr.ReadSecret = func() (string, error) { return "", nil }
	tr.stdin("\n\n")
	if code := tr.run("configure"); code != 0 {
		t.Fatalf("second exit = %d\nstdout: %s\nstderr: %s", code, tr.out, tr.errOut)
	}
	again, _ := loadProfile(tr.Dir)
	if again.GatewayURL != profile.GatewayURL || again.APIKey != profile.APIKey || again.Model != profile.Model {
		t.Fatalf("defaults were not kept: %+v", again)
	}
}

func TestConfigureSavesNothingWhenItCannot(t *testing.T) {
	g := newFakeGateway(t)
	notAGateway := httptest.NewServer(http.NotFoundHandler())
	defer notAGateway.Close()

	cases := []struct {
		name  string
		args  []string
		stdin string
		want  string
	}{
		{"rejected key", []string{"--url", g.URL, "--key-stdin", "--model", "coding/default"}, "pgw-sk-wrong\n", "rejected the API key"},
		{"no key", []string{"--url", g.URL, "--model", "coding/default"}, "", "an API key is required"},
		{"unknown route", []string{"--url", g.URL, "--key-stdin", "--model", "nope"}, testKey + "\n", `no route "nope"`},
		{"blocked route", []string{"--url", g.URL, "--key-stdin", "--model", "restricted/model"}, testKey + "\n", "API key is not allowed to use this model"},
		{"route not chosen", []string{"--url", g.URL, "--key-stdin"}, testKey + "\n", "--model is required"},
		{"not a gateway", []string{"--url", notAGateway.URL, "--key-stdin"}, testKey + "\n", "not as a Phlox-GW gateway"},
		{"bad address", []string{"--url", "gateway.example.com", "--key-stdin"}, testKey + "\n", "is not a gateway address"},
		{"no address", []string{"--key-stdin"}, testKey + "\n", "--url is required"},
		{"dry run", []string{"--url", g.URL, "--key-stdin", "--model", "coding/default", "--dry-run"}, testKey + "\n", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tr := newTestRuntime(t)
			tr.stdin(tc.stdin)
			code := tr.run(append([]string{"configure"}, tc.args...)...)
			if tc.want == "" {
				if code != 0 || !strings.Contains(tr.out.String(), "nothing was saved") {
					t.Fatalf("exit = %d\nstdout: %s\nstderr: %s", code, tr.out, tr.errOut)
				}
			} else if code == 0 || !strings.Contains(tr.errOut.String(), tc.want) {
				t.Fatalf("exit = %d; want a failure mentioning %q\nstderr: %s", code, tc.want, tr.errOut)
			}
			if _, err := os.Stat(tr.Dir); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("the helper directory was created: %v", err)
			}
		})
	}
}

func TestConfigureCanLeaveTheKeyOutOfTheProfile(t *testing.T) {
	g := newFakeGateway(t)
	tr := newTestRuntime(t)
	tr.env[KeyEnv] = testKey
	if code := tr.run("configure", "--url", g.URL, "--model", "coding/default", "--no-store-key"); code != 0 {
		t.Fatalf("exit = %d\nstderr: %s", code, tr.errOut)
	}
	data, err := os.ReadFile(profilePath(tr.Dir))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), testKey) || strings.Contains(string(data), "api_key") {
		t.Fatalf("the profile holds the key:\n%s", data)
	}

	// The key then comes from the environment.
	if code := tr.run("run", "claude"); code != 0 || len(tr.execs) != 1 {
		t.Fatalf("run exit = %d, execs = %d\nstderr: %s", code, len(tr.execs), tr.errOut)
	}
	if got := tr.execs[0].env["ANTHROPIC_AUTH_TOKEN"]; got != testKey {
		t.Fatalf("ANTHROPIC_AUTH_TOKEN = %q", got)
	}
	delete(tr.env, KeyEnv)
	if code := tr.run("run", "claude"); code == 0 || !strings.Contains(tr.errOut.String(), "no API key") {
		t.Fatalf("run without a key: exit = %d\nstderr: %s", code, tr.errOut)
	}
}

func TestConfigureWarnsAboutPlainHTTPOffThisMachine(t *testing.T) {
	g := newFakeGateway(t)
	tr := newTestRuntime(t)
	// Reach the local test server under a name that is not local.
	tr.HTTPClient = &http.Client{Transport: rewriteHost{to: strings.TrimPrefix(g.URL, "http://")}}
	tr.stdin(testKey + "\n")
	if code := tr.run("configure", "--url", "http://gateway.example.com", "--key-stdin", "--model", "coding/default"); code != 0 {
		t.Fatalf("exit = %d\nstderr: %s", code, tr.errOut)
	}
	if !strings.Contains(tr.errOut.String(), "plain HTTP") {
		t.Fatalf("expected a plain-HTTP warning:\n%s", tr.errOut)
	}
}

// rewriteHost sends every request to one address, whatever host it names.
type rewriteHost struct{ to string }

func (rw rewriteHost) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.URL.Host = rw.to
	return http.DefaultTransport.RoundTrip(r)
}

func TestRunStartsClaudeCodeWithGatewayEnvironment(t *testing.T) {
	g := newFakeGateway(t)
	tr := newTestRuntime(t)
	tr.configure(t, g)
	tr.env["ANTHROPIC_API_KEY"] = "sk-ant-other"
	tr.env["CLAUDE_CODE_USE_BEDROCK"] = "1"
	tr.env["ANTHROPIC_BASE_URL"] = "https://elsewhere.example.com"
	tr.env["PATH"] = "/usr/bin"
	tr.exitCode = 3

	if code := tr.run("run", "claude", "-p", "hello", "--model", "left-for-claude"); code != 3 {
		t.Fatalf("exit = %d; want the agent's exit code 3\nstderr: %s", code, tr.errOut)
	}
	if len(tr.execs) != 1 {
		t.Fatalf("execs = %d", len(tr.execs))
	}
	call := tr.execs[0]
	if call.path != "/opt/bin/claude" {
		t.Errorf("path = %q", call.path)
	}
	// Arguments after the agent's name belong to the agent, options included.
	if want := []string{"-p", "hello", "--model", "left-for-claude"}; !reflect.DeepEqual(call.args, want) {
		t.Errorf("args = %q; want %q", call.args, want)
	}
	want := map[string]string{
		"ANTHROPIC_BASE_URL":             g.URL + "/anthropic",
		"ANTHROPIC_AUTH_TOKEN":           testKey,
		"ANTHROPIC_MODEL":                "coding/default",
		"ANTHROPIC_DEFAULT_OPUS_MODEL":   "coding/default",
		"ANTHROPIC_DEFAULT_SONNET_MODEL": "coding/default",
		"ANTHROPIC_DEFAULT_HAIKU_MODEL":  "coding/default",
		"CLAUDE_CODE_MAX_CONTEXT_TOKENS": "128000",
		"PATH":                           "/usr/bin",
	}
	if !reflect.DeepEqual(call.env, want) {
		t.Errorf("env = %v\nwant %v", call.env, want)
	}
}

func TestRunModelOptionOverridesTheSavedRoute(t *testing.T) {
	g := newFakeGateway(t)
	tr := newTestRuntime(t)
	tr.configure(t, g)
	if code := tr.run("run", "--model", "chat/fast", "claude"); code != 0 {
		t.Fatalf("exit = %d\nstderr: %s", code, tr.errOut)
	}
	env := tr.execs[0].env
	if env["ANTHROPIC_MODEL"] != "chat/fast" {
		t.Errorf("ANTHROPIC_MODEL = %q", env["ANTHROPIC_MODEL"])
	}
	// chat/fast has no context window on record, so none is claimed.
	if value, ok := env["CLAUDE_CODE_MAX_CONTEXT_TOKENS"]; ok {
		t.Errorf("CLAUDE_CODE_MAX_CONTEXT_TOKENS = %q; want it unset", value)
	}
}

func TestRunStartsCodexWithOverrides(t *testing.T) {
	g := newFakeGateway(t)
	tr := newTestRuntime(t)
	tr.configure(t, g)
	if code := tr.run("run", "codex", "exec", "hello"); code != 0 {
		t.Fatalf("exit = %d\nstderr: %s", code, tr.errOut)
	}
	call := tr.execs[0]
	want := []string{
		"-c", "model=coding/default",
		"-c", "model_provider=phlox-gw",
		"-c", "model_providers.phlox-gw.name=Phlox-GW",
		"-c", "model_providers.phlox-gw.base_url=" + g.URL + "/v1",
		"-c", "model_providers.phlox-gw.env_key=PHLOX_GW_API_KEY",
		"-c", "model_providers.phlox-gw.wire_api=responses",
		"-c", "model_context_window=128000",
		"exec", "hello",
	}
	if !reflect.DeepEqual(call.args, want) {
		t.Errorf("args = %q\nwant %q", call.args, want)
	}
	if call.env[KeyEnv] != testKey {
		t.Errorf("%s = %q", KeyEnv, call.env[KeyEnv])
	}
	for _, arg := range call.args {
		if strings.Contains(arg, testKey) {
			t.Errorf("the API key is on the command line: %q", arg)
		}
	}
}

func TestCodexValue(t *testing.T) {
	for input, want := range map[string]string{
		"coding/default":        "coding/default",
		"http://127.0.0.1:8/v1": "http://127.0.0.1:8/v1",
		"gpt-5.5@latest":        "gpt-5.5@latest",
		"true":                  `"true"`,
		"inf":                   `"inf"`,
		"123":                   `"123"`,
		"my route":              `"my route"`,
		`say "hi"`:              `"say \"hi\""`,
		"a=b":                   `"a=b"`,
		"":                      `""`,
	} {
		if got := codexValue(input); got != want {
			t.Errorf("codexValue(%q) = %s; want %s", input, got, want)
		}
	}
}

func TestRunWritesOpenCodeConfigurationForTheInstalledVersion(t *testing.T) {
	g := newFakeGateway(t)
	for _, tc := range []struct {
		version     string
		providerKey string
		check       func(t *testing.T, provider map[string]any)
	}{
		{"1.19.6", "provider", func(t *testing.T, provider map[string]any) {
			options, _ := provider["options"].(map[string]any)
			if provider["npm"] != "@ai-sdk/openai-compatible" || options["baseURL"] != g.URL+"/v1" || options["apiKey"] != "{env:PHLOX_GW_API_KEY}" {
				t.Errorf("unexpected OpenCode 1 provider: %v", provider)
			}
		}},
		{"2.0.3", "providers", func(t *testing.T, provider map[string]any) {
			settings, _ := provider["settings"].(map[string]any)
			env, _ := provider["env"].([]any)
			if provider["package"] != "@opencode/ai/providers/openai-compatible" || settings["baseURL"] != g.URL+"/v1" || len(env) != 1 || env[0] != KeyEnv {
				t.Errorf("unexpected OpenCode 2 provider: %v", provider)
			}
		}},
		// An unreadable version gets the OpenCode 1 form.
		{"", "provider", func(*testing.T, map[string]any) {}},
	} {
		t.Run("version "+tc.version, func(t *testing.T) {
			tr := newTestRuntime(t)
			tr.installed["opencode"] = tc.version
			tr.configure(t, g)
			if code := tr.run("run", "opencode", "run", "hello"); code != 0 {
				t.Fatalf("exit = %d\nstderr: %s", code, tr.errOut)
			}
			call := tr.execs[0]
			path := filepath.Join(tr.Dir, "opencode.json")
			if call.env["OPENCODE_CONFIG"] != path || call.env[KeyEnv] != testKey {
				t.Fatalf("env = %v", call.env)
			}
			if want := []string{"run", "hello"}; !reflect.DeepEqual(call.args, want) {
				t.Errorf("args = %q", call.args)
			}
			data, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			if strings.Contains(string(data), testKey) {
				t.Fatalf("the configuration file holds the API key:\n%s", data)
			}
			var config map[string]any
			if err := json.Unmarshal(data, &config); err != nil {
				t.Fatalf("not JSON: %v\n%s", err, data)
			}
			if config["model"] != "phlox-gw/coding/default" {
				t.Errorf("model = %v", config["model"])
			}
			providers, _ := config[tc.providerKey].(map[string]any)
			provider, _ := providers["phlox-gw"].(map[string]any)
			if provider == nil {
				t.Fatalf("no %s.phlox-gw in:\n%s", tc.providerKey, data)
			}
			models, _ := provider["models"].(map[string]any)
			if len(models) != 2 || models["coding/default"] == nil || models["chat/fast"] == nil {
				t.Errorf("models = %v", models)
			}
			tc.check(t, provider)
		})
	}
}

func TestRunDryRunStartsAndWritesNothing(t *testing.T) {
	g := newFakeGateway(t)
	tr := newTestRuntime(t)
	tr.configure(t, g)
	for _, agent := range []string{"claude", "codex", "opencode"} {
		if code := tr.run("run", "--dry-run", agent, "hello"); code != 0 {
			t.Fatalf("%s: exit = %d\nstderr: %s", agent, code, tr.errOut)
		}
		out := tr.out.String()
		if !strings.Contains(out, "/opt/bin/"+agent) || !strings.Contains(out, "nothing was started") {
			t.Errorf("%s: unexpected output:\n%s", agent, out)
		}
		if strings.Contains(out, testKey) {
			t.Errorf("%s: the dry run printed the whole API key:\n%s", agent, out)
		}
	}
	if len(tr.execs) != 0 {
		t.Fatalf("a dry run started %d agent(s)", len(tr.execs))
	}
	if _, err := os.Stat(filepath.Join(tr.Dir, "opencode.json")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("a dry run wrote opencode.json: %v", err)
	}

	// A dry run also works for an agent that is not installed.
	delete(tr.installed, "codex")
	if code := tr.run("run", "--dry-run", "codex"); code != 0 || !strings.Contains(tr.out.String(), "not installed") {
		t.Fatalf("exit = %d\n%s", code, tr.out)
	}
}

func TestRunRefusesWhatItCannotStart(t *testing.T) {
	g := newFakeGateway(t)
	tr := newTestRuntime(t)

	if code := tr.run("run", "claude"); code != 1 || !strings.Contains(tr.errOut.String(), "phlox-gw client configure") {
		t.Fatalf("without a profile: exit = %d\nstderr: %s", code, tr.errOut)
	}
	tr.configure(t, g)
	if code := tr.run("run"); code != 2 || !strings.Contains(tr.errOut.String(), "name the agent") {
		t.Fatalf("without an agent: exit = %d\nstderr: %s", code, tr.errOut)
	}
	if code := tr.run("run", "emacs"); code != 2 || !strings.Contains(tr.errOut.String(), `unknown agent "emacs"`) {
		t.Fatalf("unknown agent: exit = %d\nstderr: %s", code, tr.errOut)
	}
	delete(tr.installed, "codex")
	if code := tr.run("run", "codex"); code != 1 || !strings.Contains(tr.errOut.String(), "Codex CLI is not installed") {
		t.Fatalf("missing agent: exit = %d\nstderr: %s", code, tr.errOut)
	}
	if len(tr.execs) != 0 {
		t.Fatalf("started %d agent(s)", len(tr.execs))
	}
}

func TestStatus(t *testing.T) {
	g := newFakeGateway(t)
	tr := newTestRuntime(t)
	if code := tr.run("status"); code != 1 || !strings.Contains(tr.out.String(), "Not configured") {
		t.Fatalf("exit = %d\n%s", code, tr.out)
	}
	tr.configure(t, g)
	delete(tr.installed, "opencode")
	g.Close() // status must not need the gateway
	if code := tr.run("status"); code != 0 {
		t.Fatalf("exit = %d\nstderr: %s", code, tr.errOut)
	}
	out := tr.out.String()
	for _, want := range []string{g.URL, "coding/default", "pgw-sk-test-…", "from the saved profile", "Claude Code 2.1.336", "Codex CLI 0.172.0", "opencode  not installed"} {
		if !strings.Contains(out, want) {
			t.Errorf("status output lacks %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, testKey) {
		t.Errorf("status printed the whole API key:\n%s", out)
	}
}

func TestRevertRemovesOnlyTheHelpersFiles(t *testing.T) {
	g := newFakeGateway(t)
	tr := newTestRuntime(t)
	if code := tr.run("revert"); code != 0 || !strings.Contains(tr.out.String(), "Nothing to remove") {
		t.Fatalf("exit = %d\n%s", code, tr.out)
	}
	tr.configure(t, g)
	tr.configure(t, g) // leaves a backup
	if code := tr.run("run", "opencode"); code != 0 {
		t.Fatalf("run exit = %d", code)
	}
	other := filepath.Join(tr.Dir, "notes.txt")
	if err := os.WriteFile(other, []byte("mine"), 0o600); err != nil {
		t.Fatal(err)
	}

	if code := tr.run("revert", "--dry-run"); code != 0 {
		t.Fatalf("dry run exit = %d", code)
	}
	for _, name := range []string{"client.json", "client.json.bak", "opencode.json"} {
		if _, err := os.Stat(filepath.Join(tr.Dir, name)); err != nil {
			t.Fatalf("the dry run removed %s: %v", name, err)
		}
		if !strings.Contains(tr.out.String(), name) {
			t.Errorf("the dry run did not list %s:\n%s", name, tr.out)
		}
	}

	if code := tr.run("revert"); code != 0 {
		t.Fatalf("exit = %d\nstderr: %s", code, tr.errOut)
	}
	for _, name := range []string{"client.json", "client.json.bak", "opencode.json"} {
		if _, err := os.Stat(filepath.Join(tr.Dir, name)); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("%s is still there: %v", name, err)
		}
	}
	if _, err := os.Stat(other); err != nil {
		t.Fatalf("revert removed a file it does not own: %v", err)
	}
	if code := tr.run("status"); code != 1 {
		t.Fatalf("status after revert: exit = %d", code)
	}

	// With nothing else in it, the directory goes too.
	if err := os.Remove(other); err != nil {
		t.Fatal(err)
	}
	tr.configure(t, g)
	if code := tr.run("revert"); code != 0 {
		t.Fatalf("exit = %d", code)
	}
	if _, err := os.Stat(tr.Dir); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the empty helper directory is still there: %v", err)
	}
}

func TestMainUsageAndExitCodes(t *testing.T) {
	tr := newTestRuntime(t)
	if code := tr.run(); code != 2 || !strings.Contains(tr.out.String(), "phlox-gw client configure") {
		t.Fatalf("no arguments: exit = %d\n%s", code, tr.out)
	}
	if code := tr.run("help"); code != 0 || !strings.Contains(tr.out.String(), "Agents: claude, codex, opencode") {
		t.Fatalf("help: exit = %d\n%s", code, tr.out)
	}
	if code := tr.run("bogus"); code != 2 || !strings.Contains(tr.errOut.String(), `unknown command "bogus"`) {
		t.Fatalf("unknown command: exit = %d\n%s", code, tr.errOut)
	}
	for _, command := range []string{"configure", "run", "status", "doctor", "revert"} {
		if code := tr.run(command, "--help"); code != 0 || !strings.Contains(tr.errOut.String(), "Usage: phlox-gw client "+command) {
			t.Errorf("%s --help: exit = %d\n%s", command, code, tr.errOut)
		}
		if code := tr.run(command, "--no-such-option"); code != 2 {
			t.Errorf("%s --no-such-option: exit = %d; want 2", command, code)
		}
	}
	if code := tr.run("configure", "extra"); code != 2 {
		t.Errorf("configure with an argument: exit = %d; want 2", code)
	}
}

func TestChildEnvReplacesAndRemoves(t *testing.T) {
	base := []string{"PATH=/usr/bin", "ANTHROPIC_API_KEY=old", "KEEP=a=b", "ANTHROPIC_MODEL=old"}
	got := childEnv(base, launch{
		env:   map[string]string{"ANTHROPIC_MODEL": "new", "ANTHROPIC_BASE_URL": "u"},
		unset: []string{"ANTHROPIC_API_KEY"},
	})
	want := []string{"PATH=/usr/bin", "KEEP=a=b", "ANTHROPIC_BASE_URL=u", "ANTHROPIC_MODEL=new"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("childEnv = %q\nwant %q", got, want)
	}
}

func TestParseVersion(t *testing.T) {
	for output, want := range map[string]string{
		"2.1.336 (Claude Code)": "2.1.336",
		"codex-cli 0.172.0\n":   "0.172.0",
		"1.19.6":                "1.19.6",
		"opencode v2.0":         "2.0",
		"no version here":       "",
	} {
		if got := parseVersion(output); got != want {
			t.Errorf("parseVersion(%q) = %q; want %q", output, got, want)
		}
	}
	if got := majorVersion("2.0.3"); got != 2 {
		t.Errorf("majorVersion = %d", got)
	}
	if got := majorVersion(""); got != 0 {
		t.Errorf("majorVersion of nothing = %d", got)
	}
}
