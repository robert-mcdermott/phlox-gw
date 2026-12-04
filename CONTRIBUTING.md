# Contributing to Phlox-GW

Thank you for your interest in improving Phlox-GW. This guide covers how to build and test
the project, what a pull request needs before it can merge, and the conventions the
codebase follows.

For a map of the code, read [docs/ARCHITECTURE.md](docs/ARCHITECTURE.md) first. It explains
how a gateway request flows through the packages and where to make common kinds of change.

## Reporting security issues

Do not open a public issue or pull request for a suspected vulnerability. Follow the
private reporting process in [SECURITY.md](SECURITY.md).

## Project principles

Two principles shape what gets accepted:

- **Every feature is open source.** Phlox-GW is licensed under Apache-2.0 and has no paid
  tier. Capabilities are not held back for a commercial edition.
- **Single-binary simplicity is a feature.** The gateway, admin API, and dashboard ship as
  one Go binary with SQLite by default. A change must not add a mandatory external
  dependency. Postgres is the only optional backing service today, and new optional
  integrations should stay optional.

The [roadmap](docs/ROADMAP.md) lists planned work. For anything larger than a bug fix,
open an issue to discuss the approach before writing code.

## Development setup

Requirements:

- Go at the version declared in [go.mod](go.mod). CI checks that the resolved toolchain
  matches it exactly.
- Node.js 22 or newer, only if you change files under `frontend/src`.

Common commands, run from the repository root:

```sh
go build ./...                 # build everything
go test ./...                  # full test suite
go test -race ./...            # race detector (requires cgo)
go vet ./...                   # must be clean
gofmt -l .                     # must print nothing
npm run build --prefix frontend   # rebuild dashboard assets after editing frontend/src
npm test --prefix frontend        # dashboard tests (client settings shown in the Connect view)
scripts/run-local.sh           # run a local gateway with a development data directory
```

The SQLite driver is pure Go, so everything except the race detector also works with
`CGO_ENABLED=0`. That is useful when a local C toolchain is unavailable or misconfigured.

On the first start of a new database the gateway prints a one-time administrator password
to the terminal. Sign in at `http://127.0.0.1:8080` with it and choose a new password.

## Making a change

1. Create a topic branch from `main`.
2. Make the change, with tests.
3. Run the commands above.
4. Open a pull request against `main` and describe what changed, why, and how you
   verified it.

### What CI checks

Every pull request must pass these jobs:

| Job | What it enforces |
| --- | --- |
| Quality | Toolchain version, `gofmt`, frontend source and `dist` parity, frontend tests, `go vet`, and `go test` |
| Race detector | `go test -race ./...` |
| Vulnerability scan | `govulncheck` finds no reachable vulnerabilities |
| Installer | `install.sh` works on Linux and macOS, and `install.ps1` works on Windows x86-64 and ARM64 under Windows PowerShell 5.1 and PowerShell 7 |
| Container image and Helm chart | The chart lints and renders for every deployment mode and rejects unusable values; the image builds, runs read-only as a non-root user, keeps its data across a restart, and stops cleanly |
| Release build | All five release targets cross-compile and their checksums verify |

### Tests

- Put tests next to the code they cover. Test files mirror source files:
  `providers_test.go` tests `providers.go`.
- Store tests open a real throwaway SQLite database. There are no mocks of the store, and
  migrations run on every `Open`.
- Tests that drive a full request through the HTTP handler belong in
  `internal/httpapi/gateway_test.go` or the test file for the feature.
- External services are injected through `httpapi.Options` (`HTTPClient`,
  `BedrockClientFactory`, `OIDCAuthenticator`). Add a seam like these for a new
  integration instead of calling out directly, so it can be tested without the network.
- A bug fix should come with a test that fails without the fix.

### Dashboard changes

The dashboard is plain static assets with no framework and no npm dependencies.

- Edit files in `frontend/src/static`, then run `npm run build --prefix frontend` and
  commit the regenerated `frontend/dist` files. CI fails if the two differ.
- Escape every value that is interpolated into HTML with the `esc` or `attr` helper,
  including values that come from the gateway's own API.
- Do not add inline `<script>` blocks or inline event handler attributes. The dashboard is
  served with a Content Security Policy that allows only its own script files.

### Database changes

- Schema changes must be additive and apply automatically at startup for both SQLite and
  Postgres. Add the column to the `CREATE TABLE` statement and to `columnMigrations` in
  `internal/store/schema.go`.
- Write queries once. Dialect differences belong in `internal/store`, not in callers.
- A new provider credential column must be added to `providerSecretColumns` in
  `internal/store/secrets.go` so it is encrypted at rest.

### Security-sensitive code

- Never log, return, or export provider credentials, API keys, session tokens, or the
  secrets key. Follow the write-only patterns in `internal/httpapi/providers.go` and
  `internal/httpapi/config_export.go`.
- Do not store prompt or response content. The ledger and request log hold metadata only.
- Treat request headers as caller-controlled. Client addresses come from
  `Server.clientIP`, which honors forwarding headers only from trusted proxies.

## Documentation

Update the documentation in the same pull request as the behavior it describes:

- A new or changed environment variable: `internal/config/config.go`,
  [docs/OPERATIONS.md](docs/OPERATIONS.md), and `scripts/env.example`.
- A new provider type or provider field: [docs/PROVIDERS.md](docs/PROVIDERS.md).
- A change to the code's structure: [docs/ARCHITECTURE.md](docs/ARCHITECTURE.md).
- Anything a user or operator will notice: an entry under `Unreleased` in
  [CHANGELOG.md](CHANGELOG.md). Call out upgrade steps and behavior changes explicitly.

Documentation conventions:

- Describe what the product does. Do not compare Phlox-GW with other gateway products or
  name them for comparison. Naming another product is fine when explaining how to
  interoperate with it, for example as a supported upstream endpoint or client.
- Use current model identifiers in examples.
- Do not include real credentials, hostnames, or personal data in examples.

## Commits and pull requests

- Keep each pull request to one concern. Dependency and toolchain updates go in their own
  pull request, separate from feature changes.
- Write commit messages that say what changed and why. The subject line is a short
  imperative sentence; the body explains the reason and any upgrade impact.
- Do not commit local databases, generated binaries, `.env` files, signing keys, or
  secrets key files. The `.gitignore` covers the default names.

## Releases

Maintainers cut releases by following [docs/RELEASING.md](docs/RELEASING.md). Version
numbers come from the [VERSION](VERSION) file.

## License

By contributing, you agree that your contributions are licensed under the
[Apache License 2.0](LICENSE), the same license that covers the project.
