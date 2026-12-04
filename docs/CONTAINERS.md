# Running Phlox-GW In Containers

Phlox-GW is published as a container image and has a Helm chart for Kubernetes. The image
holds the same single binary as the release downloads, so everything in the
[Operator Guide](OPERATIONS.md) applies; this guide covers what is specific to containers.

## The Image

```text
ghcr.io/robert-mcdermott/phlox-gw
```

| Tag | Meaning |
| --- | --- |
| `vX.Y.Z` | One release. Use this in production so upgrades are deliberate. |
| `latest` | The newest published stable release. It moves only when a release is published, never for prereleases. |

Images are published starting with v0.3.0, for `linux/amd64` and `linux/arm64`.

What is in it:

- The `phlox-gw` binary, CA certificates, and time zone data, on a distroless base. There
  is no shell and no package manager.
- It runs as the unprivileged user `65532`.
- It listens on `0.0.0.0:8080` and keeps its data in `/data`.

The image serves plain HTTP. Put a TLS-terminating reverse proxy or ingress in front of it,
and set `PHLOX_GW_TRUSTED_PROXIES` to that proxy's address so audit and request logs record
real client addresses.

## Verifying The Image And Chart

Releases after v0.3.0 sign the image and the Helm chart and record how the image was
built. No signing key is involved: the release workflow signs with a short-lived
certificate that names the workflow and the release tag, and the signature is recorded in
a public transparency log. Verifying confirms that the release workflow in this
repository produced the artifact, at that tag, and that it has not changed since.

With [Cosign](https://docs.sigstore.dev/cosign/system_config/installation/) 3 or newer,
check the image's signature. Replace `vX.Y.Z` in both places:

```bash
cosign verify ghcr.io/robert-mcdermott/phlox-gw:vX.Y.Z \
  --certificate-identity "https://github.com/robert-mcdermott/phlox-gw/.github/workflows/release.yml@refs/tags/vX.Y.Z" \
  --certificate-oidc-issuer "https://token.actions.githubusercontent.com"
```

The chart is signed the same way. Its version has no leading `v`, and the identity is the
same as the image's:

```bash
cosign verify ghcr.io/robert-mcdermott/charts/phlox-gw:X.Y.Z \
  --certificate-identity "https://github.com/robert-mcdermott/phlox-gw/.github/workflows/release.yml@refs/tags/vX.Y.Z" \
  --certificate-oidc-issuer "https://token.actions.githubusercontent.com"
```

Both commands print the digest that was verified. A tag can be moved and a digest cannot,
so to be sure that what you verified is what runs, deploy by that digest:
`ghcr.io/robert-mcdermott/phlox-gw@sha256:...` with Docker or Podman, or
`--set image.digest=sha256:...` with the chart.

The image also carries a build provenance attestation, which records the source commit
and the workflow run that built it. With the [GitHub CLI](https://cli.github.com/):

```bash
gh attestation verify oci://ghcr.io/robert-mcdermott/phlox-gw:vX.Y.Z \
  --repo robert-mcdermott/phlox-gw
```

The `latest` tag points at the same image as the newest release's tag, so it carries that
release's signature and attestation. v0.3.0 itself was published before signing was added
and has neither.

## Docker Or Podman

```bash
docker volume create phlox-gw-data

docker run -d --name phlox-gw \
  -p 127.0.0.1:8080:8080 \
  -v phlox-gw-data:/data \
  -e PHLOX_GW_SESSION_SECRET="$(openssl rand -base64 48)" \
  --read-only --cap-drop=ALL --security-opt=no-new-privileges \
  --restart unless-stopped \
  ghcr.io/robert-mcdermott/phlox-gw:latest
```

The one-time administrator password is printed when a new database first starts:

```bash
docker logs phlox-gw
```

Open `http://127.0.0.1:8080`, sign in as `admin`, and choose a permanent password.

Notes on the command:

- `-p 127.0.0.1:8080:8080` publishes the port on the host's loopback address only. Publish
  it more widely only behind TLS.
- `--read-only`, `--cap-drop=ALL`, and `--security-opt=no-new-privileges` are optional
  hardening. The gateway writes only to `/data`.
- Keep `PHLOX_GW_SESSION_SECRET` stable across restarts, for example from an env file or
  your secret manager. The example generates a new one, which signs everyone out when the
  container is recreated.
- Pass provider API keys as environment variables and reference them by name in
  `Admin -> Providers`, or enter them in the dashboard, where they are encrypted before
  they are stored.

Every `PHLOX_GW_*` setting in the [Operator Guide](OPERATIONS.md#environment-variables)
works as an environment variable on the container.

### Docker Compose

[`deploy/compose/compose.yaml`](../deploy/compose/compose.yaml) runs the same thing with
the same hardening:

```bash
export PHLOX_GW_SESSION_SECRET="$(openssl rand -base64 48)"
docker compose -f deploy/compose/compose.yaml up -d
docker compose -f deploy/compose/compose.yaml logs phlox-gw
```

### The Data Volume

`/data` holds:

| File | What it is |
| --- | --- |
| `phlox-gw.db` and its `-wal` and `-shm` files | The SQLite database, when SQLite is the backend. |
| `phlox-gw-secrets.key` | The key that encrypts stored provider credentials, when `PHLOX_GW_SECRETS_KEY` is not set. |
| `phlox-gw-signing-key.json` | The key that signs configuration exports. |

Back up the volume, and keep a second copy of `phlox-gw-secrets.key` somewhere other than
the database backups. Without that key, stored provider credentials cannot be read. To
keep the key out of the volume, set `PHLOX_GW_SECRETS_KEY` to a value from your secret
manager before entering any provider credentials. See
[Provider Credential Encryption](OPERATIONS.md#provider-credential-encryption).

A container without a volume at `/data` loses its database when it is removed.

### Postgres

Set `PHLOX_GW_DATABASE_URL` to use Postgres instead of SQLite. The data volume is then
needed only for the key files:

```bash
docker run -d --name phlox-gw \
  -p 127.0.0.1:8080:8080 \
  -v phlox-gw-data:/data \
  -e PHLOX_GW_SESSION_SECRET="<long-random-secret>" \
  -e PHLOX_GW_DATABASE_URL="postgres://phlox_gw:<password>@db.example.com:5432/phlox_gw?sslmode=require" \
  ghcr.io/robert-mcdermott/phlox-gw:latest
```

### Upgrading

1. Read the release's upgrade notes in the [changelog](../CHANGELOG.md).
2. Back up the data volume or the Postgres database.
3. Recreate the container from the new image tag with the same volume and environment.

Database migrations run at startup. On `SIGTERM` the gateway stops accepting new
connections and gives in-flight requests, including streams, 10 seconds to finish. Set
`PHLOX_GW_SHUTDOWN_TIMEOUT` (for example `60s`) to allow longer, and give the container
runtime a stop timeout at least that long, such as `docker stop -t 70`.

### Building The Image Yourself

```bash
docker build \
  --build-arg COMMIT="$(git rev-parse --short=12 HEAD)" \
  --build-arg BUILD_DATE="$(date -u +%Y-%m-%dT%H:%M:%SZ)" \
  -t phlox-gw:local .

scripts/test-container.sh phlox-gw:local
```

The version comes from the repository's `VERSION` file. `scripts/test-container.sh` starts
the image the way this guide recommends and checks that it serves, keeps its data across a
restart, and stops cleanly. Set `CONTAINER_RUNTIME=podman` to use Podman.

## Kubernetes With Helm

Each release after v0.3.0 publishes the chart to the GitHub Container Registry, next to
the image:

```text
oci://ghcr.io/robert-mcdermott/charts/phlox-gw
```

The chart's version is the release version without the leading `v`: release `vX.Y.Z` is
chart version `X.Y.Z`, and it deploys image tag `vX.Y.Z` by default. Helm 3.8 or newer
installs it directly, with nothing to add or clone first:

```bash
helm install phlox-gw oci://ghcr.io/robert-mcdermott/charts/phlox-gw \
  --version X.Y.Z \
  --namespace llm --create-namespace \
  --set secrets.sessionSecret="$(openssl rand -base64 48)" \
  --set secrets.secretsKey="$(openssl rand -base64 32)"
```

The examples below use `deploy/helm/phlox-gw`, the chart's path in a checkout of the
repository. With the published chart, put
`oci://ghcr.io/robert-mcdermott/charts/phlox-gw --version X.Y.Z` in its place. To run
v0.3.0, or a chart you have changed, install from a checkout of the release tag:

```bash
git clone --branch v0.3.0 https://github.com/robert-mcdermott/phlox-gw.git
cd phlox-gw

helm install phlox-gw deploy/helm/phlox-gw \
  --namespace llm --create-namespace \
  --set secrets.sessionSecret="$(openssl rand -base64 48)" \
  --set secrets.secretsKey="$(openssl rand -base64 32)"
```

Keep a copy of the `secretsKey` value outside the cluster. Stored provider credentials
cannot be read without it.

The chart prints how to read the one-time administrator password from the pod's log and
how to reach the dashboard.

### Deployment Modes

`deploymentMode` selects how data is stored, matching the gateway's own modes:

| `deploymentMode` | Pods | Storage |
| --- | --- | --- |
| `single-sqlite` (default) | Exactly 1 | SQLite on a persistent volume. Rollouts stop the old pod before starting the new one. |
| `single-postgres` | Exactly 1 | Postgres, from `secrets.databaseUrl`. |
| `cluster-postgres` | `replicaCount` | Postgres shared by every pod. Rolling updates with no unavailable pods. |

A highly available install:

```bash
helm install phlox-gw deploy/helm/phlox-gw \
  --namespace llm --create-namespace \
  --set deploymentMode=cluster-postgres \
  --set replicaCount=3 \
  --set secrets.sessionSecret="$(openssl rand -base64 48)" \
  --set secrets.secretsKey="$(openssl rand -base64 32)" \
  --set secrets.databaseUrl="postgres://phlox_gw:<password>@postgres.db.svc:5432/phlox_gw?sslmode=require"
```

The chart refuses to render combinations that cannot work, such as several replicas on
SQLite or a Postgres mode without a database URL.

### Secrets

The gateway needs up to three secret values:

| Value | Secret key | Required |
| --- | --- | --- |
| `secrets.sessionSecret` | `session-secret` | Always |
| `secrets.secretsKey` | `secrets-key` | Always |
| `secrets.databaseUrl` | `database-url` | Postgres modes |

Passing them with `--set` puts them in your shell history and in the Helm release. For
anything beyond a trial, create the Secret yourself, for example with your secret
operator, and name it:

```bash
kubectl create secret generic phlox-gw-secrets --namespace llm \
  --from-literal=session-secret="$(openssl rand -base64 48)" \
  --from-literal=secrets-key="$(openssl rand -base64 32)"

helm install phlox-gw deploy/helm/phlox-gw --namespace llm \
  --set existingSecret=phlox-gw-secrets
```

Provider API keys can be supplied as environment variables through `extraEnv` or
`extraEnvFrom` and referenced by name in `Admin -> Providers`:

```yaml
extraEnv:
  - name: OPENAI_API_KEY
    valueFrom:
      secretKeyRef:
        name: llm-provider-keys
        key: openai
```

### Ingress

```yaml
ingress:
  enabled: true
  className: nginx
  annotations:
    nginx.ingress.kubernetes.io/proxy-buffering: "off"
    nginx.ingress.kubernetes.io/proxy-read-timeout: "600"
  hosts:
    - host: llm.example.com
  tls:
    - secretName: llm-example-com-tls
      hosts:
        - llm.example.com

trustedProxies: "10.42.0.0/16"
```

- Turn response buffering off in the ingress controller, or streaming responses arrive
  all at once. The annotations above are for ingress-nginx; other controllers have their
  own settings.
- Raise the read timeout above your longest expected model response.
- Set `trustedProxies` to the address range your ingress controller's pods connect from.

### What The Chart Sets Up

- A Deployment whose pods run as a non-root user with a read-only root filesystem, no
  capabilities, and the default seccomp profile.
- Startup and liveness probes on `/health` and a readiness probe on `/ready`, which in
  cluster mode also checks the database and the node's heartbeat.
- A Service, an optional Ingress, a ServiceAccount with no API token mounted, and, unless
  you supply one, a Secret.
- In the single-node modes, a PersistentVolumeClaim that is kept when the release is
  uninstalled.
- `PHLOX_GW_INSTANCE_ID` set to the pod name in cluster mode.
- A 30 second shutdown timeout (`shutdownTimeout`) so in-flight requests can finish
  during a rollout, with `terminationGracePeriodSeconds` above it.

See [`values.yaml`](../deploy/helm/phlox-gw/values.yaml) for every setting, including
resources, scheduling, metrics, and persistence.

### Upgrading

With the published chart, name the new version:

```bash
helm upgrade phlox-gw oci://ghcr.io/robert-mcdermott/charts/phlox-gw \
  --version X.Y.Z --namespace llm --reuse-values
```

From a checkout, check out the new release tag first:

```bash
git fetch --tags && git checkout vX.Y.Z
helm upgrade phlox-gw deploy/helm/phlox-gw --namespace llm --reuse-values
```

Read the release's upgrade notes first and back up the database. In cluster mode pods are
replaced one at a time; when a release says all nodes must be upgraded together, scale to
one replica, upgrade, and scale back up.

### Limitations

- The chart is published as an OCI artifact only. There is no classic `helm repo add`
  chart repository.
- In cluster mode each pod generates its own configuration-export signing key, so a
  signed export verifies only against, and can be imported only by, the pod that produced
  it. If you rely on signed exports, mount a shared key file with `extraVolumes` and
  `extraVolumeMounts` and point `PHLOX_GW_CONFIG_SIGNING_KEY_FILE` at it through
  `extraEnv`. To accept exports from another gateway, set `PHLOX_GW_CONFIG_TRUSTED_KEYS`
  through `extraEnv`.
- The image has no shell, so `kubectl exec` and `kubectl cp` do not work against it. Use
  `kubectl logs`, the dashboard, and the `/health` and `/ready` endpoints to inspect it.
- The chart does not deploy Postgres. Use a managed database or an operator.
