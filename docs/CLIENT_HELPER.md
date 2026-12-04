# Connecting Coding Agents With `phlox-gw client`

The `phlox-gw` binary that runs the gateway can also set up coding agents on a
developer's machine to use one. You give it the gateway's address and an API key once.
After that, `phlox-gw client run claude` starts Claude Code through the gateway, and the
same for Codex CLI and OpenCode.

The helper never edits an agent's own configuration. It keeps one small profile of its
own and passes each agent what it needs when it starts it, for that run only. Starting
the agent the usual way, without the helper, behaves exactly as it did before.

Any machine with the binary can use this; it does not have to be the machine the gateway
runs on. Install it with the [installer](INSTALLING.md).

## Quick Start

1. Sign in to the gateway's dashboard and create an API key under **API Keys**.
2. Save the connection:

   ```bash
   phlox-gw client configure
   ```

   It asks for the gateway's address and the key, checks both against the gateway, and
   then lists the routes the key may call so you can pick one. Typing the key shows
   nothing on screen.
3. Start an agent:

   ```bash
   phlox-gw client run claude
   ```

Everything after the agent's name is passed to the agent unchanged:

```bash
phlox-gw client run claude -p "Summarize the README"
phlox-gw client run codex exec "List the TODOs in this repository"
phlox-gw client run opencode
```

## Commands

| Command | What it does |
| --- | --- |
| `phlox-gw client configure` | Saves the gateway address, API key, and route. |
| `phlox-gw client run AGENT [args...]` | Starts `claude`, `codex`, or `opencode` connected to the gateway. |
| `phlox-gw client status` | Shows the saved profile and which agents are installed. Does not contact the gateway. |
| `phlox-gw client doctor` | Checks the profile, gateway, key, route, and agents, and says how to fix what it finds. |
| `phlox-gw client revert` | Removes the files the helper has written. |

Each command prints its options with `--help`.

### `configure`

| Option | Meaning |
| --- | --- |
| `--url URL` | The gateway's address, for example `https://gateway.example.com`. An address pasted with `/v1` or `/anthropic` on the end is accepted. |
| `--key-stdin` | Read the API key from standard input instead of asking. |
| `--model ROUTE` | The route to use, as the gateway lists it. |
| `--no-store-key` | Do not save the key. Agents then need `PHLOX_GW_API_KEY` in the environment. |
| `--dry-run` | Show what would be saved, after checking it against the gateway, without saving. |

On a terminal, anything not given as an option is asked for. Run it again at any time to
change the route or the key; pressing Enter keeps the current value. The previous profile
is kept as `client.json.bak`.

Nothing is saved unless the address answers as a Phlox-GW gateway, the gateway accepts
the key, and the key may call the chosen route.

Without a terminal, such as in a setup script, pass everything:

```bash
printf '%s\n' "$PHLOX_GW_API_KEY" |
  phlox-gw client configure --url https://gateway.example.com --key-stdin --model coding/default
```

If `PHLOX_GW_API_KEY` is set and no key is saved yet, `configure` uses it without asking.

### `run`

| Option | Meaning |
| --- | --- |
| `--model ROUTE` | Use this route for this run instead of the saved one. |
| `--dry-run` | Show the command, environment, and files the run would use, without starting the agent or writing anything. |

Options for `run` go before the agent's name. Anything after the name belongs to the
agent:

```bash
phlox-gw client run --model chat/fast claude     # the helper's --model
phlox-gw client run claude --model chat/fast     # passed to Claude Code
```

`--dry-run` shows exactly what a run does, with the API key shortened:

```bash
phlox-gw client run --dry-run codex
```

The helper's exit status is the agent's.

### `doctor`

`doctor` works through the things that commonly go wrong and prints one line for each,
with a fix where there is one:

- The profile exists, and other accounts on the machine cannot read it.
- The address answers as a gateway, and is not plain HTTP to another machine.
- The gateway accepts the key.
- The saved route still exists for this key and is not blocked, for example by a budget.
- Each agent is installed, with its version.
- Claude Code's settings files do not override the gateway settings.

It exits with status 1 when something needs fixing, so it can gate a setup script.
Warnings alone do not change the exit status.

By default nothing reaches a model provider. Add `--request` to send one small request
through the saved route, which confirms the whole path and uses a few tokens:

```bash
phlox-gw client doctor --request
```

### `revert`

Removes the profile, its backup, and the OpenCode configuration file the helper writes,
then the helper's directory if nothing else is in it. `--dry-run` lists what would go.
Because agents' own configuration was never changed, there is nothing else to undo.

The API key stays valid on the gateway. Revoke it in the dashboard if it is no longer
needed.

## What Each Agent Is Given

| Agent | How the gateway settings reach it | Gateway API it calls |
| --- | --- | --- |
| Claude Code | Environment variables: `ANTHROPIC_BASE_URL`, `ANTHROPIC_AUTH_TOKEN`, `ANTHROPIC_MODEL`, and the three `ANTHROPIC_DEFAULT_*_MODEL` variables, all set to the chosen route. | Anthropic Messages, at `/anthropic` |
| Codex CLI | `-c` configuration overrides on its command line that define the gateway as a model provider. The key is read from `PHLOX_GW_API_KEY`. | OpenAI Responses, at `/v1` |
| OpenCode | A configuration file the helper owns, named by `OPENCODE_CONFIG`, which OpenCode merges with your own. The key is read from `PHLOX_GW_API_KEY`. | OpenAI chat completions, at `/v1` |

Details worth knowing:

- **The API key is never put on a command line**, where other processes could see it. It
  is passed in the agent's environment.
- **Context window.** When the gateway has a context window on record for the route, the
  helper tells Claude Code (`CLAUDE_CODE_MAX_CONTEXT_TOKENS`) and Codex
  (`model_context_window`). Without it, these agents cannot look up the size of a route
  name they do not recognize. An administrator sets it on the model in the dashboard.
- **Competing settings are removed for the run.** `ANTHROPIC_API_KEY` and the
  `CLAUDE_CODE_USE_BEDROCK`, `CLAUDE_CODE_USE_VERTEX`, and `CLAUDE_CODE_USE_FOUNDRY`
  switches are taken out of Claude Code's environment, because they select a different
  credential or service. Your shell's environment is not changed.
- **OpenCode's model picker** lists every route the key could call when `configure` last
  ran. Run `configure` again to refresh the list.
- **Codex warns that it has no model metadata** for a route name. This is expected and
  the request still works.

## Where Things Are Kept

The helper's files live in one directory:

| Platform | Directory |
| --- | --- |
| Linux | `$XDG_CONFIG_HOME/phlox-gw`, or `~/.config/phlox-gw` |
| macOS | `~/Library/Application Support/phlox-gw` |
| Windows | `%AppData%\phlox-gw` |

Set `PHLOX_GW_CLIENT_DIR` to use another directory.

| File | Contents |
| --- | --- |
| `client.json` | The gateway address, the route, the routes the key can call, and the API key unless `--no-store-key` was used. |
| `client.json.bak` | The profile before the last `configure`. |
| `opencode.json` | The OpenCode provider definition, rewritten each time OpenCode is started. It does not contain the key. |

The directory and the files in it are created readable only by your account.

### The API Key

By default the key is stored in `client.json` as plain text, protected by file
permissions, the same way these agents store their own credentials. If that is not
acceptable, use `--no-store-key` and provide the key in `PHLOX_GW_API_KEY` each session,
for example from a password manager's command-line tool:

```bash
phlox-gw client configure --url https://gateway.example.com --model coding/default --no-store-key
export PHLOX_GW_API_KEY="$(your-secret-tool read phlox-gw-key)"
phlox-gw client run claude
```

A saved key takes precedence over `PHLOX_GW_API_KEY`. `doctor` warns when the two differ.

Give the key its own name in the dashboard, set an expiry or a model allowlist if that
suits your policy, and rotate it there. After rotating, run `configure` again.

## Troubleshooting

Start with `phlox-gw client doctor`. Cases it cannot fix for you:

- **Claude Code ignores the gateway.** Values in the `env` section of Claude Code's
  settings files (`~/.claude/settings.json`, and `.claude/settings.json` or
  `.claude/settings.local.json` in the project) take precedence over the environment the
  helper sets. `doctor` names the entries that conflict. Remove them from that file.
  Entries that already point at this gateway are not a conflict.
- **"is not installed".** The agent's command was not found on your `PATH`. Install the
  agent, or fix `PATH`, then run `status` to confirm.
- **A route is blocked.** The gateway reports why, for example a budget or a key's model
  allowlist. Choose another route with `configure`, or ask a gateway administrator.
- **Plain HTTP warning.** The key travels unencrypted to an address on another machine.
  Use the gateway's HTTPS address.

## Limitations

- Tested with Claude Code 2.1, Codex CLI 0.172, and OpenCode 1.19 on macOS. The launch
  path for Windows is covered by automated tests but has not been run with real agents.
- OpenCode 2 uses a different configuration layout from OpenCode 1. The helper writes the
  layout that matches the installed version. The OpenCode 2 layout follows OpenCode's
  documentation and has not been run against OpenCode 2.
- One profile per directory. To use two gateways, keep a second profile by setting
  `PHLOX_GW_CLIENT_DIR`.
- Other tools, such as editor extensions and SDKs, are not started by the helper. The
  dashboard's **Connect** view shows the settings for those.
