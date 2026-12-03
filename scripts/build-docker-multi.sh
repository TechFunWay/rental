#!/bin/bash
set -euo pipefail

# PUSH=1（或 --push）：除本地 OCI 归档外，把同一份合并 manifest 推到
# Docker Hub（techfunways/rental 的 v<版本> / <版本> / latest 三个 tag），
# 需已 docker login。不开时与历史行为完全一致。
PUSH="${PUSH:-0}"
for arg in "$@"; do
  [ "$arg" = "--push" ] && PUSH=1
done

ROOT_DIR="$(cd "$(dirname "$0")/.." && pwd)"
cd "$ROOT_DIR"

APP_NAME="techfunway-rental"
IMAGE_NAME="techfunways/rental"
BUILDER_NAME="${BUILDER_NAME:-techfunway-rental-multiarch}"
VERSION="$(cat VERSION | tr -d '\n')"
VERSION="${VERSION#v}"
RELEASE_DIR="${ROOT_DIR}/release/v${VERSION}"
OCI_FILE="${RELEASE_DIR}/${APP_NAME}-v${VERSION}-docker-multiarch.oci.tar"

if ! command -v docker >/dev/null 2>&1; then
  echo "Error: Docker is required to build the multi-platform image."
  exit 1
fi

if [ ! -d "$RELEASE_DIR" ]; then
  echo "Missing ${RELEASE_DIR}. Build release archives first: make build-all"
  exit 1
fi

# build-all 压缩后即清理中间目录；多平台构建需要 linux 平台目录，
# 缺失时从对应的 tar.gz 解包，用完在脚本末尾清理。
DOCKER_TMP_DIRS=()
for arch in amd64 arm64; do
  DIR_NAME="${APP_NAME}-v${VERSION}-linux-${arch}"
  if [ ! -d "${RELEASE_DIR}/${DIR_NAME}" ]; then
    TAR_FILE="${RELEASE_DIR}/${DIR_NAME}.tar.gz"
    if [ ! -f "${TAR_FILE}" ]; then
      echo "Missing ${TAR_FILE}. Run: bash scripts/build-all.sh"
      exit 1
    fi
    tar -xzf "${TAR_FILE}" -C "${RELEASE_DIR}"
    DOCKER_TMP_DIRS+=("${RELEASE_DIR}/${DIR_NAME}")
  fi
done

find "${RELEASE_DIR}" -name '.DS_Store' -delete 2>/dev/null || true
rm -f "${OCI_FILE}"

# 合并 manifest 的 OCI 归档必须用 docker-container 驱动的 builder，
# 默认驱动不推 registry 导不出多平台合并结果。
if ! docker buildx inspect "${BUILDER_NAME}" >/dev/null 2>&1; then
  docker buildx create --name "${BUILDER_NAME}" --driver docker-container --bootstrap >/dev/null
fi

echo "Building ${IMAGE_NAME}:v${VERSION} for linux/amd64,linux/arm64..."
echo "Writing local OCI image archive (no registry push): ${OCI_FILE}"

CONTEXT_DIR="${ROOT_DIR}/build/docker-multi-context"
rm -rf "${CONTEXT_DIR}"
mkdir -p "${CONTEXT_DIR}"
trap 'rm -rf "${CONTEXT_DIR}"; for d in "${DOCKER_TMP_DIRS[@]:-}"; do [ -n "$d" ] && rm -rf "$d"; done' EXIT

# 用已编译好的双架构二进制 + FROM scratch 组镜像，避免 buildx 再拉基础镜像。
#
# scratch 里既没有 /bin/sh 也没有 /etc/ssl/certs，两件事必须自己带上：
#   1. CA 证书 —— 不带的话任何 HTTPS 出站都报
#      `x509: certificate signed by unknown authority`（匿名统计上报、检查更新、
#      备份发邮件全都会失败）。2026-12-02 用户实测 docker 安装后日志刷这条。
#   2. 时区数据 —— 不带的话 TZ=Asia/Shanghai 退化成 UTC，账单日期与日志时间差 8 小时。
CA_SRC="/etc/ssl/cert.pem"
if [ ! -f "${CA_SRC}" ]; then
  echo "Error: 找不到宿主机 CA 证书 ${CA_SRC}，无法构建可走 TLS 的镜像。" >&2
  exit 1
fi
mkdir -p "${CONTEXT_DIR}/payload/etc/ssl"
cp "${CA_SRC}" "${CONTEXT_DIR}/payload/etc/ssl/cert.pem"

mkdir -p "${CONTEXT_DIR}/payload/usr/share/zoneinfo/Asia"
for z in Asia/Shanghai UTC GMT; do
  if [ -f "/usr/share/zoneinfo/${z}" ]; then
    mkdir -p "$(dirname "${CONTEXT_DIR}/payload/usr/share/zoneinfo/${z}")"
    cp "/usr/share/zoneinfo/${z}" "${CONTEXT_DIR}/payload/usr/share/zoneinfo/${z}"
  else
    echo "Warning: /usr/share/zoneinfo/${z} 不存在，该时区会退回 UTC。" >&2
  fi
done

# 可写的临时目录（scratch 里没有 /tmp，有些库会写临时文件）。
mkdir -p "${CONTEXT_DIR}/payload/tmp"
touch "${CONTEXT_DIR}/payload/tmp/.keep"
chmod 1777 "${CONTEXT_DIR}/payload/tmp"

cat > "${CONTEXT_DIR}/Dockerfile" <<'EOF'
FROM scratch

ARG TARGETARCH
ARG VERSION

LABEL org.opencontainers.image.title="techfunway-rental"
LABEL org.opencontainers.image.description="面向房东、公寓与宿舍管理者的租房管理系统"
LABEL org.opencontainers.image.version="${VERSION}"
LABEL org.opencontainers.image.source="https://github.com/TechFunWay/rental"

WORKDIR /app
COPY techfunway-rental-v${VERSION}-linux-${TARGETARCH}/rental /app/rental
COPY techfunway-rental-v${VERSION}-linux-${TARGETARCH}/www /app/static/dist
COPY payload/etc/ssl/cert.pem /etc/ssl/cert.pem
COPY payload/usr/share/zoneinfo /usr/share/zoneinfo
COPY --chmod=1777 payload/tmp /tmp

EXPOSE 8910
VOLUME ["/app/data"]

ENV PORT=8910
ENV DATA_DIR=/app/data
ENV TZ=Asia/Shanghai

ENTRYPOINT ["/app/rental"]
CMD ["-data-dir", "/app/data", "-web-dir", "./static/dist", "-device-type", "docker"]
EOF

# ARG VERSION 需要在 COPY 路径展开前注入到上下文目录名（buildkit 支持 ${VERSION} 在 COPY 源路径）
# 上面的 Dockerfile 在 COPY 中使用 ${VERSION}，build-arg 会在该行生效。

for arch in amd64 arm64; do
  cp -a "${RELEASE_DIR}/${APP_NAME}-v${VERSION}-linux-${arch}" "${CONTEXT_DIR}/"
done

docker buildx build \
  --builder "${BUILDER_NAME}" \
  --platform linux/amd64,linux/arm64 \
  --build-arg "VERSION=${VERSION}" \
  -t "${IMAGE_NAME}:v${VERSION}" \
  -t "${IMAGE_NAME}:latest" \
  --output "type=oci,dest=${OCI_FILE}" \
  "${CONTEXT_DIR}"

echo "Multi-platform OCI image archive completed: ${OCI_FILE}"
echo "Load it on a target with: docker load -i ${OCI_FILE}"

# PUSH=1：把同一份多平台合并 manifest 推到 Docker Hub（需已 docker login）
if [ "${PUSH}" = "1" ]; then
  echo ""
  echo "Pushing multi-platform image to Docker Hub: ${IMAGE_NAME}:v${VERSION} / :latest"
  docker buildx build \
    --builder "${BUILDER_NAME}" \
    --platform linux/amd64,linux/arm64 \
    --push \
    --build-arg "VERSION=${VERSION}" \
    -t "${IMAGE_NAME}:v${VERSION}" \
    -t "${IMAGE_NAME}:latest" \
    "${CONTEXT_DIR}"
  echo "Pushed ${IMAGE_NAME}:v${VERSION} and ${IMAGE_NAME}:latest (amd64+arm64 merged manifest)"
fi
