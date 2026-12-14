#!/bin/bash
set -e

make generate > /dev/null 2>&1

exec "$(dirname "$0")/check-clean-tree.sh" "make generate"
