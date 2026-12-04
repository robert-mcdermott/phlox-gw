package clienthelper

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"time"
)

// report collects what doctor found and prints it as it goes.
type report struct {
	w        io.Writer
	failures int
	warnings int
}

func (r *report) line(mark, subject, detail string) {
	fmt.Fprintf(r.w, "%-5s %s: %s\n", mark, subject, detail)
}

func (r *report) ok(subject, detail string)   { r.line("ok", subject, detail) }
func (r *report) note(subject, detail string) { r.line("-", subject, detail) }

func (r *report) warn(subject, detail, fix string) {
	r.warnings++
	r.line("WARN", subject, detail)
	r.fix(fix)
}

func (r *report) fail(subject, detail, fix string) {
	r.failures++
	r.line("FAIL", subject, detail)
	r.fix(fix)
}

func (r *report) fix(fix string) {
	if fix != "" {
		fmt.Fprintf(r.w, "      Fix: %s\n", fix)
	}
}

// finish prints the summary and returns the command's exit code.
func (r *report) finish() int {
	fmt.Fprintln(r.w)
	switch {
	case r.failures > 0:
		fmt.Fprintf(r.w, "%s to fix, %s.\n", plural(r.failures, "problem"), plural(r.warnings, "warning"))
		return 1
	case r.warnings > 0:
		fmt.Fprintf(r.w, "No problems, %s.\n", plural(r.warnings, "warning"))
	default:
		fmt.Fprintln(r.w, "Everything checks out.")
	}
	return 0
}

func plural(n int, noun string) string {
	if n == 1 {
		return "1 " + noun
	}
	return fmt.Sprintf("%d %ss", n, noun)
}

func cmdDoctor(rt *Runtime, args []string) (int, error) {
	flags := newFlags(rt, "doctor", "doctor [options]",
		"Checks the saved profile, the gateway, the API key, the route, and each\n"+
			"installed agent, and says how to fix what it finds. Exits with status 1\n"+
			"when something needs fixing.")
	request := flags.Bool("request", false, "also send one small request through the saved route; this uses tokens")
	if err := parseFlags(flags, args); err != nil {
		return 0, err
	}
	r := &report{w: rt.Stdout}

	profile, err := loadProfile(rt.Dir)
	if errors.Is(err, ErrNoProfile) {
		r.fail("Profile", "none at "+profilePath(rt.Dir), `run "phlox-gw client configure"`)
		return r.finish(), nil
	}
	if err != nil {
		r.fail("Profile", err.Error(), "")
		return r.finish(), nil
	}
	r.ok("Profile", profilePath(rt.Dir))
	rt.checkProfilePermissions(r, profile)

	key, source := rt.resolveKey(profile)
	reachable := rt.checkGateway(r, profile)
	var live []Model
	if reachable {
		live = rt.checkKey(r, profile, key, source)
	} else {
		r.note("API key", "not checked, because the gateway could not be reached")
	}
	routeUsable := false
	if live != nil {
		routeUsable = checkRoute(r, profile, live)
	}
	if *request {
		switch {
		case !routeUsable:
			r.note("Test request", "not sent, because of the problems above")
		default:
			rt.checkRequest(r, profile, key)
		}
	}

	fmt.Fprintln(r.w)
	for _, a := range agents {
		rt.checkAgent(r, a, profile, key)
	}
	return r.finish(), nil
}

// checkProfilePermissions warns when other accounts on the machine can read
// a profile that holds the API key.
func (rt *Runtime) checkProfilePermissions(r *report, profile Profile) {
	if runtime.GOOS == "windows" || profile.APIKey == "" {
		return
	}
	info, err := os.Stat(profilePath(rt.Dir))
	if err != nil || info.Mode().Perm()&0o077 == 0 {
		return
	}
	r.warn("Profile permissions", fmt.Sprintf("the profile holds the API key and is readable by other accounts (mode %04o)", info.Mode().Perm()),
		"chmod 600 "+quoteArg(profilePath(rt.Dir)))
}

// checkGateway reports whether the saved address answers as a gateway.
func (rt *Runtime) checkGateway(r *report, profile Profile) bool {
	if strings.HasPrefix(profile.GatewayURL, "http://") && !isLocalURL(profile.GatewayURL) {
		r.warn("Gateway address", profile.GatewayURL+" uses plain HTTP, so the API key can be read on the network",
			"use the gateway's HTTPS address")
	}
	health, err := rt.gateway(profile.GatewayURL, "").health(context.Background())
	if err != nil {
		r.fail("Gateway", err.Error(), `check the address and your network, or run "phlox-gw client configure" to change it`)
		return false
	}
	r.ok("Gateway", fmt.Sprintf("Phlox-GW %s at %s", health.Version, profile.GatewayURL))
	return true
}

// checkKey returns the routes the key can see, or nil when the key did not work.
func (rt *Runtime) checkKey(r *report, profile Profile, key, source string) []Model {
	if key == "" {
		r.fail("API key", fmt.Sprintf("none: the profile does not store one and %s is not set", KeyEnv),
			fmt.Sprintf(`set %s, or run "phlox-gw client configure" to save a key`, KeyEnv))
		return nil
	}
	if env := strings.TrimSpace(rt.Getenv(KeyEnv)); profile.APIKey != "" && env != "" && env != profile.APIKey {
		r.warn("API key", fmt.Sprintf("%s is set to a different key than the saved one; the saved key is used", KeyEnv),
			`run "phlox-gw client configure" to save the key you mean to use`)
	}
	models, err := rt.gateway(profile.GatewayURL, key).models(context.Background())
	if errors.Is(err, errKeyRejected) {
		r.fail("API key", fmt.Sprintf("%s, from %s, was rejected by the gateway", redactKey(key), source),
			`create a key in the gateway dashboard under API Keys, then run "phlox-gw client configure"`)
		return nil
	}
	if err != nil {
		r.fail("API key", err.Error(), "")
		return nil
	}
	r.ok("API key", fmt.Sprintf("%s, from %s, is accepted", redactKey(key), source))
	if models == nil {
		models = []Model{}
	}
	return models
}

// checkRoute reports whether the saved route can be called right now.
func checkRoute(r *report, profile Profile, live []Model) bool {
	usable := usableModels(live)
	model, ok := findModel(live, profile.Model)
	switch {
	case !ok:
		fix := `run "phlox-gw client configure" to choose another`
		if len(usable) > 0 {
			fix += "; this key can call: " + modelIDs(usable)
		}
		r.fail("Route", fmt.Sprintf("the gateway has no route %q for this key", profile.Model), fix)
		return false
	case model.Blocked:
		reason := model.BlockedReason
		if reason == "" {
			reason = "the gateway did not say why"
		}
		r.fail("Route", fmt.Sprintf("%s is blocked: %s", profile.Model, reason),
			"ask a gateway administrator, or choose another route with \"phlox-gw client configure\"")
		return false
	}
	detail := profile.Model
	if model.ContextWindow > 0 {
		detail += fmt.Sprintf(" (context window %d tokens)", model.ContextWindow)
	}
	r.ok("Route", detail)
	if saved, ok := profile.model(profile.Model); !ok || saved.ContextWindow != model.ContextWindow {
		r.warn("Route details", "the gateway's record of this route has changed since the profile was saved",
			`run "phlox-gw client configure" to refresh it`)
	}
	return true
}

// checkRequest sends one small chat request through the saved route, which is
// the only check that reaches the model provider.
func (rt *Runtime) checkRequest(r *report, profile Profile, key string) {
	body, _ := json.Marshal(map[string]any{
		"model":      profile.Model,
		"max_tokens": 16,
		"messages":   []map[string]string{{"role": "user", "content": "Reply with the single word: ok"}},
	})
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, profile.GatewayURL+"/v1/chat/completions", bytes.NewReader(body))
	if err != nil {
		r.fail("Test request", err.Error(), "")
		return
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+key)
	started := time.Now()
	resp, err := rt.HTTPClient.Do(req)
	if err != nil {
		r.fail("Test request", describeNetworkError(err).Error(), "")
		return
	}
	defer resp.Body.Close()
	answer, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode != http.StatusOK {
		r.fail("Test request", "the gateway answered "+gatewayErrorMessage(answer, resp.StatusCode),
			"the gateway's request log, under Requests in the dashboard, records what the provider returned")
		return
	}
	r.ok("Test request", fmt.Sprintf("%s answered in %s", profile.Model, time.Since(started).Round(100*time.Millisecond)))
}

// checkAgent reports whether an agent is installed and whether anything on
// this machine would stop it from using the gateway when started by "run".
func (rt *Runtime) checkAgent(r *report, a agent, profile Profile, key string) {
	path, err := rt.LookPath(a.binary)
	if err != nil {
		r.note(a.title, "not installed")
		return
	}
	version := rt.agentVersion(path)
	shown := version
	if shown == "" {
		shown = "version unknown"
	}
	r.ok(a.title, fmt.Sprintf("%s at %s", shown, path))
	if a.name != "claude" {
		return
	}
	model, _ := profile.model(profile.Model)
	model.ID = profile.Model
	plan := a.plan(launchInput{gatewayURL: profile.GatewayURL, key: key, model: model, models: profile.Models, dir: rt.Dir, version: version})
	for _, file := range rt.claudeSettingsFiles() {
		conflicts := claudeSettingsConflicts(file, plan)
		if len(conflicts) == 0 {
			continue
		}
		r.fail(a.title+" settings", fmt.Sprintf("%s sets %s. Settings files take precedence over what \"phlox-gw client run claude\" sets, so Claude Code would not use the gateway as configured",
			file, strings.Join(conflicts, ", ")),
			"remove those entries from the \"env\" section of that file")
	}
}

// claudeSettingsFiles lists the Claude Code settings files that apply to a
// session started from the current directory.
func (rt *Runtime) claudeSettingsFiles() []string {
	var files []string
	if dir := rt.Getenv("CLAUDE_CONFIG_DIR"); dir != "" {
		files = append(files, filepath.Join(dir, "settings.json"))
	} else if rt.HomeDir != "" {
		files = append(files, filepath.Join(rt.HomeDir, ".claude", "settings.json"))
	}
	if rt.WorkDir != "" {
		files = append(files,
			filepath.Join(rt.WorkDir, ".claude", "settings.json"),
			filepath.Join(rt.WorkDir, ".claude", "settings.local.json"))
	}
	return files
}

// claudeCompetingSettings select another service or credential when set.
var claudeCompetingSettings = []string{"ANTHROPIC_API_KEY", "CLAUDE_CODE_USE_BEDROCK", "CLAUDE_CODE_USE_VERTEX", "CLAUDE_CODE_USE_FOUNDRY"}

// claudeSettingsConflicts names the environment entries in a Claude Code
// settings file that would override the launch plan. A missing or unreadable
// file has none.
func claudeSettingsConflicts(path string, plan launch) []string {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	var settings struct {
		Env map[string]any `json:"env"`
	}
	if json.Unmarshal(data, &settings) != nil {
		return nil
	}
	var conflicts []string
	for name, want := range plan.env {
		if got, ok := settings.Env[name]; ok && fmt.Sprint(got) != want {
			conflicts = append(conflicts, name)
		}
	}
	for _, name := range claudeCompetingSettings {
		got, ok := settings.Env[name]
		if !ok {
			continue
		}
		if value := strings.ToLower(strings.TrimSpace(fmt.Sprint(got))); value != "" && value != "0" && value != "false" {
			conflicts = append(conflicts, name)
		}
	}
	sort.Strings(conflicts)
	return conflicts
}
