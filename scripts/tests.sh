#!/bin/sh
set -eu
pattern=${1:-.}
if [ -n "${TEST_DATABASE_URL:-}" ]; then
    exec go test -race -count=1 -v -run "$pattern" ./...
fi
project="replay-test-$$"
cleanup() { docker compose -p "$project" -f compose.test.yaml down -v >/dev/null; }
trap cleanup EXIT
docker compose -p "$project" -f compose.test.yaml run --rm tests go test -race -count=1 -v -run "$pattern" ./...
