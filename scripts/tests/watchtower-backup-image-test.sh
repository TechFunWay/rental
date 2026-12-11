#!/bin/bash
set -euo pipefail

ROOT_DIR="$(cd "$(dirname "$0")/../.." && pwd)"
cd "$ROOT_DIR"
TMP_DIR=$(mktemp -d)
IMAGE="rental-watchtower-backup-test:$$"
PY_PID=""
cleanup() {
  if [ -n "$PY_PID" ]; then
    kill "$PY_PID" >/dev/null 2>&1 || true
    wait "$PY_PID" 2>/dev/null || true
  fi
  docker image rm "$IMAGE" >/dev/null 2>&1 || true
  rm -rf "$TMP_DIR"
}
trap cleanup EXIT

mkdir -p "$TMP_DIR/go-cache" "$TMP_DIR/data/db" "$TMP_DIR/data/full-backups" "$TMP_DIR/data/attachments"
export GOCACHE="$TMP_DIR/go-cache"
export ZIG_GLOBAL_CACHE_DIR="$TMP_DIR/zig-global-cache"
export ZIG_LOCAL_CACHE_DIR="$TMP_DIR/zig-local-cache"
ZIG_BIN="${ZIG:-$(command -v zig 2>/dev/null || true)}"
[ -n "$ZIG_BIN" ] && [ -x "$ZIG_BIN" ] || { echo "FAIL: 未找到 zig 编译器" >&2; exit 1; }

build_helper() {
  local arch="$1"
  local output="$2"
  local target
  case "$arch" in
    amd64) target="x86_64-linux-musl" ;;
    arm64) target="aarch64-linux-musl" ;;
    *) echo "unsupported arch: $arch" >&2; return 1 ;;
  esac
  (
    cd server
    CGO_ENABLED=1 GOOS=linux GOARCH="$arch" CC="$ZIG_BIN cc -target $target" \
      go build -trimpath \
      -ldflags "-s -w -linkmode external -extldflags \"-static\"" \
      -o "$output" ../scripts/watchtower-backup.go
  )
  file "$output" | grep -q "statically linked" || {
    echo "FAIL: linux/$arch backup helper 不是静态二进制" >&2
    return 1
  }
}

for arch in amd64 arm64; do
  build_helper "$arch" "$TMP_DIR/watchtower-backup-$arch"
done
HOST_ARCH=$(go env GOARCH)
build_helper "$HOST_ARCH" "$TMP_DIR/watchtower-backup"

cat > "$TMP_DIR/Dockerfile" <<'EOF'
FROM scratch
COPY watchtower-backup /usr/local/bin/watchtower-backup
ENTRYPOINT ["/usr/local/bin/watchtower-backup"]
EOF
docker build -t "$IMAGE" "$TMP_DIR" >/dev/null

# 本地 mock 应用接口：返回一份由真实 SQLite 与附件组成的全盘备份 ZIP。
python3 - "$TMP_DIR" <<'PY' &
import hashlib
import json
import os
import sqlite3
import sys
import zipfile
from http.server import BaseHTTPRequestHandler, HTTPServer

root = sys.argv[1]
data_dir = os.path.join(root, "data")
db_path = os.path.join(data_dir, "db", "rental.db")
conn = sqlite3.connect(db_path)
conn.execute("PRAGMA journal_mode=WAL")
conn.execute("CREATE TABLE users (id INTEGER PRIMARY KEY, username TEXT, role TEXT, status INTEGER, api_key TEXT, is_super INTEGER, admin_perms TEXT)")
conn.execute("INSERT INTO users VALUES (1, ?, ?, 1, ?, 1, ?)", ("admin", "admin", "test-api-key", "[\"backup\"]"))
conn.commit()
conn.close()

with open(os.path.join(data_dir, "attachments", "photo.png"), "wb") as handle:
    handle.write(b"attachment")

snapshot_path = os.path.join(root, "snapshot.db")
conn = sqlite3.connect(snapshot_path)
conn.execute("CREATE TABLE items (id INTEGER PRIMARY KEY, value INTEGER)")
conn.execute("INSERT INTO items(value) VALUES (42)")
conn.commit()
conn.close()

archive_name = "fullbackup_20261209_120000.zip"
archive_path = os.path.join(data_dir, "full-backups", archive_name)
files = []
with open(snapshot_path, "rb") as handle:
    files.append(("database/rental.db", handle.read()))
with open(os.path.join(data_dir, "attachments", "photo.png"), "rb") as handle:
    files.append(("attachments/photo.png", handle.read()))
file_infos = []
with zipfile.ZipFile(archive_path, "w") as archive:
    for name, content in files:
        info = zipfile.ZipInfo(name)
        info.external_attr = 0o600 << 16
        info.compress_type = zipfile.ZIP_STORED
        archive.writestr(info, content)
        file_infos.append({"path": name, "size": len(content), "sha256": hashlib.sha256(content).hexdigest()})
    db_info = file_infos[0]
    manifest = {
        "format": "rental-full-backup",
        "format_version": 2,
        "created_at": "2026-12-09T12:00:00Z",
        "app": {"name": "rental", "version": "test"},
        "database": {"path": "database/rental.db", "size": db_info["size"], "sha256": db_info["sha256"], "integrity_check": "ok"},
        "trees": [],
        "files": file_infos,
    }
    info = zipfile.ZipInfo("manifest.json")
    info.external_attr = 0o600 << 16
    info.compress_type = zipfile.ZIP_DEFLATED
    archive.writestr(info, json.dumps(manifest))

class Handler(BaseHTTPRequestHandler):
    def do_POST(self):
        if self.path != "/api/rental/backups/full":
            self.send_error(404)
            return
        if self.headers.get("X-API-Key") != "test-api-key":
            self.send_error(401)
            return
        body = json.dumps({"code": 0, "message": "success", "data": {"name": archive_name, "missing_files": 0}}).encode()
        self.send_response(200)
        self.send_header("Content-Type", "application/json")
        self.send_header("Content-Length", str(len(body)))
        self.end_headers()
        self.wfile.write(body)

    def log_message(self, format, *args):
        pass

server = HTTPServer(("0.0.0.0", 0), Handler)
with open(os.path.join(root, "mock-port"), "w") as handle:
    handle.write(str(server.server_port))
server.serve_forever()
PY
PY_PID=$!
PORT_FILE="$TMP_DIR/mock-port"
for _ in $(seq 1 100); do
  [ -s "$PORT_FILE" ] && break
  kill -0 "$PY_PID" 2>/dev/null || { echo "FAIL: mock API 启动失败" >&2; exit 1; }
  sleep 0.1
done
[ -s "$PORT_FILE" ] || { echo "FAIL: mock API 未就绪" >&2; exit 1; }
MOCK_PORT=$(<"$PORT_FILE")

API_URL="http://host.docker.internal:$MOCK_PORT/api/rental/backups/full"
docker run --rm \
  --add-host host.docker.internal:host-gateway \
  -e DATA_DIR=/app/data \
  -e BACKUP_DIR=/app/data/backups \
  -e WATCHTOWER_BACKUP_API_URL="$API_URL" \
  -e WATCHTOWER_BACKUP_TIMEOUT=2m \
  -v "$TMP_DIR/data:/app/data" \
  "$IMAGE"

ARCHIVES=("$TMP_DIR"/data/backups/watchtower-*.zip)
[ -f "${ARCHIVES[0]}" ] || { echo "FAIL: 镜像内未生成备份" >&2; exit 1; }
ARCHIVE="${ARCHIVES[0]}"
[ -f "$ARCHIVE.sha256" ] || { echo "FAIL: 镜像内未生成 SHA256 清单" >&2; exit 1; }
python3 - "$ARCHIVE" <<'PY'
import hashlib
import os
import sys

archive = sys.argv[1]
with open(archive, "rb") as handle:
    digest = hashlib.sha256(handle.read()).hexdigest()
with open(archive + ".sha256", encoding="utf-8") as handle:
    sidecar = handle.read().strip()
want = digest + "  " + os.path.basename(archive)
if sidecar != want:
    raise SystemExit("FAIL: SHA256 清单不匹配: " + sidecar)
PY

# 备份接口不可用必须非 0 退出，Watchtower 才会中止升级。
set +e
docker run --rm \
  --add-host host.docker.internal:host-gateway \
  -e DATA_DIR=/app/data \
  -e BACKUP_DIR=/app/data/backups \
  -e WATCHTOWER_BACKUP_API_URL="http://host.docker.internal:1/api/rental/backups/full" \
  -e WATCHTOWER_BACKUP_TIMEOUT=5s \
  -v "$TMP_DIR/data:/app/data" \
  "$IMAGE" >/dev/null 2>&1
FAIL_STATUS=$?
set -e
[ "$FAIL_STATUS" -ne 0 ] || { echo "FAIL: 备份失败时 helper 仍返回 0" >&2; exit 1; }

echo "WATCHTOWER_BACKUP_IMAGE_TEST_PASS"
