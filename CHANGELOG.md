# Changelog

All notable changes to Phlox-GW are recorded in this file. The format follows
[Keep a Changelog](https://keepachangelog.com/en/1.1.0/), and the project uses
[Semantic Versioning](https://semver.org/spec/v2.0.0.html). While the version is below
1.0, a minor release may include changes that need operator action; those are listed under
"Upgrade notes".

## [Unreleased]

## [0.4.0-rc.1] - 2026-12-03

### Upgrade notes

- The schema gains a `providers.responses_api` column when the gateway starts. In a
  cluster, upgrade every node before setting a provider to send Responses requests
  natively; a node on an older version ignores the setting and translates.

### Added

- A Connect view in the dashboard that shows ready-to-copy settings for Claude Code,
  Codex CLI, OpenCode, Aider, Cline, Continue, the OpenAI and Anthropic SDKs, and curl.
  The settings are filled in with the gateway address, the selected route, and, if the
  user enters or creates one, an API key. When the key has a model allowlist, only the
  routes it may call are offered. Commands are available for macOS and Linux shells and
  for Windows PowerShell.
- The Helm chart is published with each release as an OCI artifact at
  `oci://ghcr.io/robert-mcdermott/charts/phlox-gw`, so it installs with
  `helm install ... --version X.Y.Z` and no checkout. The chart's version now equals the
  release version without the leading `v`.
- The chart's new `image.digest` value pins the image by digest instead of by tag.
- Releases are verifiable. The container image and the Helm chart are signed by the
  release workflow without a stored key, and the image and every release binary carry a
  build provenance attestation. See "Verifying The Image And Chart" in
  `docs/CONTAINERS.md` and "Checksum And Provenance Scope" in `docs/INSTALLING.md`.
- `phlox-gw client` subcommands that connect coding agents on a developer's machine to a
  gateway. `configure` saves the gateway address, an API key, and a route after checking
  them against the gateway. `run` starts Claude Code, Codex CLI, or OpenCode through the
  gateway without editing the agent's own configuration. `status`, `doctor`, `revert`,
  and `--dry-run` previews round it out. See `docs/CLIENT_HELPER.md`.
- `/v1/models` entries now include `phlox_display_name` and `phlox_context_window`, the
  route's display name and its context window in tokens (0 when none is on record).
- Native Responses API pass-through. A new per-provider setting, **Responses API**, sends
  `/v1/responses` requests for `openai` and `azure-openai` providers to the provider's own
  Responses endpoint instead of translating them to chat completions. Hosted tools,
  reasoning items, and `previous_response_id` then work. API key policy, budgets, rate
  limits, guardrails, and usage accounting still apply. The default is unchanged: requests
  are translated. See "Responses API" in `docs/PROVIDERS.md`.
- Embeddings for models on AWS Bedrock and Google Vertex AI providers, through the same
  `POST /v1/embeddings` request as other providers. Amazon Titan Text Embeddings and
  Cohere Embed are supported on Bedrock; the text embedding models and the Gemini
  embedding models on Vertex AI. The gateway splits a request into as many provider
  calls as the model needs, supports `dimensions` and both encoding formats, and records
  usage once per request. See "Embeddings" in `docs/API_USAGE.md`.

### Changed

- An embeddings request for a Bedrock or Vertex AI model no longer returns `400` for the
  provider type. A model that is not an embedding model still returns `400`.

### Fixed

- A request to an unknown path or with an unsupported method under `/api`, `/v1`, or
  `/anthropic` now returns a JSON `404` error. It previously returned the dashboard page
  with status `200`, which scripts could take for success.
- Requests to providers now send `User-Agent: Phlox-GW/<version>` with the running version
  instead of a fixed `0.1`.
- Streamed answers on the Anthropic-compatible endpoint no longer begin with the model's
  reasoning. For routes on OpenAI-compatible providers whose models report reasoning
  separately, the reasoning text was sent as part of the answer, so clients such as Claude
  Code displayed the model's working notes before its reply. Reasoning is now used as the
  answer only when the model produces no other text and no tool call, in both streamed
  and non-streamed responses. While a model is only reasoning, the stream carries
  periodic `ping` events so that clients with an idle timeout keep waiting.

## [0.3.0] - 2026-12-02

### Upgrade notes

Read these before upgrading from v0.2.0.

- **Back up the database first.** The schema is updated when the gateway starts. On
  SQLite the providers table is rebuilt to accept the new provider types.
- **Clusters: upgrade every node before using the new features.** A node still running
  v0.2.0 cannot call a Vertex AI provider. Nodes can be upgraded one at a time.
- **Clusters: share the export signing key to import on any node.** A node accepts for
  import only exports signed with its own key or a trusted one. Unless the nodes share
  `PHLOX_GW_CONFIG_SIGNING_KEY_FILE`, each node accepts only the exports it made itself.
- **Exports now include AWS access key IDs.** A configuration export lists the access key
  ID of each Bedrock provider that uses access keys, so the provider can be recreated.
  Secret keys are still never exported.

### Added

- Google Vertex AI providers. The `vertex` type serves Gemini and other publisher models
  through Vertex AI's OpenAI-compatible endpoint, and `vertex-anthropic` serves Claude.
  Both authenticate with a service-account key stored encrypted on the provider, or with
  Application Default Credentials from the gateway's environment, including an attached
  service account on Compute Engine, Cloud Run, or GKE. See the
  [Provider Setup Guide](docs/PROVIDERS.md#google-vertex-ai).
- Signed configuration import. An export can be imported from `Admin -> Configuration` or
  the API to restore a gateway, or to promote configuration to another gateway that
  trusts the signer through the new `PHLOX_GW_CONFIG_TRUSTED_KEYS` setting. Every import
  is previewed first, runs in `merge` or `replace` mode, and is applied as one
  transaction. Exports from unknown signers and exports changed after signing are
  refused. See
  [Signed Configuration Import](docs/OPERATIONS.md#signed-configuration-import).
- `POST /v1/responses`, the OpenAI Responses API, for the SDKs and coding agents that use
  it instead of chat completions. Requests are translated to the chat pipeline, so they
  work with every provider type and inherit budgets, rate limits, guardrails, fallback
  routing, and cost accounting. Streaming and function tools are supported. The endpoint
  is stateless: `previous_response_id` and hosted tools are not supported.
- `POST /v1/embeddings` for models on OpenAI-compatible providers, including Azure OpenAI
  and Google Gemini, with the same budgets, rate limits, guardrails, fallback routing, and
  cost accounting as chat.
- `POST /anthropic/v1/messages/count_tokens`, which coding agents call to size a prompt.
  Routes on Anthropic-compatible providers are counted by the provider; other routes
  return the gateway's estimate, marked by the `X-Phlox-GW-Token-Count` header.
- An official container image, `ghcr.io/robert-mcdermott/phlox-gw`, for `linux/amd64` and
  `linux/arm64`. It is built on a distroless base, runs as a non-root user, and works with
  a read-only root filesystem. See [Running Phlox-GW In Containers](docs/CONTAINERS.md).
- A Helm chart in `deploy/helm/phlox-gw` with single-node SQLite, single-node Postgres, and
  multi-replica Postgres modes, and a Docker Compose example in `deploy/compose`.
- `install.ps1`, a PowerShell installer for native Windows on x86-64 and ARM64. It
  verifies the SHA-256 checksum and the binary's version before installing to
  `%LocalAppData%\Programs\Phlox-GW`, adds that directory to the user `PATH`, and can
  upgrade under a running gateway.
- `PHLOX_GW_SHUTDOWN_TIMEOUT`, which sets how long in-flight requests are given to finish
  when the gateway is asked to stop. The default stays at 10 seconds.

### Changed

- Configuration exports now include the access key ID of Bedrock providers that use
  access keys, and the project, location, and authentication method of Vertex AI
  providers.

## [0.2.0] - 2026-12-02

### Upgrade notes

Read these before upgrading from v0.1.0.

- **Reverse proxies must be declared.** Forwarding headers are now ignored unless the
  connection comes from an address in `PHLOX_GW_TRUSTED_PROXIES`. Until it is set, a
  gateway behind a proxy records the proxy's address in the audit and request logs.
- **Dashboard users sign in again.** Sessions moved from browser storage to a cookie.
  The reverse proxy must pass the original `Host` header and `X-Forwarded-Proto`.
- **Clusters need a shared secrets key.** `cluster-postgres` mode refuses to start without
  `PHLOX_GW_SECRETS_KEY` or a shared `PHLOX_GW_SECRETS_KEY_FILE`. Upgrade all nodes
  together: a node still running v0.1.0 cannot read encrypted provider credentials.
- **Back up the secrets key.** A single-node gateway generates `phlox-gw-secrets.key` in
  its data directory on first start. Keep a copy somewhere other than the database
  backups; stored provider credentials cannot be read without it.
- **Token counts and costs change for cached prompts.** `input_tokens` now includes input
  served from or written to a provider prompt cache on Anthropic and Bedrock routes, and
  those tokens are billed at cache rates. Existing ledger rows are not recalculated. TPM
  limits on those routes are reached sooner for cache-heavy clients.
- **The request log CSV has three new columns** at the end of each row. Existing column
  positions are unchanged.
- **Building from source requires Go 1.27.4.**

### Added

- Encryption at rest for provider credentials stored in the database (API keys, AWS secret
  access keys, AWS session tokens, and Bedrock API keys), using AES-256-GCM with a key held
  outside the database. Existing plaintext credentials are encrypted at startup. Keys can
  be rotated with `PHLOX_GW_SECRETS_KEY_PREVIOUS`.
- Prompt-cache and reasoning token accounting. Cache-read, cache-write, and reasoning
  tokens are recorded in the usage ledger and request log for OpenAI-compatible,
  Anthropic, and Bedrock routes.
- Optional per-model cache read and cache write prices. When unset, Claude models default
  to Anthropic's published rates (cache writes at 1.25× the input price; cache reads at
  0.1×, or 0.05× and 0.025× on the newer models that are priced lower) and other models
  are charged the input price.
- `PHLOX_GW_TRUSTED_PROXIES` to name the reverse proxies whose forwarding headers are
  honored.
- `POST /api/auth/logout`.
- Content Security Policy, `X-Frame-Options`, `X-Content-Type-Options`, `Referrer-Policy`,
  and `Cross-Origin-Opener-Policy` response headers.
- In-memory rate-limit counters for single-node deployments, rebuilt from the usage ledger
  at startup.
- A tag-triggered release workflow that validates, builds, and drafts a GitHub release.
- Weekly dependency update pull requests and a weekly scheduled CI run.
- `CONTRIBUTING.md` and this changelog.

### Changed

- Dashboard sessions are held in an `HttpOnly`, `SameSite=Lax` cookie instead of browser
  storage. Cookie-authenticated requests that change state must be same-origin. Bearer
  session tokens still work for scripts.
- The OIDC sign-in callback sets the session cookie and redirects instead of running
  inline script.
- Clients on translated routes receive cached-token usage in the format of the endpoint
  they called.
- Rate-limit checks on a single node no longer query the usage ledger on every request.
  Cluster mode still reads the shared ledger so limits apply across nodes.
- Upgraded to Go 1.27.4 and current versions of every dependency.

### Fixed

- Cached input tokens on Anthropic and Bedrock routes were not counted or billed.
- The audit log and request log accepted a client address supplied by any caller through
  `X-Forwarded-For` or `X-Real-IP`.
- The dashboard inserted the current username and role, the global error banner, and the
  new-key notice into the page without escaping.

### Security

- Resolved 21 reachable vulnerabilities reported by `govulncheck` in the Go standard
  library, `golang.org/x/net`, `golang.org/x/text`, `google.golang.org/grpc`, and
  OpenTelemetry by upgrading the toolchain and dependencies.
- Provider credentials are no longer stored in the database as plaintext.
- Audit source addresses can no longer be spoofed by callers that reach the gateway
  directly.
- Dashboard session tokens are no longer readable by page scripts, and the dashboard
  rejects inline scripts.

## [0.1.0] - 2026-07-11

Initial public release.

- OpenAI-compatible and Anthropic-compatible gateway endpoints in front of
  OpenAI-compatible servers, Anthropic, Azure OpenAI, Claude in Azure AI Foundry, Google
  Gemini, and AWS Bedrock, with request and response translation between protocols.
- Local and OIDC browser authentication, user-owned API keys, per-key model allowlists,
  budgets, and rate limits.
- Usage ledger, per-model pricing, user and department budgets, and chargeback reports
  with CSV export.
- Model routing with fallbacks, retries, timeouts, health-aware routing, and weighted
  traffic splitting.
- Guardrails for PII and API-key detection with redaction or blocking.
- Request metadata log, immutable audit log, Prometheus metrics, and OpenTelemetry traces.
- Signed configuration export, optional Postgres backend, and cluster mode.
- Embedded admin dashboard in a single Go binary, with SQLite by default.

[Unreleased]: https://github.com/robert-mcdermott/phlox-gw/compare/v0.4.0-rc.1...HEAD
[0.4.0-rc.1]: https://github.com/robert-mcdermott/phlox-gw/compare/v0.3.0...v0.4.0-rc.1
[0.3.0]: https://github.com/robert-mcdermott/phlox-gw/compare/v0.2.0...v0.3.0
[0.2.0]: https://github.com/robert-mcdermott/phlox-gw/compare/v0.1.0...v0.2.0
[0.1.0]: https://github.com/robert-mcdermott/phlox-gw/releases/tag/v0.1.0
