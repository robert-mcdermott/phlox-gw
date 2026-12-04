#!/usr/bin/env bash
# Lints the Helm chart, renders it for each deployment mode, checking the
# parts that matter for a working gateway and that bad values are rejected,
# and packages it the way a release publishes it.
# Requires helm 3 or newer.
set -euo pipefail

ROOT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
CHART="$ROOT_DIR/deploy/helm/phlox-gw"
WORK="$(mktemp -d)"
trap 'rm -rf "$WORK"' EXIT

fail() {
  echo "FAIL: $*" >&2
  exit 1
}

# render NAME [helm template arguments...] writes the manifests to $WORK/NAME.yaml.
render() {
  local name="$1"
  shift
  helm template gw "$CHART" --namespace llm "$@" > "$WORK/$name.yaml" ||
    fail "$name did not render"
}

expect() {
  local name="$1" pattern="$2"
  grep -Eq -- "$pattern" "$WORK/$name.yaml" || fail "$name: expected to find: $pattern"
}

refuse() {
  local name="$1" pattern="$2"
  if grep -Eq -- "$pattern" "$WORK/$name.yaml"; then
    fail "$name: did not expect to find: $pattern"
  fi
}

# must_fail DESCRIPTION MESSAGE [helm template arguments...]
must_fail() {
  local description="$1" message="$2"
  shift 2
  local output
  if output="$(helm template gw "$CHART" "$@" 2>&1)"; then
    fail "$description: rendering should have failed"
  fi
  [[ "$output" == *"$message"* ]] || fail "$description: expected the error to mention '$message', got: $output"
}

SECRETS=(--set secrets.sessionSecret=test-session-secret --set secrets.secretsKey=dGVzdC1zZWNyZXRzLWtleS0zMi1ieXRlcy1sb25nISE=)
VERSION="$(tr -d '[:space:]' < "$ROOT_DIR/VERSION")"

echo "==> Chart version matches VERSION"
app_version="$(awk '$1 == "appVersion:" { gsub(/"/, "", $2); print $2 }' "$CHART/Chart.yaml")"
[[ "$app_version" == "$VERSION" ]] || fail "Chart.yaml appVersion is $app_version but VERSION is $VERSION"
chart_version="$(awk '$1 == "version:" { gsub(/"/, "", $2); print $2 }' "$CHART/Chart.yaml")"
[[ "$chart_version" == "${VERSION#v}" ]] ||
  fail "Chart.yaml version is $chart_version but VERSION is $VERSION; the chart version must be ${VERSION#v}"

echo "==> Lint"
helm lint "$CHART" "${SECRETS[@]}" >/dev/null || fail "helm lint reported problems"

echo "==> single-sqlite (the default)"
render sqlite "${SECRETS[@]}"
expect sqlite "image: \"ghcr.io/robert-mcdermott/phlox-gw:$VERSION\""
expect sqlite 'kind: PersistentVolumeClaim'
expect sqlite 'type: Recreate'
expect sqlite 'replicas: 1'
expect sqlite 'value: "single-sqlite"'
expect sqlite 'claimName: gw-phlox-gw'
expect sqlite 'readOnlyRootFilesystem: true'
expect sqlite 'runAsNonRoot: true'
expect sqlite 'path: /ready'
expect sqlite 'key: session-secret'
expect sqlite 'key: secrets-key'
expect sqlite 'PHLOX_GW_SHUTDOWN_TIMEOUT'
refuse sqlite 'PHLOX_GW_DATABASE_URL'
refuse sqlite 'PHLOX_GW_INSTANCE_ID'
refuse sqlite 'kind: Ingress'

echo "==> single-postgres"
render postgres "${SECRETS[@]}" --set deploymentMode=single-postgres \
  --set secrets.databaseUrl='postgres://gw:pw@db:5432/gw?sslmode=require'
expect postgres 'PHLOX_GW_DATABASE_URL'
expect postgres 'key: database-url'
expect postgres 'type: Recreate'

echo "==> cluster-postgres"
render cluster "${SECRETS[@]}" --set deploymentMode=cluster-postgres --set replicaCount=3 \
  --set secrets.databaseUrl='postgres://gw:pw@db:5432/gw?sslmode=require' \
  --set trustedProxies=10.42.0.0/16 --set metrics.enabled=true \
  --set ingress.enabled=true --set ingress.className=nginx \
  --set 'ingress.hosts[0].host=llm.example.com'
expect cluster 'replicas: 3'
expect cluster 'type: RollingUpdate'
expect cluster 'emptyDir: \{\}'
expect cluster 'PHLOX_GW_INSTANCE_ID'
expect cluster 'fieldPath: metadata.name'
expect cluster 'value: "10.42.0.0/16"'
expect cluster 'PHLOX_GW_METRICS_ENABLED'
expect cluster 'kind: Ingress'
expect cluster 'host: "llm.example.com"'
expect cluster 'ingressClassName: "nginx"'
refuse cluster 'kind: PersistentVolumeClaim'

echo "==> An existing Secret and an existing claim"
render existing --set existingSecret=my-gateway-secret --set persistence.existingClaim=my-data
expect existing 'name: my-gateway-secret'
expect existing 'claimName: my-data'
refuse existing 'kind: Secret'
refuse existing 'kind: PersistentVolumeClaim'
refuse existing 'checksum/secret'

echo "==> An image pinned by digest"
DIGEST="sha256:0000000000000000000000000000000000000000000000000000000000000000"
render digest "${SECRETS[@]}" --set image.digest="$DIGEST" --set image.tag=ignored
expect digest "image: \"ghcr.io/robert-mcdermott/phlox-gw@$DIGEST\""
refuse digest 'phlox-gw:ignored'

echo "==> Values that cannot work are rejected"
must_fail "no session secret" "secrets.sessionSecret" --set secrets.secretsKey=x
must_fail "no secrets key" "secrets.secretsKey" --set secrets.sessionSecret=x
must_fail "several replicas on sqlite" "cluster-postgres" "${SECRETS[@]}" --set replicaCount=2
must_fail "postgres without a database URL" "secrets.databaseUrl" "${SECRETS[@]}" --set deploymentMode=single-postgres
must_fail "unknown deployment mode" "deploymentMode must be one of" "${SECRETS[@]}" --set deploymentMode=sqlite

echo "==> Package"
helm package "$CHART" --destination "$WORK/package" >/dev/null || fail "helm package failed"
PACKAGE="$WORK/package/phlox-gw-${VERSION#v}.tgz"
[[ -s "$PACKAGE" ]] || fail "expected helm package to write $(basename "$PACKAGE")"
helm show chart "$PACKAGE" > "$WORK/packaged-chart.yaml" || fail "the packaged chart could not be read"
expect packaged-chart "^version: ${VERSION#v}\$"
expect packaged-chart "^appVersion: \"?$VERSION\"?\$"
helm template gw "$PACKAGE" --namespace llm "${SECRETS[@]}" > "$WORK/packaged.yaml" ||
  fail "the packaged chart did not render"
expect packaged "image: \"ghcr.io/robert-mcdermott/phlox-gw:$VERSION\""

echo "Helm chart checks passed"
