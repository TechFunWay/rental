ARG VERSION=dev
ARG BUILD_TIME=unknown
ARG GIT_COMMIT=unknown

FROM node:20-alpine AS frontend-builder
WORKDIR /app/web
COPY web/package*.json ./
RUN npm ci
COPY web/ ./
RUN npm run build

FROM golang:1.26-alpine AS backend-builder
ARG VERSION
ARG BUILD_TIME
ARG GIT_COMMIT
# CGO 必须开（mattn/go-sqlite3），而 alpine 的 golang 镜像默认没有 C 编译器，
# 不装 gcc + musl-dev 会报 "cgo: C compiler \"gcc\" not found"（2026-12-02 实测）。
RUN apk add --no-cache gcc musl-dev
WORKDIR /app/server
COPY server/go.mod server/go.sum ./
RUN go mod download
COPY server/ ./
COPY scripts/watchtower-backup.go /tmp/watchtower-backup.go
# helper 需要 mattn/go-sqlite3 读取本地管理员 API Key 并复核备份数据库。
# 使用 musl 静态链接，最终 scratch 镜像无需任何动态库或 shell。
RUN CGO_ENABLED=1 GOOS=linux go build -trimpath \
  -ldflags '-s -w -linkmode external -extldflags "-static"' \
  -o /tmp/watchtower-backup /tmp/watchtower-backup.go
# 注意：输出名不能叫 rental —— server/ 下已有 rental/ 业务包目录，-o rental 会让
# Go 把二进制塞进那个目录，最终镜像 COPY 到的是源码目录而非可执行文件（2026-12-02 实测）。
RUN CGO_ENABLED=1 GOOS=linux go build -trimpath \
	  -ldflags "-X smallgo/server/version.Version=${VERSION} -X smallgo/server/version.BuildTime=${BUILD_TIME} -X smallgo/server/version.GitCommit=${GIT_COMMIT} -X smallgo/server/version.AppName=rental" \
	  -o /tmp/app-rental .

FROM alpine:3.20
RUN apk add --no-cache ca-certificates tzdata
RUN adduser -D -u 1000 appuser
WORKDIR /app
COPY --from=backend-builder /tmp/app-rental ./rental
COPY --from=backend-builder /tmp/watchtower-backup /usr/local/bin/watchtower-backup
COPY --from=frontend-builder /app/web/dist ./static/dist
RUN mkdir -p /app/data && chown -R appuser:appuser /app
USER appuser
EXPOSE 8910
VOLUME ["/app/data"]
HEALTHCHECK --interval=30s --timeout=5s --retries=3 \
  CMD ["./rental", "-healthcheck"]
ENTRYPOINT ["./rental"]
CMD ["-data-dir", "/app/data", "-web-dir", "./static/dist"]
