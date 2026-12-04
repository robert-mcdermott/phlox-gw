# Phlox-GW Public Release Preflight

**Review date:** 2026-07-10  
**Original reviewed commit:** `e8d9666` (`main` / `release_review`)  
**Status verified:** 2026-07-10 against `main` commit `11e6316`  
**Release status:** **v0.1.0 is published; unresolved follow-up items remain tracked below.**

## Purpose

This document records the final preflight review of the Phlox-GW source, documentation,
release scripts, continuous integration, and public product website. It is intended to be
both an audit record and a task list for future coding sessions.

Keep this document current while completing the work. Check an item only after its
acceptance criteria and validation steps pass. If a task is intentionally deferred, record
the decision and rationale in the task rather than silently removing it.

## Executive Summary

The core implementation is in good shape. The full test suite, race detector, `go vet`,
formatting, frontend build, cross-platform release build, checksums, current GitHub Actions
workflow, and GitHub Pages deployment all passed during the review. The live website is
visually polished, responsive, and consistent with most implemented capabilities.

The original bootstrap-credential security blocker has been resolved. A fresh database
now receives a random, one-time administrator password, and the administrator is confined
to a mandatory password-change flow before any gateway configuration is available.

The dependency-security blocker found during the original review has been resolved. The
release environment now uses Go 1.26.5, the OpenTelemetry modules use 1.44.0, and the
post-upgrade vulnerability scan reports no vulnerabilities affecting the code.

Phlox-GW v0.1.0 is now the public latest stable release. It contains all five documented
platform binaries and `checksums.txt`; a fresh post-publication download verified every
published SHA-256 entry. The README and live product site provide stable latest-release
links, platform-specific choices, checksum guidance, and the current unsigned-binary
limitation.

CI now defines the fundamental security, quality, race, frontend-parity, and cross-platform
release-build gates. A GitHub-hosted run on current `main` passed the Quality, Race detector,
Vulnerability scan, and Release build jobs. Tag-triggered artifact publication, immutable
action pinning, and required branch-protection rules remain open under PF-004. The security
and public-project follow-ups in PF-005, PF-006, and PF-009 also remain open.

## Review Scope

The review covered:

- Every Markdown document in the working tree.
- Go source, tests, schema, configuration, authentication, HTTP middleware, provider
  adapters, telemetry, store code, and release entry point.
- Frontend source and checked-in embedded distribution assets.
- Shell and PowerShell run, seeding, demo-cluster, and release scripts.
- Git configuration, branch state, ignore rules, CI workflow, and public workflow status.
- The `gh-pages` branch, live product website, its images, links, desktop layout, and
  mobile layout.
- Go dependency vulnerability analysis.
- Cross-platform artifact production and checksum verification.

The review did not validate live calls against every supported third-party provider or run
a multi-node Postgres failure exercise. Those should be performed as release-candidate
smoke tests after the blocking code changes are complete.

## Validation Results

| Check | Result | Notes |
| --- | --- | --- |
| `go test ./...` | Pass | All packages passed. |
| `go test -race ./...` | Pass | Core HTTP, store, auth, config, and telemetry packages passed. |
| `go vet ./...` | Pass | No findings. |
| `gofmt -l .` | Pass | No files reported. |
| `git diff --check` | Pass | No whitespace errors. |
| Frontend build | Pass | `npm run build` completed with no tracked output difference. |
| Release build | Pass | All five documented target binaries built successfully. |
| SHA-256 verification | Pass | Every entry in `dist/checksums.txt` verified. |
| Public CI | Pass | Run `29141772535` for `11e6316` passed Quality, Race detector, Vulnerability scan, and Release build. |
| GitHub Pages deployment | Pass | Build `1089469408` published `gh-pages` commit `5e2611e`; the HTTPS site returns HTTP 200. |
| Website asset parity | Pass | The deployed page contains the current platform download section and release guidance. |
| Website links and images | Pass | All release assets and linked repository documentation return HTTP 200; eight screenshots load. |
| Desktop/mobile website layout | Pass with polish items | Desktop and mobile browser checks found no inaccessible navigation or unintended overflow. |
| Local Markdown links | Pass | No missing local link targets found. |
| `govulncheck ./...` | Pass after remediation | 2026-07-10 rescan reported zero vulnerabilities affecting the code. |
| Public release/download | Pass | v0.1.0 is public with five binaries and `checksums.txt`; all six freshly downloaded assets verified. |

## Prioritized Findings

### PF-001 — Reachable Go and OpenTelemetry vulnerabilities

**Priority:** P0 — release blocker  
**Status:** [x] Closed on 2026-07-10; re-verified on 2026-12-01

Re-verification on 2026-12-01: dependency drift since v0.1.0 had reintroduced 21 reachable
vulnerabilities across the Go standard library, `golang.org/x/net`, `golang.org/x/text`,
`google.golang.org/grpc`, and OpenTelemetry. Upgrading to Go 1.27.4 and current module
versions returned the scan to no findings with govulncheck v1.10.0.

The official Go vulnerability scanner found Phlox-GW affected by three reachable
vulnerabilities:

| Advisory | Affected component | Version at original review | Fixed version | Impact |
| --- | --- | --- | --- | --- |
| [`GO-2026-5856`](https://pkg.go.dev/vuln/GO-2026-5856) | Go standard library `crypto/tls` | Go 1.26.4 | Go 1.26.5 | Encrypted Client Hello privacy leak. |
| [`GO-2026-4985`](https://pkg.go.dev/vuln/GO-2026-4985) | OTLP HTTP trace exporter | 1.38.0 | 1.43.0 | Oversized OTLP responses can exhaust memory. |
| [`GO-2026-4394`](https://pkg.go.dev/vuln/GO-2026-4394) | OpenTelemetry Go SDK | 1.38.0 | 1.40.0 | PATH hijacking can lead to arbitrary code execution. |

The scanner produced concrete call traces from `cmd/phlox-gw/main.go`,
`internal/httpapi/auth.go`, and `internal/telemetry/telemetry.go`; these are not merely
unused transitive dependencies.

**Resolution evidence**

- Release toolchain upgraded from Go 1.26.4 to Go 1.26.5.
- After the first expanded CI run resolved the loose `go 1.26` directive to vulnerable Go
  1.26.4, `go.mod` was tightened to the exact patched floor, Go 1.26.5.
- Direct OpenTelemetry modules upgraded from 1.38.0 to 1.44.0.
- Related indirect OpenTelemetry, gRPC, protobuf, and `golang.org/x/*` dependencies were
  updated through Go module resolution.
- `go test ./...`, `go test -race ./...`, and `go vet ./...` passed after the upgrade.
- All five release binaries were rebuilt on 2026-07-10.
- `govulncheck` reported: “No vulnerabilities found” and “Your code is affected by 0
  vulnerabilities.”

**Remediation tasks**

- [x] Update the development and release environment to Go 1.26.5 or newer.
- [x] Set the `go.mod` directive to Go 1.26.5 so local development, release builds, and
  every CI job resolve the patched standard library rather than an older 1.26 patch.
- [x] Upgrade the OpenTelemetry API, SDK, trace exporter, and related modules together to
  a mutually compatible current release, with the exporter at 1.43.0 or newer.
- [x] Run `go mod tidy` and review `go.mod` and `go.sum` for intentional changes only.
- [x] Run all normal, race, static-analysis, build, and vulnerability checks.
- [x] Track addition of the vulnerability scan to CI separately under the still-open
  PF-004 workstream.

**Acceptance criteria**

- [x] `go version` reports Go 1.26.5 or newer in the release environment.
- [x] `govulncheck ./...` reports no reachable vulnerabilities.
- [x] All automated tests and release builds pass after the dependency upgrade.
- [x] Telemetry-enabled tests cover exporter initialization and clean shutdown.

**Validation**

```bash
go version
go mod tidy
go test ./...
go test -race ./...
go vet ./...
govulncheck ./...
scripts/build-release.sh
```

### PF-002 — Universal bootstrap administrator credentials

**Priority:** P0 — release blocker  
**Status:** [x] Closed on 2026-07-10

The original implementation hashed the literal password `admin`, seeded it into every new
database, and pre-filled it in the frontend. This created a universal credential that
could be used before an operator completed manual hardening.

The loopback-only default listener reduces the default exposure; it does not make a
universal production credential acceptable. Operators are explicitly instructed how to
bind the service behind a proxy or load balancer.

**Implemented design**

- Generate a cryptographically random, 32-character one-time password for a new database
  and print it once to standard output for terminal or protected service-log capture.
- Mark the seeded administrator as requiring a password change.
- Restrict the dashboard to password-change and sign-out actions until rotation succeeds.
- Do not pre-populate password inputs in the frontend.
- Never overwrite an existing administrator password during startup.
- Increment a durable per-user session version on password change so every session issued
  with the temporary or reset password is immediately invalidated.
- Use conflict-safe database insertion so concurrent Postgres starts expose only the
  password belonging to the node that actually created the administrator.

**Remediation tasks**

- [x] Define and document the bootstrap credential behavior.
- [x] Add conflict-safe store support that reports whether this process created the
  administrator.
- [x] Add durable `must_change_password` and `session_version` fields with migration-safe
  defaults.
- [x] Replace the literal password in `cmd/phlox-gw/main.go` with cryptographic generation.
- [x] Remove the pre-filled password from `frontend/src/static/app.js`.
- [x] Add a first-login password-change screen and backend endpoint.
- [x] Restrict forced-change sessions and invalidate old tokens after rotation.
- [x] Document the local break-glass bootstrap path for OIDC deployments.
- [x] Add tests for new databases, existing-database migration, restart/idempotence,
  required rotation, old-token rejection, and concurrent startup.
- [x] Remove `admin` / `admin` examples from public documentation.

**Acceptance criteria**

- [x] No fresh installation has a predictable administrator password.
- [x] No bootstrap password is embedded in source, HTML, persisted plaintext state, or
  configuration exports; it appears only in the first-start output.
- [x] An existing database is never reseeded or reset on restart.
- [x] Service-managed deployments can capture the credential from protected standard
  output without startup prompting for input.
- [x] A first-run administrator cannot configure providers, users, or keys before
  completing required password rotation.

**Resolution evidence (2026-07-10)**

- `go test ./...` and `go test -race ./...` pass with focused bootstrap, migration,
  concurrent-start, forced-route, password-rotation, and stale-session tests.
- `go vet ./...`, `gofmt`, `git diff --check`, the Go build, and the frontend build pass.
- A clean SQLite manual smoke test displayed one generated credential banner. Restarting
  the same database did not display another credential, and the original credential still
  reached the mandatory-change screen.
- Browser validation confirmed an empty login password, the visible `v0.1.0` identity, a
  dedicated password-change screen with only Update password and Sign out actions, and no
  browser console errors. The automated HTTP test completes the rotation and proves the
  pre-rotation token and password are rejected afterward.

### PF-003 — Product site promises downloads that do not exist

**Priority:** P1 — required for launch  
**Status:** [x] Closed on 2026-07-10

At the time of review, the product site promised prebuilt macOS, Linux, and Windows
downloads while the repository had no tags or releases. Phlox-GW v0.1.0 is now public with
all five documented binaries and `checksums.txt`. The README links directly to those
assets. The live product site now provides direct latest-release downloads for each
documented platform and architecture, plus checksum, release-note, installation, and
source-build links.

**Versioning implementation completed on 2026-07-10**

- `VERSION` is the single source of truth and currently contains `v0.1.0`.
- Development builds embed `VERSION`; release builds stamp version, Git commit, and UTC
  build date through linker variables.
- `phlox-gw --version` exits before configuration loading or database initialization.
- The health API exposes the runtime version, and the dashboard shows it beside the
  product name on both the sign-in view and persistent sidebar.
- The runtime supplies the same version to startup logging, cluster node reporting,
  Prometheus build information, and OpenTelemetry service metadata unless an operator
  explicitly overrides `PHLOX_GW_OTEL_SERVICE_VERSION`.
- Tracked uncommitted changes add `-dirty` to the reported commit.
- Both release scripts validate semantic version format and support reproducible commit
  and build-date overrides.
- All five target binaries were built from the release commit and published with the
  checksum manifest. Fresh downloads of all six public assets passed SHA-256 verification,
  and the downloaded macOS ARM64 artifact reported `v0.1.0` from commit `423c49b49bac`.
  Native Linux and Windows execution tests remain on the release-candidate checklist.

**Remediation tasks**

- [x] Choose `v0.1.0` as the initial semantic version.
- [x] Add application version variables containing version, commit, and
  build date.
- [x] Add `phlox-gw --version` without opening the database or starting the server.
- [x] Stamp release metadata through `-ldflags` in both release scripts.
- [x] Use the embedded version in cluster node registration, telemetry build information,
  and startup logs instead of defaulting to `dev`.
- [x] Build all five supported binaries from the final clean release commit.
- [x] Publish the five binaries, `checksums.txt`, release notes, and upgrade expectations
  in the public v0.1.0 GitHub Release.
- [x] Add stable latest-release binary links, per-platform download commands, checksum
  verification, and unsigned-binary guidance to `README.md`.
- [x] Add direct website links to the latest release and each platform download.
- [ ] Test each artifact on its target OS/architecture or in suitable CI runners.
- [x] Document the single-source version bump and reproducible metadata override process.
- [x] Document release-owner, tag-signer, artifact-producer, and publisher responsibilities
  in `docs/RELEASING.md`, together with manual and tag-triggered publishing procedures.

**Acceptance criteria**

- [x] The public `v0.1.0` version tag and GitHub Release exist.
- [x] Every website download claim leads to an available artifact.
- [x] `--version`, startup logs, cluster status, and telemetry report the same release
  version.
- [x] Published checksums match freshly downloaded release assets.
- [x] Release notes identify available platforms, bootstrap credential behavior, known
  limitations, and upgrade/backup expectations.

**Closure note**

The broken-download launch risk is resolved. Native Linux and Windows execution remains a
separate platform-validation follow-up and does not leave the original website/release
availability finding open.

### PF-004 — CI does not enforce the full release quality bar

**Priority:** P1 — required for launch  
**Status:** In progress — fundamental gates implemented and hosted pass path verified 2026-07-10

The workflow at the time of review built the frontend, ran `go test ./...`, and built one
Linux binary. It did not run formatting checks, `go vet`, the race detector, vulnerability
scanning, cross-platform compilation, checksum verification, or frontend source/dist
parity. Consequently, that green build did not detect PF-001. The fundamental missing
gates are now implemented below. A current GitHub-hosted `main` run has verified their
successful path; publishing policy, immutable action pinning, deliberate failure-path
tests, and required branch checks remain open.

**Remediation tasks**

- [x] Add a formatting step that fails when `gofmt -l` reports files.
- [x] Add `go vet ./...`.
- [x] Install and run pinned `govulncheck` v1.6.0.
- [x] Run the race detector in a separate job so its cost is visible and cacheable.
- [x] Build the frontend and fail if `frontend/dist` differs from source-generated output.
- [x] Add the complete five-target release build to CI.
- [x] Add verification of `checksums.txt` and the native binary's embedded version.
- [ ] Upload release artifacts from tagged builds only. Defer to the PF-003 release
  publishing workflow so CI never publishes artifacts from ordinary branches or pull
  requests.
- [ ] Pin GitHub Actions to immutable commit SHAs or document and automate the chosen
  update policy. The current workflow retains the existing official `actions/*` major
  tags for this round.
- [ ] Add branch protection requiring the Quality, Race detector, Vulnerability scan, and
  Release build jobs. The updated workflow has completed successfully on `main`; the
  repository setting itself still must be enabled.

**Acceptance criteria**

- [ ] A pull request that reintroduces a reachable vulnerability fails CI. The gate is
  implemented; confirm it with a GitHub-hosted pull-request run.
- [ ] A pull request with unformatted Go, stale frontend assets, vet errors, failing tests,
  or an unsupported release target fails CI. The gates are implemented; confirm them with
  a GitHub-hosted pull-request run.
- [ ] The protected `main` branch requires all release-quality jobs.

**Implemented job boundaries**

- `Quality`: Go formatting, frontend source/dist parity, `go vet`, and the standard test
  suite.
- `Race detector`: the full Go test suite with race instrumentation in an independently
  visible and cacheable job.
- `Vulnerability scan`: reachable-vulnerability analysis using pinned `govulncheck`
  v1.6.0 and the exact Go 1.26.5 toolchain declared by `go.mod`.
- `Release build`: the repository release script builds all documented macOS, Linux, and
  Windows targets, verifies every checksum, and confirms the native artifact reports the
  version from `VERSION`.

**Validation evidence (2026-07-10)**

- The workflow parses as YAML and `git diff --check` passes.
- Frontend regeneration leaves `frontend/dist` unchanged.
- `gofmt`, `go vet ./...`, and `go test ./...` pass.
- Pinned `govulncheck` v1.6.0 reports no vulnerabilities affecting called code.
- Every job verifies and logs that its resolved Go toolchain exactly matches `go.mod`,
  preventing another silent patch-level downgrade.
- The release script builds all five documented targets in an isolated output directory,
  and all five generated SHA-256 entries verify.
- GitHub Actions run `29141772535` passed all four named jobs on `main` commit `11e6316`,
  including the five-target release build, checksum verification, native version check,
  race detector, and vulnerability scan.
- The hosted run establishes the final required-check names for branch protection; the
  protection setting and deliberate failure-path validation remain unfinished.

### PF-005 — Audit source IPs trust caller-controlled forwarding headers

**Priority:** P1 — security and audit integrity  
**Status:** [x] Closed on 2026-12-01

Resolution: forwarding headers are honored only from peers listed in
`PHLOX_GW_TRUSTED_PROXIES`, which is empty by default. Resolution logic lives in
`internal/httpapi/clientip.go`; operator guidance is in the Reverse Proxy And TLS section of
`docs/OPERATIONS.md`.

`requestIP` accepts the first value of `X-Forwarded-For` or `X-Real-IP` from every request.
A client that reaches Phlox-GW directly can therefore choose the address recorded in
request metadata and the immutable audit log. This conflicts with the product site's
promise of source-IP audit records.

**Remediation tasks**

- [x] Add an explicit trusted-proxy configuration using CIDRs and/or exact addresses.
- [x] Ignore forwarding headers unless `RemoteAddr` is a configured trusted proxy.
- [x] When multiple proxies are trusted, parse the forwarding chain from the trusted edge
  toward the client rather than blindly accepting the leftmost value.
- [x] Validate IP syntax, cap header size, and fall back to `RemoteAddr` on malformed input.
- [x] Document safe Nginx/load-balancer configuration and the direct-exposure behavior.
- [x] Add tests for direct spoofing, one trusted proxy, multiple proxies, IPv6, malformed
  values, and an empty trust list.

**Acceptance criteria**

- A direct caller cannot alter its recorded source address through HTTP headers.
- A correctly configured reverse proxy records the original client address.
- Audit and request-log behavior is documented and covered by tests.

### PF-006 — Dashboard HTML injection has a high session-token blast radius

**Priority:** P1 — security hardening before broad exposure  
**Status:** Mostly closed on 2026-12-01; automated browser tests remain open

Resolution: the three unescaped sinks (current username and role, the global error banner,
and the new-key notice) are escaped, and numeric values that were interpolated raw are
coerced or escaped. Browser sessions moved from `localStorage` to an HTTP-only,
SameSite=Lax cookie with a same-origin requirement for state-changing requests. The OIDC
callback now sets the cookie and redirects instead of emitting inline script. Dashboard
responses carry a Content Security Policy that allows only same-origin scripts, plus
`X-Frame-Options`, `X-Content-Type-Options`, `Referrer-Policy`, and
`Cross-Origin-Opener-Policy`.

Verification: a manual pass in a real browser created users, departments, a provider, a
model, a budget, a rate limit, and an API key whose text fields contained an
`<img onerror>` payload, then visited every dashboard tab and admin section and triggered
an error banner. No injected element or script execution was observed and the session
cookie was not readable from page script. Server behavior is covered by Go tests.

Residual items: the dashboard still builds views with `innerHTML` and a manual `esc`
helper rather than an auto-escaping renderer, the policy allows inline style attributes,
and there is no automated browser test for hostile strings.

The dashboard renders large templates through `innerHTML`. Most externally sourced values
use the `esc` helper, but the current username and global error text are inserted without
escaping. The bearer session token is stored in `localStorage`. A successful HTML/script
injection anywhere in the dashboard could therefore steal a twelve-hour administrator
token.

This finding identifies unsafe sinks and a dangerous authentication storage model. A full
exploitability pass should be performed rather than assuming the currently observed sinks
are the only ones.

**Remediation tasks**

- [x] Escape `state.user.username`, `state.user.role`, `state.error`, and every other
  non-constant interpolation before assigning template strings to `innerHTML`.
- [x] Audit every `innerHTML` assignment and dynamic template interpolation in
  `frontend/src/static/app.js`.
- [ ] Prefer `textContent`, DOM construction, or a small safe rendering helper for error,
  notice, username, provider response, and audit-detail fields.
- [ ] Add automated malicious-string tests covering users, departments, providers,
  models, upstream errors, OIDC claims, audit details, and playground responses.
- [x] Add security headers for dashboard responses, including an appropriate Content
  Security Policy, `X-Content-Type-Options: nosniff`, frame protection, and a referrer
  policy.
- [x] Evaluate replacing browser bearer tokens in `localStorage` with Secure, HttpOnly,
  SameSite cookies while retaining API-key authentication for gateway endpoints.
- [x] If bearer storage remains, document the decision and shorten/rotate session tokens.

**Acceptance criteria**

- A security-focused test suite can render representative hostile strings without DOM
  execution or markup injection.
- The dashboard ships with a restrictive CSP compatible with required functionality.
- Browser session credentials are inaccessible to injected JavaScript, or the residual
  risk is explicitly accepted and documented.

### PF-007 — Temporary cluster notes contradict the shipped implementation

**Priority:** P2 — documentation cleanup  
**Status:** [x] Closed on 2026-07-10

The untracked `docs/CLUSTER_DESIGN_NOTES.md` says it is temporary, asks to be deleted after
implementation, and states that cluster mode is not implemented. The rest of the product,
roadmap, operator guide, source, and website correctly describe implemented cluster mode.

**Resolution evidence**

- `docs/CLUSTER_DESIGN_NOTES.md` was removed rather than published or retained as current
  documentation.
- The remaining README, operator guide, roadmap, and website describe cluster mode as
  implemented and retain the strict distributed RPM/TPM limitation.

**Remediation tasks**

- [x] Do not commit `docs/CLUSTER_DESIGN_NOTES.md` in its current form.
- [x] Delete it if its historical planning value is no longer needed, or replace it with a
  current cluster architecture document.
- [x] Choose deletion instead of replacement; no new cluster document is required for this
  cleanup task.
- [x] Confirm the remaining cluster documentation matches the implemented release behavior.

**Acceptance criteria**

- [x] No public document says cluster mode is unimplemented.
- [x] The cluster limitation is consistently stated in the README, operator guide, website,
  and any architecture document where it is relevant.

### PF-008 — Design document misstates the frontend architecture

**Priority:** P2 — documentation accuracy  
**Status:** [x] Closed on 2026-07-10

`docs/DESIGN.md` describes `frontend/src` as a Vite/React scaffold. The actual frontend is
a plain static HTML/CSS/JavaScript application under `frontend/src/static`; `build.mjs`
copies it to `frontend/dist` without React or Vite dependencies.

**Resolution evidence**

- `docs/DESIGN.md` now describes the framework-free HTML/CSS/JavaScript application and
  the responsibilities of `index.html`, `styles.css`, and `app.js`.
- The document explains that `frontend/build.mjs` copies source assets into the checked-in
  `frontend/dist` directory embedded by the Go binary.
- A full Markdown search found no remaining outdated React/Vite frontend claims outside
  this historical preflight finding.
- React and Vite are not planned dependencies; any future framework migration must be
  justified and update the architecture and release documentation in the same change.

**Remediation tasks**

- [x] Update the frontend section in `docs/DESIGN.md` to describe the current stack.
- [x] Search all documentation for outdated Vite, React, or scaffold language.
- [x] Decide whether a future React migration remains planned; document it only as a
  future option if it is still intentional.

**Acceptance criteria**

- [x] Contributor documentation matches the checked-in frontend and build process.

### PF-009 — Public repository lacks a vulnerability disclosure policy

**Priority:** P2 — public project readiness  
**Status:** Mostly closed on 2026-12-01

`SECURITY.md`, `CONTRIBUTING.md`, and `CHANGELOG.md` are in the repository root. Enabling
GitHub private vulnerability reporting is a repository setting that still needs to be
confirmed, and issue templates and a code of conduct remain undecided.

The repository has a license and extensive product/operations documentation, but no
`SECURITY.md`. Public users need a private reporting route and a clear statement of which
versions receive fixes.

**Remediation tasks**

- [x] Add `SECURITY.md` with supported versions, private reporting instructions, scope,
  response targets, and coordinated-disclosure guidance.
- [ ] Enable GitHub private vulnerability reporting if it is available for the repository.
- [x] State expected acknowledgement, assessment, and update targets without promising an
  SLA; make remediation timing dependent on severity, complexity, and release risk.
- [x] Add `CONTRIBUTING.md` with development, testing, and pull-request expectations.
- [x] Add a changelog or define GitHub Releases as the authoritative changelog.
- [ ] Consider issue templates and a code of conduct before inviting broad contributions.

**Acceptance criteria**

- The GitHub Security tab offers a clear non-public reporting path.
- New contributors can find build, test, style, and review requirements from the repository
  root.

### PF-010 — Product website performance and sharing polish

**Priority:** P2 — launch polish  
**Status:** [ ] Open

The site is visually strong and responsive. Its eight screenshots total approximately
5 MB, are PNG-only, omit intrinsic dimensions, and load eagerly. The page has useful title,
description, Open Graph title/description/image, and a favicon, but lacks a canonical URL,
`og:url`, and common social-card metadata.

**Remediation tasks**

- [ ] Produce visually verified WebP or AVIF screenshot variants while retaining PNG
  fallback where appropriate.
- [ ] Add `width` and `height` attributes to prevent layout shift.
- [ ] Load below-the-fold screenshots lazily and decode them asynchronously.
- [ ] Create a purpose-built social preview image rather than using a full dashboard
  screenshot.
- [ ] Add canonical URL, `og:url`, Twitter/X card metadata, and theme color.
- [ ] Consider self-hosting or privacy-documenting the Google Fonts dependency.
- [ ] Run Lighthouse or an equivalent accessibility/performance audit and record results.
- [ ] Verify keyboard focus and focus trapping/return behavior in the screenshot lightbox.

**Acceptance criteria**

- The page preserves its current visual quality and responsive behavior.
- Initial transfer size is materially lower, and below-the-fold screenshots are not
  fetched eagerly.
- Social link previews use the intended title, description, and image.
- No serious accessibility finding remains.

### PF-011 — Competitive comparison claims should be supportable

**Priority:** P3 — messaging and credibility  
**Status:** [ ] Open

The website compares Phlox-GW with “typical open-source gateways” and makes broad claims
about capabilities being restricted to enterprise licenses. The positioning is clear, but
unsourced category-wide statements can become stale and may invite credibility or legal
questions.

**Remediation tasks**

- [ ] Decide whether to name and source dated competitor comparisons or soften the table
  to describe the Phlox-GW project principle without comparative factual claims.
- [ ] Add a “last verified” date if named comparisons are retained.
- [ ] Review claims about HA, hard limits, streaming, images, and “every provider” against
  documented limitations.

**Acceptance criteria**

- Every objective product claim is directly supported by current behavior or documentation.
- Comparative claims are sourced, dated, and narrowly phrased, or removed.

## Recommended Work Sequence

The following order minimizes rework and creates clean boundaries for future coding
sessions.

### Workstream 1 — Dependency security

- [x] Complete PF-001.
- [ ] Commit dependency and toolchain updates separately from feature changes.
- [x] Record the clean `govulncheck` output in this preflight report; copy it into the pull
  request or release evidence when publishing the dependency update.

### Workstream 2 — Safe first-run authentication

- [x] Complete PF-002.
- [x] Update the README and operator/design guides to match the new bootstrap experience;
  the environment example, product-site quick start, and published screenshots contain no
  bootstrap-password instructions that require changes.
- [ ] Run a clean-database smoke test on macOS, Linux, and Windows.

### Workstream 3 — Dashboard and audit hardening

- [ ] Complete PF-005 and PF-006.
- [ ] Treat source-IP correctness and browser-token protection as security-sensitive API
  changes with focused tests and manual proxy validation.

### Workstream 4 — Versioning, CI, and release automation

- [x] Complete PF-003.
- [ ] Complete PF-004.
- [x] Ensure version stamping is established before creating the first tag.
- [ ] Produce release artifacts only after the protected release-quality workflow passes.

### Workstream 5 — Documentation and public project setup

- [x] Complete PF-007.
- [x] Complete PF-008.
- [ ] Complete PF-009.
- [ ] Re-read all Markdown after authentication, versioning, and CI changes land.
- [ ] Check local links and inspect rendered Markdown on GitHub.

### Workstream 6 — Website finalization

- [ ] Complete PF-010 and PF-011.
- [x] Update the website with actual release URLs and new first-run instructions.
- [x] Deploy to `gh-pages`, verify the live page, and check every release and documentation
  call to action.

### Workstream 7 — Release-candidate validation

- [ ] Run the complete checklist below from a clean clone at the release commit.
- [ ] Exercise representative providers and both client protocols.
- [ ] Run single-node SQLite, single-node Postgres, and multi-node Postgres smoke tests.
- [x] Create the annotated `v0.1.0` tag and publish the initial release. Remaining P1
  quality and security follow-ups are retained explicitly in this plan.

## Release-Candidate Checklist

### Source and repository

- [ ] The working tree is clean at the proposed tag.
- [ ] No temporary design notes, screenshots, databases, secrets, or local tool files are
  accidentally staged.
- [ ] `README.md`, `LICENSE`, `SECURITY.md`, release notes, and operator documentation are
  present and current.
- [ ] Local Markdown links resolve.
- [ ] The GitHub default branch and required checks are configured correctly.

### Security

- [x] No predictable bootstrap credential exists.
- [x] `govulncheck ./...` is clean.
- [ ] Browser XSS/security-header tests pass.
- [x] Direct clients cannot spoof audit IPs.
- [ ] Configuration exports contain no secrets, credentials, session data, or password
  hashes.
- [ ] Secret and credential documentation clearly states that directly stored provider
  secrets are not yet encrypted at rest.
- [ ] OIDC state, nonce, return URL, cookie security, disabled-user, and admin-group tests
  pass.

### Automated quality

- [x] `gofmt -l .` prints nothing.
- [x] `go vet ./...` passes.
- [x] `go test ./...` passes.
- [x] `go test -race ./...` passes.
- [x] Frontend assets rebuild with no unexplained diff.
- [x] Full release build passes in CI.
- [x] Generated checksums verify.

### Runtime smoke tests

- [x] Clean SQLite startup and safe administrator bootstrap work.
- [x] Restart preserves the bootstrap user and credential without reseeding or redisplay;
  broader release-candidate persistence smoke testing remains part of the platform matrix.
- [ ] `/health`, `/ready`, and optional `/metrics` behave as documented.
- [ ] An API key can list models and make an OpenAI-compatible request.
- [ ] An API key can make an Anthropic-compatible request.
- [ ] Streaming, tool calls, guardrails, budgets, rate limits, usage, audit, and request
  metadata work on representative routes.
- [ ] A provider failure exercises retries, fallback, health state, and circuit breaking.
- [ ] Postgres startup, migrations, and backup/restore guidance are validated.
- [ ] Multiple cluster nodes register, become stale after failure, and recover correctly.
- [ ] The documented distributed RPM/TPM limitation remains visible.

### Artifacts

- [x] macOS ARM64 binary starts and reports the correct version.
- [ ] Linux AMD64 and ARM64 binaries start and report the correct version.
- [ ] Windows AMD64 and ARM64 binaries start and report the correct version.
- [x] Every artifact embeds the current frontend.
- [x] Artifact names and checksum filenames match the README and website.
- [x] Release notes state supported systems and known limitations.

### Public website

- [x] Every download and documentation link resolves.
- [x] The live page names the released version or clearly links to the latest release.
- [x] Desktop and mobile layouts have no unintended overflow or inaccessible navigation.
- [ ] Screenshots show the released UI and contain no real identities, credentials, or
  sensitive operational data.
- [ ] Social preview metadata renders correctly.
- [ ] Website statements match implemented and documented behavior.

### Publication

- [ ] The exact v0.1.0 tag commit passes all required GitHub Actions checks. No Actions run
  was found for tagged commit `423c49b49bac`; current `main` passes all four quality jobs.
- [x] The annotated version tag resolves to release commit `423c49b49bac`.
- [x] GitHub release assets and checksums are complete.
- [x] The GitHub Pages deployment is green and live.
- [ ] Installation and upgrade instructions have been tested from the public URLs. Public
  download, checksum, and macOS `--version` steps passed; upgrade testing remains.
- [ ] Post-release monitoring and the vulnerability-reporting inbox are ready.

## Known Limitations To Preserve In Release Notes

These are documented product limitations rather than newly discovered defects. They
should remain visible so public expectations are accurate:

- Strict distributed RPM/TPM enforcement can be race-prone under high concurrency across
  multiple cluster nodes.
- Exact cost is known after provider response, so the request that crosses a budget can
  complete and the next priced request is blocked.
- TPM enforcement uses completed ledger entries, so the request crossing the threshold
  can complete.
- Directly stored provider credentials are encrypted at rest as of 2026-12-01, under a key
  held outside the database. External secret backends are not yet implemented.
- TLS is terminated by an external reverse proxy or load balancer.
- SQLite is a single-process deployment backend and must not be shared by multiple nodes.
- Google Vertex AI, the OpenAI Responses API, embeddings, official containers, Kubernetes
  packaging, and signed configuration import are not part of the initial release.

## Release Candidate Validation: v0.4.0-rc.1

`v0.4.0-rc.1` was published as a prerelease on 2026-12-04 (UTC) to run the release
workflow's chart publishing, signing, attestation, and verification steps for the first
time before v0.4.0.

- Release: <https://github.com/robert-mcdermott/phlox-gw/releases/tag/v0.4.0-rc.1>
- Tag commit: `a675d925`. All CI jobs passed on that commit before it was tagged.
- Release workflow run: <https://github.com/robert-mcdermott/phlox-gw/actions/runs/47280344104>.
  Every step passed, including the chart push, both signatures, both attestations, and the
  workflow's own verification of them.

Checks made after publication, from a machine not signed in to the registry:

| Check | Result |
| --- | --- |
| Tag resolves to the approved commit | Pass |
| All six assets download without authentication | Pass |
| `checksums.txt` matches all five binaries | Pass |
| `gh attestation verify` for all five binaries | Pass; built by `release.yml` at the tag |
| `gh attestation verify` for the image | Pass |
| `install.sh --version v0.4.0-rc.1` into a temporary directory | Pass; the binary reports `v0.4.0-rc.1` and the tag commit |
| The default installer target stays on the stable release | Pass; `releases/latest` is v0.3.0 |
| macOS ARM64 binary starts on a new database and serves the dashboard | Pass |
| Container image pulls anonymously and reports its version | Pass |
| Chart pulls anonymously; `version` and `appVersion` are correct | Pass |
| The `latest` image tag did not move | Pass; same digest as `v0.3.0` |
| Release page and documentation links open without authentication | Pass |

Not covered by this validation:

- `cosign verify` was not run outside the workflow. A signature bundle is attached to the
  image and to the chart in the registry and is publicly readable.
- `helm show chart` and a chart installation on a cluster were not run.
- The Linux and Windows binaries were verified by checksum and attestation but not run.

## Current Working Tree Note

The untracked paths noted during the original review were resolved on 2026-12-01:

- `docs/RELEASE_PREFLIGHT.md` is now tracked, because `docs/RELEASING.md` refers to it.
- `.claude/` is ignored through `.gitignore`.
- `screenshots/` was removed. The published copies live in `images/` on the `gh-pages`
  branch.
- Local installer test artifacts and a superseded installer draft were removed.

## Exit Criteria

Phlox-GW is ready for its initial public release when:

1. PF-001 and PF-002 are closed.
2. All P1 findings are closed or have an explicit, documented risk acceptance.
3. A clean release-candidate commit passes every automated and runtime check.
4. Versioned binaries and checksums are available from a public GitHub release.
5. The live website and all documentation describe the released behavior accurately.
