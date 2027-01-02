#!/usr/bin/env bash
# Installs continua with `go install` from a release tag, with an empty module cache, and
# checks with scripts/serve-smoke.sh that the binary names the version of the tag and serves
# the web UI.
#
# Usage: scripts/go-install-smoke.sh <tag> [local|github]
#   local   (default) takes the tag from this repository, so it works before the tag is pushed
#   github  takes it from GitHub, as a user's `go install` does
#
# It never asks the public Go module proxy or checksum database for this module: they keep
# the first contents of a version that they see for good.
set -euo pipefail

tag=$1
from=${2:-local}
root=$(cd "$(dirname "$0")/.." && pwd)
module=$(sed -n 's/^module //p' "$root/go.mod")

work=$(mktemp -d)
# Go makes the files of its module cache read-only.
trap 'chmod -R u+w "$work" && rm -rf "$work"' EXIT

export GOMODCACHE="$work/mod" GOBIN="$work/bin" GOPRIVATE="$module" GOWORK=off GOFLAGS=
if [ "$from" = local ]; then
  repository=$(git -C "$root" rev-parse --path-format=absolute --git-common-dir)
  export GIT_CONFIG_COUNT=1
  export GIT_CONFIG_KEY_0="url.file://$repository.insteadOf"
  export GIT_CONFIG_VALUE_0="https://$module"
fi

# Outside of the repository, as a user runs it.
cd "$work"
go install "$module/cmd/continua@$tag"

want=${tag#v}
got=$("$GOBIN/continua" version | cut -d' ' -f2)
if [ "$got" != "$want" ]; then
  echo "smoke: the binary from go install says version $got, not $want" >&2
  exit 1
fi
"$root/scripts/serve-smoke.sh" "$GOBIN/continua"
