#!/bin/bash
set -euo pipefail

ROOT_DIR="$(cd "$(dirname "$0")/../.." && pwd)"
TMP_DIR=$(mktemp -d)
APP_DIR="${TMP_DIR}/app"
DATA_DIR="${TMP_DIR}/data"
PORT=$(python3 - <<'PY'
import socket
sock = socket.socket()
sock.bind(("127.0.0.1", 0))
print(sock.getsockname()[1])
sock.close()
PY
)
SENTINEL_PID=""
DIRECT_SERVER_PID=""

cleanup() {
    if [ -n "${DIRECT_SERVER_PID}" ]; then
        kill -TERM "${DIRECT_SERVER_PID}" 2>/dev/null || true
        wait "${DIRECT_SERVER_PID}" 2>/dev/null || true
    fi
    if [ -x "${APP_DIR}/main" ]; then
        TRIM_APPDEST="${APP_DIR}" TRIM_PKGVAR="${DATA_DIR}" \
            wizard_service_port="${PORT}" bash "${APP_DIR}/main" stop >/dev/null 2>&1 || true
    fi
    if [ -n "${SENTINEL_PID}" ]; then
        kill -TERM "${SENTINEL_PID}" 2>/dev/null || true
        wait "${SENTINEL_PID}" 2>/dev/null || true
    fi
    rm -rf "${TMP_DIR}"
}
trap cleanup EXIT

fail() {
    echo "[FAIL] $*" >&2
    exit 1
}

file_inode() {
    if stat -c %i "$1" 2>/dev/null; then
        return 0
    fi
    stat -f %i "$1"
}

launch_count() {
    if [ -f "${APP_DIR}/launches" ]; then
        wc -l < "${APP_DIR}/launches" | tr -d '[:space:]'
    else
        printf '0'
    fi
}

wait_health() {
    local attempt
    for attempt in $(seq 1 50); do
        if curl --noproxy '*' -fsS --max-time 1 "http://127.0.0.1:${PORT}/api/health" 2>/dev/null | grep -q '"status":"ok"'; then
            return 0
        fi
        sleep 0.1
    done
    return 1
}

mkdir -p "${APP_DIR}" "${DATA_DIR}"
cp "${ROOT_DIR}/fnpack/cmd/main" "${APP_DIR}/main"
cp "${ROOT_DIR}/fnpack/cmd/port_config" "${APP_DIR}/port_config"
chmod +x "${APP_DIR}/main" "${APP_DIR}/port_config"

cat > "${APP_DIR}/fake_server.py" <<'PY'
import os
import socketserver
import sys
import threading
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer

port = int(sys.argv[1])
socket_path = sys.argv[2] if len(sys.argv) > 2 else ""

class Handler(BaseHTTPRequestHandler):
    def do_GET(self):
        if self.path.endswith("/api/health"):
            status = 200
            body = b'{"code":0,"message":"success","data":{"status":"ok"}}'
        else:
            status = 404
            body = b'{"code":404,"message":"not found","data":null}'
        self.send_response(status)
        self.send_header("Content-Type", "application/json")
        self.send_header("Content-Length", str(len(body)))
        self.end_headers()
        self.wfile.write(body)

    def log_message(self, *_args):
        pass

httpd = ThreadingHTTPServer(("127.0.0.1", port), Handler)
if socket_path:
    try:
        os.unlink(socket_path)
    except FileNotFoundError:
        pass
    unix_server = socketserver.UnixStreamServer(socket_path, Handler)
    threading.Thread(target=unix_server.serve_forever, daemon=True).start()
httpd.serve_forever()
PY

cat > "${APP_DIR}/rental" <<'SH'
#!/bin/bash
set -euo pipefail
app_dir="$(CDPATH= cd -- "$(dirname -- "$0")" && pwd -P)"
printf '%s\n' "$$" >> "${app_dir}/launches"
port=""
socket_path=""
while [ "$#" -gt 0 ]; do
    case "$1" in
        -port) port="$2"; shift 2 ;;
        -gateway-socket) socket_path="$2"; shift 2 ;;
        *) shift ;;
    esac
done
python3 "${app_dir}/fake_server.py" "${port}" "${socket_path}" &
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
unset TRIM_PKGETC TRIM_SERVICE_PORT

# 端口配置缺失或内容非法时回退到应用默认端口 8910。
fallback=$(env -i PATH="${PATH}" TRIM_PKGVAR="${TMP_DIR}/port-data" \
    bash -c '. "$1"; runtime_port' _ "${ROOT_DIR}/fnpack/cmd/port_config")
[ "${fallback}" = "8910" ] || fail "missing port config fallback=${fallback}"
mkdir -p "${TMP_DIR}/port-data"
printf 'invalid\n' > "${TMP_DIR}/port-data/service_port"
fallback=$(env -i PATH="${PATH}" TRIM_PKGVAR="${TMP_DIR}/port-data" \
    bash -c '. "$1"; runtime_port' _ "${ROOT_DIR}/fnpack/cmd/port_config")
[ "${fallback}" = "8910" ] || fail "invalid port config fallback=${fallback}"
echo "PASS 端口配置缺失/非法回退 8910"

# 网关入口显式声明空 protocol，避免宿主套用默认协议。
python3 - "${ROOT_DIR}/fnpack/app/ui/config" <<'PY'
import json, sys
config = json.load(open(sys.argv[1], encoding="utf-8"))
entry = config[".url"]["techfunway-rental.main"]
assert "protocol" in entry and entry["protocol"] == "", entry
PY
echo "PASS ui/config 显式空 protocol"

# 配置回调必须把 main restart 的非零退出码传回飞牛。
CALLBACK_DIR="${TMP_DIR}/callback"
mkdir -p "${CALLBACK_DIR}/data"
cp "${ROOT_DIR}/fnpack/cmd/config_callback" "${CALLBACK_DIR}/config_callback"
cp "${ROOT_DIR}/fnpack/cmd/port_config" "${CALLBACK_DIR}/port_config"
printf '#!/bin/bash\nexit 7\n' > "${CALLBACK_DIR}/main"
chmod +x "${CALLBACK_DIR}/config_callback" "${CALLBACK_DIR}/port_config" "${CALLBACK_DIR}/main"
set +e
TRIM_PKGVAR="${CALLBACK_DIR}/data" wizard_service_port="${PORT}" \
    bash "${CALLBACK_DIR}/config_callback"
callback_status=$?
set -e
[ "${callback_status}" -eq 7 ] || fail "config_callback restart status=${callback_status}"
echo "PASS config_callback 重启失败返回非零"

# stale PID 只能清理 PID 文件，不能杀死无关进程。
sleep 120 &
SENTINEL_PID=$!
printf '%s' "${SENTINEL_PID}" > "${DATA_DIR}/app.pid"
bash "${APP_DIR}/main" stop
kill -0 "${SENTINEL_PID}" 2>/dev/null || fail "stop killed unrelated stale PID process"
[ ! -e "${DATA_DIR}/app.pid" ] || fail "stop left stale PID file"
kill -TERM "${SENTINEL_PID}"
wait "${SENTINEL_PID}" 2>/dev/null || true
SENTINEL_PID=""
echo "PASS stale PID 不误杀无关进程"

# PID 文件丢失时，start 应恢复原进程而不是删 socket 或重复拉起。
bash "${APP_DIR}/main" start
first_pid=$(cat "${DATA_DIR}/app.pid")
[ "$(launch_count)" = "1" ] || fail "first start launch count=$(launch_count)"
[ -S "${APP_DIR}/app.sock" ] || fail "fake gateway socket was not created"
socket_inode=$(file_inode "${APP_DIR}/app.sock")
rm -f "${DATA_DIR}/app.pid"
bash "${APP_DIR}/main" start
[ "$(cat "${DATA_DIR}/app.pid")" = "${first_pid}" ] || fail "start did not recover original PID"
[ "$(launch_count)" = "1" ] || fail "start duplicated process after PID loss"
[ "$(file_inode "${APP_DIR}/app.sock")" = "${socket_inode}" ] || fail "start replaced active socket after PID loss"
bash "${APP_DIR}/main" status
bash "${APP_DIR}/main" stop
echo "PASS PID 丢失后 start 恢复进程且保留活跃 socket"

# 即使进程扫描失败，只要 socket 仍在健康服务也不能删除或重复启动。
python3 "${APP_DIR}/fake_server.py" "${PORT}" "${APP_DIR}/app.sock" &
DIRECT_SERVER_PID=$!
wait_health || fail "direct fake server did not become healthy"
socket_inode=$(file_inode "${APP_DIR}/app.sock")
launches_before=$(launch_count)
set +e
bash "${APP_DIR}/main" start
active_socket_status=$?
set -e
[ "${active_socket_status}" -ne 0 ] || fail "start succeeded without locating active socket owner"
[ -S "${APP_DIR}/app.sock" ] || fail "start deleted active socket"
[ "$(file_inode "${APP_DIR}/app.sock")" = "${socket_inode}" ] || fail "start replaced active socket"
[ "$(launch_count)" = "${launches_before}" ] || fail "start duplicated process behind active socket"
kill -TERM "${DIRECT_SERVER_PID}"
wait "${DIRECT_SERVER_PID}" 2>/dev/null || true
DIRECT_SERVER_PID=""
echo "PASS 活跃 socket 存在时 start 拒绝删除或重复启动"

echo "FNOS_LIFECYCLE_TEST_PASS"
