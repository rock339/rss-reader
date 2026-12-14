#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")/.."

go test ./internal/feed -bench BenchmarkParse1000Items -benchmem -benchtime=5x
go test ./internal/feed -bench BenchmarkReadabilityExtract -benchmem -benchtime=3x
go test ./internal/store -bench 'BenchmarkIngest|BenchmarkList' -benchmem -benchtime=3x
