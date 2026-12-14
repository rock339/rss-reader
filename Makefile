.PHONY: web build run test test-all lint bench perf clean quickstart

web:
	cd web && npm ci && npm run build

build: web
	go build -o bin/rssd ./cmd/rssd

run: build
	./bin/rssd

quickstart:
	./scripts/quickstart.sh

web/node_modules:
	cd web && npm ci

web-test: web/node_modules
	cd web && npm test

test: web-test
	go test ./... -short

test-all: web-test
	go test ./...

lint:
	golangci-lint run --timeout 3m

bench:
	go test ./internal/feed -bench BenchmarkParse1000Items -benchmem -benchtime=5x
	go test ./internal/store -bench 'BenchmarkIngest|BenchmarkList' -benchmem -benchtime=3x

# Performance acceptance gates. These seed 100k rows and are intentionally
# opt-in so the fast unit suite stays fast.
perf:
	RUN_PERF=1 go test ./internal/server -run 'TestFetchThroughput100|TestAPILatency100k' -v
	RUN_PERF=1 go test ./internal/store -run TestMemoryCeiling100k -v

clean:
	rm -rf bin data web/node_modules
