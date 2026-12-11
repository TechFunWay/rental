# 租房管理交互式 setup 与后台守护

## 目标

小白用户不需要记端口、数据目录、前端目录等参数。运行 `rental setup` 后按提示逐项配置，默认保存到 `rental.config.json` 并以后台进程启动；关闭终端后服务继续运行。

## 使用方式

- Windows：双击 `启动.bat`（首次自动进入 setup；已配置后后台启动并打开浏览器）；重新配置用 `setup.bat`；停止用 `停止.bat`。
- macOS / Linux：运行 `./setup.sh`；以后用 `./start.sh`、`./stop.sh`、`./restart.sh`、`./status.sh`。
- 命令行等价命令：

```bash
rental setup
rental start
rental stop
rental restart
rental status
```

## 交互项

1. 监听地址（默认 `0.0.0.0`；只允许本机可填 `127.0.0.1`）
2. 端口（默认 `8910`）
3. 数据目录（默认 `./data`）
4. 前端目录（默认自动探测，发行包为 `./www`）
5. 上传目录（默认 `<数据目录>/uploads`）
6. 日志模式（默认 `release`，可选 `debug`）
7. 是否立即后台启动（输入 Y/n，回车默认 Y）
8. 是否打开浏览器（Windows/macOS 输入 Y/n，回车默认 Y）

所有路径会保存为绝对路径，避免从其他目录启动时找不到数据或前端。

## 配置文件

`rental.config.json` 默认保存在可执行文件目录；当前目录已存在该文件时优先使用当前目录。内容示例：

```json
{
  "host": "0.0.0.0",
  "port": 8910,
  "data_dir": "/绝对路径/data",
  "web_dir": "/绝对路径/www",
  "upload_dir": "/绝对路径/data/uploads",
  "log_mode": "release",
  "log_console": false,
  "rate_limit": 20,
  "cors_origin": "*",
  "log_retention_days": 30,
  "disable_stats": false
}
```

## 后台守护

- PID：`<数据目录>/rental.pid`
- 日志：`<数据目录>/logs/service.log`
- Unix 使用 Setsid 脱离终端；Windows 使用 DETACHED_PROCESS + CREATE_NEW_PROCESS_GROUP。
- 启动后轮询 `/api/health`，15 秒内未就绪则结束子进程并提示日志路径。
- 停止前核对 PID 对应可执行文件，过期 PID 不会误杀无关进程。
- 停止优先发送 SIGTERM（Windows 直接终止），10 秒后仍未退出则强制结束。

## 兼容性

- 原有 `rental -port ... -data-dir ...` 前台启动方式保持不变。
- 飞牛 `fnpack/cmd/main` 与 Docker 入口不受影响。
- 新增 `-host` / `HOST`，默认 `0.0.0.0`，与原 `:port` 行为一致。

## 验证

- 单元测试覆盖配置读写、启动参数、端口校验、URL 与交互输入。
- 真实终端完成 8 步交互配置，后台进程启动成功。
- 关闭终端后 `/api/health` 仍返回 200，进程继续运行。
- `stop`、`status`、`restart` 均通过。
- Windows 守护代码交叉编译通过。
