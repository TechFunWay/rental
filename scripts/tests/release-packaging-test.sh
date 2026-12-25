#!/bin/bash
set -euo pipefail

ROOT_DIR="$(cd "$(dirname "$0")/../.." && pwd)"
cd "$ROOT_DIR"
TMP_DIR=$(mktemp -d)
trap 'rm -rf "$TMP_DIR"' EXIT

fail() {
  echo "FAIL: $*" >&2
  exit 1
}

assert_contains() {
  local file=$1 pattern=$2
  grep -q -e "$pattern" "$file" || fail "$file 缺少 $pattern"
}

mkdir -p "$TMP_DIR/packaging"
bash scripts/build-all.sh --packaging-self-test "$TMP_DIR/packaging"

for file in scripts/build-all.sh scripts/build-fnpack.sh scripts/build-docker-multi.sh Dockerfile; do
  builds=$(grep -c 'go build' "$file" || true)
  trimpaths=$(grep -c 'go build -trimpath' "$file" || true)
  [ "$builds" -eq "$trimpaths" ] || fail "$file 有 go build 未带 -trimpath"
done

assert_contains scripts/build-all.sh 'LABEL="${GOOS/darwin/macos}"'
assert_contains scripts/build-all.sh 'tar --uid 0 --gid 0 --uname root --gname root'
assert_contains scripts/build-all.sh 'sanitize_zip_metadata'
assert_contains scripts/build-all.sh 'write_sha256sums'
assert_contains scripts/build-fnpack.sh 'write_sha256sums'
assert_contains scripts/build-docker-multi.sh 'write_sha256sums'
assert_contains scripts/build-all.sh 'techfunways/rental:v${VERSION}'

# 2026-12-16 起默认数据目录改为 compose 同级的 ./data 相对绑定，不再默认用命名卷
for file in deploy/docker-compose.yml deploy/docker-compose.version.yml deploy/docker-compose.latest.yml; do
  assert_contains "$file" './data:/app/data'
  if grep -q 'name: techfunway-rental-data' "$file"; then
    fail "$file 仍默认使用旧命名卷 techfunway-rental-data，应改为 ./data:/app/data"
  fi
done

VERSION="$(cat VERSION | tr -d '\n')"
VERSION="${VERSION#v}"
assert_contains deploy/docker-compose.version.yml "image: techfunways/rental:v${VERSION}"
assert_contains deploy/docker-compose.latest.yml 'com.centurylinklabs.watchtower.lifecycle.pre-update: /usr/local/bin/watchtower-backup'
assert_contains deploy/docker-compose.latest.yml '--enable-lifecycle-hooks'

assert_contains Dockerfile 'CGO_ENABLED=1 GOOS=linux go build -trimpath'
assert_contains Dockerfile 'COPY --from=backend-builder /tmp/watchtower-backup /usr/local/bin/watchtower-backup'
assert_contains scripts/build-docker-multi.sh 'CGO_ENABLED=1 GOOS=linux GOARCH="$arch"'
assert_contains scripts/build-docker-multi.sh 'watchtower-backup /usr/local/bin/watchtower-backup'

echo "RELEASE_PACKAGING_TEST_PASS"
