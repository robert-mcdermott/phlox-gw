package clienthelper

import (
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestDoctorPassesOnAWorkingSetup(t *testing.T) {
	g := newFakeGateway(t)
	tr := newTestRuntime(t)
	tr.configure(t, g)
	delete(tr.installed, "opencode")

	if code := tr.run("doctor"); code != 0 {
		t.Fatalf("exit = %d\n%s", code, tr.out)
	}
	out := tr.out.String()
	for _, want := range []string{
		"ok    Profile:",
		"ok    Gateway: Phlox-GW v9.9.9",
		"ok    API key: pgw-sk-test-…, from the saved profile, is accepted",
		"ok    Route: coding/default (context window 128000 tokens)",
		"ok    Claude Code: 2.1.336",
		"-     OpenCode: not installed",
		"Everything checks out.",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("doctor output lacks %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, testKey) {
		t.Errorf("doctor printed the whole API key:\n%s", out)
	}
	if g.chatRequests != 0 {
		t.Fatalf("doctor sent %d model request(s) without --request", g.chatRequests)
	}

	if code := tr.run("doctor", "--request"); code != 0 || !strings.Contains(tr.out.String(), "ok    Test request: coding/default answered") {
		t.Fatalf("exit = %d\n%s", code, tr.out)
	}
	if g.chatRequests != 1 {
		t.Fatalf("chat requests = %d; want 1", g.chatRequests)
	}
}

func TestDoctorReportsWhatIsWrong(t *testing.T) {
	cases := []struct {
		name   string
		break_ func(t *testing.T, tr *testRuntime, g *fakeGateway)
		args   []string
		want   []string
		code   int
	}{
		{
			name:   "no profile",
			break_: func(t *testing.T, tr *testRuntime, g *fakeGateway) { tr.run("revert") },
			want:   []string{"FAIL  Profile: none at", `Fix: run "phlox-gw client configure"`},
			code:   1,
		},
		{
			name: "damaged profile",
			break_: func(t *testing.T, tr *testRuntime, g *fakeGateway) {
				if err := os.WriteFile(profilePath(tr.Dir), []byte("{not json"), 0o600); err != nil {
					t.Fatal(err)
				}
			},
			want: []string{"FAIL  Profile:", "is not valid JSON"},
			code: 1,
		},
		{
			name:   "gateway down",
			break_: func(t *testing.T, tr *testRuntime, g *fakeGateway) { g.Close() },
			want:   []string{"FAIL  Gateway: could not reach", "-     API key: not checked", "ok    Claude Code"},
			code:   1,
		},
		{
			name: "key revoked",
			break_: func(t *testing.T, tr *testRuntime, g *fakeGateway) {
				profile, _ := loadProfile(tr.Dir)
				profile.APIKey = "pgw-sk-revoked-000000000000"
				if err := saveProfile(tr.Dir, profile); err != nil {
					t.Fatal(err)
				}
			},
			args: []string{"--request"},
			want: []string{"FAIL  API key: pgw-sk-revok…, from the saved profile, was rejected", "-     Test request: not sent"},
			code: 1,
		},
		{
			name: "no key anywhere",
			break_: func(t *testing.T, tr *testRuntime, g *fakeGateway) {
				profile, _ := loadProfile(tr.Dir)
				profile.APIKey = ""
				if err := saveProfile(tr.Dir, profile); err != nil {
					t.Fatal(err)
				}
			},
			want: []string{"FAIL  API key: none", "PHLOX_GW_API_KEY is not set"},
			code: 1,
		},
		{
			name: "route removed",
			break_: func(t *testing.T, tr *testRuntime, g *fakeGateway) {
				g.models = g.models[1:]
			},
			want: []string{`FAIL  Route: the gateway has no route "coding/default" for this key`, "this key can call: chat/fast"},
			code: 1,
		},
		{
			name: "route blocked",
			break_: func(t *testing.T, tr *testRuntime, g *fakeGateway) {
				g.models[0]["phlox_blocked"] = true
				g.models[0]["phlox_blocked_reason"] = "monthly budget exceeded"
			},
			want: []string{"FAIL  Route: coding/default is blocked: monthly budget exceeded"},
			code: 1,
		},
		{
			name: "provider failing",
			break_: func(t *testing.T, tr *testRuntime, g *fakeGateway) {
				g.chatStatus = http.StatusBadGateway
			},
			args: []string{"--request"},
			want: []string{"FAIL  Test request: the gateway answered provider unavailable (HTTP 502)"},
			code: 1,
		},
		{
			name: "route changed on the gateway",
			break_: func(t *testing.T, tr *testRuntime, g *fakeGateway) {
				g.models[0]["phlox_context_window"] = 200000
			},
			want: []string{"ok    Route: coding/default (context window 200000 tokens)", "WARN  Route details:", "No problems, 1 warning."},
			code: 0,
		},
		{
			name: "different key in the environment",
			break_: func(t *testing.T, tr *testRuntime, g *fakeGateway) {
				tr.env[KeyEnv] = "pgw-sk-another-0000000000"
			},
			want: []string{"WARN  API key: PHLOX_GW_API_KEY is set to a different key than the saved one", "ok    API key:"},
			code: 0,
		},
		{
			name: "Claude Code user settings override the gateway",
			break_: func(t *testing.T, tr *testRuntime, g *fakeGateway) {
				writeSettings(t, filepath.Join(tr.HomeDir, ".claude", "settings.json"),
					`{"env": {"ANTHROPIC_BASE_URL": "https://elsewhere.example.com", "ANTHROPIC_MODEL": "coding/default", "CLAUDE_CODE_USE_VERTEX": "1", "CLAUDE_CODE_USE_BEDROCK": "0"}}`)
			},
			// The model matches the profile and Bedrock is switched off, so neither is a conflict.
			want: []string{"FAIL  Claude Code settings:", "settings.json sets ANTHROPIC_BASE_URL, CLAUDE_CODE_USE_VERTEX. Settings files"},
			code: 1,
		},
		{
			name: "Claude Code project settings override the gateway",
			break_: func(t *testing.T, tr *testRuntime, g *fakeGateway) {
				writeSettings(t, filepath.Join(tr.WorkDir, ".claude", "settings.local.json"), `{"env": {"ANTHROPIC_API_KEY": "sk-ant-x"}}`)
			},
			want: []string{"settings.local.json sets ANTHROPIC_API_KEY."},
			code: 1,
		},
		{
			name: "Claude Code settings in a relocated directory",
			break_: func(t *testing.T, tr *testRuntime, g *fakeGateway) {
				dir := filepath.Join(tr.HomeDir, "elsewhere")
				tr.env["CLAUDE_CONFIG_DIR"] = dir
				writeSettings(t, filepath.Join(dir, "settings.json"), `{"env": {"ANTHROPIC_AUTH_TOKEN": "other"}}`)
			},
			want: []string{"sets ANTHROPIC_AUTH_TOKEN."},
			code: 1,
		},
		{
			name: "Claude Code settings that agree",
			break_: func(t *testing.T, tr *testRuntime, g *fakeGateway) {
				writeSettings(t, filepath.Join(tr.HomeDir, ".claude", "settings.json"),
					`{"env": {"ANTHROPIC_BASE_URL": "`+g.URL+`/anthropic", "EDITOR": "vi"}, "theme": "dark"}`)
			},
			want: []string{"Everything checks out."},
			code: 0,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			g := newFakeGateway(t)
			tr := newTestRuntime(t)
			tr.configure(t, g)
			tc.break_(t, tr, g)
			code := tr.run(append([]string{"doctor"}, tc.args...)...)
			out := tr.out.String()
			if code != tc.code {
				t.Errorf("exit = %d; want %d", code, tc.code)
			}
			for _, want := range tc.want {
				if !strings.Contains(out, want) {
					t.Errorf("doctor output lacks %q", want)
				}
			}
			if t.Failed() {
				t.Logf("doctor output:\n%s\nstderr:\n%s", out, tr.errOut)
			}
		})
	}
}

func writeSettings(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestDoctorWarnsWhenOthersCanReadTheKey(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("file modes do not describe access on Windows")
	}
	g := newFakeGateway(t)
	tr := newTestRuntime(t)
	tr.configure(t, g)
	if err := os.Chmod(profilePath(tr.Dir), 0o644); err != nil {
		t.Fatal(err)
	}
	if code := tr.run("doctor"); code != 0 || !strings.Contains(tr.out.String(), "WARN  Profile permissions:") || !strings.Contains(tr.out.String(), "chmod 600") {
		t.Fatalf("exit = %d\n%s", code, tr.out)
	}
}

func TestDoctorWarnsAboutPlainHTTPOffThisMachine(t *testing.T) {
	g := newFakeGateway(t)
	tr := newTestRuntime(t)
	tr.HTTPClient = &http.Client{Transport: rewriteHost{to: strings.TrimPrefix(g.URL, "http://")}}
	tr.stdin(testKey + "\n")
	if code := tr.run("configure", "--url", "http://gateway.example.com", "--key-stdin", "--model", "coding/default"); code != 0 {
		t.Fatalf("configure exit = %d\n%s", code, tr.errOut)
	}
	if code := tr.run("doctor"); code != 0 || !strings.Contains(tr.out.String(), "WARN  Gateway address: http://gateway.example.com uses plain HTTP") {
		t.Fatalf("exit = %d\n%s", code, tr.out)
	}
}
