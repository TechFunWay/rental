#!/bin/bash
set -e

ROOT_DIR="$(cd "$(dirname "$0")/.." && pwd)"
cd "$ROOT_DIR"

APP_NAME="rental"
PACKAGE_PREFIX="techfunway-rental"
VERSION=$(cat VERSION | tr -d '\n')
VERSION="${VERSION#v}"
BUILD_TIME=$(date +%Y-%m-%dT%H:%M:%S)
GIT_COMMIT=$(git rev-parse --short HEAD 2>/dev/null || echo "unknown")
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
  (cd "${BUILD_DIR}" && zip -qr "screenshots-v${VERSION}.zip" screenshots)
  echo "Copied screenshots and screenshots-v${VERSION}.zip"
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
      go build -ldflags "${LDFLAGS} -extldflags -static" -o "${BINARY_NAME}" .
    cd "$ROOT_DIR"
  elif [ "$GOOS" = "windows" ]; then
    # Windows 也必须开 CGO：SQLite 驱动是 mattn/go-sqlite3，没有纯 Go 实现。交叉编译
    # 时 CGO_ENABLED 默认是 0，编出来的是官方 stub——程序能启动，一碰数据库就报
    # "go-sqlite3 requires cgo to work"。改用 mingw-w64 编真正的 CGO 二进制。
    if command -v x86_64-w64-mingw32-gcc >/dev/null 2>&1; then
      cd server
      CGO_ENABLED=1 GOOS=$GOOS GOARCH=$GOARCH CC=x86_64-w64-mingw32-gcc \
        go build -ldflags "${LDFLAGS} -extldflags -static" -o ${BINARY_NAME}.exe .
      cd "$ROOT_DIR"
    else
      # 本机没有 mingw-w64（如 macOS 上 Homebrew 不可写装不上）时，改用 Debian 容器
      # 里的 gcc-mingw-w64-x86-64 编译，产物与宿主机 mingw 编出的等价。
      echo "  本机未找到 x86_64-w64-mingw32-gcc，改用 Docker 容器（gcc-mingw-w64-x86-64）编译 Windows 版..."
      docker run --rm \
        -v "${ROOT_DIR}/server:/src" \
        -v "go-build-cache:/root/.cache/go-build" \
        -v "go-mod-cache:/go/pkg/mod" \
        -w /src \
        -e "LDFLAGS=${LDFLAGS}" \
        -e "BINARY_NAME=${BINARY_NAME}" \
        golang:1.26-bookworm \
        sh -c 'apt-get update -qq && apt-get install -y -qq gcc-mingw-w64-x86-64 >/dev/null 2>&1 && CGO_ENABLED=1 GOOS=windows GOARCH=amd64 CC=x86_64-w64-mingw32-gcc go build -ldflags "$LDFLAGS -extldflags -static" -o "${BINARY_NAME}.exe" .'
      if [ ! -f "server/${BINARY_NAME}.exe" ]; then
        echo "错误：Windows 二进制未生成（容器内 mingw 编译失败）"
        exit 1
      fi
    fi
  else
    cd server
    CGO_ENABLED=1 GOOS=$GOOS GOARCH=$GOARCH go build -ldflags "${LDFLAGS}" -o ${BINARY_NAME} .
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
      cp scripts/windows/启动.bat scripts/windows/使用说明.txt "${BUILD_DIR}/${OUTPUT_NAME}/"
      # bat 必须 CRLF，否则 Windows 下 rem 注释与换行会串行（生成时已是 CRLF，
      # 这里再兜一次，防止有人用编辑器改成 LF 后重新打包）。
      for f in start.bat; do
        if [ -f "${BUILD_DIR}/${OUTPUT_NAME}/$f" ]; then
          sed -i.bak 's/$/\r/' "${BUILD_DIR}/${OUTPUT_NAME}/$f" 2>/dev/null || true
          rm -f "${BUILD_DIR}/${OUTPUT_NAME}/$f.bak"
        fi
      done
    fi
  else
    cp server/${BINARY_NAME} ${BUILD_DIR}/${OUTPUT_NAME}/rental
    rm server/${BINARY_NAME}
  fi

  cp -r server/static/dist ${BUILD_DIR}/${OUTPUT_NAME}/www

  cd "${ROOT_DIR}/${BUILD_DIR}"
  if [ "$GOOS" = "windows" ]; then
    # 中文文件名（启动.bat / 使用说明.txt）必须带 UTF-8 标志位，否则 Windows
    # 资源管理器解压出来是乱码；Info-ZIP 的 zip 不置这个标志，改用 Python。
    python3 "${ROOT_DIR}/scripts/mkzip.py" . "${OUTPUT_NAME}"
  else
    COPYFILE_DISABLE=1 tar czf ${OUTPUT_NAME}.tar.gz ${OUTPUT_NAME}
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
    cp deploy/docker-compose.version.yml "${BUILD_DIR}/docker-compose.version.yml"
  fi
  echo "Copied docker-compose files"
fi

find "${BUILD_DIR}" -name '.DS_Store' -delete

# 目录说明：告诉用户每个文件是什么、哪个能装飞牛（2026-12-02 实测有用户
# 把 docker-multiarch.oci.tar 当飞牛安装包导入，报「格式错误」）。
if [ -f "${ROOT_DIR}/scripts/RELEASE-README.txt" ]; then
  cp "${ROOT_DIR}/scripts/RELEASE-README.txt" "${BUILD_DIR}/"
fi

echo "All builds completed in ${BUILD_DIR}/"
