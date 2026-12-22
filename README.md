# 租房管理（rental）

[![Release](https://img.shields.io/github/v/release/TechFunWay/rental)](https://github.com/TechFunWay/rental/releases/latest)
[![License](https://img.shields.io/github/license/TechFunWay/rental)](LICENSE)
[![Docker Image](https://img.shields.io/docker/v/techfunways/rental?sort=semver&label=docker%20image)](https://hub.docker.com/r/techfunways/rental)

面向个人房东、小型公寓运营者、工厂宿舍管理员的租房管理系统：结构化房源、租约到期提醒、月度抄表账单（水电气费用自动计算）、收款与欠缴跟踪、CSV 模板导入导出、收费单据打印；电脑端表格与手机端卡片双布局，支持飞牛 fnOS 一键登录与 Docker 自托管。

> A self-hosted rental management app for landlords, small apartment operators and dorm managers: rooms, tenants, monthly meter readings, bills, payments and receipts — with desktop tables and a mobile card layout. Docker / fnOS NAS ready.

版本功能与修复记录见 [CHANGELOG.md](./CHANGELOG.md)。最新安装包见 [Releases](https://github.com/TechFunWay/rental/releases)。

基于 [smallgo](https://gitee.com/TechFunWay/smallgo) 应用框架实例化（Go/Gin/GORM/SQLite + Vue 3/TS/Vite/Pinia/Tailwind），默认端口 **8910**。

如果这个项目对你有帮助，欢迎[支持作者](#支持作者)。

## 界面预览

> 以下截图为 v0.11.0 实拍，数据为演示用示例数据（假姓名、假号码）。

**总览**：房源总数、在住人数、本月实收与欠缴，以及当月收缴情况一屏看全。

![总览](docs/screenshots/dashboard.png)

**抄表账单**：月度账单列出抄表读数（上月 → 本月）、各项费用与欠缴状态；顶部可按账期、类型、状态、区域等筛选。

![抄表账单](docs/screenshots/bills.png)

**账单详情**：点开一张账单看费用明细、已收与欠缴，以及每笔收款流水（含实收、收款方式与凭证）。

![账单详情](docs/screenshots/bill-detail.png)

**收费单据**：可打印或另存 PDF 的收费单据，含计租区间、已收与实收金额。

![收费单据](docs/screenshots/receipt.png)

**登记收款**：填本次收款合计、实际收款（可抹零）与收款方式，并上传转账截图凭证。

![登记收款](docs/screenshots/pay-dialog.png)

**收款记录**：每笔收款的时间、房号、租户、账期、项目明细，以及实收 / 收款方式 / 凭证；顶部可切换统计口径（按入账 / 按实收）。

![收款记录](docs/screenshots/payments.png)

**统计分析**：按月查看应收、已收与收缴率，支持按入账 / 按实收两种口径。

![统计分析](docs/screenshots/analytics.png)

**统计报表**：选定账期区间（本月 / 上月 / 近 3 个月 / 今年，或起止账期）查看明细，列有房号、租户、各项费用、状态、交租时间、收款人；可按缴费状态、费用项目、收款人、关键词筛选，支持明细、按账期、按房源、按租户、按费用项目、按收款人六种维度，并可导出当前报表 CSV。

**抄表记录**：每房每月的水电气读数、用量与抄表时间，支持录入读数与抄表开票。

![抄表记录](docs/screenshots/meters.png)

**房源管理**：小区 / 楼栋 / 单元 / 楼层 / 房号，默认租金、水电单价、卫生费、管理费与抄表底数。

![房源管理](docs/screenshots/rooms.png)

**租户管理**：入住 / 退租、租约到期提醒、押金与缴费周期。

![租户管理](docs/screenshots/tenants.png)

**手机端**（390 × 844）：底部导航 + 卡片式列表。

<p>
  <img src="docs/screenshots/mobile-dashboard.png" width="300" alt="手机端总览" />
  <img src="docs/screenshots/mobile-bills.png" width="300" alt="手机端账单" />
  <img src="docs/screenshots/mobile-tenants.png" width="300" alt="手机端租户" />
</p>

> 移动端专属布局：底部导航栏、账单/房源/租户卡片式列表、弹窗自适应窄屏；桌面端保持全字段表格。明暗双主题自适应。更多界面截图见 [docs/screenshots/](docs/screenshots/)。

## 安装与使用（零基础照着做）

### 0. 先搞懂一件事：它是网页服务

**这个程序没有桌面窗口，也不是双击就弹界面的软件。** 它启动后会在你的电脑上开一个「网站」，
你用**浏览器**访问就能用。

- 推荐先运行 **setup 交互式配置**并选择后台启动；这样关闭黑色窗口，网站也会继续运行。
- 双击 `rental.exe` 之所以「没反应」，是因为它是**后台服务**，不带界面；
  请用下面 Windows 一节的 `启动.bat`，或手动在命令行里启动。
- 第一次打开要**注册**，第一个注册的账号自动成为管理员。

### 1. 选一种安装方式

| 你的情况 | 用哪个方式 | 一句话理由 |
|---|---|---|
| 有一台飞牛 NAS | [飞牛 fnOS](#6-方式五飞牛-fnos应用中心安装包) | 点几下装好，开机自启，手机随时访问 |
| 有 Docker（群晖/威联通/服务器/自己电脑） | [Docker](#5-方式四docker推荐-nas--服务器) | 一条命令，升级方便，数据不丢 |
| Windows 电脑，不想装任何东西 | [Windows](#2-方式一windows) | 解压即用 |
| Mac 电脑 | [macOS](#3-方式二macos) | 解压即用 |
| Linux 服务器 | [Linux](#4-方式三linux) | 解压即用，可配开机自启 |

下载渠道（五种方式都用这里的包）：

| 渠道 | 地址 |
|---|---|
| GitHub Releases（推荐） | <https://github.com/TechFunWay/rental/releases> —— 各平台压缩包、飞牛 `.fpk`、`docker-compose.yml` |
| Gitee 发行版 | <https://gitee.com/TechFunWay/rental/releases> —— 国内镜像，产物与 GitHub 一致 |
| Docker 镜像 | `docker pull techfunways/rental:latest`（amd64 / arm64 多平台） |
| 官网介绍页 | <https://techfunway.wycto.cn/fnapp/rental> |

**文件名怎么读**：`techfunway-rental-v0.7.9-windows-amd64.zip`

- `windows` / `macos` / `linux` = 系统（`macos` 就是 macOS）
- `amd64` = Intel/AMD 的 64 位（绝大多数电脑）；`arm64` = ARM 64 位（Apple 芯片、部分 NAS）
- `.zip` 是 Windows 包，`.tar.gz` 是 macOS / Linux 包，`.fpk` 是飞牛安装包

> Releases 里还有一个 `techfunway-rental-v0.7.9-docker-multiarch.oci.tar`：**它不是给你直接运行的程序，
> 也不能装进飞牛**（往飞牛应用中心导入会提示「格式错误」），而是打包好、含 amd64 + arm64 两个架构的
> Docker 镜像归档，供「没有网络」或「内网镜像仓库」的场景用 `docker load` 导入后再 `docker compose up`。
> 普通用户请忽略它，直接用 Docker 一节的镜像或 compose。
> （老版本文件名里没有 `docker-` 前缀，内容一样。）

### 2. 方式一：Windows

> **系统要求：Windows 10 / 11，64 位（x64）。**
> 本项目使用的 Go 自 1.21 起已不再支持 Windows 7 / 8 / 8.1——在这些老系统上程序无法启动
> （会报 `bcryptprimitives.dll not found` 或直接闪退）。**Win7 用户请改用 Docker 方式**，
> 或升级到 Windows 10 及以上。

1. **下载** `techfunway-rental-v<版本>-windows-amd64.zip`。
2. **解压**：右键压缩包 → 解压到当前文件夹。
   **不要在压缩包里直接双击运行**，必须先解压。
   解压后目录里应该有这几样，**`rental.exe` 和 `www` 文件夹两个都不能少、不能分开**：

   ```
   techfunway-rental-v0.7.9-windows-amd64\
   ├── rental.exe          ← 后端服务（含接口）
   ├── www\                ← 前端页面，缺了浏览器只会显示 404
   ├── 启动.bat            ← 第一次配置 / 以后后台启动（推荐）
   ├── setup.bat           ← 重新进入交互式配置
   ├── 停止.bat            ← 停止后台服务
   ├── rental.config.json  ← setup 后生成的端口与路径配置
   └── 使用说明.txt        ← 遇到问题先看这个
   ```

3. **启动（推荐）**：**双击 `启动.bat`**。第一次运行会进入交互式配置，依次询问监听地址、端口、
   数据目录、前端目录、上传目录、日志模式，最后询问是否后台启动。全部回车即可使用默认值。
   配置会保存为 `rental.config.json`；以后双击 `启动.bat` 会按保存的配置直接后台启动并打开浏览器，
   **关闭黑色窗口也不会停止服务**。启动成功后会显示访问地址。

   ```
   rental 0.7.8
   Web Dir:     ./www
   Access URL:  http://localhost:8910
   ```

   > 想重新配置就双击 `setup.bat`；停止服务双击 `停止.bat`。

4. **或者手动启动**：在解压出来的目录里，点地址栏输入 `cmd` 回车（在该目录打开命令行），然后输入：

   ```bat
   rental.exe setup
   ```

   > 注意写 `rental.exe`，**不要写 `./rental.exe`**——`./` 是 Linux / macOS 的写法，Windows 命令行不认，
   > 会提示「不是内部或外部命令」。

5. **打开使用**：浏览器地址栏输入 <http://localhost:8910>（以 setup 里填写的端口为准），先点「立即注册」建管理员账号。
6. **关闭服务**：双击 `停止.bat`，或在命令行执行 `rental.exe stop`。
7. **让手机也能访问**：见下面[常见问题](#9-常见问题)里的「手机怎么访问」。

### 3. 方式二：macOS

1. **先看芯片**：苹果菜单 → 关于本机 → 「芯片」一栏。
   `Apple M1 / M2 / M3 / M4` 下载 `macos-arm64`；`Intel` 下载 `macos-amd64`。
2. **解压**：双击 `.tar.gz` 即自动解压出同名文件夹。
3. **第一次运行会被系统拦住**（应用未签名，属正常现象）：右键点 `rental` 文件 → 打开 → 再点「打开」。
   或用终端执行一次：`xattr -d com.apple.quarantine ./rental`。
4. **启动**：打开「终端」，`cd` 到解压出来的目录，执行：

   ```bash
   ./setup.sh
   ```

   > `setup.sh` 会交互式询问端口和路径，并默认后台启动；关闭终端后服务继续运行。以后启动用 `./start.sh`，停止用 `./stop.sh`，查看状态用 `./status.sh`。

5. **打开使用**：浏览器访问 <http://localhost:8910>。

### 4. 方式三：Linux

1. **看架构**：`uname -m` —— `x86_64` 用 `linux-amd64`，`aarch64` 用 `linux-arm64`。
2. **解压并赋权**：

   ```bash
   tar -xzf techfunway-rental-v0.7.9-linux-amd64.tar.gz
   cd techfunway-rental-v0.7.9-linux-amd64
   chmod +x rental      # 不写这步会报 Permission denied
   ```

3. **交互式配置并后台启动（推荐）**：按提示设置端口和路径；默认后台运行，关闭终端也会继续。以后用 `./start.sh` / `./stop.sh` / `./status.sh` 管理。
4. **后台常驻（systemd）**：新建 `/etc/systemd/system/rental.service`：

   ```ini
   [Unit]
   Description=Rental 租房管理
   After=network.target
   
   [Service]
   Type=simple
   WorkingDirectory=/opt/rental
   ExecStart=/opt/rental/rental -data-dir /opt/rental/data
   Restart=always
   RestartSec=3
   User=rental
   
   [Install]
   WantedBy=multi-user.target
   ```

   ```bash
   sudo systemctl daemon-reload
   sudo systemctl enable --now rental
   sudo systemctl status rental      # 看是否 active (running)
   ```

5. **放行端口**：`sudo ufw allow 8910/tcp`（Debian/Ubuntu）或
   `sudo firewall-cmd --add-port=8910/tcp --permanent && sudo firewall-cmd --reload`（CentOS/RHEL）。

### 5. 方式四：Docker（推荐 NAS / 服务器）

1. **先装 Docker**：Windows / macOS 装 [Docker Desktop](https://www.docker.com/products/docker-desktop/)，
   Linux 用 `curl -fsSL https://get.docker.com | sh`。装完等托盘图标变绿，或 `docker info` 能正常输出再继续。
2. **推荐用 compose**：新建一个目录，放入 `docker-compose.yml`：

   ```yaml
   services:
     rental:
       image: techfunways/rental:latest
       container_name: techfunway-rental
       ports:
         - "8910:8910"            # 左边是电脑上的端口，右边是容器内端口，别改右边
       volumes:
         - ./data:/app/data        # 数据目录，映射到当前目录下的 data/
       environment:
         - ENV=release
         - DATA_DIR=/app/data
       restart: unless-stopped
   ```

   ```bash
   docker compose up -d        # 启动
   docker compose logs -f      # 看日志，Ctrl+C 退出查看（不会停服务）
   docker compose down         # 停止（数据在 ./data 里，不会丢）
   docker compose pull && docker compose up -d   # 升级
   ```

3. **或者一条命令**：

   ```bash
   docker run -d --name techfunway-rental \
     -p 8910:8910 \
     -v /你的路径/rental-data:/app/data \
     -e ENV=release -e DATA_DIR=/app/data \
     --restart unless-stopped \
     techfunways/rental:latest
   ```

4. **端口被占用**：改冒号**左边**的数字，例如 `-p 18910:8910`，然后访问 `http://localhost:18910`。
   改右边（容器内端口）会导致打不开，这是最常见的错误。
5. **数据在哪**：compose 用相对路径 `./data` 就是当前目录下的 `data/`；
   用命名卷的话，`docker volume inspect <卷名>` 能看到宿主机实际路径。
   **删容器不丢数据，删卷才丢。**

### 6. 方式五：飞牛 fnOS（应用中心安装包）

1. **看 CPU 架构**：飞牛「系统设置 → 关于」里看处理器。Intel / AMD 选 `x86`，ARM 选 `arm64`。
2. **下载** `techfunway-rental_v<版本>_x86.fpk` 或 `_arm64.fpk`。
3. **安装**：飞牛桌面 → 应用中心 → 右上角「手动安装」→ 选择下载的 `.fpk` → 等待完成。
4. **打开**：装好后桌面出现「租房管理」图标，点开即用。走飞牛统一网关，**不用记端口、不用自己输地址**。
5. **登录**：可以点「使用飞牛 NAS 登录」，也可以普通账号密码注册登录。
6. **数据位置**：存在飞牛的应用数据目录里，**卸载应用不会删数据**，重装 / 升级都不丢。

### 7. 启动参数逐项说明

用 `rental.exe -help`（macOS / Linux 用 `./rental -help`）可以随时看到这张表。

**推荐先用交互式配置，不用记参数：**

| 命令 | 作用 |
|---|---|
| `rental setup` | 逐项询问监听地址、端口、数据目录、前端目录、上传目录、日志模式，保存配置并默认后台启动 |
| `rental start` | 按 `rental.config.json` 后台启动；加 `--open` 同时打开浏览器 |
| `rental stop` | 停止后台服务 |
| `rental restart` | 重启后台服务 |
| `rental status` | 查看运行状态、访问地址、PID 与日志路径 |

Windows 可双击 `启动.bat`（首次自动进入 setup）、`setup.bat`（重新配置）、`停止.bat`；
macOS / Linux 可运行 `./setup.sh`、`./start.sh`、`./stop.sh`、`./restart.sh`、`./status.sh`。

| 参数 | 默认值 | 是干什么的 | 什么时候需要改 |
|---|---|---|---|
| `-port` | `8910` | 服务监听哪个端口，就是浏览器地址里 `:` 后面那个数字 | 端口被别的软件占用时改，例如 `-port 18910`，然后访问 `http://localhost:18910` |
| `-host` | 空（自动） | 直连端口监听地址。留空只绑本机 `127.0.0.1` 和本机各网卡的局域网 IPv4，**不监听 IPv6 全地址**（飞牛上架要求） | 一般不用改。只允许本机填 `127.0.0.1`；确实需要公网可达（全部 IPv4+IPv6，有暴露风险）填 `0.0.0.0`；飞牛包在「运行配置 → 监听地址」填 |
| `-data-dir` | `./data` | **所有数据都放这个文件夹**：数据库、上传的图片附件、日志 | 想把数据放到别的盘（如 NAS 存储空间、D 盘）时改 |
| `-web-dir` | 自动探测 | 前端页面文件所在目录。不填时按 `./` → `./www` → `./ui` → `./static/dist` 顺序找第一个含 `index.html` 的 | 一般**不用改**；只有自己把 `www` 挪到别处才需要指过去 |
| `-upload-dir` | `<数据目录>/uploads` | 通用上传接口的文件目录 | 业务证件照、表盘照片和合同分别固定在 `attachments/`、`contracts/`，不随此参数迁移；一般不用改 |
| `-logmode` | `release` | 日志详细程度；`debug` 会打印每个请求 | 排查问题时临时改成 `debug`，平时别动 |
| `-rate-limit` | `20` | 未登录接口每分钟最多请求几次，防刷 | 内网自用嫌慢可以设 `0`（不限） |
| `-cors-origin` | `*` | 允许哪些网址跨域调用接口 | 只在做二次开发、前后端分离部署时需要改 |
| `-log-retention-days` | `30` | 日志保留几天，超期自动删 | 想留更久就改大；`0` = 永久保留 |
| `-log-console` | 开（`true`） | 日志是否同时打印到命令行窗口 | 一般不用改。飞牛安装包内部已自动关闭（日志归 NAS） |
| `-device-type` | 空 | 只用于匿名统计里的「部署形态」标签 | 一般不用管 |
| `-disable-stats` | 关 | 关闭匿名使用统计上报 | 不想上报任何数据时加这个开关 |
| `-fnos-app` | 关 | 以飞牛统一网关模式运行（走 Unix Socket） | **只在飞牛上由安装包自动加**，手动部署不要用 |
| `-gateway-socket` | 空 | 飞牛网关 Socket 路径（配合 `-fnos-app`） | 同上，飞牛安装包自动填 |
| `-gateway-prefix` | `/app/techfunway-rental` | 飞牛网关路径前缀（配合 `-fnos-app`） | 同上，一般不改 |
| `-reset-admin-password` | — | 把管理员密码重置为 `admin123` 后退出 | 忘记管理员密码时用，**用完记得登录改掉** |
| `-version` | — | 打印版本号后退出 | 想知道装的是哪个版本 |
| `-healthcheck` | — | 检查本机健康接口后退出 | Docker 健康检查自动使用，一般不用手填 |
| `-help` / `-h` | — | 打印全部参数说明后退出 | 忘了参数怎么写 |

**环境变量对照表**：同名环境变量优先级**高于**命令行参数（Docker 里就是靠它传参）。

| 环境变量 | 对应参数 | 说明 |
|---|---|---|
| `PORT` | `-port` | 监听端口 |
| `HOST` | `-host` | 监听地址 |
| `DATA_DIR` | `-data-dir` | 数据目录 |
| `DB_PATH` | 无 | 直接指定数据库文件路径（默认 `<数据目录>/db/rental.db`） |
| `WEB_DIR` | `-web-dir` | 前端目录，设了就不再自动探测 |
| `ENV` | `-logmode` | `release` / `debug` |
| `RATE_LIMIT` | `-rate-limit` | 未登录接口限流 |
| `CORS_ORIGIN` | `-cors-origin` | 允许的跨域来源 |
| `LOG_RETENTION_DAYS` | `-log-retention-days` | 日志保留天数 |
| `LOG_CONSOLE` | `-log-console` | `true` / `false` |
| `DEVICE_TYPE` | `-device-type` | 部署形态标签 |
| `DISABLE_STATS` | `-disable-stats` | 设 `1` 或 `true` 关闭统计上报 |

**常用组合示例**（每条都写明做了什么）：

```bat
:: Windows：换成 18910 端口，数据放 D 盘（避开系统盘）
rental.exe -port 18910 -data-dir D:\rental-data
```

```bash
# macOS / Linux：换端口 + 打开调试日志（排查问题时用）
./rental -port 18910 -data-dir ./data -logmode debug

# 只想知道版本
./rental -version
```

### 8. 数据存在哪、怎么备份、怎么升级

数据全部在 `-data-dir` 指定的目录里（默认 `./data`）：

```
data/
├── db/rental.db      ← 数据库（账号、房源、租户、账单、收款全在这）
├── attachments/     ← 证件照、表盘照片等业务附件
├── contracts/       ← 合同扫描件
├── uploads/         ← 通用上传接口文件
├── logs/            ← 运行日志与恢复/升级记录
├── backups/         ← 旧版单库 .db 快照
└── full-backups/    ← 全盘 ZIP（数据库 + attachments + contracts + 校验清单）
```

- **备份**：推荐在应用内「系统管理 → 全盘备份」生成 ZIP，包含数据库、业务附件和合同；旧版「备份」仍只生成 `.db` 快照。
- **恢复**：全盘备份支持从**本地上传 ZIP** 恢复；旧版 `.db` 上传仅用于同版本数据库紧急恢复，不含附件/合同，不用于换机。恢复前会自动做一次全盘安全快照，校验失败不会换库。
- **迁移/换机**：必须整体复制 `data` 目录，**不能只复制 `db/rental.db`**，否则合同、照片和附件会丢；推荐直接用全盘备份 ZIP 恢复。迁移后要抽查历史合同、附件、账单和收款是否正常。
- **升级**：替换掉 `rental.exe` 与 `www` 目录（或 `docker compose pull && up -d`），**`data` 目录不要动**。重启前会检查降级风险，重启后核对健康与核心数据行数；飞牛升级失败会停用新库并提示用升级前快照恢复。

### 9. 常见问题

**① 双击 `rental.exe` 没反应 / 窗口一闪就没了**
→ 它是后台服务，不是桌面软件，双击不带界面。请双击 `启动.bat`，第一次会进入交互式 setup；
想看报错就在该目录开命令行运行 `rental.exe`，窗口会停住并打印错误。

**② 浏览器打开显示 `404 page not found`**
→ 几乎都是 `www` 文件夹没和 `rental.exe` 放在同一级目录。把 `www` 整个目录放回去再启动。
新版已支持自动识别 `www`，如果你用的是旧包，也可以显式指定：`rental.exe -web-dir .\www`。

**③ 提示端口被占用（`address already in use` / `bind: address already in use`）**
→ 8910 被别的程序占了。双击 `setup.bat` 改一个没用过的端口（例如 18910），然后访问 `http://localhost:18910`。

**④ 忘记管理员密码**
→ 在数据目录所在机器上执行 `rental.exe -reset-admin-password -data-dir .\data`，
密码会被重置为 `admin123`，登录后请立刻改掉。

**⑤ 手机怎么访问**
→ 手机和电脑连**同一个 WiFi**，在手机浏览器打开 `http://<电脑的局域网IP>:8910`，
例如 `http://192.168.1.10:8910`。查本机 IP：Windows 命令行输入 `ipconfig`，找「IPv4 地址」；
macOS / Linux 用 `ifconfig` 或 `ip addr`。

**⑥ Windows 防火墙拦住 / 手机打不开**
→ 第一次启动时如果弹出「是否允许访问网络」，一定要点**允许**。已经点了拒绝的话，
去「Windows 安全中心 → 防火墙和网络保护 → 允许应用通过防火墙」里把 `rental.exe` 勾上（专用网络即可）。

**⑦ 升级会不会丢数据**
→ 不会，只要不动 `data` 目录。升级只替换程序与前端文件。

**⑧ 那个 `docker-multiarch.oci.tar` 是什么，能直接运行吗**
→ 不能，**也不能装进飞牛**（导入飞牛应用中心会提示「格式错误」，因为飞牛只认 `.fpk`）。
它是 Docker 镜像归档（含 amd64 + arm64 两个架构），给离线 / 内网环境用的：
`docker load -i techfunway-rental-v0.7.9-docker-multiarch.oci.tar` 导入后，再 `docker compose up -d`。
不想折腾 Docker 就直接下对应系统的压缩包。

**⑨ 飞牛应用中心导入提示「格式错误」**
→ 你选的文件不是飞牛安装包。飞牛**只接受 `.fpk`**，其它（`.tar.gz`、`.zip`、`.oci.tar`）一律报这个错。
装飞牛请下 `techfunway-rental_v<版本>_x86.fpk`（Intel/AMD 的 NAS）或 `_arm64.fpk`（ARM 的 NAS）。

## 功能一览

- **房源管理**：统一「房源类型」（小区住宅/自建房民房）与「所在区域」录入，楼栋、单元、楼层始终显示且选填，房号必填；PC 端楼栋+单元一行、楼层+房号一行。收款、账单、抄表、租户页面支持「区域→楼栋→单元→楼层→房源」五级联动查询，选择上级自动收窄下级并清空失效条件；房源下拉统一支持按房号、区域、楼栋、单元、楼层、租户搜索；默认租金/卫生费/管理费、电/燃气单价覆盖、抄表底数（吨/度/方）。
- **租户管理**：入住/退租，宿舍场景同房多名租户；租约到期时间与剩余天数着色提醒
- **计费与缴费按租户设置**：水费按吨/包月与金额、缴费周期（月付/季付/半年付/年付）、缴费日、提前提醒天数都在租户上填写——每个租户可以不一样；租户没填的项跟随偏好设置里的全局默认，登记租户时表单按全局默认预填
- **合同存档**：每个租户可上传多份合同文件（拍照/扫描件/PDF，≤20MB/个），文件存应用数据目录、读取需登录且校验归属，支持在线预览与下载，退租后记录保留
- **抄表台账**：每房每月的水/电/燃气表读数独立记录，自动算上期差值用量；空置房、非到期月的房子也能记，抄表开票时自动沉淀一条；每条记录可记**抄表时间**（几号上门抄的，选填，不参与计费）
- **表种可按需关掉**：只用得上水表的房东（自建房、统管宿舍）可在台账设置或系统配置里关掉**电表 / 燃气表**——关掉后抄表记录、抄表开票、账单列表与编辑、房源表单与详情、收费单据都不再出现这块表，新生成的账单也不再收这一项（已开出的账单是快照，金额与单据不变）
- **介绍费（房源挂赏金）**：房东可给房源挂介绍费（固定金额或月租金百分比，跟着租金自动算），中介/村委推荐成交后线下结算；平台只标注不经手钱，规则由管理员设（自愿填写 / 最低介绍费 / 无介绍费），列表与详情显示徽标，免登录房源登记页同样可挂
- **平台化与房东入驻**：角色分**系统管理员 / 房东 / 租户**三层；房东注册时提交入驻资料（姓名、电话、地区、房源规模、说明），平台管理员审核通过后开通——通过即拥有自己的个人台账（数据默认隔离），驳回会停用账号且可随时恢复
- **免登录房源登记（村委/中介）**：房源管理里生成台账级「房源登记链接」，发到村民群，村民不用注册登录就能扫码登记要出租的房屋（可带现有租户与照片）；提交进「待审房源」队列，核对后一键建入台账，供查询与推荐空房
- **房源房东信息**：房源可记房东姓名与联系电话（选填），列表显示房东小徽标、详情单列，免登录房源登记通过审核时自动带入登记人信息，方便中介/村委核实与带看
- **房源跨台账移动**：列表每行「移动」可把房源连同租户、入住成员、账单与收款、抄表记录、合同与附件、房间照片整体挪到另一个自己有权限的共同台账（附件文件一起搬迁；移出需完全权限、移入需操作权限）
- **房源详情**：列表每行点「详情」看全这间房——房间照片（可拍多张、点开看大图）、租金与计费口径、入住人身份资料（身份证号/住址/紧急联系人/租约与押金，可复制），历史租客也能展开查看
- **租户与住户成员分开**：每个租户名下可登记同住成员（配偶、子女、父母、同事…），成员只登记身份、**不参与计费**，账单/抄表/收款只按租户算；登记租户的表单里就能「＋ 添加成员」逐行录入、与租户一起保存，之后还可在「成员 n」弹窗里维护；身份证号自动带出生日期与性别，退租时成员自动置为已搬离，总览「在住人数」按租户 + 成员统计
- **抄表照片**：水/电/燃气表盘照片随手拍照留档（每张表最多 6 张），与读数一起按「房间 + 账期」保存；抄表记录列表一键看大图，账单详情里也按表种列出本期照片，现场凭证随时可查
- **月度抄表账单**：一键生成当月账单，自动衔接上月读数；水电气费用 = 用量 × 单价（分位四舍五入）；应付合计 = 租金 + 水电燃气 + 卫生费 + 管理费；支持直填读数
- **房租周期与水电独立**：房租可选月付/季付/半年付/年付（固定费只在到期月按 3/6/12 个月一次收），**水/电/燃气与包月水费始终按月抄表出账**——账单每月一张，非到期月就是只含水电的「月账单」
- **抄表时可直接改租金与备注**：抄表开票弹窗里能改本期租金金额、写备注（如租金对应的租期区间），不用先建账再去账单页编辑
- **缴费提醒**：按租户设置缴费日（1-28 号）与提前提醒天数，总览卡片与导航角标自动汇总临期与逾期；每天 8 点可经钉钉群机器人 / 邮箱 / 短信 / QQ 机器人推送当日汇总（渠道在偏好设置里绑定，绑定目标加密存储）
- **收款与欠缴**：多次收款累加，是否欠缴 / 欠缴额自动判定，欠缴徽标
- **模板导入导出**：CSV/XLSX 模板下载、账单/房源导出，XLSX 月份保持 YYYY-MM 文本；导入自动建房建租户、同月账单更新
- **租户批量导出**：租户列表按当前筛选一键导出 CSV（派出所要人场景），前 15 列可原样回导，另附在租状态、出生日期、年龄、性别
- **取暖费按供暖季出账**：收费项目可设生效月份（如 11 月→3 月，支持跨年），窗口外的账期不收这项；留空即全年都收
- **登记链接二维码**：房源登记链接可下载成二维码图片，打印贴房门/公告栏，租客扫码即填资料
- **房间物品台账**：每间房记录有什么东西（冰箱/洗衣机/钥匙几把…），标明「房东提供」还是「租客自带」，可写状况与备注、可拍照留档；跟着房间走不跟租客，退租照单核对缺失与损坏
- **少交多交结转**：上期少交自动加进本期应缴、多交自动抵扣（默认关闭，台账设置里按台账开启，只影响开启后新生成的账单）
- **租户资料粘贴识别**：外网不通、登记链接打不开时，租客把资料按「姓名：张三」一行一个字段（中英文冒号都行）写成文字微信发来，房东在「租户管理 → 粘贴识别」里整段粘贴即可本地解析成草稿（不调 AI、不发网络请求），多位租户写在同一条消息里一起识别，核对补全后一键批量入库；认不出的行原样提示，入库规则与 CSV 导入一致
- **收费单据**：单据编号、出租方抬头、缴费周期、明细与合计（含押金与自定义收费项目），浏览器打印 / 另存 PDF
- **账单批量 PDF**：账单列表勾选多张账单后统一生成 PDF，默认按「小区-房号-月份.pdf」命名并打包为 ZIP，方便外发
- **押金单照片**：押金不再只录一个数字——租户列表押金列、登记/编辑租户表单里可直接拍押金单实物留档，按租户保存、可看大图与删除，退租结算与对账有据可查
- **抄表开票预览**：开票前就把自定义收费项目（宽带费/停车费等）、首张押金与上期结转列进「本期应缴」，与保存后的账单口径一致；抄表记录列表带出本期账单金额并单列自定义收费合计
- **数字带单位**：读数（吨/度/方）与单价（元/吨、元/度、元/方、元/月）默认带单位显示；可在「业务配置」关闭读数后的单位，分别把水表、电表、燃气表读数小数位设为 0/1/2，并把金额小数位设为 0/1/2；配置同时影响录入、列表、导出、打印与 PDF
- **业务配置**：管理后台新增「业务配置」菜单，展示系统预设的配置名称、配置键、配置值、说明；不支持新增或删除，仅支持修改配置值。配置支持文本、开关、单选、多选与 JSON，JSON 可选固定字段、动态 JSON、固定字段+动态键值，固定键只读并显示中文标签；「抄表账单/抄表记录：读数与金额格式」用于控制对应菜单、录入、导出和单据的格式
- **框架能力**：登录认证、飞牛 NAS 一键登录、用户管理、系统配置、备份恢复、审计日志、版本检查、明暗主题、赞赏支持
- **自定义收费项目**：除租金/水/电/燃气/卫生/管理六项外可自建收费项目（宽带费、停车费等），每项可设固定金额与月付/季付周期、可停用
- **按项目周期出账**：读数类项目按月收，固定费项目按缴费周期到期才收；多月周期租户的非到期月出「月账单」、到期月出对应周期账单，一键出账每月都能开出不漏抄水电
- **租户收费项目勾选**：登记租户时逐项勾选是否参与结算（如不收卫生费、燃气），被排除的项目在账单与单据中计 0；租户档案另含身份证号
- **收款流水与统计分析**：每次收款单独记录并按项目分摊，收款弹窗可按项目勾选；新增收款记录页与统计分析页（汇总卡、收入趋势、项目构成）
- **空置分析**：实时空置清单（空置房数、空置率）与按月空置趋势、按房源排行，估算空置造成的收益损失；历史空置按入住/退租日期重建并如实标注估算口径
- **账单详情**：账单可查看逐项费用（计费说明、周期、金额、已收、欠缴）与收款流水分摊明细
- **租客登录与只读门户**：租客在注册页选「我是租客」自己注册账号，房东在「租户管理」里把它关联到对应租户档案（关联即开通）后，租客登录即可查看**只属于自己**的登记资料、月度账单与明细（可看单据）、缴费记录与租赁合同；租客不是台账成员，看不到别人的数据，也不能改任何业务数据
- **租户资料变更申请**：租客可申请修改手机号、身份证号、身份证住址、紧急联系人与证件照，**提交后不立即生效**；房东在「租户管理 → 资料变更申请」里逐项对照正式值与申请值，通过才覆盖正式资料，也可驳回并写明理由（驳回/撤回会删除本次上传的证件照）

## 技术栈

- 后端：Go + Gin + GORM + SQLite（WAL，`CGO_ENABLED=1`）
- 前端：Vue 3 + TypeScript + Pinia + Vue Router + Tailwind CSS + Vite
- 部署：Docker（多平台）、飞牛 fnOS `.fpk`、裸二进制

## 源码开发

> 只想装上用起来的话，看上面的[安装与使用](#安装与使用零基础照着做)就够了，本节是给改代码的人看的。

```bash
# 后端（默认 :8910）
cd server && go run .

# 前端开发（:3000，代理 /api 与 /uploads 到 :8910）
cd web && npm ci && npm run dev

# 生产构建（前端必须先于后端）
make build

# 运行
./setup.sh -web-dir ./static/dist -port 8910
```

首次启动注册的第一个用户为管理员。业务数据存储于 `data/db/rental.db`（SQLite，WAL）。

自己构建 Docker 镜像：

```bash
make build-docker          # 当前机器架构
make build-docker-multi    # linux/amd64 + linux/arm64 合并本地 OCI
```

## 业务数据规则

| 规则 | 说明 |
|---|---|
| 费用计算 | 用量 = max(0, 本月读数 − 上月读数)；费用 = 用量 × 单价，四舍五入到分 |
| 计费与缴费来源 | 租户设置 → 偏好设置中的全局默认（水费按吨/包月与金额、缴费周期、缴费日、提醒天数）；房间生效值取该房在租租户的设置，同房多名租户时逐项取第一个显式设置的租户 |
| 单价优先级 | 账单行内单价 > 房间覆盖价（电/燃气）> 偏好设置中的全局默认价 |
| 读数衔接 | 生成新账单时“上月读数”自动取上一期账单的“本月读数”，无历史则取房间底数 |
| 欠缴判定 | 应付合计 − 已收 > 0 即欠缴；差额为欠缴额（半分容差） |
| 删除保护 | 存在账单的房源不可删除；账单删除需二次确认 |
| 角色划分 | 管理员 / 出租人（房东）/ 租户三种。租户只能进「租客服务」，业务接口一律拒绝；出租人按台账 × 模块勾选权限 |
| 租户可见范围 | 只显示「本人所在房源 + 开票时姓名快照命中本人 + 账期落在入住/退租区间内」的账单，以及自己名下的合同与资料附件；换租客后前任的账单不会串到新租客 |
| 租户可改字段 | 手机号、身份证号、身份证住址、紧急联系人、紧急联系电话、证件照；姓名/房间/租金/租期/押金/计费设置由房东维护 |
| 变更生效方式 | 租户提交申请 → 房东审核通过 → 只覆盖申请里填写了内容的字段（留空表示本次不改）|

## 构建 fnOS / Docker

```bash
make build-all          # 五平台压缩包 + 截图 + compose 到 release/v<版本>/
make fnpack             # 飞牛 .fpk（x86 + arm64），使用本机 Go + zig cc + fnpack 签名
make build-docker-multi # 本地多平台合并镜像 OCI 归档
```

## 与上游框架同步

框架层文件与 smallgo 基线保持一致，业务代码集中在 `server/rental/` 与 `web/src/views|api`。检查漂移：

```bash
./scripts/check-sync.sh .
```

## 支持作者

本应用免费、无广告，所有数据都保存在你自己的设备上。它对你有多大价值，就按你认可的价格自愿支持；也可以不给，不影响使用。

<p align="center">
  <img src="docs/donate-wechat.png" alt="微信赞赏码" width="260" />
</p>

支付后可在应用内「支持作者」弹窗中点击【已支持】，填写赞赏金额（预设 1/5/10/50 元或自行输入）后发送一次匿名支持计数（仅设备统计信息与金额标注，与微信账号和支付记录无任何关联）。

## 许可证

本项目以开源方式发布，详见 [LICENSE](LICENSE)。
