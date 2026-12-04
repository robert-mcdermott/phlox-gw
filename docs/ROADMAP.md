# Phlox-GW Roadmap

## Now

- [x] Go single-binary scaffold with embedded dashboard.
- [x] SQLite schema and migrations.
- [x] Local auth, seeded admin, users, API keys.
- [x] Provider and model catalog.
- [x] Admin UI for users, providers, models, model pricing, budgets, API keys, and usage.
- [x] Admin lifecycle controls: disable/delete users, reset passwords, delete providers/models.
- [x] OpenAI-compatible and Anthropic-compatible gateway endpoints.
- [x] Usage ledger, pricing, and budget enforcement.
- [x] CSV usage export for chargeback.
- [x] Model health-test action for enabled OpenAI, Anthropic-compatible, and Bedrock models.
- [x] OpenAI-compatible streaming pass-through with usage capture when upstream emits usage chunks.
- [x] Admin API key inventory with per-key model allowlists, monthly budgets, RPM limits, and TPM limits.
- [x] Immutable audit log for local login, admin, and API key lifecycle events.
- [x] Persisted provider health state with automatic failure tracking and circuit-open blocking.
- [x] Admin operations dashboard with 30-day cost, token, request, error, and latency trends.
- [x] Bedrock Converse adapter with AWS SDK credential chain support for non-streaming text chat.
- [x] Entra ID/OIDC browser login with local provisioning, department claim mapping, and admin group mapping.
- [x] API key rotation workflow and self-service expiration controls.
- [x] User, department, provider, and model-level RPM/TPM rate limits.
- [x] Provider reliability policies: ordered fallback routes, retry attempts, per-attempt request timeouts, and health-aware routing.
- [x] Weighted routing and traffic-splitting policies.
- [x] Budget burn-down, provider drilldowns, and model drilldowns.
- [x] Bedrock ConverseStream support with OpenAI-compatible SSE translation, data URL image input mapping, and function tool-call mapping.
- [x] Anthropic-compatible streaming pass-through with streamed usage capture from compatible endpoints.
- [x] Request/response metadata search and CSV export without storing prompt content by default.
- [x] Built-in guardrail policy layer with PII/API-key redaction and blocking controls.
- [x] Custom regex guardrail patterns with admin preview testing.
- [x] Prometheus metrics and OpenTelemetry traces.
- [x] Signed admin configuration export.
- [x] Anthropic-compatible streaming translation to Bedrock ConverseStream.
- [x] Optional Postgres database backend with SQLite still the default.
- [x] Cluster deployment hardening with Postgres: explicit deployment modes, migration locking, node heartbeats, readiness checks, admin cluster UI, and single-host demo runbook.
- [x] Azure provider types: Azure OpenAI deployments (api-key header and api-version handling) and Claude models in Azure AI Foundry via the Anthropic Messages API.
- [x] Reasoning-model parameter handling: health tests, the playground, and Anthropic-to-OpenAI translation retry with `max_completion_tokens` when an upstream rejects legacy sampling parameters.
- [x] Google Gemini provider type using the Gemini API (AI Studio keys) via Google's OpenAI-compatible surface, with streamed usage capture.
- [x] Internal refactor: split `internal/httpapi/server.go` and `internal/store/store.go` into focused files (gateway entry points, protocol bridges, admin handlers, policy gates, routing, per-entity persistence), with test files split to match.

- [x] Trusted-proxy handling for client addresses: forwarding headers are honored only from
  configured proxies, so audit and request log IPs cannot be spoofed by direct callers.
- [x] Dashboard hardening: HTTP-only cookie sessions with same-origin enforcement, a
  Content Security Policy that allows only the dashboard's own scripts, and standard
  browser security headers.
- [x] Prompt-cache and reasoning token accounting: cached input is recorded separately and
  priced at per-model cache rates across the OpenAI, Anthropic, and Bedrock protocols, with
  the breakdown preserved for clients on translated routes.
- [x] Encryption at rest for provider credentials stored in the database, with the key
  held outside the database, startup migration of existing plaintext values, and key
  rotation.
- [x] In-memory rate-limit counters for single-node deployments, rebuilt from the usage
  ledger at startup, removing the per-request ledger aggregate queries. Cluster mode
  continues to read the shared ledger.
- [x] `/v1/embeddings` gateway endpoint for OpenAI-compatible providers, with per-model
  pricing, budgets, rate limits, guardrails, and fallback routing.
- [x] Embeddings for Bedrock and Vertex AI embedding models, translated from the same
  `/v1/embeddings` request.
- [x] Anthropic-compatible `count_tokens` endpoint, counted by the provider where it can
  be and estimated by the gateway otherwise.
- [x] PowerShell installer for native Windows.
- [x] OpenAI Responses API surface, stateless, translated to the chat pipeline so it works
  with every provider type, with function tools and streaming.
- [x] Official container image for `linux/amd64` and `linux/arm64`, published from the
  release workflow, with a Docker Compose example and a Helm chart covering single-node
  SQLite and multi-replica Postgres deployments.

- [x] Google Vertex AI provider types for Gemini and other publisher models (`vertex`) and
  Claude (`vertex-anthropic`), authenticated with a stored service-account key or
  Application Default Credentials.
- [x] Signed configuration import: restore a gateway from its own export or promote
  configuration from a trusted gateway, with a preview of every change, merge and replace
  modes, and all-or-nothing application.
- [x] Supply-chain evidence for releases: the Helm chart published as an OCI artifact,
  the image and chart signed without a stored key, and build provenance attestations for
  the image and every binary.
- [x] Dashboard Connect view: ready-to-copy settings for popular coding agents and SDKs,
  filled in with the gateway address, the routes the signed-in user may call, and
  optionally a newly created API key.
- [x] Native Responses API pass-through, set per provider, for providers that have a
  Responses API of their own: hosted tools, reasoning items, and conversation state held
  by the provider work, with the gateway's policy, guardrails, and accounting still applied.

## Next

- External secrets management (Vault and AWS Secrets Manager backends) for provider
  credentials.
- Client setup helper for coding agents and SDK tools, building on the dashboard Connect
  view and delivered in stages:
  - [x] `phlox-gw client` subcommands, shipped in the same binary, that connect locally
    installed agents to the gateway: a guided `configure`, `run` to start Claude Code,
    Codex CLI, or OpenCode through the gateway, `status`, a `doctor` command that
    diagnoses a broken setup, `--dry-run` previews, and `revert`. The helper never edits
    an agent's own configuration.
  - Browser sign-in from the helper to mint a user-owned API key without copy and paste,
    with the key stored in the operating system keychain where one is available.
  - Model discovery so each agent's model picker lists the routes the user can call, and a
    `usage` command that shows the user's spend against their budget.
  - Administrator-published defaults (enabled agents, default routes per agent) that the
    helper fetches from the gateway, so users supply only the gateway URL.

## Later

- Semantic response cache.
- Strict distributed RPM/TPM counters for hard global cluster limits under high
  concurrency, replacing the per-request ledger queries that cluster mode still uses, and
  admission-time counting so in-flight requests count toward RPM.
- Teams/organizations with scoped admin roles and service accounts beyond the current
  admin/user split.
- SCIM or Microsoft Graph sync for departments and groups after Entra ID SSO.
- External guardrail/policy plugins (webhook policy engine) and richer policy composition.
- Additional modalities (images, audio) as demand warrants.

## Principles

- Every feature ships fully open source under Apache-2.0. Capabilities that comparable
  products gate behind enterprise licenses (SSO, audit logs, guardrails, metrics,
  clustering) stay free here.
- Single-binary simplicity is a product feature. New capabilities must not introduce
  mandatory external dependencies beyond the optional Postgres backend.
