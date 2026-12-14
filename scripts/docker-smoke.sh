#!/usr/bin/env bash
# Builds the Docker image (deploy/docker/Dockerfile) from the linux release archive for
# this machine's CPU, and checks that the container keeps its data in a named volume
# across a restart and across a new container. Needs a running Docker daemon.
#
# Usage: scripts/docker-smoke.sh <dist dir>
# Example: make release-snapshot && scripts/docker-smoke.sh dist
set -euo pipefail

dist=$1
root=$(cd "$(dirname "$0")/.." && pwd)
port=${SMOKE_PORT:-18080}
url="http://127.0.0.1:$port"
image=continua:smoke
volume=continua-smoke-$$
token=smoke-token-$$

case $(uname -m) in
  x86_64 | amd64) arch=amd64 ;;
  arm64 | aarch64) arch=arm64 ;;
  *) echo "docker-smoke: unsupported CPU $(uname -m)" >&2; exit 1 ;;
esac

context=$(mktemp -d)
tar -xzf "$(ls "$dist"/continua_*_linux_"$arch".tar.gz)" -C "$context" continua
docker build -f "$root/deploy/docker/Dockerfile" -t "$image" "$context"

container=""
cleanup() {
  if [ -n "$container" ]; then docker rm -f "$container"; fi
  docker volume rm -f "$volume"
}
trap cleanup EXIT

fail() {
  echo "docker-smoke: $*" >&2
  if [ -n "$container" ]; then docker logs "$container" >&2; fi
  exit 1
}

wait_healthy() {
  local status=000
  for _ in $(seq 1 30); do
    status=$(curl -sS -o "$context/health.json" -w '%{http_code}' "$url/api/health" || true)
    [ "$status" = 200 ] && return 0
    sleep 1
  done
  fail "GET /api/health answered $status"
}

start() {
  container=$(docker run -d -p "127.0.0.1:$port:8080" -v "$volume:/data" \
    -e CONTINUA_AUTH_TOKEN="$token" "$image")
  wait_healthy
}

has_trace() {
  curl -fsS -o "$context/traces.json" -H "Authorization: Bearer $token" "$url/api/traces" &&
    grep -q '"name":"docker-smoke"' "$context/traces.json"
}

start
curl -fsS -o "$context/index.html" "$url/" || fail "GET / failed"
grep -q '<title>Continua</title>' "$context/index.html" || fail "GET / did not return the UI"

curl -fsS -X POST "$url/v1/traces" \
  -H "Authorization: Bearer $token" -H 'Content-Type: application/json' \
  -d '{"resourceSpans":[{"scopeSpans":[{"spans":[{"traceId":"5b8efff798038103d269b633813fc60c","spanId":"eee19b7ec3c1b174","name":"docker-smoke","startTimeUnixNano":"1700000000000000000","endTimeUnixNano":"1700000001000000000"}]}]}]}' \
  || fail "POST /v1/traces failed"
has_trace || fail "the trace is not listed after ingest"

docker restart "$container"
wait_healthy
has_trace || fail "the trace is gone after a restart"

docker rm -f "$container"
container=""
start
has_trace || fail "the trace is gone in a new container on the same volume"

echo "docker-smoke: the image keeps its data in the named volume $volume"
