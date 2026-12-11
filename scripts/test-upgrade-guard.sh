#!/bin/bash
set -euo pipefail

ROOT="$(CDPATH= cd -- "$(dirname -- "$0")/.." && pwd)"
TMP=$(mktemp -d "${ROOT}/tmp/upgrade-guard-tests.XXXXXX")
EXTRA_PIDS=""
case "${TMP}" in
    "${ROOT}/tmp"/upgrade-guard-tests.*) ;;
    *) echo "unexpected temp dir: ${TMP}" >&2; exit 1 ;;
esac

cleanup() {
    local pidfile pid
    for pid in ${EXTRA_PIDS}; do
        kill -TERM "${pid}" 2>/dev/null || true
        wait "${pid}" 2>/dev/null || true
    done
    for pidfile in "${TMP}"/*/data/app.pid "${TMP}"/*/app.pid; do
        [ -f "${pidfile}" ] || continue
        pid=$(head -n 1 "${pidfile}" | tr -d '[:space:]')
        case "${pid}" in
            ''|*[!0-9]*) ;;
            *) kill -TERM "${pid}" 2>/dev/null || true ;;
        esac
    done
    rm -rf -- "${TMP}"
}
trap cleanup EXIT

fail() {
    echo "[FAIL] $*" >&2
    exit 1
}

sha256_file() {
    local file=$1
    if command -v sha256sum >/dev/null 2>&1; then
        sha256sum "${file}" | awk '{print $1}'
    else
        shasum -a 256 "${file}" | awk '{print $1}'
    fi
}

make_db() {
    local data=$1 users=${2:-1} bills=${3:-3}
    mkdir -p "${data}/db"
    mkdir -p "${data}/attachments/ledger-1" "${data}/contracts/ledger-1"
    printf 'old-attachment' > "${data}/attachments/ledger-1/photo.png"
    printf 'old-contract' > "${data}/contracts/ledger-1/lease.pdf"
    python3 - "${data}/db/rental.db" "${users}" "${bills}" <<'PY'
import sqlite3, sys
path, users, bills = sys.argv[1], int(sys.argv[2]), int(sys.argv[3])
db = sqlite3.connect(path)
for table in ("users", "orgs", "rooms", "tenants", "bills", "payments", "meter_records", "bill_payment_requests", "custom_order_payment_requests", "file_cleanup_outbox", "rental_business_configs"):
    db.execute(f"CREATE TABLE {table} (id INTEGER PRIMARY KEY)")
for user_id in range(1, users + 1):
    db.execute("INSERT INTO users(id) VALUES (?)", (user_id,))
for bill_id in range(1, bills + 1):
    db.execute("INSERT INTO bills(id) VALUES (?)", (bill_id,))
for request_id in range(1, 3):
    db.execute("INSERT INTO bill_payment_requests(id) VALUES (?)", (request_id,))
db.execute("INSERT INTO custom_order_payment_requests(id) VALUES (1)")
db.execute("INSERT INTO file_cleanup_outbox(id) VALUES (1)")
db.execute("INSERT INTO rental_business_configs(id) VALUES (1)")
db.commit()
db.close()
PY
}

verify_snapshot() {
    local data=$1 users=$2 bills=$3
    python3 - "${data}" "${users}" "${bills}" <<'PY'
import json, sqlite3, sys
import hashlib
from pathlib import Path
data = Path(sys.argv[1])
users, bills = int(sys.argv[2]), int(sys.argv[3])
meta = json.loads((data / ".upgrade_guard.json").read_text())
assert meta["counts"]["users"] == users, meta
assert meta["counts"]["bills"] == bills, meta
assert meta["counts"]["bill_payment_requests"] == 2, meta
assert meta["counts"]["custom_order_payment_requests"] == 1, meta
assert meta["counts"]["file_cleanup_outbox"] == 1, meta
assert meta["counts"]["rental_business_configs"] == 1, meta
db = sqlite3.connect(meta["snapshot"])
assert db.execute("PRAGMA integrity_check").fetchone()[0] == "ok"
assert hashlib.sha256(Path(meta["snapshot"]).read_bytes()).hexdigest() == meta["snapshot_sha256"]
assert hashlib.sha256(Path(meta["files_manifest"]).read_bytes()).hexdigest() == meta["files_sha256"]
files_snapshot = Path(meta["files_snapshot"])
assert files_snapshot.is_dir(), meta
assert (files_snapshot / "attachments/ledger-1/photo.png").read_bytes() == b"old-attachment"
assert (files_snapshot / "contracts/ledger-1/lease.pdf").read_bytes() == b"old-contract"
assert (data / ".upgrade_guard_snapshot_sha256").read_text().strip() == meta["snapshot_sha256"]
assert (data / ".upgrade_guard_files_snapshot").read_text().strip() == str(files_snapshot)
assert db.execute("SELECT COUNT(*) FROM users").fetchone()[0] == users
assert db.execute("SELECT COUNT(*) FROM bills").fetchone()[0] == bills
db.close()
PY
}

expect_blocked() {
    local name=$1 data=$2 pattern=$3 output status
    set +e
    output=$(TRIM_PKGVAR="${data}" bash "${ROOT}/fnpack/cmd/upgrade_init" 2>&1)
    status=$?
    set -e
    [ "${status}" -ne 0 ] || fail "${name} should have been blocked"
    [[ "${output}" == *"${pattern}"* ]] || fail "${name} missing expected message: ${output}"
    [ ! -e "${data}/.upgrade_guard.json" ] || fail "${name} wrote guard metadata"
}

free_port() {
    python3 - <<'PY'
import socket
sock = socket.socket()
sock.bind(("127.0.0.1", 0))
print(sock.getsockname()[1])
sock.close()
PY
}

write_fake_app() {
    local app=$1 mode=$2 port=$3
    mkdir -p "${app}"
    cat > "${app}/fake_server.py" <<'PY'
import os
import sys
from http.server import BaseHTTPRequestHandler, HTTPServer

mode, port = sys.argv[1], int(sys.argv[2])
fail_file = sys.argv[3] if len(sys.argv) > 3 else ""
ready_file = sys.argv[4] if len(sys.argv) > 4 else ""

def fail_requested():
    return bool(fail_file and os.path.exists(fail_file))

class Handler(BaseHTTPRequestHandler):
    def do_GET(self):
        if self.path.endswith("/api/health"):
            if mode in ("slow", "controlled") and not fail_requested():
                status, body = 503, b'{"status":"pending","state":"migrating","progress":25}'
            else:
                status, body = 200, b'{"code":0,"message":"success","data":{"status":"ok"}}'
        elif self.path.endswith("/api/upgrade-guard/status"):
            if mode == "fail" or (mode == "controlled" and fail_requested()):
                status, body = 503, b'{"status":"error","state":"failed","message":"degraded"}'
            elif mode in ("slow", "controlled"):
                status, body = 503, b'{"status":"pending","state":"migrating","progress":25}'
            else:
                status, body = 200, b'{"code":0,"message":"success","data":{"status":"ok"}}'
        else:
            status, body = 404, b'{"code":404,"message":"not found","data":null}'
        self.send_response(status)
        self.send_header("Content-Type", "application/json")
        self.send_header("Content-Length", str(len(body)))
        self.end_headers()
        self.wfile.write(body)

    def log_message(self, *_args):
        pass

httpd = HTTPServer(("127.0.0.1", port), Handler)
if ready_file:
    open(ready_file, "w").close()
httpd.serve_forever()
PY
    cat > "${app}/rental" <<'BASH'
#!/bin/bash
set -euo pipefail
port=""
data_dir=""
while [ "$#" -gt 0 ]; do
    if [ "$1" = "-port" ]; then
        port="$2"
        shift 2
    elif [ "$1" = "-data-dir" ]; then
        data_dir="$2"
        shift 2
    else
        shift
    fi
done
if [ "${FAKE_MODE}" = "stub" ]; then
    trap 'exit 0' TERM INT
    while :; do sleep 1; done
fi
if [ "${FAKE_MODE}" = "marker-fail" ]; then
    [ -n "${data_dir}" ] || exit 2
    mkdir -p "${data_dir}/.upgrade_guard_blocked"
fi
server_mode="${FAKE_MODE}"
[ "${server_mode}" = "marker-fail" ] && server_mode=fail
python3 "$(dirname -- "$0")/fake_server.py" "${server_mode}" "${port}" "${FAKE_FAIL_FILE:-}" "${FAKE_READY_FILE:-}" &
child=$!
trap 'kill -TERM "${child}" 2>/dev/null || true; wait "${child}" 2>/dev/null || true' TERM INT EXIT
wait "${child}"
BASH
    chmod +x "${app}/rental"
}

prepare_guard_data() {
    local data=$1 port=$2 snapshot files_snapshot snapshot_sha files_sha attachment_sha contract_sha
    mkdir -p "${data}/db"
    printf 'current-db\n' > "${data}/db/rental.db"
    mkdir -p "${data}/attachments/ledger-1" "${data}/contracts/ledger-1"
    printf 'current-attachment' > "${data}/attachments/ledger-1/photo.png"
    printf 'current-contract' > "${data}/contracts/ledger-1/lease.pdf"
    snapshot="${data}/backups/upgrade_fake.db"
    files_snapshot="${data}/backups/upgrade_fake.files"
    mkdir -p "${data}/backups" "${files_snapshot}/attachments/ledger-1" "${files_snapshot}/contracts/ledger-1"
    printf 'snapshot-db\n' > "${snapshot}"
    printf 'old-attachment' > "${files_snapshot}/attachments/ledger-1/photo.png"
    printf 'old-contract' > "${files_snapshot}/contracts/ledger-1/lease.pdf"
    snapshot_sha=$(sha256_file "${snapshot}")
    attachment_sha=$(sha256_file "${files_snapshot}/attachments/ledger-1/photo.png")
    contract_sha=$(sha256_file "${files_snapshot}/contracts/ledger-1/lease.pdf")
    printf '%s  %s\n' "${attachment_sha}" 'attachments/ledger-1/photo.png' > "${data}/.upgrade_guard_files"
    printf '%s  %s\n' "${contract_sha}" 'contracts/ledger-1/lease.pdf' >> "${data}/.upgrade_guard_files"
    files_sha=$(sha256_file "${data}/.upgrade_guard_files")
    printf '%s\n' "${snapshot}" > "${data}/.upgrade_guard_snapshot"
    printf '%s\n' "${snapshot_sha}" > "${data}/.upgrade_guard_snapshot_sha256"
    printf '%s\n' "${files_snapshot}" > "${data}/.upgrade_guard_files_snapshot"
    cat > "${data}/.upgrade_guard.json" <<JSON
{"version":1,"source_db":"fake","snapshot":"${snapshot}","snapshot_sha256":"${snapshot_sha}","files_manifest":"${data}/.upgrade_guard_files","files_sha256":"${files_sha}","files_snapshot":"${files_snapshot}","counts":{"users":1},"created_at":"test"}
JSON
    printf '%s\n' "${port}" > "${data}/service_port"
}

wait_for_file() {
    local file=$1 attempts=${2:-100} attempt
    for ((attempt = 0; attempt < attempts; attempt++)); do
        [ -e "${file}" ] && return 0
        sleep 0.05
    done
    return 1
}

assert_current_data_untouched() {
    local data=$1
    [ "$(cat "${data}/db/rental.db")" = "current-db" ] || fail "database was moved or restored unexpectedly: ${data}"
    [ "$(cat "${data}/attachments/ledger-1/photo.png")" = "current-attachment" ] || fail "attachments were moved or restored unexpectedly: ${data}"
    [ "$(cat "${data}/contracts/ledger-1/lease.pdf")" = "current-contract" ] || fail "contracts were moved or restored unexpectedly: ${data}"
    if compgen -G "${data}/db/upgrade-failures/*/rental.db" >/dev/null; then
        fail "failed database was quarantined unexpectedly: ${data}"
    fi
}

expect_start_blocked() {
    local data=$1 app=$2 output status
    set +e
    output=$(TRIM_PKGVAR="${data}" TRIM_APPDEST="${app}" bash "${ROOT}/fnpack/cmd/main" start 2>&1)
    status=$?
    set -e
    [ "${status}" -ne 0 ] || fail "blocked restart unexpectedly succeeded: ${data}"
    [[ "${output}" == *"升级保护"* ]] || fail "blocked restart missing upgrade guidance: ${output}"
}

# 1. 正常运行中的旧进程必须明确阻止升级，不能边写边做快照。
data="${TMP}/success/data"
make_db "${data}" 1 3
python3 -c 'import time; time.sleep(120)' -data-dir "${data}" &
old_pid=$!
printf '%s' "${old_pid}" > "${data}/app.pid"
set +e
output=$(TRIM_PKGVAR="${data}" bash "${ROOT}/fnpack/cmd/upgrade_init" 2>&1)
status=$?
set -e
[ "${status}" -ne 0 ] || fail "running old process should have blocked upgrade"
[[ "${output}" == *"仍在运行"* ]] || fail "running old process missing explicit stop guidance: ${output}"
[ ! -e "${data}/.upgrade_guard.json" ] || fail "running old process wrote guard metadata"
[ ! -e "${data}/backups" ] || fail "running old process created snapshot directory"
kill "${old_pid}"
wait "${old_pid}" 2>/dev/null || true

# 1b. 旧进程退出后再验证正常快照与关键行数。
TRIM_PKGVAR="${data}" bash "${ROOT}/fnpack/cmd/upgrade_init"
verify_snapshot "${data}" 1 3

# 2. 无 python3 时 sqlite3 兜底仍产生可验证快照。
data="${TMP}/sqlite/data"
make_db "${data}" 1 2
TRIM_PKGVAR="${data}" RENTAL_UPGRADE_GUARD_BACKEND=sqlite3 bash "${ROOT}/fnpack/cmd/upgrade_init"
verify_snapshot "${data}" 1 2

# 3. 空目录/缺库必须阻止升级。
data="${TMP}/empty/data"
mkdir -p "${data}/db"
expect_blocked "empty data dir" "${data}" "旧数据库不存在"

# 3b. 有库文件但没有任何账号，也按空库阻止升级。
data="${TMP}/zero-user/data"
make_db "${data}" 0 0
expect_blocked "zero-user database" "${data}" "没有任何账号"

# 4. 快照目录不可写必须阻止升级且不留元数据。
data="${TMP}/snapshot-failure/data"
make_db "${data}" 1 1
printf 'not a directory\n' > "${data}/backups"
expect_blocked "snapshot failure" "${data}" "无法创建快照目录"

# 5. 旧进程 -data-dir 与升级目标不一致必须阻止升级。
data="${TMP}/mismatch/data"
other="${TMP}/mismatch/other"
make_db "${data}" 1 1
make_db "${other}" 1 1
python3 -c 'import time; time.sleep(120)' -data-dir "${other}" &
old_pid=$!
printf '%s' "${old_pid}" > "${data}/app.pid"
expect_blocked "data dir mismatch" "${data}" "不一致"
kill "${old_pid}"
wait "${old_pid}" 2>/dev/null || true

# 6. 升级启动后健康检查与计数校验成功，元数据归档。
data="${TMP}/main-success/data"
app="${TMP}/main-success/app"
port=$(free_port)
write_fake_app "${app}" success "${port}"
prepare_guard_data "${data}" "${port}"
TRIM_PKGVAR="${data}" TRIM_APPDEST="${app}" FAKE_MODE=success \
    RENTAL_UPGRADE_GUARD_ATTEMPTS=30 RENTAL_UPGRADE_GUARD_INTERVAL=0.1 \
    bash "${ROOT}/fnpack/cmd/main" start
[ -f "${data}/.upgrade_guard.verified.json" ] || fail "successful guard metadata was not archived"
[ ! -e "${data}/.upgrade_guard.json" ] || fail "pending guard metadata remained after success"
TRIM_PKGVAR="${data}" TRIM_APPDEST="${app}" bash "${ROOT}/fnpack/cmd/main" stop

# 7b. 慢迁移：进程仍存活且返回 progress 时只继续等待；超时不隔离数据，但必须返回失败并保留保护记录。
data="${TMP}/slow-migration/data"
app="${TMP}/slow-migration/app"
port=$(free_port)
write_fake_app "${app}" slow "${port}"
prepare_guard_data "${data}" "${port}"
set +e
TRIM_PKGVAR="${data}" TRIM_APPDEST="${app}" FAKE_MODE=slow \
    RENTAL_UPGRADE_GUARD_ATTEMPTS=2 RENTAL_UPGRADE_GUARD_INTERVAL=0.1 \
    bash "${ROOT}/fnpack/cmd/main" start
status=$?
set -e
[ "${status}" -ne 0 ] || fail "slow migration timeout unexpectedly returned success"
[ ! -e "${data}/.upgrade_guard_blocked" ] || fail "slow migration was quarantined"
[ -e "${data}/.upgrade_guard.json" ] || fail "slow migration lost pending guard metadata"
[ "$(cat "${data}/db/rental.db")" = "current-db" ] || fail "slow migration unexpectedly replaced current database"
[ "$(cat "${data}/attachments/ledger-1/photo.png")" = "current-attachment" ] || fail "slow migration unexpectedly replaced attachments"
TRIM_PKGVAR="${data}" TRIM_APPDEST="${app}" bash "${ROOT}/fnpack/cmd/main" stop

# 7. 升级启动后计数/健康校验失败：停用并隔离新库，后续启动继续被阻止。
data="${TMP}/main-failure/data"
app="${TMP}/main-failure/app"
port=$(free_port)
write_fake_app "${app}" fail "${port}"
prepare_guard_data "${data}" "${port}"
set +e
TRIM_PKGVAR="${data}" TRIM_APPDEST="${app}" FAKE_MODE=fail \
    RENTAL_UPGRADE_GUARD_ATTEMPTS=3 RENTAL_UPGRADE_GUARD_INTERVAL=0.1 \
    bash "${ROOT}/fnpack/cmd/main" start
status=$?
set -e
[ "${status}" -ne 0 ] || fail "failed post-start verification returned success"
[ -f "${data}/.upgrade_guard_blocked" ] || fail "missing blocked marker"
[ "$(cat "${data}/db/rental.db")" = "snapshot-db" ] || fail "failed upgrade did not restore snapshot database"
[ "$(cat "${data}/attachments/ledger-1/photo.png")" = "old-attachment" ] || fail "failed upgrade did not restore attachments"
[ "$(cat "${data}/contracts/ledger-1/lease.pdf")" = "old-contract" ] || fail "failed upgrade did not restore contracts"
compgen -G "${data}/db/upgrade-failures/*/rental.db" >/dev/null || fail "failed database was not quarantined"
set +e
TRIM_PKGVAR="${data}" TRIM_APPDEST="${app}" bash "${ROOT}/fnpack/cmd/main" start >/dev/null 2>&1
status=$?
set -e
[ "${status}" -ne 0 ] || fail "blocked restart unexpectedly succeeded"

# 7c. stop 失败：保护标记必须先写；未确认旧进程退出时绝不搬移 DB/附件。
data="${TMP}/stop-failure/data"
app="${TMP}/stop-failure/app"
port=$(free_port)
write_fake_app "${app}" fail "${port}"
prepare_guard_data "${data}" "${port}"
set +e
(
    kill() {
        case "$1" in
            -TERM|-KILL)
                case "$0" in
                    */fnpack/cmd/main)
                        [ -f "${TRIM_PKGVAR}/.upgrade_guard_blocked" ] || : > "${TRIM_PKGVAR}/stop-without-marker"
                        return 1
                        ;;
                    *) builtin kill "$@" ;;
                esac
                ;;
            *) builtin kill "$@" ;;
        esac
    }
    export -f kill
    TRIM_PKGVAR="${data}" TRIM_APPDEST="${app}" FAKE_MODE=fail \
        RENTAL_UPGRADE_GUARD_ATTEMPTS=3 RENTAL_UPGRADE_GUARD_INTERVAL=0.1 \
        bash "${ROOT}/fnpack/cmd/main" start
) >"${data}/stop-failure.out" 2>&1
status=$?
set -e
[ "${status}" -ne 0 ] || fail "stop failure unexpectedly returned success"
[ -f "${data}/.upgrade_guard_blocked" ] || fail "stop failure lost blocked marker"
[ ! -e "${data}/stop-without-marker" ] || fail "stop was attempted before blocked marker was written"
[ ! -e "${data}/db/upgrade-failures" ] || fail "stop failure created isolation directory"
remaining_pid=$(head -n 1 "${data}/app.pid" | tr -d '[:space:]')
kill -0 "${remaining_pid}" 2>/dev/null || fail "stop failure unexpectedly stopped the process"
assert_current_data_untouched "${data}"
[[ "$(cat "${data}/stop-failure.out")" == *"停止旧进程失败"* ]] || fail "stop failure missing explicit refusal message"
TRIM_PKGVAR="${data}" TRIM_APPDEST="${app}" bash "${ROOT}/fnpack/cmd/main" stop >/dev/null 2>&1 || true
expect_start_blocked "${data}" "${app}"

# 7d. marker 写入/rename 失败：必须保留备用封锁，且不能停止或搬移数据。
data="${TMP}/marker-failure/data"
app="${TMP}/marker-failure/app"
port=$(free_port)
write_fake_app "${app}" marker-fail "${port}"
prepare_guard_data "${data}" "${port}"
set +e
output=$(TRIM_PKGVAR="${data}" TRIM_APPDEST="${app}" FAKE_MODE=marker-fail \
    RENTAL_UPGRADE_GUARD_ATTEMPTS=3 RENTAL_UPGRADE_GUARD_INTERVAL=0.1 \
    bash "${ROOT}/fnpack/cmd/main" start 2>&1)
status=$?
set -e
[ "${status}" -ne 0 ] || fail "marker write failure unexpectedly returned success"
[ -d "${data}/.upgrade_guard_blocked" ] || fail "marker write failure did not preserve blocking marker path"
[ ! -e "${data}/db/upgrade-failures" ] || fail "marker write failure created isolation directory"
remaining_pid=$(head -n 1 "${data}/app.pid" | tr -d '[:space:]')
kill -0 "${remaining_pid}" 2>/dev/null || fail "marker write failure unexpectedly stopped the process"
assert_current_data_untouched "${data}"
[[ "${output}" == *"无法原子写入或校验保护标记"* ]] || fail "marker write failure missing explicit message: ${output}"
TRIM_PKGVAR="${data}" TRIM_APPDEST="${app}" bash "${ROOT}/fnpack/cmd/main" stop >/dev/null 2>&1 || true
expect_start_blocked "${data}" "${app}"
set +e
output=$(TRIM_PKGVAR="${data}" bash "${ROOT}/fnpack/cmd/upgrade_init" 2>&1)
status=$?
set -e
[ "${status}" -ne 0 ] || fail "upgrade_init ignored blocked marker path"
[[ "${output}" == *"人工恢复保护状态"* ]] || fail "upgrade_init missing blocked marker guidance: ${output}"

# 7e. 多进程：stop 即使成功停止 PID 文件中的进程，发现另一个旧进程后也必须拒绝搬移。
data="${TMP}/multi-process/data"
app="${TMP}/multi-process/app"
port=$(free_port)
write_fake_app "${app}" controlled "${port}"
prepare_guard_data "${data}" "${port}"
fail_file="${data}/fail-now"
ready_file="${data}/server-ready"
TRIM_PKGVAR="${data}" TRIM_APPDEST="${app}" FAKE_MODE=controlled \
    FAKE_FAIL_FILE="${fail_file}" FAKE_READY_FILE="${ready_file}" \
    RENTAL_UPGRADE_GUARD_ATTEMPTS=100 RENTAL_UPGRADE_GUARD_INTERVAL=0.1 \
    bash "${ROOT}/fnpack/cmd/main" start >"${data}/multi-process.out" 2>&1 &
start_pid=$!
EXTRA_PIDS="${EXTRA_PIDS} ${start_pid}"
wait_for_file "${ready_file}" 200 || fail "controlled fake server did not become ready"
[ -f "${data}/app.pid" ] || fail "controlled fake server did not write pid file"
FAKE_MODE=stub "${app}/rental" -data-dir "${data}" -port "${port}" &
second_pid=$!
EXTRA_PIDS="${EXTRA_PIDS} ${second_pid}"
sleep 0.1
: > "${fail_file}"
set +e
wait "${start_pid}"
status=$?
set -e
[ "${status}" -ne 0 ] || fail "multi-process rollback unexpectedly returned success"
[ -f "${data}/.upgrade_guard_blocked" ] || fail "multi-process rollback lost blocked marker"
[ ! -e "${data}/db/upgrade-failures" ] || fail "multi-process rollback created isolation directory"
assert_current_data_untouched "${data}"
[[ "$(cat "${data}/multi-process.out")" == *"仍在运行"* ]] || fail "multi-process rollback missing live-process refusal"
kill -TERM "${second_pid}" 2>/dev/null || true
wait "${second_pid}" 2>/dev/null || true
expect_start_blocked "${data}" "${app}"

# 7f. 磁盘/路径失败：隔离目录无法创建时仍保留 marker，且不能搬移 DB/附件。
data="${TMP}/isolation-failure/data"
app="${TMP}/isolation-failure/app"
port=$(free_port)
write_fake_app "${app}" fail "${port}"
prepare_guard_data "${data}" "${port}"
printf 'not a directory\n' > "${data}/db/upgrade-failures"
set +e
output=$(TRIM_PKGVAR="${data}" TRIM_APPDEST="${app}" FAKE_MODE=fail \
    RENTAL_UPGRADE_GUARD_ATTEMPTS=3 RENTAL_UPGRADE_GUARD_INTERVAL=0.1 \
    bash "${ROOT}/fnpack/cmd/main" start 2>&1)
status=$?
set -e
[ "${status}" -ne 0 ] || fail "isolation directory failure unexpectedly returned success"
[ -f "${data}/.upgrade_guard_blocked" ] || fail "isolation directory failure lost blocked marker"
assert_current_data_untouched "${data}"
[[ "${output}" == *"无法创建隔离目录"* ]] || fail "isolation directory failure missing explicit message: ${output}"
expect_start_blocked "${data}" "${app}"

# 7g. 原子 marker 写入中断留下的临时文件也必须阻止再次升级。
data="${TMP}/temp-marker/data"
mkdir -p "${data}"
printf 'partial marker\n' > "${data}/.upgrade_guard_blocked.tmp.interrupted"
set +e
output=$(TRIM_PKGVAR="${data}" bash "${ROOT}/fnpack/cmd/upgrade_init" 2>&1)
status=$?
set -e
[ "${status}" -ne 0 ] || fail "upgrade_init ignored interrupted marker write"
[[ "${output}" == *"未完成的升级保护标记写入"* ]] || fail "interrupted marker missing explicit guidance: ${output}"

# 8. 正常首次安装没有 guard 元数据时保持原有快速启动路径。
data="${TMP}/first-install/data"
app="${TMP}/first-install/app"
port=$(free_port)
write_fake_app "${app}" success "${port}"
mkdir -p "${data}"
printf '%s\n' "${port}" > "${data}/service_port"
TRIM_PKGVAR="${data}" TRIM_APPDEST="${app}" FAKE_MODE=success \
    bash "${ROOT}/fnpack/cmd/main" start
[ ! -e "${data}/.upgrade_guard.verified.json" ] || fail "first install unexpectedly created guard metadata"
TRIM_PKGVAR="${data}" TRIM_APPDEST="${app}" bash "${ROOT}/fnpack/cmd/main" stop

echo "[PASS] upgrade guard tests completed"
