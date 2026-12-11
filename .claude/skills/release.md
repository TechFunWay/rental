# Release Workflow

Package a new version of smallgo and create a git tag.

## Steps

1. **Update version** — set in both `VERSION` and `app.json`:
   ```
   echo "v0.1.0" > VERSION
   ```
   Edit `app.json` → `version` field to `0.1.0`.

2. **Build all platforms** — runs frontend build + cross-compilation for 5 targets:
   ```bash
   bash scripts/build-all.sh
   ```

3. **Build fnOS packages** — builds `.fpk` packages using `fnpack build`:
   ```bash
   bash scripts/build-fnpack.sh
   ```

4. **Verify artifacts** — check that all packages exist:
   ```bash
   ls -lh release/v0.1.0/
   ```

5. **Commit and tag**:
   ```bash
   git add -A
   git commit -m "release: v0.1.0"
   git tag v0.1.0
   ```

## Config File

`app.json` at project root holds app metadata for both fnOS and Docker.

## fnpack 目录结构

`fnpack/` 是基于 `fnpack create` 生成的标准模板，**不要手动修改目录结构**。

```
fnpack/
├── manifest              # key=value 格式，= 两侧有空格
├── ICON.PNG              # 64x64
├── ICON_256.PNG          # 256x256
├── app/
│   └── ui/
│       ├── config        # 桌面入口定义
│       └── images/
│           ├── icon_64.png
│           └── icon_256.png
├── cmd/                  # 生命周期脚本（使用 TRIM_* 环境变量）
│   ├── main              # start/stop/status
│   ├── install_init
│   ├── install_callback
│   ├── upgrade_init
│   ├── upgrade_callback
│   ├── uninstall_init
│   ├── uninstall_callback
│   ├── config_init
│   └── config_callback
├── config/
│   ├── privilege         # run-as: package
│   └── resource          # data-share 声明
└── wizard/
    ├── install
    └── uninstall
```

## 构建流程

`scripts/build-fnpack.sh` 执行以下步骤：

1. 构建前端 → `web/dist/`
2. 交叉编译 Go 二进制 → `server/smallgo-linux-{arch}`
3. 复制 `fnpack/` 模板到临时目录
4. 将二进制放入 `app/smallgo`
5. 将前端文件放入 `app/ui/`
6. 用 `sed` 替换 manifest 中的 `platform`（amd64→x86, arm64→arm）和 `version`
7. 调用 `fnpack build` 生成 `.fpk`（自动验证文件完整性）

## 关键规则

- **不要手写 manifest 格式** — 必须符合 `fnpack create` 生成的格式（`=` 两侧有空格）
- **不要手打 tar 包** — 必须用 `fnpack build`，它会验证必要文件和格式
- **每个架构单独打包** — amd64 用 `platform=x86`，arm64 用 `platform=arm`
- `release/` 在 `.gitignore` 中，产物不入库

## Release 目录

```
release/v0.1.0/
  smallgo-darwin-amd64.tar.gz
  smallgo-darwin-arm64.tar.gz
  smallgo-linux-amd64.tar.gz
  smallgo-linux-arm64.tar.gz
  smallgo-windows-amd64.zip
  smallgo_amd64.fpk
  smallgo_arm64.fpk
```
