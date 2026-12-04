package clienthelper

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"golang.org/x/term"
)

// Runtime is the helper's view of the machine it runs on. Tests replace the
// parts that touch the terminal, the network, and other programs.
type Runtime struct {
	Stdin  io.Reader
	Stdout io.Writer
	Stderr io.Writer

	// Getenv and Environ read the helper's own environment.
	Getenv  func(string) string
	Environ func() []string
	// Dir is where the helper keeps its files.
	Dir string
	// HomeDir is the user's home directory and WorkDir the current directory.
	// Doctor reads agents' settings files from both; nothing writes to them.
	HomeDir string
	WorkDir string

	HTTPClient *http.Client
	// LookPath finds an agent's program.
	LookPath func(string) (string, error)
	// Output runs a program and returns what it printed.
	Output func(ctx context.Context, path string, args ...string) (string, error)
	// Exec replaces the helper with the agent, or runs it and returns its
	// exit code where a process cannot be replaced.
	Exec func(path string, args []string, env []string) (int, error)

	// Interactive reports whether questions can be asked on a terminal.
	Interactive func() bool
	// ReadSecret reads a line from the terminal without showing it.
	ReadSecret func() (string, error)
	Now        func() time.Time

	lines *bufio.Reader
}

// NewRuntime returns the Runtime for the real machine.
func NewRuntime() (*Runtime, error) {
	dir := os.Getenv(DirEnv)
	if dir == "" {
		base, err := os.UserConfigDir()
		if err != nil {
			return nil, fmt.Errorf("find the user configuration directory: %w (set %s to choose one)", err, DirEnv)
		}
		dir = filepath.Join(base, "phlox-gw")
	}
	home, _ := os.UserHomeDir()
	workDir, _ := os.Getwd()
	return &Runtime{
		Stdin:   os.Stdin,
		Stdout:  os.Stdout,
		Stderr:  os.Stderr,
		Getenv:  os.Getenv,
		Environ: os.Environ,
		Dir:     dir,
		HomeDir: home,
		WorkDir: workDir,
		// Each call sets its own deadline.
		HTTPClient: &http.Client{},
		LookPath:   exec.LookPath,
		Output: func(ctx context.Context, path string, args ...string) (string, error) {
			out, err := exec.CommandContext(ctx, path, args...).CombinedOutput()
			return string(out), err
		},
		Exec: execAgent,
		Interactive: func() bool {
			return term.IsTerminal(int(os.Stdin.Fd())) && term.IsTerminal(int(os.Stdout.Fd()))
		},
		ReadSecret: func() (string, error) {
			value, err := term.ReadPassword(int(os.Stdin.Fd()))
			fmt.Fprintln(os.Stdout)
			return string(value), err
		},
		Now: time.Now,
	}, nil
}

const usage = `Connect coding agents on this machine to a Phlox-GW gateway.

Usage:
  phlox-gw client configure   Save the gateway address, API key, and route to use
  phlox-gw client run AGENT   Start a coding agent connected to the gateway
  phlox-gw client status      Show the saved profile and which agents are installed
  phlox-gw client doctor      Check the profile, the gateway, the key, and the agents
  phlox-gw client revert      Remove everything the helper has written

Agents: %s

The helper does not edit an agent's own configuration. "run" starts the agent
with the gateway settings for that run only, so the agent's normal setup is
untouched and "revert" only has the helper's own files to remove.

Run "phlox-gw client COMMAND --help" for a command's options.
`

// errUsage marks a command-line mistake; its message has already been shown.
var errUsage = errors.New("usage")

// Main runs "phlox-gw client" with the given arguments and returns the exit code.
func Main(args []string, rt *Runtime) int {
	if len(args) == 0 || args[0] == "help" || args[0] == "--help" || args[0] == "-h" {
		fmt.Fprintf(rt.Stdout, usage, agentNames())
		if len(args) == 0 {
			return 2
		}
		return 0
	}
	commands := map[string]func(*Runtime, []string) (int, error){
		"configure": cmdConfigure,
		"run":       cmdRun,
		"status":    cmdStatus,
		"doctor":    cmdDoctor,
		"revert":    cmdRevert,
	}
	command, ok := commands[args[0]]
	if !ok {
		fmt.Fprintf(rt.Stderr, "phlox-gw client: unknown command %q\n\n", args[0])
		fmt.Fprintf(rt.Stderr, usage, agentNames())
		return 2
	}
	code, err := command(rt, args[1:])
	if err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		if errors.Is(err, errUsage) {
			return 2
		}
		fmt.Fprintf(rt.Stderr, "phlox-gw client %s: %v\n", args[0], err)
		if code == 0 {
			code = 1
		}
	}
	return code
}

// newFlags returns a flag set whose usage text goes to the user's terminal.
func newFlags(rt *Runtime, name, synopsis, description string) *flag.FlagSet {
	flags := flag.NewFlagSet(name, flag.ContinueOnError)
	flags.SetOutput(rt.Stderr)
	flags.Usage = func() {
		fmt.Fprintf(rt.Stderr, "Usage: phlox-gw client %s\n\n%s\n", synopsis, description)
		first := true
		flags.VisitAll(func(f *flag.Flag) {
			if first {
				fmt.Fprintln(rt.Stderr, "\nOptions:")
				first = false
			}
			name, usage := flag.UnquoteUsage(f)
			if name != "" {
				name = " " + strings.ToUpper(name)
			}
			fmt.Fprintf(rt.Stderr, "  --%s%s\n        %s\n", f.Name, name, usage)
		})
	}
	return flags
}

// parseFlags reports a parse failure as a usage error; the flag package has
// already printed the reason and the usage text.
func parseFlags(flags *flag.FlagSet, args []string) error {
	if err := flags.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return err
		}
		return errUsage
	}
	return nil
}

func (rt *Runtime) gateway(baseURL, key string) gateway {
	return gateway{baseURL: baseURL, key: key, client: rt.HTTPClient}
}

// resolveKey returns the key to use and where it came from.
func (rt *Runtime) resolveKey(p Profile) (key, source string) {
	if p.APIKey != "" {
		return p.APIKey, "the saved profile"
	}
	if value := strings.TrimSpace(rt.Getenv(KeyEnv)); value != "" {
		return value, "the " + KeyEnv + " environment variable"
	}
	return "", ""
}

func (rt *Runtime) readLine() (string, error) {
	if rt.lines == nil {
		rt.lines = bufio.NewReader(rt.Stdin)
	}
	line, err := rt.lines.ReadString('\n')
	if err != nil && line == "" {
		return "", err
	}
	return strings.TrimSpace(line), nil
}

// ask prints a question and returns the answer, or the default when the
// answer is empty.
func (rt *Runtime) ask(question, def string) (string, error) {
	if def != "" {
		fmt.Fprintf(rt.Stdout, "%s [%s]: ", question, def)
	} else {
		fmt.Fprintf(rt.Stdout, "%s: ", question)
	}
	answer, err := rt.readLine()
	if err != nil {
		return "", fmt.Errorf("no answer to %q: %w", question, err)
	}
	if answer == "" {
		return def, nil
	}
	return answer, nil
}

// ---- configure ----

func cmdConfigure(rt *Runtime, args []string) (int, error) {
	flags := newFlags(rt, "configure", "configure [options]",
		"Saves the gateway address, an API key, and the route agents should use.\n"+
			"Asks for whatever is not given as an option. The key is checked against\n"+
			"the gateway before anything is saved.")
	urlFlag := flags.String("url", "", "gateway address, for example https://gateway.example.com")
	keyStdin := flags.Bool("key-stdin", false, "read the API key from standard input")
	noStoreKey := flags.Bool("no-store-key", false, "do not save the API key; agents then need "+KeyEnv+" in the environment")
	modelFlag := flags.String("model", "", "route to use, as listed by the gateway")
	dryRun := flags.Bool("dry-run", false, "show what would be saved without saving it")
	if err := parseFlags(flags, args); err != nil {
		return 0, err
	}
	if flags.NArg() > 0 {
		fmt.Fprintf(rt.Stderr, "phlox-gw client configure: unexpected argument %q\n", flags.Arg(0))
		return 0, errUsage
	}

	existing, err := loadProfile(rt.Dir)
	if err != nil && !errors.Is(err, ErrNoProfile) {
		// A damaged profile is replaced; say so rather than fail.
		fmt.Fprintf(rt.Stderr, "Ignoring the existing profile: %v\n", err)
		existing = Profile{}
	}
	interactive := rt.Interactive()

	// Gateway address.
	rawURL := *urlFlag
	if rawURL == "" {
		if !interactive {
			if existing.GatewayURL == "" {
				return 0, errors.New("--url is required when not running on a terminal")
			}
			rawURL = existing.GatewayURL
		} else if rawURL, err = rt.ask("Gateway address", existing.GatewayURL); err != nil {
			return 0, err
		}
	}
	gatewayURL, err := normalizeGatewayURL(rawURL)
	if err != nil {
		return 0, err
	}
	if strings.HasPrefix(gatewayURL, "http://") && !isLocalURL(gatewayURL) {
		fmt.Fprintln(rt.Stderr, "Warning: this address uses plain HTTP, so the API key can be read on the network. Use an HTTPS address for anything beyond local testing.")
	}
	health, err := rt.gateway(gatewayURL, "").health(context.Background())
	if err != nil {
		return 0, err
	}
	fmt.Fprintf(rt.Stdout, "Found Phlox-GW %s at %s\n", health.Version, gatewayURL)

	// API key.
	var key string
	switch {
	case *keyStdin:
		if key, err = rt.readLine(); err != nil {
			return 0, fmt.Errorf("read the API key from standard input: %w", err)
		}
	case strings.TrimSpace(rt.Getenv(KeyEnv)) != "" && (!interactive || existing.APIKey == ""):
		key = strings.TrimSpace(rt.Getenv(KeyEnv))
		fmt.Fprintf(rt.Stdout, "Using the API key in %s\n", KeyEnv)
	case interactive:
		prompt := "API key (input is hidden)"
		if existing.APIKey != "" {
			prompt = fmt.Sprintf("API key (input is hidden; press Enter to keep %s)", redactKey(existing.APIKey))
		}
		fmt.Fprintf(rt.Stdout, "%s: ", prompt)
		if key, err = rt.ReadSecret(); err != nil {
			return 0, fmt.Errorf("read the API key: %w", err)
		}
		if strings.TrimSpace(key) == "" {
			key = existing.APIKey
		}
	default:
		key = existing.APIKey
	}
	key = strings.TrimSpace(key)
	if key == "" {
		return 0, fmt.Errorf("an API key is required: create one in the gateway dashboard under API Keys, then pass it with --key-stdin or in %s", KeyEnv)
	}

	models, err := rt.gateway(gatewayURL, key).models(context.Background())
	if err != nil {
		return 0, err
	}
	usable := usableModels(models)
	if len(usable) == 0 {
		return 0, errors.New("the gateway accepted the key, but it has no route this key can call; ask an administrator to enable a model or widen the key's model allowlist")
	}

	// Route.
	model := *modelFlag
	if model == "" {
		model = existing.Model
		if !containsModel(usable, model) {
			model = ""
		}
		if interactive {
			if model, err = rt.chooseModel(usable, model); err != nil {
				return 0, err
			}
		} else if model == "" {
			if len(usable) > 1 {
				return 0, fmt.Errorf("--model is required when not running on a terminal; this key can call: %s", modelIDs(usable))
			}
			model = usable[0].ID
		}
	}
	if !containsModel(usable, model) {
		if blocked, ok := findModel(models, model); ok && blocked.Blocked {
			return 0, fmt.Errorf("route %q cannot be used with this key: %s", model, blocked.BlockedReason)
		}
		return 0, fmt.Errorf("the gateway has no route %q for this key; it can call: %s", model, modelIDs(usable))
	}

	profile := Profile{GatewayURL: gatewayURL, Model: model, Models: usable, UpdatedAt: rt.Now().UTC()}
	if !*noStoreKey {
		profile.APIKey = key
	}

	fmt.Fprintln(rt.Stdout)
	fmt.Fprintf(rt.Stdout, "  Gateway  %s\n", profile.GatewayURL)
	fmt.Fprintf(rt.Stdout, "  Route    %s\n", profile.Model)
	if *noStoreKey {
		fmt.Fprintf(rt.Stdout, "  API key  not saved; set %s before starting an agent\n", KeyEnv)
	} else {
		fmt.Fprintf(rt.Stdout, "  API key  %s, saved readable only by you\n", redactKey(key))
	}
	fmt.Fprintf(rt.Stdout, "  Profile  %s\n\n", profilePath(rt.Dir))
	if *dryRun {
		fmt.Fprintln(rt.Stdout, "Dry run: nothing was saved.")
		return 0, nil
	}
	if err := saveProfile(rt.Dir, profile); err != nil {
		return 0, fmt.Errorf("save the profile: %w", err)
	}
	fmt.Fprintln(rt.Stdout, "Saved. Start an agent with:")
	for _, a := range agents {
		marker := ""
		if _, err := rt.LookPath(a.binary); err != nil {
			marker = "   (not installed)"
		}
		fmt.Fprintf(rt.Stdout, "  phlox-gw client run %s%s\n", a.name, marker)
	}
	return 0, nil
}

func usableModels(models []Model) []Model {
	usable := make([]Model, 0, len(models))
	for _, m := range models {
		if !m.Blocked {
			usable = append(usable, m)
		}
	}
	sort.SliceStable(usable, func(i, j int) bool { return usable[i].ID < usable[j].ID })
	return usable
}

func findModel(models []Model, id string) (Model, bool) {
	for _, m := range models {
		if m.ID == id {
			return m, true
		}
	}
	return Model{}, false
}

func containsModel(models []Model, id string) bool {
	_, ok := findModel(models, id)
	return ok && id != ""
}

func modelIDs(models []Model) string {
	ids := make([]string, len(models))
	for i, m := range models {
		ids[i] = m.ID
	}
	return strings.Join(ids, ", ")
}

// chooseModel asks which route to use. current is the default, if any.
func (rt *Runtime) chooseModel(models []Model, current string) (string, error) {
	if len(models) == 1 {
		fmt.Fprintf(rt.Stdout, "Using route %s, the only one this key can call\n", models[0].ID)
		return models[0].ID, nil
	}
	fmt.Fprintln(rt.Stdout, "Routes this key can call:")
	def := "1"
	for i, m := range models {
		label := m.ID
		if m.Name != "" && m.Name != m.ID {
			label += "  (" + m.Name + ")"
		}
		fmt.Fprintf(rt.Stdout, "  %2d. %s\n", i+1, label)
		if m.ID == current {
			def = strconv.Itoa(i + 1)
		}
	}
	for {
		answer, err := rt.ask("Route to use, by number or name", def)
		if err != nil {
			return "", err
		}
		if n, err := strconv.Atoi(answer); err == nil && n >= 1 && n <= len(models) {
			return models[n-1].ID, nil
		}
		if containsModel(models, answer) {
			return answer, nil
		}
		fmt.Fprintf(rt.Stdout, "%q is not one of the routes listed.\n", answer)
	}
}

// ---- run ----

func cmdRun(rt *Runtime, args []string) (int, error) {
	flags := newFlags(rt, "run", "run [options] AGENT [agent arguments...]",
		"Starts a coding agent connected to the gateway. Everything after the\n"+
			"agent's name is passed to the agent unchanged.\n\nAgents: "+agentNames())
	modelFlag := flags.String("model", "", "route to use for this run instead of the saved one")
	dryRun := flags.Bool("dry-run", false, "show how the agent would be started without starting it")
	if err := parseFlags(flags, args); err != nil {
		return 0, err
	}
	rest := flags.Args()
	if len(rest) == 0 {
		fmt.Fprintf(rt.Stderr, "phlox-gw client run: name the agent to start: %s\n", agentNames())
		return 0, errUsage
	}
	a, ok := findAgent(rest[0])
	if !ok {
		fmt.Fprintf(rt.Stderr, "phlox-gw client run: unknown agent %q; choose one of: %s\n", rest[0], agentNames())
		return 0, errUsage
	}
	agentArgs := rest[1:]
	if len(agentArgs) > 0 && agentArgs[0] == "--" {
		agentArgs = agentArgs[1:]
	}

	profile, err := loadProfile(rt.Dir)
	if err != nil {
		return 0, err
	}
	key, _ := rt.resolveKey(profile)
	if key == "" {
		return 0, fmt.Errorf("no API key: the profile does not store one and %s is not set", KeyEnv)
	}
	model := Model{ID: profile.Model}
	if *modelFlag != "" {
		model = Model{ID: *modelFlag}
	}
	if known, ok := profile.model(model.ID); ok {
		model = known
	}
	if model.ID == "" {
		return 0, errors.New(`the profile has no route; run "phlox-gw client configure"`)
	}

	path, lookErr := rt.LookPath(a.binary)
	if lookErr != nil && !*dryRun {
		return 0, fmt.Errorf("%s is not installed: no %q command was found on your PATH", a.title, a.binary)
	}
	version := ""
	if lookErr == nil {
		version = rt.agentVersion(path)
	}
	plan := a.plan(launchInput{gatewayURL: profile.GatewayURL, key: key, model: model, models: profile.Models, dir: rt.Dir, version: version})
	argv := append(append([]string{}, plan.args...), agentArgs...)

	if *dryRun {
		rt.printPlan(a, path, plan, argv, key)
		return 0, nil
	}
	for _, file := range plan.files {
		if err := os.MkdirAll(filepath.Dir(file.path), 0o700); err != nil {
			return 0, err
		}
		if err := writePrivateFile(file.path, file.content); err != nil {
			return 0, fmt.Errorf("write %s: %w", file.path, err)
		}
	}
	code, err := rt.Exec(path, argv, childEnv(rt.Environ(), plan))
	if err != nil {
		return 1, fmt.Errorf("start %s: %w", a.title, err)
	}
	return code, nil
}

// agentVersion asks an agent for its version; "" when it does not answer.
func (rt *Runtime) agentVersion(path string) string {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	out, err := rt.Output(ctx, path, "--version")
	if err != nil {
		return ""
	}
	return parseVersion(out)
}

// printPlan shows what "run" would do, with the API key shortened.
func (rt *Runtime) printPlan(a agent, path string, plan launch, argv []string, key string) {
	w := rt.Stdout
	if path == "" {
		path = a.binary + "   (not installed)"
	}
	fmt.Fprintf(w, "Would start %s, which uses the gateway's %s.\n\n", a.title, a.surface)
	fmt.Fprintf(w, "Command:\n  %s", path)
	for _, arg := range argv {
		fmt.Fprintf(w, " %s", quoteArg(arg))
	}
	fmt.Fprintln(w)
	names := make([]string, 0, len(plan.env))
	for name := range plan.env {
		names = append(names, name)
	}
	sort.Strings(names)
	fmt.Fprintln(w, "\nEnvironment variables set for the agent:")
	for _, name := range names {
		value := plan.env[name]
		if value == key {
			value = redactKey(key)
		}
		fmt.Fprintf(w, "  %s=%s\n", name, value)
	}
	if len(plan.unset) > 0 {
		fmt.Fprintf(w, "\nRemoved from the agent's environment:\n  %s\n", strings.Join(plan.unset, ", "))
	}
	for _, file := range plan.files {
		fmt.Fprintf(w, "\nFile the helper would write, and owns:\n  %s\n", file.path)
		for _, line := range strings.Split(strings.TrimRight(string(file.content), "\n"), "\n") {
			fmt.Fprintf(w, "    %s\n", line)
		}
	}
	for _, note := range plan.notes {
		fmt.Fprintf(w, "\nNote: %s\n", note)
	}
	fmt.Fprintln(w, "\nDry run: nothing was started or written.")
}

// quoteArg shows an argument the way a shell would need it typed.
func quoteArg(arg string) string {
	if arg != "" && !strings.ContainsAny(arg, " \t\n\"'\\$`<>|&;()*?[]{}~#!") {
		return arg
	}
	return "'" + strings.ReplaceAll(arg, "'", `'\''`) + "'"
}

// ---- status ----

func cmdStatus(rt *Runtime, args []string) (int, error) {
	flags := newFlags(rt, "status", "status",
		"Shows the saved profile and which agents are installed. It does not\n"+
			"contact the gateway; use \"phlox-gw client doctor\" for that.")
	if err := parseFlags(flags, args); err != nil {
		return 0, err
	}
	profile, err := loadProfile(rt.Dir)
	if errors.Is(err, ErrNoProfile) {
		fmt.Fprintf(rt.Stdout, "Not configured. Run \"phlox-gw client configure\" to connect to a gateway.\nProfile location: %s\n", profilePath(rt.Dir))
		return 1, nil
	}
	if err != nil {
		return 0, err
	}
	key, source := rt.resolveKey(profile)
	fmt.Fprintf(rt.Stdout, "Gateway   %s\n", profile.GatewayURL)
	fmt.Fprintf(rt.Stdout, "Route     %s\n", profile.Model)
	if key == "" {
		fmt.Fprintf(rt.Stdout, "API key   missing: not saved, and %s is not set\n", KeyEnv)
	} else {
		fmt.Fprintf(rt.Stdout, "API key   %s, from %s\n", redactKey(key), source)
	}
	fmt.Fprintf(rt.Stdout, "Profile   %s\n", profilePath(rt.Dir))
	if !profile.UpdatedAt.IsZero() {
		fmt.Fprintf(rt.Stdout, "Saved     %s\n", profile.UpdatedAt.Local().Format("2006-01-02 15:04"))
	}
	fmt.Fprintln(rt.Stdout, "\nAgents:")
	for _, a := range agents {
		path, err := rt.LookPath(a.binary)
		if err != nil {
			fmt.Fprintf(rt.Stdout, "  %-9s not installed\n", a.name)
			continue
		}
		version := rt.agentVersion(path)
		if version == "" {
			version = "version unknown"
		}
		fmt.Fprintf(rt.Stdout, "  %-9s %s %s — start with: phlox-gw client run %s\n", a.name, a.title, version, a.name)
	}
	return 0, nil
}

// ---- revert ----

func cmdRevert(rt *Runtime, args []string) (int, error) {
	flags := newFlags(rt, "revert", "revert [options]",
		"Removes the helper's profile and the files it has written. Agents'\n"+
			"own configuration was never changed, so nothing else needs undoing.")
	dryRun := flags.Bool("dry-run", false, "list what would be removed without removing it")
	if err := parseFlags(flags, args); err != nil {
		return 0, err
	}
	// Only files the helper itself creates are removed, by name, so a
	// directory the user pointed the helper at is never emptied of other files.
	owned := []string{profileFile, backupFile, "opencode.json"}
	removed := 0
	for _, name := range owned {
		path := filepath.Join(rt.Dir, name)
		if _, err := os.Lstat(path); err != nil {
			continue
		}
		removed++
		if *dryRun {
			fmt.Fprintf(rt.Stdout, "Would remove %s\n", path)
			continue
		}
		if err := os.Remove(path); err != nil {
			return 0, err
		}
		fmt.Fprintf(rt.Stdout, "Removed %s\n", path)
	}
	if removed == 0 {
		fmt.Fprintln(rt.Stdout, "Nothing to remove.")
		return 0, nil
	}
	if !*dryRun {
		// Remove the directory too if the helper's files were all it held.
		_ = os.Remove(rt.Dir)
		fmt.Fprintln(rt.Stdout, "The API key is still valid on the gateway. Revoke it in the dashboard under API Keys if it is no longer needed.")
	}
	return 0, nil
}
