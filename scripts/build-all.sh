#!/bin/bash
set -e

ROOT_DIR="$(cd "$(dirname "$0")/.." && pwd)"
cd "$ROOT_DIR"

archive_tar() {
  local output=$1 directory=$2
  # BSD tar（macOS）与 GNU tar 都支持这些长选项：归档内不记录打包机账号。
  COPYFILE_DISABLE=1 tar --uid 0 --gid 0 --uname root --gname root -czf "$output" "$directory"
}

sanitize_zip_metadata() {
  local archive=$1
  # mkzip.py 负责中文文件名编码；这里再把时间、权限、扩展字段等个人元数据固定。
  python3 - "$archive" <<'PY'
import os
import sys
import zipfile

archive = sys.argv[1]
tmp = archive + ".sanitized"
with zipfile.ZipFile(archive, "r") as src, zipfile.ZipFile(tmp, "w", zipfile.ZIP_DEFLATED) as dst:
    dst.comment = b""
    for info in src.infolist():
        name = info.filename
        basename = name.rsplit("/", 1)[-1]
        if basename == ".DS_Store" or basename.startswith("._"):
            continue
        clean = zipfile.ZipInfo(name, date_time=(1980, 1, 1, 0, 0, 0))
        clean.compress_type = zipfile.ZIP_DEFLATED
        clean.create_system = 0
        clean.external_attr = 0x10 if info.is_dir() else 0x20
        clean.internal_attr = 0
        clean.extra = b""
        clean.comment = b""
        dst.writestr(clean, src.read(info))
os.replace(tmp, archive)
PY
}

write_sha256sums() {
  local directory=$1
  (
    cd "$directory"
    : > SHA256SUMS.txt
    for artifact in *.tar.gz *.zip *.fpk *.oci.tar docker-compose.yml docker-compose.latest.yml docker-compose.version.yml; do
      [ -f "$artifact" ] || continue
      if command -v sha256sum >/dev/null 2>&1; then
        sha256sum "$artifact"
      else
        shasum -a 256 "$artifact"
      fi
    done >> SHA256SUMS.txt
  )
}

packaging_self_test() {
  local tmp=$1
  mkdir -p "$tmp/tar-root/www" "$tmp/zip-root/www"
  printf 'hello\n' > "$tmp/tar-root/www/index.html"
  printf 'hello\n' > "$tmp/zip-root/www/index.html"
  ( cd "$tmp" && archive_tar fixture.tar.gz tar-root )
  python3 - "$tmp/fixture.tar.gz" <<'PY'
import sys, tarfile
with tarfile.open(sys.argv[1], "r:gz") as tf:
    member = next(m for m in tf.getmembers() if m.isfile())
    assert (member.uid, member.gid, member.uname, member.gname) == (0, 0, "root", "root"), member
PY
  python3 - "$tmp/zip-root" "$tmp/fixture.zip" <<'PY'
import struct, sys, zipfile
root, output = sys.argv[1:]
with zipfile.ZipFile(output, "w") as zf:
    info = zipfile.ZipInfo("zip-root/中文.txt", date_time=(2024, 5, 6, 7, 8, 10))
    info.create_system = 3
    info.external_attr = 0o100600 << 16
    info.extra = struct.pack("<HH4s", 0xCAFE, 4, b"meta")
    info.comment = b"personal"
    zf.writestr(info, b"hello")
PY
  sanitize_zip_metadata "$tmp/fixture.zip"
  python3 - "$tmp/fixture.zip" <<'PY'
import sys, zipfile
with zipfile.ZipFile(sys.argv[1]) as zf:
    assert zf.comment == b""
    assert zf.namelist() == ["zip-root/中文.txt"], zf.namelist()
    for info in zf.infolist():
        assert info.date_time == (1980, 1, 1, 0, 0, 0), info
        assert info.create_system == 0, info
        assert info.extra == b"" and info.comment == b"", info
PY
  printf 'artifact\n' > "$tmp/artifact.tar.gz"
  write_sha256sums "$tmp"
  grep -q 'artifact.tar.gz$' "$tmp/SHA256SUMS.txt"
  echo "PASS build-all packaging helpers"
}

if [ "${1:-}" = "--packaging-self-test" ]; then
  [ -n "${2:-}" ] || { echo "usage: $0 --packaging-self-test <temp-dir>" >&2; exit 2; }
  packaging_self_test "$2"
  exit 0
fi

APP_NAME="rental"
PACKAGE_PREFIX="techfunway-rental"
VERSION=$(cat VERSION | tr -d '\n')
VERSION="${VERSION#v}"
BUILD_TIME=$(date +%Y-%m-%dT%H:%M:%S)
GIT_COMMIT=$(git rev-parse --short HEAD 2>/dev/null || echo "unknown")
if [[ -n "$(git status --porcelain 2>/dev/null)" ]]; then
  GIT_COMMIT="${GIT_COMMIT}-dirty"
fi
LDFLAGS="-X smallgo/server/version.Version=${VERSION} -X smallgo/server/version.BuildTime=${BUILD_TIME} -X smallgo/server/version.GitCommit=${GIT_COMMIT} -X smallgo/server/version.AppName=${APP_NAME}"

echo "Building frontend..."
cd web && npm ci && npm run build && cd ..

echo "Copying frontend..."
rm -rf server/static/dist
cp -r web/dist server/static/dist

BUILD_DIR="release/v${VERSION}"
rm -rf ${BUILD_DIR}
mkdir -p ${BUILD_DIR}

# 发行目录自包含 README 截图（真实来源仍以 docs/screenshots/ 为准）。
if [ -d docs/screenshots ]; then
  mkdir -p "${BUILD_DIR}/screenshots"
  cp docs/screenshots/*.png "${BUILD_DIR}/screenshots/"
  echo "Copied screenshots (local only, no zip)"
fi

if [ -f CHANGELOG.md ]; then
  cp CHANGELOG.md "${BUILD_DIR}/CHANGELOG.md"
fi

PLATFORMS=(
  "linux/amd64"
  "linux/arm64"
  "darwin/amd64"
  "darwin/arm64"
  "windows/amd64"
)

for PLATFORM in "${PLATFORMS[@]}"; do
  IFS="/" read -r GOOS GOARCH <<< "$PLATFORM"
  # 产物文件名里的系统名：Go 的 GOOS 叫 darwin，但用户只认 macos，
  # 产物一律写成 macos（2026-12-02 用户定调，全部应用统一）。
  LABEL="${GOOS/darwin/macos}"
  OUTPUT_NAME="${PACKAGE_PREFIX}-v${VERSION}-${LABEL}-${GOARCH}"
  BINARY_NAME="${APP_NAME}-${GOOS}-${GOARCH}"

  echo "Building ${OUTPUT_NAME}..."

  if [ "$GOOS" = "linux" ]; then
    # Linux 交叉编译统一用本机 zig cc：Apple Silicon 上 docker --platform linux/amd64
    # 会走 QEMU，Go 1.26 在 QEMU 下曾出现 bulkBarrierPreWrite 崩溃；zig 原生交叉编译
    # 更稳也更快（与 build-fnpack.sh 同一口径）。
    ZIG="${ZIG:-${ROOT_DIR}/../tmp/tools/zig-aarch64-macos-0.17.0/zig}"
    if [ ! -x "$ZIG" ]; then
      echo "错误：未找到 zig 编译器：$ZIG" >&2
      exit 1
    fi
    case "$GOARCH" in
      amd64) ZIG_TARGET="x86_64-linux-musl" ;;
      arm64) ZIG_TARGET="aarch64-linux-musl" ;;
      *) echo "错误：不支持的 Linux 架构：$GOARCH" >&2; exit 1 ;;
    esac
    cd server
    CGO_ENABLED=1 GOOS=linux GOARCH="$GOARCH" CC="$ZIG cc -target $ZIG_TARGET" \
      go build -trimpath -ldflags "${LDFLAGS} -extldflags -static" -o "${BINARY_NAME}" .
    cd "$ROOT_DIR"
  elif [ "$GOOS" = "windows" ]; then
    # Windows 也必须开 CGO：SQLite 驱动是 mattn/go-sqlite3，没有纯 Go 实现。交叉编译
    # 时 CGO_ENABLED 默认是 0，编出来的是官方 stub——程序能启动，一碰数据库就报
    # "go-sqlite3 requires cgo to work"。改用 mingw-w64 编真正的 CGO 二进制。
    if command -v x86_64-w64-mingw32-gcc >/dev/null 2>&1; then
      cd server
      CGO_ENABLED=1 GOOS=$GOOS GOARCH=$GOARCH CC=x86_64-w64-mingw32-gcc \
        go build -trimpath -ldflags "${LDFLAGS} -extldflags -static" -o ${BINARY_NAME}.exe .
      cd "$ROOT_DIR"
    else
      # 本机没有 mingw-w64 时，用本机 zig cc 的 mingw 目标编译 Windows 版——
      # **不再起 Docker 容器**（2026-12-06 用户定调：Docker 只用于镜像构建）。
      ZIG_BIN="${ZIG:-$(command -v zig 2>/dev/null || true)}"
      if [ -z "$ZIG_BIN" ] || [ ! -x "$ZIG_BIN" ]; then
        echo "错误：本机既没有 x86_64-w64-mingw32-gcc 也没有 zig，无法编 Windows 版" >&2
        echo "  装一个即可：brew install mingw-w64（或 brew install zig）" >&2
        exit 1
      fi
      echo "  本机未找到 x86_64-w64-mingw32-gcc，改用本机 zig cc（x86_64-windows-gnu）编译 Windows 版..."
      ( cd "$ROOT_DIR/server" && \
        ZIG_GLOBAL_CACHE_DIR="${ROOT_DIR}/../tmp/tools/zig-cache" \
        ZIG_LOCAL_CACHE_DIR="${ROOT_DIR}/../tmp/tools/zig-cache-local" \
        CGO_ENABLED=1 GOOS=windows GOARCH=amd64 CC="$ZIG_BIN cc -target x86_64-windows-gnu" \
          go build -trimpath -ldflags "${LDFLAGS} -extldflags -static" -o "${BINARY_NAME}.exe" . )
      if [ ! -f "server/${BINARY_NAME}.exe" ]; then
        echo "错误：Windows 二进制未生成（zig mingw 编译失败）"
        exit 1
      fi
    fi
  else
    cd server
    CGO_ENABLED=1 GOOS=$GOOS GOARCH=$GOARCH go build -trimpath -ldflags "${LDFLAGS}" -o ${BINARY_NAME} .
    cd "$ROOT_DIR"
  fi

  mkdir -p ${BUILD_DIR}/${OUTPUT_NAME}

  if [ "$GOOS" = "windows" ]; then
    cp server/${BINARY_NAME}.exe ${BUILD_DIR}/${OUTPUT_NAME}/rental.exe
    rm server/${BINARY_NAME}.exe
    # Windows 用户不熟悉命令行：直接双击 rental.exe 既没有窗口也看不到日志，
    # 很容易以为「程序没反应」；浏览器又因为找不到 www 报 404
    # （2026-12-02 实测反馈）。包内直接带上启动脚本与中文说明。
    if [ -d scripts/windows ]; then
      cp scripts/windows/启动.bat scripts/windows/setup.bat scripts/windows/停止.bat scripts/windows/使用说明.txt "${BUILD_DIR}/${OUTPUT_NAME}/"
      # bat 必须 CRLF，否则 Windows 下 rem 注释与换行会串行（生成时已是 CRLF，
      # 这里再兜一次，防止有人用编辑器改成 LF 后重新打包）。
      python3 - "${BUILD_DIR}/${OUTPUT_NAME}" <<'PY'
from pathlib import Path
import sys
for name in ['启动.bat', 'setup.bat', '停止.bat']:
    p = Path(sys.argv[1]) / name
    data = p.read_bytes().replace(b'\r\n', b'\n').replace(b'\n', b'\r\n')
    p.write_bytes(data)
PY
    fi
  else
    cp server/${BINARY_NAME} ${BUILD_DIR}/${OUTPUT_NAME}/rental
    rm server/${BINARY_NAME}
    if [ -d scripts/unix ]; then
      cp scripts/unix/*.sh "${BUILD_DIR}/${OUTPUT_NAME}/"
    fi
  fi

  cp -r server/static/dist ${BUILD_DIR}/${OUTPUT_NAME}/www

  cd "${ROOT_DIR}/${BUILD_DIR}"
  if [ "$GOOS" = "windows" ]; then
    # 中文文件名（启动.bat / 使用说明.txt）必须带 UTF-8 标志位，否则 Windows
    # 资源管理器解压出来是乱码；Info-ZIP 的 zip 不置这个标志，改用 Python。
    python3 "${ROOT_DIR}/scripts/mkzip.py" . "${OUTPUT_NAME}"
    sanitize_zip_metadata "${OUTPUT_NAME}.zip"
  else
    archive_tar "${OUTPUT_NAME}.tar.gz" "${OUTPUT_NAME}"
  fi
  cd "$ROOT_DIR"

  rm -rf ${BUILD_DIR}/${OUTPUT_NAME}

  echo "Built ${OUTPUT_NAME}"
done

# docker-compose：版本镜像 tag 钉死本版本；latest 文件原样复制。
if [ -d deploy ]; then
  sed "s|techfunways/rental:latest|techfunways/rental:v${VERSION}|" deploy/docker-compose.yml > "${BUILD_DIR}/docker-compose.yml"
  cp deploy/docker-compose.latest.yml "${BUILD_DIR}/docker-compose.latest.yml"
  if [ -f deploy/docker-compose.version.yml ]; then
    sed -E "s|techfunways/rental:v[0-9][^[:space:]]*|techfunways/rental:v${VERSION}|g" \
      deploy/docker-compose.version.yml > "${BUILD_DIR}/docker-compose.version.yml"
  fi
  echo "Copied docker-compose files"
fi

find "${BUILD_DIR}" -name '.DS_Store' -delete
write_sha256sums "${BUILD_DIR}"

# 目录说明：告诉用户每个文件是什么、哪个能装飞牛（2026-12-02 实测有用户
# 把 docker-multiarch.oci.tar 当飞牛安装包导入，报「格式错误」）。
if [ -f "${ROOT_DIR}/scripts/RELEASE-README.txt" ]; then
  cp "${ROOT_DIR}/scripts/RELEASE-README.txt" "${BUILD_DIR}/"
fi

echo "All builds completed in ${BUILD_DIR}/"
