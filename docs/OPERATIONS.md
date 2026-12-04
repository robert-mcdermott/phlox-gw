# Phlox-GW Operator Guide

This guide covers building, configuring, deploying, backing up, and troubleshooting
Phlox-GW.

## Build And Test

Run all tests:

```bash
go test ./...
```

Build the single binary:

```bash
go build -o phlox-gw ./cmd/phlox-gw
```

The compiled binary embeds `frontend/dist`, so users do not need a separate web server for
the dashboard.

At startup the binary prints a Phlox-branded terminal banner with its version, build
identity, Go/platform runtime, process ID, dashboard address, deployment instance, and
sanitized database target. ANSI brand colors are used only for an interactive terminal;
redirected service logs receive the same banner as plain text. Set `NO_COLOR=1` or
`CLICOLOR=0` to disable terminal color explicitly.

Build the frontend and all release binaries:

```bash
scripts/build-release.sh
```

This writes binaries and checksums under `dist/`:

- `phlox-gw-darwin-arm64`
- `phlox-gw-linux-amd64`
- `phlox-gw-linux-arm64`
- `phlox-gw-windows-amd64.exe`
- `phlox-gw-windows-arm64.exe`
- `checksums.txt`

The script runs `npm run build` in `frontend/` first, so the embedded UI is regenerated
before Go compiles. Use `--skip-frontend` when `frontend/dist` is already current:

```bash
scripts/build-release.sh --skip-frontend
```

On Windows PowerShell, use the equivalent helper:

```powershell
scripts\build-release.ps1
```

The frontend source for the embedded dashboard lives in `frontend/src/static`. `npm run
build` copies that source into `frontend/dist`, which is what `embed.go` includes in the
single binary.

### Versioning And Release Builds

The repository-root `VERSION` file is the product-version source of truth. It contains a
semantic version with a leading `v`, currently:

```text
v0.4.0-rc.1
```

Normal development builds embed that value. `scripts/build-release.sh` and
`scripts/build-release.ps1` additionally stamp the current Git commit and UTC build date
into every binary. Inspect a binary without initializing configuration or opening a
database:

```bash
./phlox-gw --version
```

For a new release:

1. Update `VERSION` to the intended version, for example `v0.3.0` or `v0.3.0-rc.1`.
2. Commit the version change with the release changes.
3. Run the full release build.
4. Execute a native artifact with `--version` and confirm version, commit, and build date.
5. Complete the release checks, then create a Git tag matching `VERSION` exactly.

See the [Release Guide](RELEASING.md) for the complete manual publishing process,
asset verification, and the proposed tag-triggered GitHub Actions workflow.

The release scripts reject invalid version formats. In reproducible build automation,
set `PHLOX_GW_BUILD_COMMIT` and `PHLOX_GW_BUILD_DATE` explicitly; otherwise they default to
the current Git commit and current UTC timestamp. If tracked changes are uncommitted, the
reported commit includes a `-dirty` suffix.

For local runs, copy the environment template and use the run helper:

```bash
cp scripts/env.example .env
scripts/run-local.sh
```

On Windows:

```powershell
Copy-Item scripts\env.example .env
scripts\run-local.ps1
```

## First-Run Administrator Bootstrap

When Phlox-GW starts with a new, empty database, it creates the local `admin` account with
a cryptographically random temporary password. The binary prints that password once in a
first-run banner on standard output. It does not store the plaintext password or print it
again on later starts.

Sign in as `admin` with the displayed temporary password. The dashboard immediately asks
for a new password of 12–72 bytes and blocks every other dashboard and administration API
until the change succeeds. Password rotation invalidates every session issued for the
temporary password.

Treat first-start output as a secret: restrict service-log access and retention, complete
the password change promptly, and then remove the bootstrap log if your operational policy
permits it. If the output is lost before the first login, remove the still-unused database
and start again. Never remove a database that contains configuration or operational data;
restore it from backup instead.

Existing databases are never reseeded. Schema migration preserves existing passwords and
sessions without forcing a password change. Enabling OIDC does not remove the local
bootstrap account; it remains the initial break-glass path for configuring SSO and can be
disabled after an OIDC administrator has been verified.

## Runtime Files

Phlox-GW uses SQLite by default and writes one SQLite database file:

```text
<PHLOX_GW_DATA_DIR>/phlox-gw.db
```

If `PHLOX_GW_DATA_DIR` is not set, the current working directory is used.

Keep the database on persistent local storage. Do not place the same SQLite database file
behind multiple running Phlox-GW nodes.

Postgres is available as an optional database backend. When Postgres is enabled, the
application still uses `PHLOX_GW_DATA_DIR` for local runtime files such as signing keys,
but users, providers, models, keys, budgets, usage, request logs, and audit logs are stored
in Postgres instead of the SQLite file.

```bash
export PHLOX_GW_DATABASE_URL="postgres://phlox_gw:<password>@db.example.com:5432/phlox_gw?sslmode=require"
```

Do not commit Postgres connection strings or shell files that contain passwords.

Phlox-GW may also create an Ed25519 signing key used for admin configuration exports:

```text
<PHLOX_GW_DATA_DIR>/phlox-gw-signing-key.json
```

Protect this file like other instance secrets. It contains the private key used to sign
future configuration exports from the same gateway instance, and a gateway accepts for
import anything signed with its own key.

Provider credentials stored in the database are encrypted with a key kept in a third file:

```text
<PHLOX_GW_DATA_DIR>/phlox-gw-secrets.key
```

See [Provider Credential Encryption](#provider-credential-encryption) for how it is created,
backed up, and rotated.

## Signed Configuration Export

Administrators can download a signed JSON configuration bundle from
`Admin -> Configuration` or directly from:

```text
GET /api/admin/config/export
```

The endpoint requires an admin session. The response is a JSON document with
`kind`, `version`, `generated_at`, `payload`, and `signature` fields. The signature uses
Ed25519 and covers the bundle version, kind, generation timestamp, and payload. The public
key and key ID are included with the export so another process can verify that the file has
not been changed after download.

The exported payload includes:

- Providers, including base URLs, provider type, AWS region, Bedrock authentication
  method and access key ID, Vertex AI project, location, and authentication method,
  enabled state, and environment-variable secret references.
- Models, routes, upstream model IDs, pricing, context window, fallback routes, weighted
  routes, retry settings, timeouts, streaming support, and health-routing settings.
- Budgets and rate limits.
- Guardrail policy, built-in detector toggles, custom regex patterns, actions, and
  redaction text.

The export deliberately excludes:

- Direct provider API key values, AWS secret keys, AWS session tokens, Bedrock API keys,
  and Google Cloud service-account keys.
- Users, password hashes, user-minted API keys, and API-key hashes.
- Sessions, request metadata logs, usage ledger rows, and audit log rows.
- Runtime provider health state.
- Runtime environment secrets such as the session secret and OIDC client secret.

Each provider carries a `secret_source` marker describing how its secret is supplied so it
can be re-entered when recreating the provider in another environment:

- `environment`: the secret comes from the referenced environment variable.
- `direct-redacted`: a direct provider API key was stored and redacted.
- `aws-credential-chain`: Bedrock resolves credentials from the AWS SDK credential chain.
- `aws-access-keys-redacted`: Bedrock access keys were stored and redacted.
- `bedrock-api-key-redacted`: a Bedrock API key was stored and redacted.
- `gcp-application-default`: Vertex AI uses Application Default Credentials.
- `gcp-service-account-redacted`: a service-account key was stored and redacted.

Re-enter any redacted secret manually, or move it to an environment variable, when
recreating the provider in another environment.

## Signed Configuration Import

A signed export can be imported from `Admin -> Configuration`, to restore a gateway from
one of its own exports or to promote configuration from one gateway to another, such as
from staging to production.

An import always has two steps. The preview shows exactly what would be created, updated,
and removed, and changes nothing. Applying makes those changes in one database
transaction: either all of them are made or none are.

### Which Exports A Gateway Accepts

A gateway imports an export only when it trusts the key that signed it:

- Its own signing key. Exports a gateway made itself can always be restored to it.
- Keys listed in `PHLOX_GW_CONFIG_TRUSTED_KEYS`, a comma-separated list of the public keys
  of other gateways.

To promote from gateway A to gateway B, open `Admin -> Configuration` on A, copy its
public key from the `Signing key` panel, add it to `PHLOX_GW_CONFIG_TRUSTED_KEYS` on B, and
restart B. The public key is not a secret.

Take the public key from the gateway itself, never from an export file. An export carries
its signer's public key only so a gateway can look the signer up; anyone can sign a file
with a key of their own. An export from an unknown signer, or one changed after it was
signed, is refused and nothing is imported.

In cluster mode, share one signing key file between the nodes with
`PHLOX_GW_CONFIG_SIGNING_KEY_FILE`. Otherwise each node has its own key and accepts only
the exports it made itself.

### Merge And Replace

| Mode | What it does |
| --- | --- |
| `merge` (default) | Adds what the export has and the gateway lacks, and updates what differs. Removes nothing. |
| `replace` | Also removes providers, models, budgets, and rate limits that the export does not contain, so the gateway matches the export. |

Use `merge` to promote changes and `replace` to restore a gateway to an earlier state.

Entries are matched by what identifies them to users, not by internal ID: providers by
ID, models by route, and budgets and rate limits by scope. The guardrail policy is a
single setting and is replaced as a whole in both modes.

An import never changes users, API keys, sessions, usage history, request logs, or the
audit log.

### Credentials

An export carries no stored credentials, so an import cannot set them:

- A provider that already exists keeps its stored credentials.
- A provider that reads its key from an environment variable works as soon as that
  variable is set on the target gateway. The preview warns when it is not.
- A new provider whose credential was stored on the source gateway is created
  **disabled**, and the preview says so. Enter the credential in `Admin -> Providers`,
  then enable the provider. Later imports keep it.

For promotion between environments, prefer environment-variable keys, the AWS credential
chain, and Application Default Credentials, which need nothing re-entered.

### Things The Preview Warns About

The preview lists settings that are imported but will have no effect until something else
is in place:

- User budgets and user rate limits. They apply to user IDs, which differ between
  gateways. Department budgets and limits carry over.
- Rate limits for a provider or route the gateway will not have.
- Fallback and weighted routes that point at routes the gateway will not have.

### Importing From The Command Line

Both steps are available to scripts. They take the export file as the request body and
need an admin session:

```bash
# Sign in and keep the session cookie.
curl -sS -c cookies.txt -H "Content-Type: application/json" \
  -d '{"username":"admin","password":"<password>"}' \
  https://llm.example.com/api/auth/login

# Preview. Nothing is changed.
curl -sS -b cookies.txt \
  --data-binary @phlox-gw-admin-config.json \
  "https://llm.example.com/api/admin/config/import/preview?mode=merge"

# Apply.
curl -sS -b cookies.txt \
  --data-binary @phlox-gw-admin-config.json \
  "https://llm.example.com/api/admin/config/import?mode=merge"
```

The preview response includes a `plan_digest`. Pass it to the apply request as
`&plan_digest=<value>` to have the import refused if the gateway's configuration changed
after the preview, so that what is applied is exactly what was reviewed.

A file that cannot be imported, for example because a model refers to a provider that is
neither in the export nor on the gateway, is rejected as a whole with a list of the
problems. Every import is written to the audit log as `config.import`.

Exports made by v0.1.0 and v0.2.0 can be imported. They do not include the access key ID
of Bedrock providers that use access keys; create such a provider in `Admin -> Providers`
before importing, and the import then updates it.

## Demo Data Seeding

For product screenshots, documentation, or demos, Phlox-GW includes a reusable demo
data seeder:

```bash
scripts/seed-demo-data.sh phlox-gw.db
```

For a department-only budget demo, where all demo budgets are department budgets and no
demo user budgets are created, use:

```bash
scripts/seed-demo-department-budgets.sh phlox-gw.db
```

Both shell scripts call the same Go implementation, `scripts/seed-demo-data.go`. To call
it directly, use:

```bash
go run ./scripts/seed-demo-data.go -db phlox-gw.db -budget-mode department-and-user -yes
go run ./scripts/seed-demo-data.go -db phlox-gw.db -budget-mode department -yes
```

Stop Phlox-GW before running it, or run it against a copied database. The script is
idempotent for demo data: it replaces rows with the `demo_` prefix, creates 18 demo users,
adds budgets according to the selected budget mode, configures the `bedrock` provider,
and inserts 30 days of Bedrock usage and request metadata split across:

- `bedrock/us.anthropic.claude-opus-4-8`
- `bedrock/us.anthropic.claude-sonnet-4-6`

The six demo departments are `Bridgeworks`, `SciComp`, `Informatics`, `SoftwareEng`,
`CompBio`, and `DaSL`. Bridgeworks is intentionally over its current monthly budget so
budget warning and hard-limit states are visible in the dashboard. The script replaces
department budgets for those six department names, so do not run it against production
data.

## Environment Variables

### Core Settings

| Variable | Default | Required | Description |
| --- | --- | --- | --- |
| `PHLOX_GW_ADDR` | `127.0.0.1:8080` | No | HTTP listen address. Use `0.0.0.0:8080` only when the host/network is trusted or TLS is terminated in front of the gateway. |
| `PHLOX_GW_DATA_DIR` | current working directory | No | Directory containing local runtime files and the default SQLite database. Created on startup if missing. |
| `PHLOX_GW_SESSION_SECRET` | generated development secret | Production | HMAC secret for browser sessions. Set to a stable high-entropy value before shared use. |
| `PHLOX_GW_DEPLOYMENT_MODE` | inferred | No | Deployment mode: `single-sqlite`, `single-postgres`, or `cluster-postgres`. |
| `PHLOX_GW_INSTANCE_ID` | hostname plus process id | Cluster | Stable node identity shown in logs and Admin -> Cluster. |
| `PHLOX_GW_CONFIG_SIGNING_KEY_FILE` | `<PHLOX_GW_DATA_DIR>/phlox-gw-signing-key.json` | Cluster recommended | Shared Ed25519 signing key file for signed config exports. Mount the same file on every node. |
| `PHLOX_GW_CONFIG_TRUSTED_KEYS` | empty | No | Comma-separated public keys of other gateways whose signed configuration exports this gateway accepts for import. See [Signed Configuration Import](#signed-configuration-import). |
| `PHLOX_GW_SECRETS_KEY_FILE` | `<PHLOX_GW_DATA_DIR>/phlox-gw-secrets.key` | Cluster, unless `PHLOX_GW_SECRETS_KEY` is set | File holding the key that encrypts stored provider credentials. Generated on first start in single-node modes. See [Provider Credential Encryption](#provider-credential-encryption). |
| `PHLOX_GW_SECRETS_KEY` | empty | No | The same key supplied directly, as base64 or hex for 32 bytes. Takes precedence over the key file. |
| `PHLOX_GW_SECRETS_KEY_PREVIOUS` | empty | During rotation | Space or comma separated older keys that can still decrypt stored credentials. |
| `PHLOX_GW_SECRETS_DISCARD_UNREADABLE` | `false` | No | Recovery switch: clears stored credentials that cannot be decrypted instead of refusing to start. |
| `PHLOX_GW_SHUTDOWN_TIMEOUT` | `10s` | No | How long in-flight requests, including streams, are given to finish after the process receives `SIGINT` or `SIGTERM`. |
| `PHLOX_GW_TRUSTED_PROXIES` | empty | Behind a proxy | Space or comma separated IP addresses and CIDR ranges of reverse proxies and load balancers whose `X-Forwarded-For` and `X-Real-IP` headers are honored. See [Reverse Proxy And TLS](#reverse-proxy-and-tls). |

The development session secret changes each process start. Users may be logged out after a
restart unless `PHLOX_GW_SESSION_SECRET` is set.

Generate a secret on Linux or macOS:

```bash
openssl rand -base64 48
```

Generate one with PowerShell:

```powershell
$bytes = New-Object byte[] 48
[Security.Cryptography.RandomNumberGenerator]::Fill($bytes)
[Convert]::ToBase64String($bytes)
```

### Database Backend

SQLite is the default and requires no database server:

```bash
export PHLOX_GW_DATABASE_DRIVER=sqlite
export PHLOX_GW_DB_PATH=/var/lib/phlox-gw/phlox-gw.db
```

`PHLOX_GW_DB_PATH` is optional. If it is not set, Phlox-GW uses
`<PHLOX_GW_DATA_DIR>/phlox-gw.db`.

To use Postgres, provide a Postgres URL. If `PHLOX_GW_DATABASE_DRIVER` is not set,
Phlox-GW infers `postgres` when `PHLOX_GW_DATABASE_URL` is present.

Example database setup:

```sql
CREATE ROLE phlox_gw LOGIN PASSWORD '<password>';
CREATE DATABASE phlox_gw OWNER phlox_gw;
```

```bash
export PHLOX_GW_DATABASE_URL="postgres://phlox_gw:<password>@db.example.com:5432/phlox_gw?sslmode=require"
```

| Variable | Default | Description |
| --- | --- | --- |
| `PHLOX_GW_DATABASE_DRIVER` | `sqlite`, or `postgres` when `PHLOX_GW_DATABASE_URL` is set | Database backend. Accepted values: `sqlite`, `postgres`. Aliases: `sqlite3`, `postgresql`, `pgx`. |
| `PHLOX_GW_DATABASE_URL` | empty | Postgres connection URL used by the pgx driver. |
| `PHLOX_GW_POSTGRES_DSN` | empty | Alias for `PHLOX_GW_DATABASE_URL`. |
| `PHLOX_GW_DB_PATH` | `<PHLOX_GW_DATA_DIR>/phlox-gw.db` | SQLite database path. Ignored by Postgres. |
| `PHLOX_GW_DB_MAX_OPEN_CONNS` | `25` | Postgres maximum open database connections. SQLite uses one connection. |
| `PHLOX_GW_DB_MAX_IDLE_CONNS` | `25` | Postgres maximum idle connections. |
| `PHLOX_GW_DB_CONN_MAX_LIFETIME` | `30m` | Postgres connection maximum lifetime. |
| `PHLOX_GW_DB_MIGRATION_LOCK_TIMEOUT` | `30s` | Timeout while waiting for the Postgres advisory migration lock at startup. |
| `PHLOX_GW_CLUSTER_HEARTBEAT_INTERVAL` | `10s` | Cluster node heartbeat interval. |
| `PHLOX_GW_CLUSTER_NODE_STALE_AFTER` | `45s` | Time after which a node is shown as stale in Admin -> Cluster. |

Phlox-GW creates the required tables at startup for both SQLite and Postgres. Existing
SQLite databases are not automatically copied into Postgres; migrate data with an external
database migration/export process if you need to move an existing installation.

### Deployment Modes

Phlox-GW supports three deployment modes:

| Mode | Database | Intended use |
| --- | --- | --- |
| `single-sqlite` | SQLite | Default local or small single-node deployment. |
| `single-postgres` | Postgres | One gateway process with an external database server. |
| `cluster-postgres` | Postgres | Multiple gateway processes behind a load balancer. |

If `PHLOX_GW_DEPLOYMENT_MODE` is not set, Phlox-GW uses `single-sqlite` unless
`PHLOX_GW_DATABASE_URL` is set, in which case it uses `single-postgres`.
`cluster-postgres` is never inferred; set it explicitly.

Cluster mode requires:

- `PHLOX_GW_DEPLOYMENT_MODE=cluster-postgres`
- `PHLOX_GW_DATABASE_URL` pointing to Postgres
- the same stable `PHLOX_GW_SESSION_SECRET` on every node
- the same secrets key on every node, through `PHLOX_GW_SECRETS_KEY` or a shared
  `PHLOX_GW_SECRETS_KEY_FILE`
- provider/API environment variables available on every node
- a stable `PHLOX_GW_INSTANCE_ID` per node

Recommended cluster settings:

```bash
export PHLOX_GW_DEPLOYMENT_MODE=cluster-postgres
export PHLOX_GW_DATABASE_URL="postgres://phlox_gw:<password>@db.example.com:5432/phlox_gw?sslmode=require"
export PHLOX_GW_SESSION_SECRET="<same-long-random-secret-on-every-node>"
export PHLOX_GW_INSTANCE_ID="phlox-gw-1"
export PHLOX_GW_CONFIG_SIGNING_KEY_FILE="/var/lib/phlox-gw/shared/phlox-gw-signing-key.json"
export PHLOX_GW_SECRETS_KEY_FILE="/var/lib/phlox-gw/shared/phlox-gw-secrets.key"
export PHLOX_GW_DB_MAX_OPEN_CONNS=25
export PHLOX_GW_DB_MAX_IDLE_CONNS=25
export PHLOX_GW_DB_CONN_MAX_LIFETIME=30m
export PHLOX_GW_DB_MIGRATION_LOCK_TIMEOUT=30s
export PHLOX_GW_CLUSTER_HEARTBEAT_INTERVAL=10s
export PHLOX_GW_CLUSTER_NODE_STALE_AFTER=45s
```

In cluster mode, startup schema creation and migrations are protected by a Postgres
advisory lock so multiple nodes can start at the same time without racing schema changes.
Nodes write heartbeats to the `cluster_nodes` table in every deployment mode. The table
is a live membership registry, not a history: a node deletes its own row on graceful
shutdown, and rows that stop refreshing (for example after a crash) are shown as stale
and then garbage-collected automatically once they exceed the retention window (ten
times the stale threshold, with a ten-minute minimum). Admins can view deployment mode,
database backend, current node, and active or stale nodes in `Admin -> Cluster`.

Load balancers can use:

- `GET /health` for process liveness. This does not require database access.
- `GET /ready` for readiness. This checks database connectivity and, in cluster mode, the
  current node heartbeat.

Current limitation: budget and rate-limit checks use shared database state, but strict
distributed RPM/TPM enforcement can still be race-prone under very high concurrency. Use
conservative limits or front-door rate limiting when hard global guarantees are required.

### Local Postgres With Podman

For local development or validation, run Postgres in Podman with a persistent named
volume:

```bash
podman volume create phlox-gw-postgres

podman run -d \
  --name phlox-gw-postgres \
  -e POSTGRES_USER=phlox_gw \
  -e POSTGRES_PASSWORD=phlox-gw-dev-password \
  -e POSTGRES_DB=phlox_gw \
  -p 127.0.0.1:5432:5432 \
  -v phlox-gw-postgres:/var/lib/postgresql/data \
  docker.io/library/postgres:16
```

Verify the container is running and accepting connections:

```bash
podman ps
podman logs phlox-gw-postgres
podman exec phlox-gw-postgres pg_isready -U phlox_gw -d phlox_gw
```

Rebuild Phlox-GW after database-code changes. Running `go test` does not update the local
`./phlox-gw` executable:

```bash
go build -o phlox-gw ./cmd/phlox-gw
```

Start Phlox-GW against the Podman Postgres instance:

```bash
export PHLOX_GW_DATABASE_URL="postgres://phlox_gw:phlox-gw-dev-password@127.0.0.1:5432/phlox_gw?sslmode=disable"
export PHLOX_GW_DATA_DIR=".phlox-gw-data"
export PHLOX_GW_SESSION_SECRET="$(openssl rand -base64 48)"

./phlox-gw
```

The startup log should include:

```text
db_driver=postgres db=postgres
```

If it shows `db_driver=sqlite`, the running process did not receive
`PHLOX_GW_DATABASE_URL` or the binary was not rebuilt with Postgres support.

When using `scripts/run-local.sh`, place the Postgres URL in `.env`:

```bash
PHLOX_GW_DATABASE_URL=postgres://phlox_gw:phlox-gw-dev-password@127.0.0.1:5432/phlox_gw?sslmode=disable
```

Useful lifecycle commands:

```bash
podman stop phlox-gw-postgres
podman start phlox-gw-postgres
podman logs -f phlox-gw-postgres
```

To inspect the initialized schema:

```bash
podman exec -it phlox-gw-postgres psql -U phlox_gw -d phlox_gw -c '\dt'
```

To delete the local Postgres container and all persisted local database data:

```bash
podman rm -f phlox-gw-postgres
podman volume rm phlox-gw-postgres
```

### Single-Host Demo Cluster

For demos or development validation, start two or three Phlox-GW nodes on one workstation
against the same Postgres container. First start Postgres as shown above and export the
database URL:

```bash
export PHLOX_GW_DATABASE_URL="postgres://phlox_gw:phlox-gw-dev-password@127.0.0.1:5432/phlox_gw?sslmode=disable"
```

Then run:

```bash
scripts/run-demo-cluster.sh
```

The script starts three nodes by default:

- `http://127.0.0.1:8081/`
- `http://127.0.0.1:8082/`
- `http://127.0.0.1:8083/`

It writes runtime files under `.phlox-gw-cluster-demo/`, generates one shared session
secret, uses one shared config signing key path, and writes per-node logs in that
directory. Press `Ctrl+C` in the script terminal to stop all demo nodes.

Optional controls:

```bash
export PHLOX_GW_CLUSTER_NODES=2
export PHLOX_GW_CLUSTER_BASE_PORT=8091
export PHLOX_GW_CLUSTER_DEMO_DIR=.phlox-gw-cluster-demo
scripts/run-demo-cluster.sh
```

For a new shared Postgres database, exactly one node creates the bootstrap administrator.
Find its one-time password in the protected per-node logs:

```bash
grep -h "Temporary password:" .phlox-gw-cluster-demo/node-*.log
```

Open the first node, sign in as `admin` with that temporary password, complete the required
password change, and then inspect `Admin -> Cluster`.

### OIDC And Entra ID

| Variable | Default | Description |
| --- | --- | --- |
| `PHLOX_GW_OIDC_ENABLED` | `false` | Enables browser SSO. |
| `PHLOX_GW_OIDC_DISPLAY_NAME` | `Entra ID` | Login button label. |
| `PHLOX_GW_OIDC_ISSUER_URL` | empty | OIDC issuer URL. Required when OIDC is enabled. |
| `PHLOX_GW_OIDC_CLIENT_ID` | empty | OIDC client ID. Required when OIDC is enabled. |
| `PHLOX_GW_OIDC_CLIENT_SECRET` | empty | OIDC client secret. Required when OIDC is enabled. |
| `PHLOX_GW_OIDC_REDIRECT_URL` | derived from request host | Callback URL. Set explicitly behind some proxies. |
| `PHLOX_GW_OIDC_SCOPES` | `openid profile email` | Space, comma, or newline separated scopes. |
| `PHLOX_GW_OIDC_USERNAME_CLAIM` | `preferred_username` | Claim used for local username. |
| `PHLOX_GW_OIDC_DEPARTMENT_CLAIM` | `department` | Claim used for chargeback and department budgets. |
| `PHLOX_GW_OIDC_GROUPS_CLAIM` | `groups` | Claim used for admin group mapping. |
| `PHLOX_GW_OIDC_ADMIN_GROUPS` | empty | Space, comma, or newline separated group IDs or names that grant admin. |
| `PHLOX_GW_OIDC_AUTO_PROVISION` | `true` | Creates local users on first successful SSO login. |

Example Entra ID configuration:

```bash
export PHLOX_GW_OIDC_ENABLED=true
export PHLOX_GW_OIDC_DISPLAY_NAME="Entra ID"
export PHLOX_GW_OIDC_ISSUER_URL="https://login.microsoftonline.com/<tenant-id>/v2.0"
export PHLOX_GW_OIDC_CLIENT_ID="<application-client-id>"
export PHLOX_GW_OIDC_CLIENT_SECRET="<client-secret>"
export PHLOX_GW_OIDC_REDIRECT_URL="https://gateway.example.com/api/auth/oidc/callback"
export PHLOX_GW_OIDC_DEPARTMENT_CLAIM="department"
export PHLOX_GW_OIDC_GROUPS_CLAIM="groups"
export PHLOX_GW_OIDC_ADMIN_GROUPS="<admin-group-object-id>"
```

In Entra ID, configure the application redirect URI to match
`/api/auth/oidc/callback`. If the organization emits group overage claims instead of full
group membership in the ID token, admin group mapping may require additional identity
work in a future release.

## Observability

Phlox-GW can expose Prometheus metrics and export OpenTelemetry traces. Both are disabled
by default so a new local install does not expose an unauthenticated scrape endpoint or
attempt outbound telemetry export.

### Prometheus Metrics

| Variable | Default | Description |
| --- | --- | --- |
| `PHLOX_GW_METRICS_ENABLED` | `false` | Exposes a Prometheus scrape endpoint when `true`. |
| `PHLOX_GW_METRICS_PATH` | `/metrics` | Metrics scrape path. |

Example:

```bash
export PHLOX_GW_METRICS_ENABLED=true
export PHLOX_GW_METRICS_PATH=/metrics
```

Scrape target:

```yaml
scrape_configs:
  - job_name: phlox-gw
    static_configs:
      - targets: ["127.0.0.1:8080"]
```

Gateway metrics include:

- `phlox_gw_http_requests_total`
- `phlox_gw_http_request_duration_seconds`
- `phlox_gw_upstream_requests_total`
- `phlox_gw_upstream_request_duration_seconds`
- `phlox_gw_upstream_tokens_total`
- `phlox_gw_upstream_cost_usd_total`
- `phlox_gw_build_info`

Labels intentionally avoid user IDs, usernames, API-key IDs, prompts, responses, tool
contents, and provider secrets. Use the SQLite usage ledger and admin reports for
per-user and per-department chargeback.

### OpenTelemetry Traces

| Variable | Default | Description |
| --- | --- | --- |
| `PHLOX_GW_OTEL_TRACES_ENABLED` | `false` | Enables OTLP/HTTP trace export. |
| `PHLOX_GW_OTEL_SERVICE_NAME` | `phlox-gw` | Service name attached to exported traces. |
| `PHLOX_GW_OTEL_SERVICE_VERSION` | binary version | Optional override for the service version label. |
| `PHLOX_GW_OTEL_EXPORTER_OTLP_TRACES_ENDPOINT` | `OTEL_EXPORTER_OTLP_TRACES_ENDPOINT` or `OTEL_EXPORTER_OTLP_ENDPOINT` | OTLP/HTTP traces endpoint. |
| `PHLOX_GW_OTEL_EXPORTER_OTLP_INSECURE` | `OTEL_EXPORTER_OTLP_INSECURE` or `false` | Allows insecure OTLP transport. |
| `PHLOX_GW_OTEL_SAMPLE_RATIO` | `1.0` | Trace sampling ratio from `0.0` to `1.0`. |

Example with a local OpenTelemetry Collector:

```bash
export PHLOX_GW_OTEL_TRACES_ENABLED=true
export PHLOX_GW_OTEL_EXPORTER_OTLP_TRACES_ENDPOINT=http://127.0.0.1:4318/v1/traces
export PHLOX_GW_OTEL_EXPORTER_OTLP_INSECURE=true
export PHLOX_GW_OTEL_SAMPLE_RATIO=1.0
```

Trace spans include inbound HTTP requests and child spans around upstream provider calls.
Attributes include method, route, provider ID, provider type, model route, upstream model
ID, protocol, status, and latency. Spans do not include prompt text, response text, tool
contents, API keys, or provider secrets.

## Provider Configuration

Create providers in `Admin -> Providers`.

Per-provider setup instructions — with field-by-field tables for OpenAI-compatible
services (OpenAI, Ollama, vLLM, LM Studio, LiteLLM, OpenRouter), Anthropic, Azure OpenAI,
Claude in Azure AI Foundry, Google Gemini, Google Vertex AI, and AWS Bedrock's three
authentication methods — are in the [Provider Setup Guide](PROVIDERS.md).

Provider API keys can be entered directly or referenced through an environment variable
set on the gateway host. Stored secrets are write-only in the admin UI: they are never
returned to the browser, and saving a provider with a blank secret field keeps the stored
value. They are encrypted in the database as described below.

### Provider Credential Encryption

Credentials entered in `Admin -> Providers` (direct API keys, AWS secret access keys, AWS
session tokens, and Bedrock API keys) are encrypted with AES-256-GCM before they are
written to the database. The key is kept outside the database, so a database file, dump,
or backup on its own does not expose provider credentials. Each encrypted value is bound
to its provider and field, so it cannot be copied to another provider and still decrypt.

This protects against exposure of the database alone. It does not protect against someone
who can read both the database and the key, such as an attacker with full access to the
gateway host. Environment variable references (`api_key_env`) and the AWS credential chain
keep the credential out of the database entirely and remain a good choice.

**Where the key comes from**

1. `PHLOX_GW_SECRETS_KEY`, if set: 32 bytes as base64 or 64 hex characters.
2. Otherwise the file named by `PHLOX_GW_SECRETS_KEY_FILE`, which defaults to
   `<PHLOX_GW_DATA_DIR>/phlox-gw-secrets.key`.
3. In `single-sqlite` and `single-postgres` modes, a missing key file is generated on
   first start with owner-only permissions.
4. In `cluster-postgres` mode a missing key is a startup error, because every node must
   use the same key. Create one and give it to every node:

   ```bash
   openssl rand -base64 32 > /var/lib/phlox-gw/shared/phlox-gw-secrets.key
   chmod 600 /var/lib/phlox-gw/shared/phlox-gw-secrets.key
   ```

At startup the gateway encrypts any credentials that are still stored as plaintext and
confirms that every stored credential can be decrypted. The log line
`provider credential encryption enabled` reports the key ID in use and how many values were
encrypted or re-encrypted. The key ID is a short fingerprint, not the key.

**Back up the key separately from the database.** Without it, stored provider credentials
cannot be recovered and must be entered again. Storing the key next to the database backup
defeats the purpose of encrypting.

**Rotating the key**

1. Generate a new key.
2. Set it as `PHLOX_GW_SECRETS_KEY` or write it to the key file, and put the old key in
   `PHLOX_GW_SECRETS_KEY_PREVIOUS`.
3. Restart. Every stored credential is re-encrypted with the new key; the log reports the
   count as `rekeyed`. In a cluster, give all nodes the new configuration and restart them
   together.
4. Remove `PHLOX_GW_SECRETS_KEY_PREVIOUS` and restart once more.

**If the key is lost**

The gateway refuses to start when a stored credential cannot be decrypted, and the error
names the provider and field. Restore the original key if you can. If it is gone, start
once with `PHLOX_GW_SECRETS_DISCARD_UNREADABLE=true`: the unreadable credentials are cleared
and listed in the log, everything else about each provider is kept, and you can enter the
credentials again in `Admin -> Providers`. Remove the variable afterwards.

**Upgrading from v0.1.0**

Existing plaintext credentials are encrypted on the first start of the new version; no
action is needed for a single node beyond backing up the generated key file. A cluster must
be given a shared key before it will start, and all nodes must be upgraded together,
because a node still running v0.1.0 cannot read encrypted credentials.

## Model Configuration

Create models in `Admin -> Models`.

Required fields:

- Provider.
- Upstream model ID.
- Route ID, or blank to default to `provider_id/model_id`.
- Input and output price in USD per 1 million tokens.

Recommended fields:

- Display name.
- Context window.
- Streaming support.
- Retry attempts and request timeout.
- Fallback routes and weighted routes for resilience or traffic splitting.

Pricing can be set to zero for free local models. Budgets only block priced models.

### Prompt Cache And Reasoning Tokens

Providers bill input tokens that were read from or written to a prompt cache at different
rates from ordinary input. Phlox-GW records these separately and prices them with two
optional per-model fields, both in USD per 1 million tokens:

| Field | Applies to | When left blank |
| --- | --- | --- |
| Cache read cost | Input tokens served from the provider's prompt cache | Claude models: 0.1 × the input price, or the lower rate listed below for newer models. All other models: the input price. |
| Cache write cost | Input tokens written to the prompt cache | Claude models: 1.25 × the input price. All other models: the input price. |

"Claude models" means models on `anthropic` and `azure-anthropic` providers, and Bedrock
models whose upstream model ID contains `anthropic.`. The Claude defaults follow
Anthropic's first-party rates as published in November 2026: cache writes at 1.25 × the
input price for the five-minute cache, and cache reads at 0.1 × the input price except for
these models, which are recognized by their upstream model ID:

| Upstream model ID contains | Default cache read rate |
| --- | --- |
| `claude-opus-5-5`, `claude-sonnet-5-5` | 0.05 × the input price |
| `claude-fable-5-1`, `claude-fable-5-2`, `claude-mythos-5-1`, `claude-mythos-5-2` | 0.025 × the input price |

The defaults are a starting point, not a price list. Set the fields explicitly whenever
accuracy matters, and always in these cases:

- An Azure AI Foundry deployment whose name does not contain the model ID, because the
  model cannot be recognized and the 0.1 × default applies.
- Bedrock and other partner platforms, which set their own prices.
- One-hour cache writes, which Anthropic bills at 2 × the input price.
- Any non-Claude model with a cached-input discount.
- A model released after this version of Phlox-GW.

Enter `0` to make cached tokens free; a blank field means "use the default".

How the ledger counts tokens:

- `input_tokens` is every input token, including cached ones, for every provider. Providers
  that report cached tokens separately from input (Anthropic and Bedrock) are normalized to
  this meaning.
- `cache_read_tokens` and `cache_write_tokens` are the cached portions of `input_tokens`.
- `reasoning_tokens` is the portion of `output_tokens` a model spent on reasoning. It is
  recorded for visibility and is billed at the output price as part of `output_tokens`.
- Cost is uncached input at the input price, plus cache reads and cache writes at their
  rates, plus output at the output price.

The cache and reasoning breakdown appears in `Admin -> Requests` and at the end of each row
in the request log CSV export. Clients receive the breakdown in the format of the endpoint
they called, including on routes translated to another provider protocol. The exception is
an Anthropic-format stream translated from an OpenAI-compatible or Bedrock route, which
reports output tokens only; the ledger still records the full breakdown.

Upgrading from v0.1.0: that release ignored cached tokens on Anthropic and Bedrock routes,
so those requests were under-counted and under-billed. Ledger rows written before the
upgrade are not recalculated. Because cached tokens now count as input, TPM limits on
those routes are reached sooner than before for cache-heavy clients such as coding agents.

## Playground

`Admin -> Playground` sends test chat messages through any enabled model route so
providers and models can be validated end to end from the dashboard, without minting an
API key. Pick a model route, optionally set a system prompt and max tokens, and send
messages. Responses show the provider, upstream model, HTTP status, latency, and token
counts. Failed exchanges stay visible in the transcript but are excluded from the
conversation history sent on later turns.

Playground requests use the same provider credentials and adapters as gateway traffic
(including Bedrock authentication methods), so a successful reply confirms the provider,
credentials, and route are working. Playground traffic bypasses API keys, budgets, rate
limits, and guardrails, and is not recorded in the usage ledger or request log. Each
playground call is recorded in the audit log as `playground.chat` with the model route,
status, and latency, but never message contents.

## Users, Keys, Budgets, And Limits

Users can mint and manage their own API keys from `API Keys`.

Administrators can:

- Create, disable, reset, and delete users.
- Create API keys for users.
- Rotate or revoke keys.
- Set per-key model allowlists.
- Set per-key monthly budget, RPM, and TPM limits.
- Set monthly user or department budgets.
- Set enterprise RPM and TPM limits scoped to user, department, provider, or model.

Rate limits use a rolling one-minute window. TPM counts every input and output token,
including input tokens served from a prompt cache. Both RPM and TPM count completed
requests, so the request that crosses a threshold can finish and the next one is blocked,
and requests that are still in flight are not yet counted.

Where the counts are kept depends on the deployment mode:

- `single-sqlite` and `single-postgres`: the gateway keeps the last minute of activity in
  memory, so checking a limit does not query the database. The counters are rebuilt from
  the usage ledger at startup, so limits keep counting across a restart.
- `cluster-postgres`: every node reads the last minute from the shared usage ledger, so a
  limit applies to the cluster as a whole. This costs one aggregate query per applicable
  limit on each request.

Budget checks happen before dispatch, but final cost is known after the provider responds.
The request that crosses a monthly budget can finish and the next priced request is
blocked.

## Monthly Chargeback Reporting

`Admin -> Budgets` opens with a monthly chargeback report for billing and cost recovery.
Pick a billing month (current month is the default; every month with ledger data is
selectable) to see spend grouped by department, with a per-user breakdown inside each
department. Department rows show requests, tokens, cost, the department budget with
utilization, and share of total spend; user rows show each member's usage and share of
their department. Click a department row to collapse or expand its user breakdown, or
use `Collapse all` for a department-level summary.

Department and username are captured on each ledger row at request time, so historical
months bill against the department a user belonged to when the spend happened, even if
they have since moved or been deleted. Department budget columns always reflect current
budget definitions.

**CSV export for finance.** The `Download CSV` button exports the selected month as flat
per-user rows suitable for pivoting or import into billing systems:

```text
month,department,user_id,username,requests,input_tokens,output_tokens,total_tokens,cost_usd,department_budget_usd
```

**API integration.** The same report is available as JSON for financial reporting
systems. Authenticate with an admin login to get a session token, then request the month:

```bash
TOKEN=$(curl -s -X POST http://127.0.0.1:8080/api/auth/login \
  -H 'Content-Type: application/json' \
  -d '{"username":"admin","password":"<password>"}' | jq -r .token)

curl -s http://127.0.0.1:8080/api/admin/chargeback?month=2026-06 \
  -H "Authorization: Bearer ${TOKEN}"
```

The response includes the period bounds, totals, per-department and per-user rollups,
and `available_months` listing every month with ledger data. Omit `month` for the
current month. `GET /api/admin/chargeback/export.csv?month=YYYY-MM` returns the CSV
form with the same authentication.

## Guardrail Policy

Configure guardrail policy in `Admin -> Guardrails`.

The first built-in detector supports:

- Email addresses.
- US-style phone numbers.
- Social Security numbers.
- Credit-card numbers, validated with Luhn checks.
- Common API key and token patterns.

Administrators can add custom regex patterns for organization-specific identifiers,
internal hostnames, project codes, secrets, or other local data classes. Custom regexes use
Go's RE2 syntax. Invalid regexes are rejected on save and in the preview tool. Each custom
pattern can be disabled, redacted with its own replacement text, or set to block.

Input policy actions:

- `off`: request content is not inspected.
- `redact`: matching values are replaced before provider dispatch.
- `block`: matching requests are rejected before provider dispatch.

Output policy actions:

- `off`: response content is not inspected.
- `redact`: matching values are replaced before the client receives the response.
- `block`: non-stream responses are replaced with a policy error after provider return.

When output action is `block`, streaming requests are rejected before dispatch. This keeps
hard blocking semantics clear because streamed bytes cannot be recalled after they are
written to the client.

Use the built-in preview panel to test unsaved policy changes against sample text. Preview
samples are inspected in memory and are not written to SQLite.

Guardrail inspection is in memory. Phlox-GW does not store prompt text, response text, or
tool contents by default.

## Linux systemd Example

Create a dedicated user and data directory:

```bash
sudo useradd --system --home /var/lib/phlox-gw --shell /usr/sbin/nologin phlox-gw
sudo mkdir -p /opt/phlox-gw /var/lib/phlox-gw
sudo cp phlox-gw /opt/phlox-gw/phlox-gw
sudo chown -R phlox-gw:phlox-gw /var/lib/phlox-gw
```

Create `/etc/phlox-gw.env`:

```text
PHLOX_GW_ADDR=127.0.0.1:8080
PHLOX_GW_DATA_DIR=/var/lib/phlox-gw
PHLOX_GW_SESSION_SECRET=<long-random-secret>
OPENAI_API_KEY=<optional>
ANTHROPIC_API_KEY=<optional>
AWS_PROFILE=<optional>
```

Create `/etc/systemd/system/phlox-gw.service`:

```ini
[Unit]
Description=Phlox-GW LLM Gateway
After=network-online.target
Wants=network-online.target

[Service]
User=phlox-gw
Group=phlox-gw
EnvironmentFile=/etc/phlox-gw.env
WorkingDirectory=/var/lib/phlox-gw
ExecStart=/opt/phlox-gw/phlox-gw
Restart=on-failure
RestartSec=5
NoNewPrivileges=true
PrivateTmp=true

[Install]
WantedBy=multi-user.target
```

Enable and start:

```bash
sudo systemctl daemon-reload
sudo systemctl enable --now phlox-gw
sudo systemctl status phlox-gw
```

## macOS LaunchAgent Sketch

For a user-level service, place the binary in a stable path and create a LaunchAgent plist
that sets the same environment variables. The most important settings are
`PHLOX_GW_DATA_DIR` and `PHLOX_GW_SESSION_SECRET`.

For development, running `./phlox-gw` directly is usually simpler.

## Windows Service Sketch

Phlox-GW runs as a normal console executable on Windows:

```powershell
$env:PHLOX_GW_ADDR="127.0.0.1:8080"
$env:PHLOX_GW_DATA_DIR="C:\ProgramData\Phlox-GW"
$env:PHLOX_GW_SESSION_SECRET="<long-random-secret>"
.\phlox-gw.exe
```

To run it as a service, use your organization's preferred Windows service wrapper or
service manager and configure the same environment variables.

## Reverse Proxy And TLS

Terminate TLS in front of Phlox-GW. A minimal Nginx location looks like:

```nginx
location / {
    proxy_pass http://127.0.0.1:8080;
    proxy_http_version 1.1;
    proxy_set_header Host $host;
    proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
    proxy_set_header X-Forwarded-Proto $scheme;
    proxy_buffering off;
}
```

`proxy_buffering off` is useful for streaming chat completions.

### Client Addresses Behind A Proxy

The audit log and request log record a client IP address for every event. Forwarding
headers are set by whoever sends the request, so Phlox-GW ignores `X-Forwarded-For` and
`X-Real-IP` unless the connection comes from an address listed in
`PHLOX_GW_TRUSTED_PROXIES`. With the default empty value the recorded address is always
the TCP peer, which behind a proxy is the proxy itself.

List every proxy and load balancer that connects to the gateway, as single addresses or
CIDR ranges:

```bash
# Nginx on the same host
export PHLOX_GW_TRUSTED_PROXIES="127.0.0.1 ::1"

# A load balancer subnet in front of a cluster
export PHLOX_GW_TRUSTED_PROXIES="10.20.0.0/24"
```

Resolution rules:

- If the peer is not trusted, forwarding headers are ignored and the peer address is
  recorded. The gateway logs one warning the first time this happens so a missing setting
  is easy to spot.
- If the peer is trusted, `X-Forwarded-For` is read from right to left. The first address
  that is not itself a trusted proxy is recorded. Anything to its left was supplied by that
  client and is not trusted.
- `X-Real-IP` is used only when a trusted proxy sends no `X-Forwarded-For`.
- A malformed or oversized header falls back to the last address that could be verified.

Configure the proxy to append to `X-Forwarded-For` as the Nginx example above does, and
do not list address ranges that clients can connect from. Trusting a range that includes
clients lets those clients choose the address recorded for them.

### Dashboard Sessions And Browser Security Headers

The dashboard keeps its session in a cookie named `phlox_gw_session`. The cookie is
`HttpOnly` and `SameSite=Lax`, lasts 12 hours, and is marked `Secure` when the request
arrived over HTTPS, either directly or as reported by `X-Forwarded-Proto: https` from the
proxy. Keep the `X-Forwarded-Proto` line from the Nginx example so the cookie is marked
`Secure` in production.

Requests authenticated by that cookie are rejected with `403` when they change state and
come from another origin. The check uses the browser's `Sec-Fetch-Site` header and falls
back to comparing `Origin` with `Host`, so the proxy must pass the original `Host` header
through, as the Nginx example does.

Scripts and integrations are unaffected: `POST /api/auth/login` still returns a `token`
that can be sent as `Authorization: Bearer <token>`, and bearer requests are not subject to
the cross-origin check. `POST /api/auth/logout` clears the dashboard cookie.

Dashboard and admin API responses carry these headers:

| Header | Value |
| --- | --- |
| `Content-Security-Policy` | Same-origin scripts, styles, images, fonts, and API calls only. Inline scripts are not allowed; inline style attributes are. Framing is denied. |
| `X-Frame-Options` | `DENY` |
| `X-Content-Type-Options` | `nosniff` (also sent on gateway API responses) |
| `Referrer-Policy` | `no-referrer` |
| `Cross-Origin-Opener-Policy` | `same-origin` |

`Strict-Transport-Security` is left to the TLS-terminating proxy.

Upgrading from v0.1.0: that release honored forwarding headers from any caller. A gateway
behind a proxy now records the proxy address until `PHLOX_GW_TRUSTED_PROXIES` is set.

When using OIDC behind a proxy, set `PHLOX_GW_OIDC_REDIRECT_URL` to the public HTTPS URL
if the derived callback URL does not match the identity provider registration.

## Backup And Restore

For simple deployments:

1. Stop Phlox-GW.
2. Copy `phlox-gw.db` to backup storage.
3. Start Phlox-GW.

Back up `phlox-gw-secrets.key` once, to a different location from the database backups.
It is needed to read provider credentials out of any restored database.

For higher uptime environments, use SQLite backup tooling appropriate for your platform.
Always test restore into a separate data directory before relying on a backup process.

Restore:

1. Stop Phlox-GW.
2. Replace `phlox-gw.db` in the configured data directory, and make sure the
   `phlox-gw-secrets.key` that was in use when the backup was taken is present.
3. Start Phlox-GW.
4. Check `/api/health` and sign in as an admin.

## Upgrade

1. Back up `phlox-gw.db` and, separately, `phlox-gw-secrets.key` if it exists.
2. Stop the running process.
3. Replace the binary.
4. Start the process.
5. Check logs and `/api/health`.

Schema migrations run during startup through the store initialization path.

## Health Check

```bash
curl -sS http://127.0.0.1:8080/api/health
```

Expected response:

```json
{
  "name": "phlox-gw",
  "status": "ok",
  "version": "v0.3.0",
  "time": "2026-06-24T00:00:00Z"
}
```

## Troubleshooting

### Browser Login Fails After Restart

Set a stable `PHLOX_GW_SESSION_SECRET`. The development secret is generated on startup.

### OIDC Callback Fails

Check:

- `PHLOX_GW_OIDC_ISSUER_URL`.
- Client ID and client secret.
- Redirect URI registered in the identity provider.
- Public callback URL when behind a reverse proxy.
- System clock on the gateway host.

### API Key Request Returns 401

Check:

- The `Authorization: Bearer <key>` header for OpenAI-compatible calls.
- The `x-api-key: <key>` or bearer header for Anthropic-compatible calls.
- Key active state, expiry, and owner active state.
- Whether the key was rotated and the client still has the old plaintext key.

### API Key Request Returns 403

Check model allowlists, route names, user status, and whether an admin disabled the
provider or model.

### API Key Request Returns 402

A user, department, or API-key monthly budget is exhausted for a priced model.

### API Key Request Returns 429

A key, user, department, provider, or model RPM/TPM limit is currently exceeded.

### Provider Is Marked Down

Repeated transport errors, 401/403, 429, or 5xx responses open a provider circuit for a
cooldown period. Check provider credentials, endpoint reachability, upstream quota, and
the provider's last error in the admin UI.

### Tokens Or Cost Are Zero

For providers that return usage metadata, check whether the upstream response includes it.
For OpenAI-compatible text calls that omit usage metadata, Phlox-GW estimates tokens in
memory for future requests. Older rows cannot be backfilled because prompt and response
content are not stored by default.
