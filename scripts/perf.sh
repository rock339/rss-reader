#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")/.."

echo "== fetch + API latency gates =="
RUN_PERF=1 go test ./internal/server -run 'TestFetchThroughput100|TestAPILatency100k' -v

echo "== 100k memory gate =="
RUN_PERF=1 go test ./internal/store -run TestMemoryCeiling100k -v
