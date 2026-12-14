#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")/.."

echo "== Web tests (outbox + Vitest components) =="
(cd web && npm test)

echo "== Go tests (fast) =="
go test ./... -short

echo "== go vet =="
go vet ./...

if command -v golangci-lint >/dev/null 2>&1; then
  echo "== golangci-lint =="
  golangci-lint run --timeout 3m
else
  echo "golangci-lint not found; install it before merging" >&2
  exit 1
fi
