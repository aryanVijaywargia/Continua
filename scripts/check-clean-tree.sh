#!/bin/bash
# Fail when the working tree has changed or new files that git does not ignore.
# Usage: scripts/check-clean-tree.sh "<the step that just ran>"
# CI runs it after make generate, the tests and make build (#435).
set -euo pipefail

step="${1:-the last step}"
status="$(git status --porcelain)"
if [[ -n "$status" ]]; then
    echo "❌ $step changed or created files that git does not ignore:"
    echo "$status"
    git diff
    exit 1
fi

echo "✓ $step left the tree clean"
