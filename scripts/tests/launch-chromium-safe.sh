#!/bin/sh
set -eu

# rental 仓库内自包含的安全 Chromium 启动器，供本机与 CI 共用。
# 用法：launch-chromium-safe.sh <chrome-edge-binary> [args...]

if [ "$#" -lt 1 ]; then
  echo "usage: $0 <chrome-or-edge-binary> [args...]" >&2
  exit 2
fi

BROWSER=$1
shift
BROWSER=$(printf '%s' "$BROWSER" | tr '\\' '/')
case "$BROWSER" in
  /*|[A-Za-z]:/*) ;;
  *) BROWSER=$(command -v "$BROWSER") || { echo "browser not found: $BROWSER" >&2; exit 127; } ;;
esac

if [ -n "${DSH_REAL_HOME:-}" ]; then
  HOME=$DSH_REAL_HOME
fi
export HOME

has_profile=0
for arg in "$@"; do
  case "$arg" in
    --user-data-dir|--user-data-dir=*) has_profile=1 ;;
  esac
done
if [ "$has_profile" -eq 0 ]; then
  PROFILE="${TMPDIR:-/tmp}/techfunway-chromium-$(date +%s)-$$"
  mkdir -p "$PROFILE"
  set -- --user-data-dir="$PROFILE" "$@"
fi

exec "$BROWSER" \
  --use-mock-keychain \
  --password-store=basic \
  --no-sandbox \
  --disable-gpu \
  --disable-dev-shm-usage \
  --no-proxy-server \
  --disable-background-networking \
  --disable-component-update \
  --disable-sync \
  --metrics-recording-only \
  --no-first-run \
  --no-default-browser-check \
  "$@"
