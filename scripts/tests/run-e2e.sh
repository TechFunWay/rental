#!/usr/bin/env bash
# 默认构建并启动隔离后端，再运行核心与补充浏览器场景；设置 RENTAL_E2E_MANAGE_SERVER=0 可连接既有服务。
set -euo pipefail

ROOT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
cd "$ROOT_DIR"

MODE="${1:-all}"
case "$MODE" in
  all|core|coverage) ;;
  *) echo "usage: $0 [all|core|coverage]" >&2; exit 2 ;;
esac

export RENTAL_E2E_PORT="${RENTAL_E2E_PORT:-18910}"
export RENTAL_BASE_URL="${RENTAL_BASE_URL:-http://127.0.0.1:${RENTAL_E2E_PORT}}"
export RENTAL_E2E_USER="${RENTAL_E2E_USER:-e2e}"
export RENTAL_E2E_PASS="${RENTAL_E2E_PASS:-E2E12345}"
export RENTAL_E2E_CDP_BASE="${RENTAL_E2E_CDP_BASE:-20020}"
OUTPUT_DIR_SHELL="${RENTAL_E2E_OUTPUT_DIR:-${ROOT_DIR}/tmp/e2e-artifacts}"
mkdir -p "$OUTPUT_DIR_SHELL"
if [[ "$OSTYPE" == msys* || "$OSTYPE" == cygwin* ]]; then
  export RENTAL_E2E_OUTPUT_DIR="$(cygpath -w "$OUTPUT_DIR_SHELL")"
else
  export RENTAL_E2E_OUTPUT_DIR="$OUTPUT_DIR_SHELL"
fi

if [[ -f "${ROOT_DIR}/../.agents/scripts/check-chromium-safe.sh" ]]; then
  sh "${ROOT_DIR}/../.agents/scripts/check-chromium-safe.sh" "$ROOT_DIR" scripts/tests
else
  sh scripts/tests/check-chromium-safe.sh "$ROOT_DIR" scripts/tests
fi

SERVER_PID=""
DATA_DIR=""
AUTO_DATA_DIR=0
cleanup() {
  local status=$?
  if [[ -n "$SERVER_PID" ]] && kill -0 "$SERVER_PID" 2>/dev/null; then
    kill "$SERVER_PID" 2>/dev/null || true
    for ((i = 0; i < 20; i++)); do
      kill -0 "$SERVER_PID" 2>/dev/null || break
      sleep 0.2
    done
    kill -9 "$SERVER_PID" 2>/dev/null || true
  fi
  if [[ "$AUTO_DATA_DIR" -eq 1 && "$status" -eq 0 && "${RENTAL_E2E_KEEP_DATA:-0}" != "1" ]]; then
    rm -rf "$DATA_DIR"
  fi
  if [[ "$status" -ne 0 ]]; then
    echo "E2E failed; logs and downloads: $RENTAL_E2E_OUTPUT_DIR" >&2
    if [[ -n "$DATA_DIR" ]]; then echo "E2E data retained at: $DATA_DIR" >&2; fi
  fi
}
trap cleanup EXIT
trap 'exit 130' INT
trap 'exit 143' TERM

start_server() {
  local bin
  if [[ -z "${RENTAL_E2E_BACKEND_BIN:-}" ]]; then
    bin="${ROOT_DIR}/tmp/rental-e2e"
    case "$OSTYPE" in *msys*|*cygwin*) bin="${bin}.exe" ;; esac
    mkdir -p "$(dirname "$bin")"
    local bin_arg="$bin"
    if [[ "$OSTYPE" == msys* || "$OSTYPE" == cygwin* ]]; then
      bin_arg="$(cygpath -w "$bin")"
    fi
    (cd server && CGO_ENABLED=1 go build -o "$bin_arg" .)
  else
    bin="$RENTAL_E2E_BACKEND_BIN"
  fi

  if [[ -z "${RENTAL_E2E_DATA_DIR:-}" ]]; then
    DATA_DIR="$(mktemp -d "${TMPDIR:-/tmp}/rental-e2e-data.XXXXXX")"
    AUTO_DATA_DIR=1
  else
    DATA_DIR="$RENTAL_E2E_DATA_DIR"
    mkdir -p "$DATA_DIR"
  fi
  if [[ "$OSTYPE" == msys* || "$OSTYPE" == cygwin* ]]; then
    export RENTAL_E2E_DATA_DIR="$(cygpath -w "$DATA_DIR")"
  else
    export RENTAL_E2E_DATA_DIR="$DATA_DIR"
  fi

  local web_dir="$ROOT_DIR/web/dist"
  if [[ "$OSTYPE" == msys* || "$OSTYPE" == cygwin* ]]; then
    web_dir="$(cygpath -w "$web_dir")"
  fi
  "$bin" -host 127.0.0.1 -port "$RENTAL_E2E_PORT" -data-dir "$RENTAL_E2E_DATA_DIR" \
    -web-dir "$web_dir" -disable-stats -rate-limit 0 \
    > "$OUTPUT_DIR_SHELL/server.log" 2>&1 &
  SERVER_PID=$!

  local payload
  payload="$(node -e 'process.stdout.write(JSON.stringify({username:process.env.RENTAL_E2E_USER,password:process.env.RENTAL_E2E_PASS}))')"
  for ((i = 0; i < 60; i++)); do
    if curl -fsS "http://127.0.0.1:${RENTAL_E2E_PORT}/api/health" >/dev/null 2>&1; then
      if ! curl -fsS -H 'Content-Type: application/json' -d "$payload" \
        "http://127.0.0.1:${RENTAL_E2E_PORT}/api/auth/register" >/dev/null 2>&1; then
        curl -fsS -H 'Content-Type: application/json' -d "$payload" \
          "http://127.0.0.1:${RENTAL_E2E_PORT}/api/auth/login" >/dev/null
      fi
      return
    fi
    if ! kill -0 "$SERVER_PID" 2>/dev/null; then
      echo "Test server exited during startup" >&2
      cat "$OUTPUT_DIR_SHELL/server.log" >&2 || true
      return 1
    fi
    sleep 1
  done
  echo "Test server did not become ready" >&2
  cat "$OUTPUT_DIR_SHELL/server.log" >&2 || true
  return 1
}

if [[ "${RENTAL_E2E_MANAGE_SERVER:-1}" == "1" ]]; then
  [[ -f "${ROOT_DIR}/web/dist/index.html" ]] || { echo "Build frontend first: npm run build --prefix web" >&2; exit 1; }
  start_server
fi

run_node() {
  local script="$1"
  local port="$2"
  echo "==> ${script}"
  RENTAL_E2E_CDP_PORT="$port" node "scripts/tests/${script}"
}

run_core() {
  run_node rental-flow-e2e.mjs "$RENTAL_E2E_CDP_BASE"
  run_node custom-item-e2e.mjs "$((RENTAL_E2E_CDP_BASE + 2))"
  run_node tenant-filter-e2e.mjs "$((RENTAL_E2E_CDP_BASE + 3))"
  run_node cleanup-p1-data.mjs "$((RENTAL_E2E_CDP_BASE + 4))"
  run_node p1-table-date-e2e.mjs "$((RENTAL_E2E_CDP_BASE + 5))"
  run_node cleanup-p1-data.mjs "$((RENTAL_E2E_CDP_BASE + 6))"
  run_node cleanup-p2-data.mjs "$((RENTAL_E2E_CDP_BASE + 7))"
  run_node p2-tenant-billing-e2e.mjs "$((RENTAL_E2E_CDP_BASE + 8))"
  run_node cleanup-p2-data.mjs "$((RENTAL_E2E_CDP_BASE + 9))"
}

run_coverage() {
  run_node bill-pdf-e2e.mjs "$((RENTAL_E2E_CDP_BASE + 10))"
  run_node xlsx-roundtrip-e2e.mjs "$((RENTAL_E2E_CDP_BASE + 11))"
  run_node table-settings-e2e.mjs "$((RENTAL_E2E_CDP_BASE + 12))"
  run_node backup-missing-file-e2e.mjs "$((RENTAL_E2E_CDP_BASE + 13))"
  run_node public-room-apply-e2e.mjs "$((RENTAL_E2E_CDP_BASE + 14))"
  run_node business-config-e2e.mjs "$((RENTAL_E2E_CDP_BASE + 15))"
  run_node room-house-style-e2e.mjs "$((RENTAL_E2E_CDP_BASE + 16))"
  run_node room-select-e2e.mjs "$((RENTAL_E2E_CDP_BASE + 17))"
  run_node room-cascade-e2e.mjs "$((RENTAL_E2E_CDP_BASE + 18))"
  run_node format-config-e2e.mjs "$((RENTAL_E2E_CDP_BASE + 19))"
  run_node reset-filters-e2e.mjs "$((RENTAL_E2E_CDP_BASE + 20))"
  run_node export-filters-e2e.mjs "$((RENTAL_E2E_CDP_BASE + 21))"
  run_node custom-order-pay-e2e.mjs "$((RENTAL_E2E_CDP_BASE + 22))"
}

case "$MODE" in
  core) run_core ;;
  coverage) run_coverage ;;
  all) run_core; run_coverage ;;
esac

echo "E2E ${MODE} suite passed"
