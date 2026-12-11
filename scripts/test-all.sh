#!/usr/bin/env bash
set -euo pipefail

ROOT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$ROOT_DIR/server"

export CGO_ENABLED=1
export GOTOOLCHAIN="${GOTOOLCHAIN:-go1.26.11}"
export GOPROXY="${GOPROXY:-https://goproxy.cn,direct}"
export GOCACHE="${GOCACHE:-${ROOT_DIR}/tmp/go-build-cache}"

go test ./... -count=1
go test -count=1 ../scripts/watchtower-backup.go ../scripts/watchtower-backup_test.go
bash ../scripts/tests/fnos-lifecycle-test.sh
bash ../scripts/tests/fnos-start-readiness-test.sh
bash ../scripts/tests/release-packaging-test.sh
bash ../scripts/tests/watchtower-backup-image-test.sh
