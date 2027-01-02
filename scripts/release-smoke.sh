#!/usr/bin/env bash
# Smoke-tests one release archive from a GoReleaser dist directory: checks it against the
# checksum file, unpacks it, and starts the binary with scripts/serve-smoke.sh.
#
# Usage: scripts/release-smoke.sh <dist dir> <os>_<arch>
# Example: make release-snapshot && scripts/release-smoke.sh dist darwin_arm64
set -euo pipefail

dist=$1
target=$2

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
"$(dirname "$0")/serve-smoke.sh" "$work/continua"

echo "smoke: $name is good ($(wc -c < "$work/continua" | tr -d ' ') byte binary)"
