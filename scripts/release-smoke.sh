#!/usr/bin/env bash
# Smoke-tests one release archive from a GoReleaser dist directory: checks it against the
# checksum file, unpacks it, starts the binary with an empty CONTINUA_HOME and no
# database, and checks GET /api/health, which must report the binary's version, and the
# embedded UI at /.
#
# Usage: scripts/release-smoke.sh <dist dir> <os>_<arch>
# Example: make release-snapshot && scripts/release-smoke.sh dist darwin_arm64
set -euo pipefail

dist=$1
target=$2
port=${SMOKE_PORT:-18080}
url="http://127.0.0.1:$port"

archive=$(ls "$dist"/continua_*_"$target".tar.gz)
name=$(basename "$archive")

want=$(awk -v f="$name" '$2 == f { print $1 }' "$dist"/continua_*_checksums.txt)
case $(uname -s) in
  Darwin) got=$(shasum -a 256 "$archive" | cut -d' ' -f1) ;;
  *) got=$(sha256sum "$archive" | cut -d' ' -f1) ;;
esac
if [ -z "$want" ] || [ "$want" != "$got" ]; then
  echo "smoke: $name does not match the checksum file (want '$want', got '$got')" >&2
  exit 1
fi

work=$(mktemp -d)
tar -xzf "$archive" -C "$work"
"$work/continua" version
# `continua version` prints "continua <version> (commit: ..., built: ...)".
version=$("$work/continua" version | cut -d' ' -f2)

# The default store: SQLite in CONTINUA_HOME, on the default loopback bind.
unset DATABASE_URL CONTINUA_AUTH_TOKEN HOST
export CONTINUA_HOME="$work/home" PORT="$port"
"$work/continua" > "$work/server.log" 2>&1 &
pid=$!
trap 'kill "$pid" || true' EXIT

fail() {
  echo "smoke: $*" >&2
  cat "$work/server.log" >&2
  exit 1
}

status=000
for _ in $(seq 1 30); do
  kill -0 "$pid" || fail "the server exited"
  status=$(curl -sS -o "$work/health.json" -w '%{http_code}' "$url/api/health" || true)
  [ "$status" = 200 ] && break
  sleep 1
done
[ "$status" = 200 ] || fail "GET /api/health answered $status"
grep -q '"status":"ok"' "$work/health.json" || fail "unexpected health body: $(cat "$work/health.json")"
grep -qF "\"version\":\"$version\"" "$work/health.json" ||
  fail "GET /api/health does not report version $version: $(cat "$work/health.json")"

curl -fsS -o "$work/index.html" "$url/" || fail "GET / failed"
grep -q '<title>Continua</title>' "$work/index.html" || fail "GET / did not return the UI"
script=$(grep -o '/assets/index-[^"]*\.js' "$work/index.html" | head -n 1)
[ -n "$script" ] || fail "the UI page names no script"
curl -fsS -o "$work/app.js" "$url$script" || fail "GET $script failed"

[ -f "$CONTINUA_HOME/continua.db" ] || fail "no $CONTINUA_HOME/continua.db"

echo "smoke: $name serves /api/health and the UI ($(wc -c < "$work/continua" | tr -d ' ') byte binary)"
