#!/bin/bash
set -euo pipefail

ROOT_DIR="$(cd "$(dirname "$0")/../.." && pwd)"
TMP_DIR=$(mktemp -d)
APP_DIR="${TMP_DIR}/app"
DATA_DIR="${TMP_DIR}/data"
PORT=$((20000 + $$ % 10000))
START_PID=""

cleanup() {
    if [ -n "${START_PID}" ] && kill -0 "${START_PID}" 2>/dev/null; then
        kill -TERM "${START_PID}" 2>/dev/null || true
        wait "${START_PID}" 2>/dev/null || true
    fi
    if [ -x "${APP_DIR}/main" ]; then
        "${APP_DIR}/main" stop >/dev/null 2>&1 || true
    fi
    rm -rf "${TMP_DIR}"
}
trap cleanup EXIT

mkdir -p "${APP_DIR}" "${DATA_DIR}"
cp "${ROOT_DIR}/fnpack/cmd/main" "${APP_DIR}/main"
cp "${ROOT_DIR}/fnpack/cmd/port_config" "${APP_DIR}/port_config"
cp "${ROOT_DIR}/fnpack/cmd/install_callback" "${APP_DIR}/install_callback"
cp "${ROOT_DIR}/fnpack/cmd/upgrade_callback" "${APP_DIR}/upgrade_callback"
chmod +x "${APP_DIR}/main" "${APP_DIR}/port_config" "${APP_DIR}/install_callback" "${APP_DIR}/upgrade_callback"

cat > "${APP_DIR}/fake_server.py" <<'PY'
import json
import sys
from http.server import BaseHTTPRequestHandler, HTTPServer

class Handler(BaseHTTPRequestHandler):
    def do_GET(self):
        body = json.dumps({"code": 0, "message": "success", "data": {"status": "ok"}}, separators=(",", ":")).encode()
        self.send_response(200)
        self.send_header("Content-Type", "application/json")
        self.send_header("Content-Length", str(len(body)))
        self.end_headers()
        self.wfile.write(body)
    def log_message(self, *args):
        pass

HTTPServer(("127.0.0.1", int(sys.argv[1])), Handler).serve_forever()
PY

cat > "${APP_DIR}/rental" <<'SH'
#!/bin/bash
set -e
port=""
while [ "$#" -gt 0 ]; do
    case "$1" in
        -port) port="$2"; shift 2 ;;
        *) shift ;;
    esac
done
[ -n "${port}" ] || port="${TEST_PORT:-20000}"
if [ "${FAKE_EXIT:-0}" = "1" ]; then
    exit 1
fi
sleep "${FAKE_READY_DELAY:-2}"
python3 "$(dirname "$0")/fake_server.py" "${port}" &
child=$!
trap 'kill -TERM "${child}" 2>/dev/null || true; wait "${child}" 2>/dev/null || true' TERM INT EXIT
wait "${child}"
SH
chmod +x "${APP_DIR}/rental"

export TRIM_APPDEST="${APP_DIR}"
export TRIM_PKGVAR="${DATA_DIR}"
export wizard_service_port="${PORT}"
export RENTAL_STARTUP_INTERVAL=1
export RENTAL_STARTUP_TIMEOUT=10
export RENTAL_STARTUP_ATTEMPTS=10

started_at=$(date +%s)
"${APP_DIR}/main" start &
START_PID=$!

for _ in $(seq 1 50); do
    [ -f "${DATA_DIR}/app.pid" ] && break
    sleep 0.1
done
[ -f "${DATA_DIR}/app.pid" ] || { echo "FAIL: 启动脚本未写入 PID"; exit 1; }

set +e
"${APP_DIR}/main" status
early_status=$?
set -e
[ "${early_status}" -eq 3 ] || { echo "FAIL: 服务未就绪时 status=${early_status}，应为 3"; exit 1; }
echo "PASS 服务启动中 status 返回未就绪"

wait "${START_PID}"
START_PID=""
elapsed=$(( $(date +%s) - started_at ))
[ "${elapsed}" -ge 2 ] || { echo "FAIL: start 提前返回，耗时 ${elapsed}s"; exit 1; }
echo "PASS start 等待服务就绪后返回，耗时 ${elapsed}s"

"${APP_DIR}/main" status
echo "PASS 服务就绪后 status 返回 0"

"${APP_DIR}/main" stop

for callback in install_callback upgrade_callback; do
    callback_started=$(date +%s)
    FAKE_READY_DELAY=2 "${APP_DIR}/${callback}"
    callback_elapsed=$(( $(date +%s) - callback_started ))
    [ "${callback_elapsed}" -ge 2 ] || { echo "FAIL: ${callback} 提前返回，耗时 ${callback_elapsed}s"; exit 1; }
    "${APP_DIR}/main" status
    echo "PASS ${callback} 等待服务就绪后返回，耗时 ${callback_elapsed}s"
    "${APP_DIR}/main" stop
done

set +e
FAKE_EXIT=1 "${APP_DIR}/main" start
failed_status=$?
set -e
[ "${failed_status}" -ne 0 ] || { echo "FAIL: 进程启动即退出时 start 仍返回成功"; exit 1; }
echo "PASS 进程启动失败时 start 返回失败"

echo "FNOS_START_READINESS_TEST_PASS"
