package clienthelper

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// agent describes one coding agent the helper can start.
type agent struct {
	// name is what the user types: phlox-gw client run <name>.
	name string
	// title is the agent's product name.
	title string
	// binary is the command looked up on PATH.
	binary string
	// surface names the gateway API the agent calls.
	surface string
	// plan works out how to start the agent against the gateway.
	plan func(in launchInput) launch
}

// launchInput is everything a launch plan depends on.
type launchInput struct {
	gatewayURL string
	key        string
	model      Model
	// models are the routes to offer inside agents that have a model picker.
	models []Model
	// dir is where the helper keeps the files it owns.
	dir string
	// version is the agent's own version string, or "" when unknown.
	version string
}

// launch is how one agent is started for one run. Nothing in it changes the
// agent's own configuration.
type launch struct {
	// env holds variables to set for the agent.
	env map[string]string
	// unset names variables removed from the agent's environment because
	// they would compete with the gateway settings.
	unset []string
	// args are placed before the user's own arguments.
	args []string
	// files are written before the agent starts. The helper owns them.
	files []managedFile
	// notes are shown by --dry-run and status.
	notes []string
}

// managedFile is a file the helper creates and may delete.
type managedFile struct {
	path    string
	content []byte
}

var agents = []agent{
	{name: "claude", title: "Claude Code", binary: "claude", surface: "Anthropic Messages API", plan: planClaude},
	{name: "codex", title: "Codex CLI", binary: "codex", surface: "OpenAI Responses API", plan: planCodex},
	{name: "opencode", title: "OpenCode", binary: "opencode", surface: "OpenAI chat completions API", plan: planOpenCode},
}

func findAgent(name string) (agent, bool) {
	for _, a := range agents {
		if a.name == name {
			return a, true
		}
	}
	return agent{}, false
}

func agentNames() string {
	names := make([]string, len(agents))
	for i, a := range agents {
		names[i] = a.name
	}
	return strings.Join(names, ", ")
}

// planClaude starts Claude Code with the environment variables it reads its
// gateway settings from.
func planClaude(in launchInput) launch {
	l := launch{
		env: map[string]string{
			"ANTHROPIC_BASE_URL":   in.gatewayURL + "/anthropic",
			"ANTHROPIC_AUTH_TOKEN": in.key,
			"ANTHROPIC_MODEL":      in.model.ID,
			// Without these, Claude Code's built-in model aliases and its
			// background tasks would ask the gateway for Anthropic model names.
			"ANTHROPIC_DEFAULT_OPUS_MODEL":   in.model.ID,
			"ANTHROPIC_DEFAULT_SONNET_MODEL": in.model.ID,
			"ANTHROPIC_DEFAULT_HAIKU_MODEL":  in.model.ID,
		},
		// A provider API key in the environment is a second credential for
		// Claude Code to choose between, and the cloud-provider switches send
		// requests somewhere other than the gateway.
		unset: []string{"ANTHROPIC_API_KEY", "CLAUDE_CODE_USE_BEDROCK", "CLAUDE_CODE_USE_VERTEX", "CLAUDE_CODE_USE_FOUNDRY"},
		notes: []string{"Values in Claude Code's own settings.json take precedence over these variables. \"phlox-gw client doctor\" reports any that conflict."},
	}
	if in.model.ContextWindow > 0 {
		// Claude Code cannot look up the window of a route name it does not
		// recognize and would otherwise assume a very large one.
		l.env["CLAUDE_CODE_MAX_CONTEXT_TOKENS"] = strconv.Itoa(in.model.ContextWindow)
	}
	return l
}

// planCodex starts Codex with configuration overrides on its command line,
// which define the gateway as a model provider for that run only.
func planCodex(in launchInput) launch {
	overrides := []string{
		"model=" + codexValue(in.model.ID),
		"model_provider=phlox-gw",
		"model_providers.phlox-gw.name=Phlox-GW",
		"model_providers.phlox-gw.base_url=" + codexValue(in.gatewayURL+"/v1"),
		"model_providers.phlox-gw.env_key=" + KeyEnv,
		"model_providers.phlox-gw.wire_api=responses",
	}
	if in.model.ContextWindow > 0 {
		overrides = append(overrides, "model_context_window="+strconv.Itoa(in.model.ContextWindow))
	}
	l := launch{env: map[string]string{KeyEnv: in.key}}
	for _, override := range overrides {
		l.args = append(l.args, "-c", override)
	}
	return l
}

// planOpenCode starts OpenCode with a configuration file the helper owns,
// named by OPENCODE_CONFIG. OpenCode merges it with the user's own.
func planOpenCode(in launchInput) launch {
	models := map[string]any{}
	for _, m := range in.models {
		if m.Blocked {
			continue
		}
		models[m.ID] = openCodeModel(m)
	}
	// The selected route is always listed, even if the stored list is stale.
	models[in.model.ID] = openCodeModel(in.model)

	var provider map[string]any
	var config map[string]any
	if majorVersion(in.version) >= 2 {
		provider = map[string]any{
			"name":     "Phlox-GW",
			"env":      []string{KeyEnv},
			"package":  "@opencode/ai/providers/openai-compatible",
			"settings": map[string]any{"baseURL": in.gatewayURL + "/v1"},
			"models":   models,
		}
		config = map[string]any{"providers": map[string]any{"phlox-gw": provider}}
	} else {
		// OpenCode 1 does not start on the newer form.
		provider = map[string]any{
			"npm":     "@ai-sdk/openai-compatible",
			"name":    "Phlox-GW",
			"options": map[string]any{"baseURL": in.gatewayURL + "/v1", "apiKey": "{env:" + KeyEnv + "}"},
			"models":  models,
		}
		config = map[string]any{"provider": map[string]any{"phlox-gw": provider}}
	}
	config["$schema"] = "https://opencode.ai/config.json"
	config["model"] = "phlox-gw/" + in.model.ID

	content, _ := json.MarshalIndent(config, "", "  ")
	path := filepath.Join(in.dir, "opencode.json")
	l := launch{
		env:   map[string]string{KeyEnv: in.key, "OPENCODE_CONFIG": path},
		files: []managedFile{{path: path, content: append(content, '\n')}},
		notes: []string{fmt.Sprintf("%d route(s) are listed in OpenCode's model picker. Run \"phlox-gw client configure\" again to refresh the list.", len(models))},
	}
	if in.version == "" {
		l.notes = append(l.notes, "OpenCode's version could not be read, so the configuration is written in the OpenCode 1 form.")
	}
	return l
}

func openCodeModel(m Model) map[string]any {
	name := m.Name
	if name == "" {
		name = m.ID
	}
	return map[string]any{"name": name}
}

// plainCodexValue matches text Codex reads as a plain string: it starts with
// a letter and has nothing TOML or a command interpreter gives meaning to.
var plainCodexValue = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_./:@-]*$`)

// codexValue writes a string for a Codex "-c key=value" override. Codex reads
// the value as TOML and falls back to the literal text when it is not TOML.
// Plain text is passed as it is, which keeps quotes out of the command line:
// on Windows agents are usually started through a .cmd file, where quotes in
// arguments are unreliable. Anything else is written as a TOML string.
func codexValue(value string) string {
	switch value {
	case "true", "false", "inf", "nan":
		// These would be read as a boolean or a number.
	default:
		if plainCodexValue.MatchString(value) {
			return value
		}
	}
	// JSON string syntax is valid TOML basic-string syntax for what Go emits.
	quoted, _ := json.Marshal(value)
	return string(quoted)
}

var versionPattern = regexp.MustCompile(`(\d+)\.(\d+)(?:\.(\d+))?`)

// parseVersion pulls the first dotted version number out of a program's
// --version output, such as "codex-cli 0.172.0" or "2.1.333 (Claude Code)".
func parseVersion(output string) string {
	return versionPattern.FindString(output)
}

// majorVersion returns the leading number of a version, or 0 when unknown.
func majorVersion(version string) int {
	match := versionPattern.FindStringSubmatch(version)
	if match == nil {
		return 0
	}
	major, _ := strconv.Atoi(match[1])
	return major
}

// childEnv applies a launch to the helper's own environment: variables the
// launch sets replace existing ones, and the ones it unsets are dropped.
func childEnv(base []string, l launch) []string {
	drop := map[string]bool{}
	for name := range l.env {
		drop[name] = true
	}
	for _, name := range l.unset {
		drop[name] = true
	}
	out := make([]string, 0, len(base)+len(l.env))
	for _, entry := range base {
		name, _, _ := strings.Cut(entry, "=")
		if !drop[name] {
			out = append(out, entry)
		}
	}
	names := make([]string, 0, len(l.env))
	for name := range l.env {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		out = append(out, name+"="+l.env[name])
	}
	return out
}
