# Phlox-GW

[![CI](https://github.com/robert-mcdermott/phlox-gw/actions/workflows/ci.yml/badge.svg?branch=main)](https://github.com/robert-mcdermott/phlox-gw/actions/workflows/ci.yml)

Phlox-GW is a self-hosted enterprise LLM gateway. It gives administrators one place to
publish model routes, control who can use them, attach prices, enforce budgets and rate
limits, and report usage for chargeback.

Phlox-GW is a gateway and governance layer that sits between users, applications, local model runtimes, cloud LLM APIs, and AWS Bedrock.

![phlox-gw operations ui](https://robert-mcdermott.github.io/phlox-gw/images/operations.png)

## Download

### macOS, Linux, and WSL

Install the latest stable release into `$HOME/.local/bin`:

```bash
curl --proto '=https' --tlsv1.2 -fsSL \
  https://raw.githubusercontent.com/robert-mcdermott/phlox-gw/main/install.sh |
  sh
```

The installer detects the supported operating system and architecture, downloads the raw
release binary and `checksums.txt`, verifies SHA-256, and installs the executable as
`phlox-gw`. It does not use `sudo`, modify `PATH`, create application data, or start the
gateway.

To inspect the installer before running it:

```bash
curl --proto '=https' --tlsv1.2 -fsSLo install-phlox-gw.sh \
  https://raw.githubusercontent.com/robert-mcdermott/phlox-gw/main/install.sh

less install-phlox-gw.sh
sh install-phlox-gw.sh
```

### Windows

Install the latest stable release from PowerShell:

```powershell
irm https://raw.githubusercontent.com/robert-mcdermott/phlox-gw/main/install.ps1 | iex
```

The installer picks the binary for this computer's CPU (x86-64 or ARM64), downloads it
with `checksums.txt`, verifies SHA-256 and the binary's version, and installs it as
`%LocalAppData%\Programs\Phlox-GW\phlox-gw.exe`. It adds that directory to your user
`PATH`, so open a new terminal to use `phlox-gw`. It needs no administrator rights,
creates no application data, and does not start the gateway.

To inspect the installer before running it:

```powershell
Invoke-WebRequest -UseBasicParsing https://raw.githubusercontent.com/robert-mcdermott/phlox-gw/main/install.ps1 -OutFile install-phlox-gw.ps1
Get-Content install-phlox-gw.ps1
powershell -ExecutionPolicy Bypass -File .\install-phlox-gw.ps1
```

See the [Installation Guide](docs/INSTALLING.md) for version pinning, custom installation
directories, system-wide installation, checksum scope, first-run guidance, and upgrades.

### Containers and Kubernetes

From v0.3.0, each release is also published as a container image for `linux/amd64` and
`linux/arm64`:

```bash
docker run -d --name phlox-gw \
  -p 127.0.0.1:8080:8080 \
  -v phlox-gw-data:/data \
  -e PHLOX_GW_SESSION_SECRET="$(openssl rand -base64 48)" \
  ghcr.io/robert-mcdermott/phlox-gw:latest

docker logs phlox-gw   # one-time administrator password
```

A Helm chart for Kubernetes is in [`deploy/helm/phlox-gw`](deploy/helm/phlox-gw), with a
single-node SQLite mode and a multi-replica Postgres mode. See
[Running Phlox-GW In Containers](docs/CONTAINERS.md) for hardening options, the data
volume, Docker Compose, and the chart's settings.

### Manual downloads

Direct downloads remain available for environments that prohibit remote installer
scripts and for users who prefer a manual installation. These links follow the latest
non-prerelease GitHub Release, so they do not need to change for every new version.

| Operating system | Architecture | Download |
| --- | --- | --- |
| macOS | Apple silicon (ARM64) | [`phlox-gw-darwin-arm64`](https://github.com/robert-mcdermott/phlox-gw/releases/latest/download/phlox-gw-darwin-arm64) |
| Linux | x86-64 | [`phlox-gw-linux-amd64`](https://github.com/robert-mcdermott/phlox-gw/releases/latest/download/phlox-gw-linux-amd64) |
| Linux | ARM64 | [`phlox-gw-linux-arm64`](https://github.com/robert-mcdermott/phlox-gw/releases/latest/download/phlox-gw-linux-arm64) |
| Windows | x86-64 | [`phlox-gw-windows-amd64.exe`](https://github.com/robert-mcdermott/phlox-gw/releases/latest/download/phlox-gw-windows-amd64.exe) |
| Windows | ARM64 | [`phlox-gw-windows-arm64.exe`](https://github.com/robert-mcdermott/phlox-gw/releases/latest/download/phlox-gw-windows-arm64.exe) |

The [checksum manifest](https://github.com/robert-mcdermott/phlox-gw/releases/latest/download/checksums.txt)
contains SHA-256 hashes for every binary. Use the
[releases page](https://github.com/robert-mcdermott/phlox-gw/releases) for release notes
and version-pinned downloads, and the [changelog](CHANGELOG.md) for upgrade notes.

#### macOS

```bash
ASSET="phlox-gw-darwin-arm64"
curl -fLO "https://github.com/robert-mcdermott/phlox-gw/releases/latest/download/$ASSET"
curl -fLO "https://github.com/robert-mcdermott/phlox-gw/releases/latest/download/checksums.txt"
grep "  $ASSET$" checksums.txt | shasum -a 256 -c -
chmod +x "$ASSET"
./"$ASSET" --version
./"$ASSET"
```

#### Linux

Use `phlox-gw-linux-arm64` instead on an ARM64 system.

```bash
ASSET="phlox-gw-linux-amd64"
curl -fLO "https://github.com/robert-mcdermott/phlox-gw/releases/latest/download/$ASSET"
curl -fLO "https://github.com/robert-mcdermott/phlox-gw/releases/latest/download/checksums.txt"
grep "  $ASSET$" checksums.txt | sha256sum --check -
chmod +x "$ASSET"
./"$ASSET" --version
./"$ASSET"
```

#### Windows PowerShell

Use `phlox-gw-windows-arm64.exe` instead on a Windows ARM64 system.

```powershell
$Asset = "phlox-gw-windows-amd64.exe"
$BaseURL = "https://github.com/robert-mcdermott/phlox-gw/releases/latest/download"

Invoke-WebRequest "$BaseURL/$Asset" -OutFile $Asset
Invoke-WebRequest "$BaseURL/checksums.txt" -OutFile checksums.txt

$Expected = ((Select-String -Path checksums.txt -Pattern "  $Asset$").Line -split '\s+')[0]
$Actual = (Get-FileHash -Algorithm SHA256 $Asset).Hash.ToLowerInvariant()
if ($Actual -ne $Expected) { throw "Checksum verification failed" }

& ".\$Asset" --version
& ".\$Asset"
```

Release binaries are not code-signed for Windows or notarized for macOS. macOS Gatekeeper
or Windows SmartScreen may therefore require confirmation under your organization's
security policy. Build from source if that is not permitted in your environment. Releases
after v0.3.0 can be traced to the workflow run that built them: binaries carry a build
provenance attestation, and the container image and Helm chart are signed. See
[Checksum And Provenance Scope](docs/INSTALLING.md#checksum-and-provenance-scope) and
[Verifying The Image And Chart](docs/CONTAINERS.md#verifying-the-image-and-chart).

## What It Does

Phlox-GW provides:

- Local browser authentication with admin and user roles.
- Optional Entra ID or other OIDC single sign-on.
- User-owned API keys for programmatic access.
- OpenAI-compatible gateway endpoints for OpenAI, Ollama, OpenRouter, LiteLLM, vLLM,
  LM Studio, and other compatible endpoints, including request/response translation to
  Anthropic-protocol and Bedrock routes.
- Anthropic-compatible gateway endpoint support, including request/response translation
  to OpenAI-compatible and Bedrock routes, and token counting for coding agents.
- OpenAI Responses API support, translated to every provider type, for the SDKs and
  coding agents that use it instead of chat completions. Providers with a Responses API
  of their own can receive requests untranslated, which keeps hosted tools, reasoning
  items, and provider-held conversation state.
- OpenAI-compatible embeddings with the same budgets, rate limits, guardrails, routing,
  and cost accounting as chat, including embedding models on AWS Bedrock and Google
  Vertex AI.
- A built-in helper, `phlox-gw client`, that connects Claude Code, Codex CLI, and OpenCode
  on a developer's machine to the gateway without editing their configuration, and
  diagnoses a setup that is not working.
- AWS Bedrock access through OpenAI-compatible and Anthropic-compatible endpoints using
  Bedrock Converse and ConverseStream.
- Azure support for both Azure OpenAI deployments and Claude models in Azure AI Foundry.
- Google Gemini support through the Gemini API with AI Studio API keys.
- Google Vertex AI support for Gemini and Claude models, using a service-account key or
  the gateway's own Google Cloud identity.
- Provider and model catalog management from the admin UI.
- Admin playground for sending test chat messages through any model route to validate
  providers and models without minting an API key.
- Public model routes that can be stable aliases instead of provider-specific names.
- Per-model input and output prices in USD per 1 million tokens.
- Per-user and per-department monthly chargeback from an append-only usage ledger.
- User, department, provider, model, and API-key level RPM and TPM limits.
- User, department, and API-key monthly budgets with hard-limit enforcement.
- Provider health tracking with circuit-open blocking after repeated failures.
- Model fallback routes, retries, request timeouts, health-aware routing, and weighted
  traffic splitting.
- Admin operations charts for cost, tokens, requests, errors, latency, providers, and
  models.
- Budget burn-down views and CSV exports.
- Monthly chargeback reports by department and user with CSV download and a JSON API for
  financial-system integration.
- Request metadata search and CSV export without storing prompt text, response text, image
  bytes, tool contents, API keys, or provider secrets by default.
- Built-in guardrail policy controls for PII/API-key detection, request redaction or
  blocking, and response redaction or non-stream blocking.
- Signed, sanitized admin configuration export and import for review, backup, restore,
  and promotion between environments, without exporting secrets or user credentials.
  Imports are previewed before they are applied and accepted only from trusted signers.
- A browser dashboard embedded into the same Go binary as the gateway API.
- A Connect view in the dashboard with ready-to-copy settings for coding agents and SDKs,
  including Claude Code, Codex CLI, OpenCode, Aider, Cline, and Continue, filled in with
  the gateway address and the routes the signed-in user may call.
- A SQLite database that can live next to the application binary or in a configured data
  directory.

## Architecture

```text
Applications, SDKs, and users
  |
  |  OpenAI-compatible /v1/*
  |  Anthropic-compatible /anthropic/v1/*
  v
Phlox-GW single Go binary
  |
  |-- Browser auth and API key auth
  |-- Provider and model route catalog
  |-- Budget, API-key policy, rate-limit, and guardrail gates
  |-- Provider adapters for OpenAI-compatible, Anthropic-compatible, Azure, and Bedrock
  |-- Usage ledger, request metadata log, audit log, and admin APIs
  |-- Embedded dashboard assets from frontend/dist
  v
SQLite or Postgres database
```

SQLite single-instance mode remains the default. Postgres can be used for a single node
or explicit `cluster-postgres` mode, where multiple gateway processes share one Postgres
database behind a load balancer.

## Requirements

- The prebuilt binaries have no Go or Node.js runtime dependency.
- Building from source requires Go matching [go.mod](go.mod), currently Go 1.27.4.
- Node.js and npm are required only to rebuild the frontend from `frontend/src`.
- Network access from the gateway host to the configured upstream providers.
- AWS credentials on the gateway host if you use Bedrock.

The checked-in `frontend/dist` assets are already embedded by `go build`, so a normal
backend build does not require Node.

Check the running binary's release identity without starting the server:

```bash
./phlox-gw --version
```

## Quick Start From Source

From the repository root:

```bash
go test ./...
scripts/build-release.sh --skip-frontend
scripts/run-local.sh
```

On the first start of a new database, Phlox-GW prints a one-time administrator credential
banner to the terminal:

```text
Username: admin
Temporary password: <randomly generated value>
```

Open [http://127.0.0.1:8080](http://127.0.0.1:8080), sign in with that credential, and
choose a permanent password. The dashboard blocks all other actions until the password is
changed. The temporary password is not printed again on restart, so retain the protected
first-start terminal or service log until setup is complete.

By default Phlox-GW uses SQLite, stores `phlox-gw.db` in the current working directory,
and listens on `127.0.0.1:8080`.

## Production-Oriented Run

Set a persistent data directory and a long random session secret:

```bash
export PHLOX_GW_ADDR="127.0.0.1:8080"
export PHLOX_GW_DATA_DIR="/var/lib/phlox-gw"
export PHLOX_GW_SESSION_SECRET="$(openssl rand -base64 48)"

./phlox-gw
```

SQLite remains the default database. To use single-node Postgres instead, set a database
URL:

```bash
export PHLOX_GW_DATABASE_URL="postgres://phlox_gw:<password>@db.example.com:5432/phlox_gw?sslmode=require"

./phlox-gw
```

To run multiple nodes, use explicit cluster mode with the same session secret and the same
secrets key on every node:

```bash
export PHLOX_GW_DEPLOYMENT_MODE=cluster-postgres
export PHLOX_GW_DATABASE_URL="postgres://phlox_gw:<password>@db.example.com:5432/phlox_gw?sslmode=require"
export PHLOX_GW_SESSION_SECRET="<same-long-random-secret-on-every-node>"
export PHLOX_GW_SECRETS_KEY_FILE="/var/lib/phlox-gw/shared/phlox-gw-secrets.key"
export PHLOX_GW_INSTANCE_ID="node-1"

./phlox-gw
```

The [Operator Guide](docs/OPERATIONS.md#local-postgres-with-podman) includes a local
Podman Postgres setup, cluster runbook, and single-host demo cluster script.

For production, put Phlox-GW behind a TLS-terminating reverse proxy or load balancer. The
application currently serves HTTP directly and expects TLS to be handled at the edge.

See the [Operator Guide](docs/OPERATIONS.md) for systemd, macOS, Windows, OIDC, backup,
and reverse-proxy guidance, and the [Provider Setup Guide](docs/PROVIDERS.md) for
per-provider configuration.

## Build Options

Build the frontend and all release binaries:

```bash
scripts/build-release.sh
```

This writes:

- `dist/phlox-gw-darwin-arm64`
- `dist/phlox-gw-linux-amd64`
- `dist/phlox-gw-linux-arm64`
- `dist/phlox-gw-windows-amd64.exe`
- `dist/phlox-gw-windows-arm64.exe`
- `dist/checksums.txt`

On Windows PowerShell:

```powershell
scripts\build-release.ps1
```

### Versioning Releases

The repository-root [`VERSION`](VERSION) file is the single source of truth for the
Phlox-GW product version. The current release line is `v0.4.0`. Development builds embed
that file directly. The release scripts read the same file and stamp the version, current
Git commit, and UTC build time into every platform binary.

The complete [Release Guide](docs/RELEASING.md) documents both manual GitHub publication
and the recommended tag-triggered Actions workflow that creates a draft release for human
review.

To prepare the next release:

1. Change `VERSION` to the next semantic version, including the leading `v`, such as
   `v0.4.0` or `v0.4.0-rc.1`.
2. Commit the version change with the release changes.
3. Run `scripts/build-release.sh` or `scripts\build-release.ps1`.
4. Run the native artifact with `--version` and confirm the version and commit.
5. After validation, create a Git tag with the exact value from `VERSION`.

The build scripts reject invalid version strings. Automated/reproducible builds may set
`PHLOX_GW_BUILD_COMMIT` and `PHLOX_GW_BUILD_DATE`; otherwise those values come from Git and
the current UTC time. Builds made with tracked, uncommitted changes add `-dirty` to the
reported commit.

Build just the Go binaries when `frontend/dist` is already current:

```bash
scripts/build-release.sh --skip-frontend
```

The frontend source lives in `frontend/src/static`. `npm run build` copies those files into
`frontend/dist`, and the Go binary embeds `frontend/dist`.

For local runs, copy the environment template and start the gateway:

```bash
cp scripts/env.example .env
scripts/run-local.sh
```

On Windows:

```powershell
Copy-Item scripts\env.example .env
scripts\run-local.ps1
```

## First-Time Setup

1. Start the gateway and sign in as `admin`.
2. Go to `Admin -> Users` and create real users with departments.
3. Go to `Admin -> Providers` and enable or create provider profiles.
4. Go to `Admin -> Models` and create routes for upstream models.
5. Set input and output prices in USD per 1 million tokens.
6. Go to `Admin -> Playground` and send a test chat message to validate each route.
7. Go to `Admin -> Budgets` and configure user or department monthly limits.
8. Go to `Admin -> Rate Limits` for user, department, provider, or model RPM/TPM limits.
9. Go to `Admin -> Guardrails` if you want PII redaction or blocking.
10. Go to `API Keys` as a user, or `Admin -> API Keys` as an admin, and mint a key.
11. Test the key with `/v1/models` or `/v1/chat/completions`.

## Providers

Provider rows describe where Phlox-GW sends requests after model routing.

| Provider type | Typical base URL | Notes |
| --- | --- | --- |
| `openai` | `https://api.openai.com/v1` | Also works for OpenRouter, LiteLLM, vLLM, Ollama, LM Studio, and other OpenAI-compatible APIs. |
| `openai` for Ollama | `http://localhost:11434/v1` | Local Ollama exposes an OpenAI-compatible API at `/v1`. |
| `anthropic` | `https://api.anthropic.com` | Phlox-GW appends `/v1/messages`. |
| `azure-openai` | `https://myresource.openai.azure.com` | Azure OpenAI deployments via the per-deployment data-plane API with `api-key` auth. |
| `azure-anthropic` | `https://myresource.services.ai.azure.com/anthropic` | Claude deployments in Azure AI Foundry, called through the Anthropic Messages API. Client `anthropic-beta` header values are filtered to Foundry-supported features (overridable per provider) so strict header validation doesn't 400 clients like Claude Code. |
| `google` | blank | Google Gemini with AI Studio API keys; blank defaults to Google's OpenAI-compatible endpoint. |
| `vertex` | blank | Gemini and other publisher models on Google Vertex AI in the configured project and location, with Google Cloud credentials. |
| `vertex-anthropic` | blank | Claude models on Google Vertex AI in the configured project and location, with Google Cloud credentials. |
| `bedrock` | blank | Calls Bedrock in the configured AWS region using one of three authentication methods. |

Provider API keys can be stored directly or referenced through an environment variable.
For example, set `api_key_env` to `OPENAI_API_KEY` and run the gateway with that
environment variable set. Stored secrets are write-only in the admin UI, are never
returned to the browser, and are encrypted in the database with a key kept outside it. See
[Provider Credential Encryption](docs/OPERATIONS.md#provider-credential-encryption) for key
handling, backup, and rotation.

The [Provider Setup Guide](docs/PROVIDERS.md) has a field-by-field table for every
provider type — OpenAI-compatible services (including Ollama, vLLM, LM Studio,
OpenRouter, and LiteLLM), Anthropic, Azure OpenAI, Claude in Azure AI Foundry, Google
Gemini, Google Vertex AI, and AWS Bedrock's three authentication methods.

## Models And Routes

A model row maps a public route to an upstream provider model.

Important fields:

- `Provider`: the provider profile that owns the upstream endpoint or Bedrock region.
- `Upstream model id`: the model name Phlox-GW sends upstream.
- `Route id`: the public model name clients send to Phlox-GW. If blank, it defaults to
  `provider_id/model_id`.
- `Input cost` and `Output cost`: USD per 1 million tokens.
- `Cache read cost` and `Cache write cost`: optional USD per 1 million tokens for input
  served from or written to a provider prompt cache. Blank uses the provider default.
- `Streaming`: whether the route should be advertised for streaming.
- `Fallback routes`: ordered backup routes to try on provider failure.
- `Weighted routes`: traffic split entries such as `openai/gpt-5.5 80`.

Example route:

```text
Provider: local-ollama
Upstream model id: gemma4:31b-cloud
Route id: local-ollama/gemma4:31b-cloud
```

Clients then call:

```json
{
  "model": "local-ollama/gemma4:31b-cloud",
  "messages": [
    { "role": "user", "content": "Write a one sentence status update." }
  ]
}
```

For detailed route behavior, see [Model Routing](docs/ROUTING.md).

## Using The Gateway

List available models:

```bash
curl -sS http://127.0.0.1:8080/v1/models \
  -H "Authorization: Bearer pgw-sk-your-key"
```

Call an OpenAI-compatible chat route. The route may point to an OpenAI-compatible,
Anthropic-protocol (including Claude in Azure AI Foundry), or Bedrock provider for both
streaming and non-streaming requests; the gateway translates the request and response:

```bash
curl -sS http://127.0.0.1:8080/v1/chat/completions \
  -H "Authorization: Bearer pgw-sk-your-key" \
  -H "Content-Type: application/json" \
  -d '{
    "model": "local-ollama/gemma4:31b-cloud",
    "messages": [
      { "role": "user", "content": "Explain Phlox-GW in one sentence." }
    ]
  }'
```

Stream a response:

```bash
curl -N http://127.0.0.1:8080/v1/chat/completions \
  -H "Authorization: Bearer pgw-sk-your-key" \
  -H "Content-Type: application/json" \
  -d '{
    "model": "local-ollama/gemma4:31b-cloud",
    "stream": true,
    "messages": [
      { "role": "user", "content": "Give me three deployment checks." }
    ]
  }'
```

Call the Anthropic-compatible endpoint. The route may point to an Anthropic-compatible
provider or an OpenAI-compatible provider for both streaming and non-streaming requests.
Bedrock routes are also supported for both streaming and non-streaming requests through
Bedrock Converse and ConverseStream translation:

```bash
curl -sS http://127.0.0.1:8080/anthropic/v1/messages \
  -H "x-api-key: pgw-sk-your-key" \
  -H "anthropic-version: 2023-06-01" \
  -H "Content-Type: application/json" \
  -d '{
    "model": "anthropic/claude-sonnet-5-5",
    "max_tokens": 256,
    "messages": [
      { "role": "user", "content": "Summarize this gateway." }
    ]
  }'
```

More examples are in [API Usage](docs/API_USAGE.md).

## Configuration

Core environment variables:

| Variable | Default | Purpose |
| --- | --- | --- |
| `PHLOX_GW_ADDR` | `127.0.0.1:8080` | HTTP listen address. |
| `PHLOX_GW_DATA_DIR` | current working directory | Directory containing local runtime files and the default SQLite database. |
| `PHLOX_GW_SESSION_SECRET` | random development secret | HMAC secret for browser sessions. Set this explicitly for shared use. |
| `PHLOX_GW_DEPLOYMENT_MODE` | `single-sqlite`, or `single-postgres` when `PHLOX_GW_DATABASE_URL` is set | Deployment mode. Supports `single-sqlite`, `single-postgres`, and `cluster-postgres`. |
| `PHLOX_GW_INSTANCE_ID` | derived from hostname and process id | Node identity shown in logs and Admin -> Cluster. Set a stable value in cluster mode. |
| `PHLOX_GW_CONFIG_SIGNING_KEY_FILE` | `<PHLOX_GW_DATA_DIR>/phlox-gw-signing-key.json` | Optional shared Ed25519 signing key file for signed admin config exports. In cluster mode, mount the same file on every node. |
| `PHLOX_GW_CONFIG_TRUSTED_KEYS` | empty | Comma-separated public keys of other gateways whose signed configuration exports this gateway accepts for import. |
| `PHLOX_GW_SECRETS_KEY_FILE` | `<PHLOX_GW_DATA_DIR>/phlox-gw-secrets.key` | Key file that encrypts provider credentials stored in the database. Generated on first start for a single node; cluster nodes must share one. `PHLOX_GW_SECRETS_KEY` supplies the key directly instead. |
| `PHLOX_GW_TRUSTED_PROXIES` | empty | Reverse proxy addresses or CIDR ranges whose `X-Forwarded-For` and `X-Real-IP` headers are honored for audit and request log client IPs. Forwarding headers from any other peer are ignored. |

Database settings:

| Variable | Default | Purpose |
| --- | --- | --- |
| `PHLOX_GW_DATABASE_DRIVER` | `sqlite`, or `postgres` when `PHLOX_GW_DATABASE_URL` is set | Database backend. Supports `sqlite` and `postgres`. |
| `PHLOX_GW_DATABASE_URL` | empty | Postgres connection URL. Setting this enables Postgres when no explicit driver is set. |
| `PHLOX_GW_DB_PATH` | `<PHLOX_GW_DATA_DIR>/phlox-gw.db` | SQLite database path. |
| `PHLOX_GW_POSTGRES_DSN` | empty | Legacy alias for `PHLOX_GW_DATABASE_URL`. |
| `PHLOX_GW_DB_MAX_OPEN_CONNS` | `25` | Postgres maximum open connections. SQLite always uses one connection. |
| `PHLOX_GW_DB_MAX_IDLE_CONNS` | `25` | Postgres maximum idle connections. |
| `PHLOX_GW_DB_CONN_MAX_LIFETIME` | `30m` | Postgres connection lifetime. |
| `PHLOX_GW_DB_MIGRATION_LOCK_TIMEOUT` | `30s` | Timeout while waiting for the Postgres advisory migration lock at startup. |
| `PHLOX_GW_CLUSTER_HEARTBEAT_INTERVAL` | `10s` | Cluster node heartbeat interval. |
| `PHLOX_GW_CLUSTER_NODE_STALE_AFTER` | `45s` | Time after which a cluster node is shown as stale. |

OIDC and Entra ID settings:

| Variable | Purpose |
| --- | --- |
| `PHLOX_GW_OIDC_ENABLED` | Enables browser SSO when `true`. |
| `PHLOX_GW_OIDC_DISPLAY_NAME` | Button label in the login UI. Defaults to `Entra ID`. |
| `PHLOX_GW_OIDC_ISSUER_URL` | OIDC issuer, for example `https://login.microsoftonline.com/<tenant-id>/v2.0`. |
| `PHLOX_GW_OIDC_CLIENT_ID` | Application client ID. |
| `PHLOX_GW_OIDC_CLIENT_SECRET` | Application client secret. |
| `PHLOX_GW_OIDC_REDIRECT_URL` | Optional fixed callback URL. |
| `PHLOX_GW_OIDC_SCOPES` | Optional space or comma separated scopes. `openid` is always included. |
| `PHLOX_GW_OIDC_USERNAME_CLAIM` | Claim used for the local username. Defaults to `preferred_username`. |
| `PHLOX_GW_OIDC_DEPARTMENT_CLAIM` | Claim used for chargeback department. Defaults to `department`. |
| `PHLOX_GW_OIDC_GROUPS_CLAIM` | Claim containing group memberships. Defaults to `groups`. |
| `PHLOX_GW_OIDC_ADMIN_GROUPS` | Space or comma separated groups that grant Phlox-GW admin role. |
| `PHLOX_GW_OIDC_AUTO_PROVISION` | Creates local users on first SSO login. Defaults to `true`. |

Telemetry settings:

| Variable | Purpose |
| --- | --- |
| `PHLOX_GW_METRICS_ENABLED` | Exposes Prometheus metrics when `true`. Defaults to `false`. |
| `PHLOX_GW_METRICS_PATH` | Metrics scrape path. Defaults to `/metrics`. |
| `PHLOX_GW_OTEL_TRACES_ENABLED` | Enables OpenTelemetry trace export when `true`. Defaults to `false`. |
| `PHLOX_GW_OTEL_EXPORTER_OTLP_TRACES_ENDPOINT` | OTLP/HTTP traces endpoint, for example `http://localhost:4318/v1/traces`. |
| `PHLOX_GW_OTEL_EXPORTER_OTLP_INSECURE` | Allows insecure OTLP transport when `true`. |
| `PHLOX_GW_OTEL_SAMPLE_RATIO` | Trace sampling ratio from `0.0` to `1.0`. Defaults to `1.0`. |

The full configuration reference is in the [Operator Guide](docs/OPERATIONS.md).

## Accounting And Privacy

The usage ledger records request metadata needed for chargeback: user, department, API key
metadata, provider, model route, token counts, cost, status, latency, and timestamp.

Input tokens that a provider read from or wrote to its prompt cache are recorded
separately and priced at their own per-model rates, so cache-heavy clients such as coding
agents are charged what the provider charges. Reasoning tokens are recorded as a portion
of output. See the [Operator Guide](docs/OPERATIONS.md#prompt-cache-and-reasoning-tokens)
for the pricing rules and defaults.

Provider-reported token usage is preferred. Some local OpenAI-compatible providers omit
usage metadata, especially for streaming responses. In that case Phlox-GW estimates text
tokens in memory so cost accounting does not fall to zero. Prompt and response content are
discarded after the estimate and are not written to SQLite by default.

The guardrail policy can detect email addresses, phone numbers, SSNs, credit-card numbers,
common API key/token patterns, and administrator-defined custom regex patterns. Input
policies can redact or block before provider dispatch. Output policies can redact responses
before the client receives them or block non-stream responses after provider return. Hard
output blocking rejects streaming requests because a stream cannot be unsent once bytes
have left the gateway. The Guardrails admin panel includes a local preview tool for testing
draft pattern changes before saving.

## Documentation

- [Installation Guide](docs/INSTALLING.md): installer usage, manual downloads, first run,
  checksum scope, and upgrades.
- [Release Guide](docs/RELEASING.md): manual and tag-triggered publication, release
  ownership, signing, checksums, and post-release verification.
- [Operator Guide](docs/OPERATIONS.md): build, configuration, SSO, deployment, backups,
  and troubleshooting.
- [Containers and Kubernetes](docs/CONTAINERS.md): the container image, Docker Compose,
  and the Helm chart.
- [Provider Setup Guide](docs/PROVIDERS.md): field-by-field setup tables for every
  provider type.
- [Connecting Coding Agents](docs/CLIENT_HELPER.md): the `phlox-gw client` commands that
  start Claude Code, Codex CLI, and OpenCode through a gateway.
- [API Usage](docs/API_USAGE.md): client endpoints, curl examples, streaming, errors, and
  integration notes.
- [Design](docs/DESIGN.md): architecture and implementation decisions.
- [Architecture](docs/ARCHITECTURE.md): contributor code map — the request lifecycle,
  what each file does, and where to make common changes.
- [Model Routing](docs/ROUTING.md): route IDs, fallback routes, weighted routes, and common
  patterns.
- [Plan](docs/PLAN.md): product scope and implementation phases.
- [Roadmap](docs/ROADMAP.md): completed and planned work.
- [Changelog](CHANGELOG.md): what changed in each release, with upgrade notes.
- [Contributing](CONTRIBUTING.md): development setup, tests, CI checks, and conventions.
- [Security Policy](SECURITY.md): how to report a vulnerability privately.

## License

Phlox-GW is licensed under the [Apache License 2.0](LICENSE).

## Repository Map

```text
cmd/phlox-gw/        Binary entry point
embed.go            Go embed declaration for frontend/dist
VERSION             Product version source used by development and release builds
install.sh          Checksum-verifying macOS/Linux release installer
install.ps1         Checksum-verifying Windows release installer
Dockerfile          Container image build
deploy/              Docker Compose example and Helm chart
internal/auth/       Password hashing, API key generation, and signed session tokens
internal/config/     Environment and data path loading
internal/httpapi/    Browser, admin, API key, provider, and gateway handlers
internal/store/      SQLite schema, migrations, and persistence methods
frontend/dist/       Embedded dashboard assets
frontend/src/static/ Source dashboard assets used by the frontend build
docs/                Design, architecture, operator, API, routing, plan, and roadmap docs
scripts/             Build, run, demo, and installer-validation utilities
```

For a deeper code map — the gateway request lifecycle, per-file responsibilities, and
"to change X, edit Y" recipes — see [docs/ARCHITECTURE.md](docs/ARCHITECTURE.md).

## Current Roadmap Focus

The gateway foundation, guardrails, observability, signed configuration export and import,
optional Postgres, and first cluster deployment support are in place. The next major implementation
areas are external secrets management and later semantic response caching.
