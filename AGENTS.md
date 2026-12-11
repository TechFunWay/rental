# AGENTS.md

Full-stack app: Go/Gin/GORM/SQLite + Vue 3/TypeScript/Vite/Pinia/Tailwind.

## Key Commands

| Command | What it does |
|---|---|
| `make dev` | Build frontend + backend, then run from `dev/` (simulates prod layout) |
| `make build` | `make build-frontend` + `make build-backend` |
| `make build-frontend` | `cd web && npm ci && npm run build` (runs `vue-tsc && vite build`), copies to `server/static/dist/` |
| `make build-backend` | `cd server && go build -ldflags "..." -o smallgo .` |
| `make build-linux` | Cross-compile for `linux/amd64` |
| `make build-docker` | Multi-stage Docker (Node 20 → Go 1.25 → Alpine 3.20) |
| `make fnpack` | Build `.fpk` packages for fnOS devices |
| `cd server && go run .` | Backend dev server (port 8910) |
| `cd server && go vet ./...` | Static analysis |
| `cd web && npm run dev` | Frontend dev server (port 3000, proxies `/api` and `/uploads` to :8910) |
| `cd web && npx vue-tsc --noEmit` | Type-check only |
| `./scripts/new-app.sh <name> "<显示名>"` | Scaffold a new app module (backend app + API client + view); follow the printed 3-step checklist |
| `./scripts/check-sync.sh ../bill ../reminders` | Diff framework-owned files against instance repos (bill/reminders share module `smallgo/server`) |
| `.gitea/workflows/ci.yml` | Gitea Actions CI: `go vet` + `go test` + `vue-tsc` + `npm run build` on push/PR |

## Architecture

- **Backend entry**: `server/main.go` → `config.Parse()` → `server.Start()` (module: `smallgo/server`)
- **Frontend entry**: `web/src/main.ts`
- **API**: All routes under `/api/`. Unified JSON response: `{ code, message, data }`
- **Auth**: Bearer token / X-API-Key / cookie. Token in `localStorage`, Axios interceptor auto-attaches and redirects on 401
- **DB**: SQLite with `MaxOpenConns=1`, WAL mode, foreign_keys on (set in DSN pragmas + on startup), auto-migrates on startup. Versioned upgrades (with downgrade protection) in `server/database/upgrade.go`

### App registry

`server/apps/registry.go` defines `apps.App`. Apps register via `init()` and a blank import in `server/main.go`.

```go
type App struct {
    Name        string                                  // internal id, e.g. "qrcode"
    DisplayName string                                  // optional sidebar label
    Icon        string                                  // optional sidebar icon (SVG name / emoji)
    RoutePrefix string                                  // optional URL prefix this app owns
    NavPosition int                                     // optional sidebar ordering
    Setup       func(api *gin.RouterGroup, db *gorm.DB) // route registration (required)
    Migrate     func(db *gorm.DB) error                 // optional one-off data migration, runs after AutoMigrate
    Shutdown    func()                                  // optional cleanup at process exit
}
```

Each optional field is zero-value safe. To contribute GORM models to AutoMigrate, call `database.RegisterModels(&Note{}, &Tag{})` from the same `init()` (in `smallgo/server/database/database.go`). To add one-off data migrations, append to `database.Upgrades` (see `server/database/upgrade.go`).

Server honors `Migrate`/`Shutdown` via `apps.MigrateAll(db)` and `apps.ShutdownAll()`. See `server/qrcode/` for a minimal example, or run `./scripts/new-app.sh <name> "<显示名>"` to generate a full working skeleton (backend app with GORM model + paginated list/create/delete routes, plus a matching `web/src/api/<name>.ts` client and `web/src/views/<Name>View.vue` page). The scaffold only writes new files; it prints the three manual follow-ups (blank import in `server/main.go`, route in `web/src/router/index.ts`, nav item in `MainLayout.vue`).

#### Framework-provided extension points & shared services

- **User deletion guards** — apps may veto framework user deletion when their business data still references the account, and register per-user cleanups that run inside the deletion transaction:
  ```go
  database.RegisterUserDeleteGuard(func(db *gorm.DB, userID uint) (bool, error) {
      var n int64
      db.Model(&Note{}).Where("user_id = ?", userID).Count(&n)
      return n > 0, nil // true = keep the user
  })
  database.RegisterUserDeleteCleanup(func(db *gorm.DB, userID uint) error {
      return db.Where("user_id = ?", userID).Delete(&Note{}).Error
  })
  ```
  Deletion blocked by a guard surfaces as `user.ErrUserDeleteBlocked` (HTTP 400).
- **Realtime push (SSE)** — `server/realtime` is a per-user Server-Sent Events broker. The framework serves the default broker at `GET /api/realtime` (auth required, 20s heartbeat, slow-client drop semantics). Apps push from any goroutine:
  ```go
  realtime.Publish(userID, "todo.updated", gin.H{"id": id})
  ```
  Browsers subscribe with `EventSource('/api/realtime')` and receive JSON `{type, data, sent_at}` frames. For app-local topic namespaces, create a `realtime.NewBroker()` and register its `Handler()` on your own route.
- **CSV/JSON exports** — `utils.WriteCSV(c, filename, rows)` (UTF-8 BOM, Excel-safe CJK) and `utils.WriteJSONFile(c, filename, data)` set `Content-Disposition` automatically; `utils.ExportFilename(name, ext)` adds a timestamp so downloads never collide. See `audit.handleExport` for the established pattern.
- **Framework-provided stats & donate** — `server/stats` ships the family's anonymous usage statistics + "支持开发者" donation counter (ported from the `bookmarks` reference implementation). Heartbeat reports device-level info only (hashed device id / os / arch / version), never hostname or user data; endpoint `https://techfunway.wycto.cn/api/apps.online/refresh` overridable via `STATS_ENDPOINT`. Opt-out via `-disable-stats` / `DISABLE_STATS=1`, or at runtime through the admin `stats_enabled` config. `POST /api/donate/support` (auth) sends one anonymous `donate_support` event; the upstream response must be 2xx or the endpoint returns an error (Go's `http.Post` does not treat 4xx/5xx as errors).
- **Version check** — `server/update` exposes `GET /api/version/check` (auth): queries the release channel (`UPDATE_CHECK_URL` env override, default GitHub Releases for TechFunWay/smallgo), caches for 24h, degrades gracefully to `has_update:false`. The frontend shows an update banner for admins.
- **Database backups** — `server/backup` gives admins `GET/POST /api/backups`, `GET /api/backups/:name/download`, `DELETE /api/backups/:name` plus a daily 03:00 auto-backup scheduler job (gated by `backup_auto_enabled`, retention `backup_keep_count`, both admin sysconfig keys). Snapshots use `VACUUM INTO` (WAL-safe) and live in `{data-dir}/backups/`.
- **Login token TTL** — all login flows (password, register, fnOS) issue JWTs whose TTL follows the `login_expiry_days` sysconfig (1–365 days, default 7). `auth.GenerateTokenWithTTL` is the underlying primitive; keep `GenerateToken` (default 7d) for non-login use cases.

### Upgrade history (admin)

`GET /api/upgrade-history` (adminGroup) returns every applied `upgrade_records` row via `database.ListUpgradeRecords`, newest version first — the admin counterpart of the version/health endpoints.

#### Common lifecycle patterns

- **Recurring background work** — register a `scheduler.Job` from the app's `init()` rather than spawning a goroutine directly. The scheduler already handles start/stop ordering and panic recovery:
  ```go
  func init() {
      scheduler.Register(scheduler.Job{
          Name:     "lottery_inbox_poll",
          Interval: 5 * time.Minute,
          RunAtStart: true,
          Run:      pollLotteryInbox,
      })
  }
  ```
- **Long-lived goroutines** (websocket / long polling / persistent connection) — spawn from `Migrate` (after AutoMigrate) or `Setup`, capture a stop channel in a package var, and stop it in `Shutdown`:
  ```go
  var stopSync chan struct{}

  func init() {
      apps.Register(apps.App{
          Name:  "bookmarks_sync",
          Setup: func(api *gin.RouterGroup, db *gorm.DB) {  // start when routes wire up
              stopSync = make(chan struct{})
              go runSyncLoop(db, stopSync)
          },
          Shutdown: func() { close(stopSync) },
          ...
      })
  }
  ```
- **Raw `database/sql` access** — GORM's connection is reachable as `db.DB()` (returns `*sql.DB`). Apps ported from raw-`database/sql` siblings can use it directly without changing the contract:
  ```go
  Setup: func(api *gin.RouterGroup, db *gorm.DB) {
      sqlDB, _ := db.DB()
      // sqlDB.Exec("PRAGMA foreign_keys=ON") etc — same *sql.DB GORM uses
  }
  ```

### Config registry (sysconfig)

`server/sysconfig/registry.go` defines a runtime config registry on top of the `system_configs` KV table. Each key is described by a `ConfigDef{Key, Scope, Type, Default, Public, Internal, Group, Label, Description, Options}`.

- **Scopes**: `system` (admin-writable, server-wide) and `user` (per-user override, any authenticated user can write their own).
- **Types**: `string`, `bool`, `int`, `select` (drives frontend control + backend validation).
- **Internal keys** (e.g. `jwt_secret`) are never returned by any endpoint and `PUT` returns 403.
- Apps register their own keys from `init()` via `sysconfig.RegisterConfig(def)`. Built-in keys: `site_title`, `site_description`, `allow_register`, `require_login`, `login_expiry_days` (system, public), `log_retention_days` (system), `jwt_secret` (system, internal), `theme_mode` (user, select: system/light/dark).
- `sysconfig.ListConfigs(scope)`, `GetConfigDef(key)`, `Validate(def, value)` are the read/validate helpers.

Routes are wired in `server/sysconfig/handlers.go` via `RegisterRoutes(public, auth, admin, db)`:

| Endpoint | Group | Behavior |
|---|---|---|
| `GET /api/configs/public` | public (rate-limited) | Public system keys only |
| `GET /api/configs/system` | admin | All non-internal system keys with values |
| `GET /api/configs/meta` | admin | `[]ConfigMeta` for system scope (internal excluded) |
| `GET /api/configs/user/meta` | auth | `[]ConfigMeta` for user scope (value = user override else default) |
| `GET /api/configs` | auth | Non-admin: public system keys + own user keys. Admin: non-internal system keys + own user keys |
| `PUT /api/configs` | auth | Registry-driven: internal → 403; system scope → admin-only + type validation (400 on invalid); user scope → validated, stored per-user; unregistered keys fall back to legacy ad-hoc per-user KV (backward compatible) |

`ConfigMeta` JSON: `{ key, scope, type, value, default, public, group, label, description, options? }`.

### Theme system (frontend)

- Tailwind v3 with `darkMode: 'class'`
- Color values are RGB-triplet CSS variables (`--color-brand-500`, `--color-background`, `--color-foreground`, `--color-surface`, `--color-muted`, `--color-border`, etc.) defined in `web/src/styles/themes.css`. Tailwind resolves them through `<alpha-value>` so opacity utilities keep working.
- Two theme dimensions:
  - **mode** (`light` / `dark` / `system`) — Pinia `useThemeStore` (`web/src/stores/theme.ts`) toggles the `.dark` class on `<html>` and persists to `localStorage`.
  - **brand** (`default` plus any custom `.brand-<id>` class added to `themes.css`) — adds a `.brand-<id>` class to `<html>` which overrides the brand color variables. Used for white-labelling different deployments.
- FOUC is prevented by a small blocking `<script>` in `web/index.html` that sets `.dark` / `.brand-*` before any CSS or Vue mounts.
- New `useThemeStore` API: `{ mode, brand, isDark, toggle, setMode, setBrand, apply }`.
- Starter primitives live in `web/src/components/ui/`: `Button.vue`, `Card.vue`, `ThemeToggle.vue`. Theme toggle cycles dark → light → system → dark.
- `theme_mode` is a registered user-scope config. After login, `stores/auth.ts` syncs it from the server so theme preference follows the user across devices; saving it in `SettingsView` calls `themeStore.setMode` and persists server-side per user.

### Layout & shared components (frontend)

- `.page-container` utility in `web/src/style.css` (`w-full space-y-6`) is the standard authenticated-view wrapper. It replaces per-view `max-w-{4,5,6,7}xl mx-auto` so all authenticated views use the full available width. New views should use it instead of hand-rolling max-width.
- `web/src/components/PageHeader.vue` — title + description props plus an `actions` slot; standard page header for authenticated views.
- `web/src/components/ConfigGroupList.vue` — metadata-driven grouped config form. Renders group panels (e.g. 站点设置 / 访问控制 / 外观), type-aware controls (bool switch, select, number, text), dirty badge and per-row save. Backs `AdminConfigView` (system scope) and `SettingsView` (user scope).
- `AdminConfigView.vue` — system-scope configs only, metadata-driven (labels, descriptions, typed controls).
- `SettingsView.vue` at `/settings` — user-scope configs (currently `theme_mode`), visible to ALL authenticated users (sidebar nav item 偏好设置 with sliders icon).

## Configuration

Flag/env defaults:
- `rental setup` → interactive wizard; saves `rental.config.json` and starts a detached background process by default
- `rental start|stop|restart|status` → manage the background service using the saved config
- `-host` / `HOST` → `0.0.0.0`
- `-port` / `PORT` → `8910`
- `-data-dir` / `DATA_DIR` → `./data`
- `-web-dir` → auto-detected when not passed: `./`, `./www`, `./ui`, `./static/dist` (first one containing `index.html`). Release zips put the frontend in `www/`, so users never need to pass it
- `-rate-limit` / `RATE_LIMIT` → `20` (req/min on public endpoints; `0` = unlimited)
- `-cors-origin` / `CORS_ORIGIN` → `*`
- `-log-retention-days` / `LOG_RETENTION_DAYS` → `30` (`0` = keep forever); logs in `{data-dir}/logs`
- `-log-console` / `LOG_CONSOLE` → `true` (mirror every log entry to stdout). Default is true so plain binary users see the startup banner and access URL; fnOS passes `-log-console=false` from `fnpack/cmd/main` (logs belong to the NAS), Docker keeps stdout
- `-fnos-app` + `-gateway-socket` / `-gateway-prefix` → fnOS unified-gateway mode (Unix-socket listener; gateway identity headers are only trusted on socket connections)
- `-device-type` / `DEVICE_TYPE` → deployment shape (`fnos`/`docker`/empty) used only by the stats platform breakdown
- `-disable-stats` / `DISABLE_STATS=1` → turn off anonymous usage statistics
- `ENV` env → controls Gin log mode (`release`/`debug`)
- `-reset-admin-password` → resets admin to `admin123` then exits

Extra envs: `STATS_ENDPOINT` (stats endpoint override, testing), `UPDATE_CHECK_URL` (release channel override, testing).

## Framework family & sync policy

techfunway 家族的应用（bill、reminders，后续新应用）是 smallgo 框架的**实例**：Go module 同为 `smallgo/server`，框架层包与 smallgo 基线保持一致，只叠加各自的业务包（如 `bill/`、`reminder/`）。

- **框架层文件**（`apps/`、`audit/`、`auth/`、`config/dotenv.go`、`database/`、`logger/`、`middleware/`、`realtime/`、`response/`、`scheduler/`、`security/`、`sysconfig/`、`upload/`、`utils/`）应与 smallgo 基线一致；`scripts/check-sync.sh <实例仓库>...` 会按 whitelist 逐一 diff，输出 MISSING / DRIFTED / OK。
- **实例化文件**（每个实例必然不同）：`config/config.go`（端口、gateway-prefix）、`main.go`（业务 import）、`server/server.go`、`version/version.go`（AppName）、`database/models.go`、`user/*`、业务包。
- **新能力的回流方向**：实例仓库先出现的通用能力，应把业务无关的部分提炼为 smallgo 框架扩展点（参照 `UserDeleteGuard` 自 bill 回流、`realtime` SSE 自 reminders 抽象），再由实例回填框架文件，而不是继续复制粘贴。
- **新应用启动**：复制 smallgo（或以其为模板建仓）→ 改 `version.AppName` / `config` 默认端口 / `fnpack/manifest` 与 `app.json` 的端口和应用名 → `scripts/new-app.sh` 生成首个业务模块。端口分配表见各仓库 `app.json`（8900 smallgo / 8906 reminders / 8907 bill …）。
- **CI**：`.gitea/workflows/ci.yml` 可直接复制到实例仓库（无实例特定配置）。

## Gotchas

- **CGO_ENABLED=1 required** (SQLite via `mattn/go-sqlite3`). Cross-compile needs care.
- **First registered user becomes admin.**
- **JWT secret auto-generated** in `system_configs` table on first start, hidden via `internalKeys` (never returned by config endpoints, never writable via the PUT route).
- **API error codes**: `0`=success, `1001`=user_exists, `1002`=invalid_credentials, `1003`=register_disabled.
- **Backend tests**: `cd server && go test ./...` (httptest API tests + unit tests). No frontend test runner yet.
- **Docker EXPOSE is 8910** (matches the CLI default; docker-compose maps 8910:8910).
- **Frontend must be built before backend** in production (static files embedded in Go binary or served from `server/static/dist/`).
- **Graceful shutdown** on SIGINT/SIGTERM (5s timeout). Apps' `Shutdown` callbacks fire via `apps.ShutdownAll()` in reverse registration order.
- **ldflags** use `smallgo/server/version.{Version,BuildTime,GitCommit,AppName}`. `version.Version` is the gatekeeper for the upgrade ladder: if a previously-applied DB version is higher than the running binary's version, the server refuses to start to avoid schema corruption.
- **Stats module supersedes the old telemetry deletion** — the family later standardized on the `bookmarks` reference implementation (anonymous, opt-out, HTTPS). `server/stats` is the framework-owned version; do NOT reintroduce `server/telemetry/`, and do not widen the reported payload beyond device-level fields.
- **Version metadata** — `/api/version` exposes the running version and update information. Donation state is remembered client-side; do not rely on a removed `startedAt` field.

## 改动必须用无头浏览器验证（2026-11-25 用户硬性要求）

**每次改完代码，必须起实例、用无头浏览器真实点击界面把业务走一遍再交付**，不许只跑
单测或只看构建通过就报完成。用户原话：「你每次改完都要调用无头浏览器测试一遍，点击页面
的按钮菜单等进行业务逻辑测试验证，这个记录下来，每次改完都要这样测试验证，免得总是有问题」。

最低要求：

1. 用临时端口 + 临时数据目录起实例（如 `-port 8915 -data-dir tmp/e2e-data`），不污染日常实例；
2. 真实鼠标点击（CDP `Input.dispatchMouseEvent`）+ 真实键盘输入（`Input.insertText`），
   不要只调接口；按钮在弹窗里要先 `scrollIntoView({behavior:'instant'})` 并校验点位在视口内，
   否则点击会落到空处（本仓库已踩过）；
3. 覆盖**改动点 + 相邻入口**：改了注册就去点「立即注册」与首管理员初始化，改了账单就去
   点单据、导出、抄表；连续跑 2 轮以上；
4. 断言页面实际渲染结果（innerText / 下载文件内容 / 接口数据），并确认无 JS 报错、
   375~412 宽无横向溢出；
5. 涉及飞牛包时，装到 151 后再用无头浏览器打开页面确认一遍。

## 验证顺序：先本机服务验证，再打飞牛包验证（2026-12-03 用户定调）

**功能做完必须先在本机服务上验证通过，没问题了才打飞牛安装包**，不许跳步或合并。
用户原话：「以后做完功能先本机服务测试验证一遍，没问题了再打飞牛安装包测试验证」。

三步顺序固定：

1. **本机服务验证**（第一道闸）：起实例 + 无头浏览器真实点击走完新功能，断言渲染结果；
   不通过就回改，**不许进入下一步**。
2. **打飞牛安装包**：只有本机全绿才 `bash scripts/build-fnpack.sh`（签名包）。
3. **飞牛实机验证**（第二道闸）：装 151（x86）或 172.18.99.30（arm）后，再用无头浏览器
   打开实机页面确认一遍。

为什么这个顺序不能反：本机改一行重启几十秒，打包（zig 交叉编译两个架构）加传包装包要好
几分钟；而且飞牛应用中心**不允许降级安装**，装错版本必须先卸载再装，可能丢数据。把本机
验证做扎实，飞牛那一趟基本只剩「确认能装上、能打开」。

踩过的反例：本机只跑了单测就打包，装到 151 才发现界面有问题，来回重装两三轮。

详见父仓库记忆 `.agents/memory/test-order-local-then-nas.md`。

可复用脚本：`tmp/e2e-ui.mjs`（三轮业务回归）、`tmp/run-e2e.sh`（重置环境后连跑），
按新功能补断言即可。

## 本机验证实例常驻 8910，每次开发完必须重启（2026-11-25 用户定调）

本机对外验证实例固定跑在 **8910**（生产数据），**不要停**；每次开发/改完代码后必须重启它，
让新代码生效后再验证。用户原话：「不用停，每次开发完都重启8910」。

- 数据目录：`/Users/weiyi/develop/apps/rental/data-8910`（不在 git 仓库、不在 tmp，勿删）
- 一键重启：`bash tmp/restart-8910.sh` —— 重建前端(base /) + 重建后端 + 重启 8910 并轮询健康检查
- 注意：8910 的前端必须用 **base '/'** 构建（`npm run build` 默认即是）；给飞牛打包用的
  `web/dist` 是 base `/app/techfunway-rental/`，直连 8910 会 404，别混用。
