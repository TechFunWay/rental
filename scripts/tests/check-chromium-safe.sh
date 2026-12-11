#!/bin/sh
set -eu

ROOT=${1:-.}
if [ "$#" -gt 0 ]; then shift; fi
cd "$ROOT"
status=0
dirs="${*:-scripts/tests}"
files=$(
  for d in $dirs; do
    [ -d "$d" ] || continue
    grep -R -l -E 'chromium\.launch|puppeteer\.launch|Google Chrome\.app|Microsoft Edge\.app|remote-debugging-port' "$d" \
      --include='*.js' --include='*.cjs' --include='*.mjs' --include='*.sh' --include='*.ts' \
      --exclude-dir=node_modules --exclude-dir=.git --exclude-dir=release --exclude-dir=dist --exclude-dir=vendor 2>/dev/null || true
  done | sort -u
)
for f in $files; do
  case "$f" in
    scripts/tests/launch-chromium-safe.sh|scripts/tests/check-chromium-safe.sh) continue ;;
  esac
  if grep -q -E 'chromium\.launch|puppeteer\.launch' "$f"; then
    echo "FAIL 直接调用 Playwright/Puppeteer launch: $f"
    status=1
  fi
  if grep -q -E 'Google Chrome\.app|Microsoft Edge\.app|remote-debugging-port' "$f" && ! grep -q 'launch-chromium-safe.sh' "$f"; then
    echo "FAIL 浏览器未通过安全启动器: $f"
    status=1
  fi
done
if [ "$status" -eq 0 ]; then
  echo "OK: 未发现绕过安全启动器的浏览器脚本"
fi
exit "$status"
