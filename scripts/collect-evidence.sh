#!/usr/bin/env bash
set -euo pipefail

ROOT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$ROOT_DIR"
VERSION="$(cat VERSION | tr -d '\n')"
OUT_DIR="${1:-$ROOT_DIR/tmp/evidence/v$VERSION}"
mkdir -p "$OUT_DIR"

HEAD="$(git rev-parse HEAD)"
BRANCH="$(git branch --show-current || true)"
DIRTY=false
[ -n "$(git status --porcelain)" ] && DIRTY=true
# macOS 默认没有 GNU sha256sum，退回系统自带的 shasum -a 256（Linux 两个都可用）。
if command -v sha256sum >/dev/null 2>&1; then HASH_CMD="sha256sum"; else HASH_CMD="shasum -a 256"; fi
DIFF_SHA="$(git diff --binary | $HASH_CMD | awk '{print $1}')"
STATUS_SHA="$(git status --porcelain | $HASH_CMD | awk '{print $1}')"
WORKTREE_SHA="$(python3 - <<'PY'
import hashlib, subprocess
h=hashlib.sha256()
h.update(subprocess.check_output(['git','diff','--binary']))
paths=[p for p in subprocess.check_output(['git','ls-files','--others','--exclude-standard','-z']).split(b'\0') if p]
for raw in paths:
    path=raw.decode('utf-8', 'surrogateescape')
    h.update(raw+b'\0')
    with open(path,'rb') as f:
        for chunk in iter(lambda:f.read(1024*1024),b''):
            h.update(chunk)
print(h.hexdigest())
PY
)"
UNTRACKED_COUNT="$(git ls-files --others --exclude-standard | wc -l | tr -d ' ')"

{
  printf '{\n'
  printf '  "version": "%s",\n' "$VERSION"
  printf '  "git_head": "%s",\n' "$HEAD"
  printf '  "git_branch": "%s",\n' "$BRANCH"
  printf '  "dirty": %s,\n' "$DIRTY"
  printf '  "worktree_diff_sha256": "%s",\n' "$DIFF_SHA"
  printf '  "worktree_content_sha256": "%s",\n' "$WORKTREE_SHA"
  printf '  "untracked_files": %s,\n' "$UNTRACKED_COUNT"
  printf '  "status_sha256": "%s",\n' "$STATUS_SHA"
  printf '  "collected_at": "%s",\n' "$(date -u +%Y-%m-%dT%H:%M:%SZ)"
  for artifact in release/v"$VERSION"/*.fpk release/v"$VERSION"/*.tar.gz release/v"$VERSION"/*.zip release/v"$VERSION"/*.oci.tar; do
    [ -f "$artifact" ] || continue
    printf '  "artifact_%s_sha256": "%s",\n' "$(basename "$artifact" | sed 's/[^A-Za-z0-9]/_/g')" "$(shasum -a 256 "$artifact" | awk '{print $1}')"
  done
  printf '  "note": "dirty tree evidence; rebuild after commit/tag for immutable provenance"\n'
  printf '}\n'
} > "$OUT_DIR/metadata.json"

printf '%s\n' "$OUT_DIR/metadata.json"
