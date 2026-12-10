#!/bin/bash
set -e

pnpm install --frozen-lockfile
make build

echo "✅ Build complete: bin/continua"
