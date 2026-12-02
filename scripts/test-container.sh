#!/usr/bin/env bash
# Runs a built Phlox-GW container image the way the documentation recommends
# (read-only root filesystem, no capabilities, a data volume) and checks that
# it starts, serves, persists its data, and stops cleanly.
#
# Usage: scripts/test-container.sh IMAGE
# Set CONTAINER_RUNTIME=podman to use Podman instead of Docker.
set -euo pipefail

IMAGE="${1:?usage: scripts/test-container.sh IMAGE}"
RUNTIME="${CONTAINER_RUNTIME:-docker}"
ROOT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
PORT="${PHLOX_GW_TEST_PORT:-18098}"
NAME="phlox-gw-container-test-$$"
VOLUME="phlox-gw-container-test-data-$$"
URL="http://127.0.0.1:$PORT"

cleanup() {
  "$RUNTIME" rm -f "$NAME" >/dev/null 2>&1 || true
  "$RUNTIME" volume rm -f "$VOLUME" >/dev/null 2>&1 || true
}
trap cleanup EXIT

fail() {
  echo "FAIL: $*" >&2
  echo "--- container logs ---" >&2
  "$RUNTIME" logs "$NAME" 2>&1 | tail -40 >&2 || true
  exit 1
}

wait_for_health() {
  for _ in $(seq 1 60); do
    if curl -fsS "$URL/health" >/dev/null 2>&1; then
      return 0
    fi
    sleep 0.5
  done
  fail "the gateway did not answer /health"
}

expected_version="$(tr -d '[:space:]' < "$ROOT_DIR/VERSION")"

echo "==> Dockerfile builds with the Go version in go.mod"
go_mod_version="$(awk '$1 == "go" { print $2; exit }' "$ROOT_DIR/go.mod")"
dockerfile_version="$(sed -n 's/^ARG GO_VERSION=//p' "$ROOT_DIR/Dockerfile" | head -1)"
[[ -n "$go_mod_version" && "$dockerfile_version" == "$go_mod_version" ]] ||
  { echo "FAIL: Dockerfile GO_VERSION is '$dockerfile_version' but go.mod requires '$go_mod_version'" >&2; exit 1; }

echo "==> Version"
version_output="$("$RUNTIME" run --rm "$IMAGE" --version)"
echo "$version_output"
[[ "$version_output" == "phlox-gw $expected_version"* ]] || fail "expected version $expected_version"

echo "==> Image runs as a non-root user"
image_user="$("$RUNTIME" image inspect "$IMAGE" --format '{{.Config.User}}')"
[[ "$image_user" == "65532:65532" ]] || fail "image user is '$image_user', expected 65532:65532"

echo "==> Start with a read-only root filesystem and no capabilities"
"$RUNTIME" run -d --name "$NAME" \
  -p "127.0.0.1:$PORT:8080" \
  -v "$VOLUME:/data" \
  --read-only --cap-drop=ALL --security-opt=no-new-privileges \
  "$IMAGE" >/dev/null
wait_for_health

health="$(curl -fsS "$URL/health")"
[[ "$health" == *"\"version\":\"$expected_version\""* ]] || fail "unexpected /health: $health"
[[ "$health" == *'"status":"ok"'* ]] || fail "unexpected /health: $health"
[[ "$(curl -fsS -o /dev/null -w '%{http_code}' "$URL/ready")" == "200" ]] || fail "/ready is not 200"
[[ "$(curl -fsS -o /dev/null -w '%{http_code}' "$URL/")" == "200" ]] || fail "the dashboard is not served"
curl -fsSI "$URL/" | grep -qi '^content-security-policy:' || fail "the dashboard has no Content-Security-Policy header"
[[ "$(curl -sS -o /dev/null -w '%{http_code}' "$URL/v1/models")" == "401" ]] || fail "/v1/models should require an API key"

logs="$("$RUNTIME" logs "$NAME" 2>&1)"
[[ "$logs" == *"FIRST-RUN ADMINISTRATOR"* ]] || fail "a new database should print the one-time administrator password"
[[ "$logs" == *"provider credential encryption enabled"* ]] || fail "credential encryption was not enabled"

echo "==> Restart keeps the database and the secrets key"
first_key_id="$(printf '%s\n' "$logs" | grep -o 'key_id=[0-9a-f]*' | head -1)"
"$RUNTIME" restart "$NAME" >/dev/null
wait_for_health
logs="$("$RUNTIME" logs "$NAME" 2>&1)"
passwords="$(printf '%s\n' "$logs" | grep -c 'FIRST-RUN ADMINISTRATOR' || true)"
[[ "$passwords" == "1" ]] || fail "the administrator password was printed $passwords times; the database was not kept"
key_ids="$(printf '%s\n' "$logs" | grep -o 'key_id=[0-9a-f]*' | sort -u | wc -l | tr -d ' ')"
[[ "$key_ids" == "1" && -n "$first_key_id" ]] || fail "the secrets key changed across a restart"

echo "==> Stops cleanly on SIGTERM"
"$RUNTIME" stop -t 15 "$NAME" >/dev/null
exit_code="$("$RUNTIME" inspect "$NAME" --format '{{.State.ExitCode}}')"
[[ "$exit_code" == "0" ]] || fail "exit code $exit_code after SIGTERM"

echo "Container image checks passed"
