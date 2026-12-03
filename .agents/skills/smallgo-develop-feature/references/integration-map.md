# SmallGo Integration Map

Read only the sections relevant to the requested feature.

## Backend startup order

`server/main.go` blank-imports app packages, so package `init()` functions run before `main`.

Runtime order in `server/server/server.go`:

1. parse config and initialize logging;
2. open SQLite;
3. run `database.AutoMigrate`;
4. run versioned `database.RunUpgrades`;
5. run `apps.MigrateAll`;
6. initialize registered config defaults;
7. build router and call `apps.SetupAll`;
8. start the scheduler;
9. on shutdown, stop the HTTP server and call `apps.ShutdownAll` in reverse registration order.

This order means:

- register models, upgrades, configs, and scheduler jobs in package `init()`;
- use `Migrate` for post-schema initialization that needs the database;
- use `Setup` for route wiring and, only when appropriate, worker startup;
- make `Shutdown` tolerate partial startup and avoid closing a nil or already-closed channel.

`scheduler.Job.Run` is `func()` and receives no `*gorm.DB`. A database-backed job therefore needs package state initialized before `scheduler.Start` (for example from app `Migrate`/`Setup`) or a deliberately introduced dependency-injection change. Test the initialization ordering instead of assuming the scheduler injects a database.

## Router and authorization map

`server.NewRouter` constructs these groups:

| Group | Middleware | Typical use |
|---|---|---|
| `publicGroup` | public rate limiter | registration, login, forgot-password, public configuration |
| `optionalAuthGroup` | optional current-user resolution | behavior that changes when valid credentials are present |
| `authGroup` | `RequireAuth` | user profile, uploads, user-scoped configuration |
| `adminGroup` | `RequireAuth` + `RequireAdmin` | users, audit, system configuration |

Current constraint: `apps.SetupAll(publicGroup, db)` gives apps only `publicGroup`. An app that needs protected groups requires explicit core wiring or an intentional registry API change.

Handlers can read authenticated context keys `userID`, `username`, and `role`.

## API contract

- Prefix all API routes with `/api`; router groups already own that prefix.
- Use `{ "code", "message", "data" }` for JSON responses.
- Use `response.SuccessPage` for lists, yielding `{items,total,page,pageSize}` inside `data`.
- Keep HTTP status and application code aligned.
- Use Bearer token, `X-API-Key`, or cookie through shared auth middleware.
- Audit material mutations with `audit.Log` when an authenticated actor changes security-sensitive or administrative state.

Useful sources:

- `server/response/response.go`
- `server/utils/pagination.go`
- `server/user/handler.go`
- `server/audit/audit.go`
- `server/server/server_test.go`

## Persistence choices

Use `database.RegisterModels` plus `AutoMigrate` for additive GORM schema. Use `database.Upgrades` for one-time effects such as:

- transforming or backfilling existing rows;
- seeding required data;
- non-additive DDL;
- changes whose exact execution must be recorded.

Upgrade rules:

- assign a unique dotted numeric version at or below the binary's target `VERSION`;
- never edit or reuse a version already released;
- default to the per-upgrade transaction;
- use `NoTx` only when the SQLite operation genuinely cannot run in a transaction;
- make the operation safe to retry because a `NoTx` side effect can succeed before its record insert fails.

SQLite uses WAL, foreign keys, a five-second busy timeout, and one open connection. Avoid designs that require concurrent write transactions.

## Runtime configuration

`sysconfig.ConfigDef` is both policy and UI metadata:

- `ScopeSystem`: admin writable, server-wide;
- `ScopeUser`: authenticated user override;
- `Public`: readable without authentication only for system settings;
- `Internal`: never returned and never writable through the config API;
- `TypeString`, `TypeBool`, `TypeInt`, `TypeSelect`: drive backend validation and frontend controls.

The frontend system/user settings pages already consume metadata. Extend `ConfigGroupList.vue` only for friendly group names, friendly select labels, or a genuinely new control type.

User-scope defaults are resolved from definitions when no override exists; do not pre-create a row for every user unless the feature has a separate data requirement.

## Frontend wiring map

| Concern | File |
|---|---|
| Axios instance, auth header, global 401 | `web/src/api/request.ts` |
| typed feature requests | `web/src/api/*.ts` |
| lazy routes and guards | `web/src/router/index.ts` |
| sidebar entries and breadcrumb titles | `web/src/layouts/MainLayout.vue` |
| standard view wrapper | `.page-container` in `web/src/style.css` |
| standard title/actions | `web/src/components/PageHeader.vue` |
| theme variables | `web/src/styles/themes.css` |
| theme mode/brand behavior | `web/src/stores/theme.ts` |
| metadata-driven settings | `web/src/components/ConfigGroupList.vue` |

Authenticated routes live below `/admin`, including ordinary user pages. `requiresAdmin` is a separate child-route flag.

## Search shortcuts

Use these to find current patterns before editing:

```bash
rg -n "apps.Register|RegisterModels|database.Upgrades|RegisterConfig" server
rg -n "SuccessPage|NormalizePage|audit.Log" server
rg -n "requiresAdmin|mainNav|adminNav|titleMap" web/src
rg -n "page-container|PageHeader|text-foreground|bg-surface" web/src
```
