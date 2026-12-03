---
name: smallgo-develop-feature
description: Implement, extend, or review features in the SmallGo repository across its Go/Gin/GORM/SQLite backend and Vue 3/TypeScript/Pinia/Tailwind frontend. Use for adding or porting an app module, CRUD or paginated APIs, authenticated/admin routes, GORM models and data upgrades, runtime configuration, scheduler jobs or long-lived workers, frontend API clients, authenticated views, router/sidebar integration, theme-aware UI, and feature-level tests.
---

# Develop a SmallGo Feature

Use the repository's extension points without assuming they provide wiring that does not yet exist.

## Start from current state

1. Read `AGENTS.md` completely.
2. Run `git status --short` and preserve unrelated user changes.
3. Inspect the nearest existing implementation instead of relying only on documentation:
   - app registration: `server/qrcode/qrcode.go`
   - core route groups: `server/server/server.go`
   - API conventions: `server/user/handler.go`, `server/response/response.go`
   - frontend integration: `web/src/router/index.ts`, `web/src/layouts/MainLayout.vue`
4. Read [references/integration-map.md](references/integration-map.md) when the task crosses layers, changes authorization, adds persistence, or adds navigation.

## Classify the change

- Put an independently owned feature in `server/<feature>/` and self-register it with `apps.Register`.
- Keep framework-wide auth, users, audit, upload, configuration, and security changes in their existing core packages.
- Add only the layers the requested behavior needs. Do not create a frontend page for a backend-only endpoint or a data upgrade for a purely additive model that `AutoMigrate` can safely handle.

## Implement the backend

1. Define request and response shapes explicitly. Bind into dedicated input structs; never bind API input directly into a persisted model when that enables mass assignment.
2. Scope user-owned reads, updates, and deletes in the database query itself (`id` plus current `userID`). Prefer the same 404 result for absent and foreign-owned resources. Map sort/filter inputs through fixed whitelists before passing them to GORM.
3. Return the unified envelope through `response.Success`, `response.SuccessPage`, or the appropriate `response.Error*` helper. Preserve HTTP status semantics as well as the JSON `code`.
4. Normalize list pagination with `utils.Atoi`, `utils.NormalizePage`, and `utils.Offset`; cap page size.
5. Register additive GORM models from the feature's `init()` with `database.RegisterModels`.
6. Add a versioned `database.Upgrade` only for one-off data transformation, seeding, or schema work that `AutoMigrate` cannot safely express. Make it retry-safe and test it.
7. Register runtime settings with `sysconfig.RegisterConfig`. Choose scope, type, visibility, default, group, labels, and options deliberately. Never expose secrets; mark them `Internal`.
8. Register recurring work with `scheduler.Register`. Because `Job.Run` receives no database argument, capture database access through state initialized by `Migrate` or `Setup`, and guard against the scheduler observing uninitialized state. Start long-lived goroutines only from `Setup` or `Migrate`, retain a stop mechanism, and close it from `Shutdown`.
9. Blank-import a self-registering feature in `server/main.go`.

### Treat app route authorization as an explicit design decision

`apps.SetupAll` currently passes the rate-limited public group to every `App.Setup`. `DisplayName`, `Icon`, `RoutePrefix`, and `NavPosition` are metadata only; they do not create route groups or frontend navigation.

- Register genuinely public endpoints through the current `Setup`.
- For authenticated or admin endpoints, wire them through the existing groups in `server.NewRouter`, or deliberately evolve the app registry contract and update its tests and all callers.
- Never place a protected endpoint in `App.Setup` while assuming the registry adds authentication.

## Implement the frontend

1. Add typed request functions under `web/src/api/` and reuse `api/request.ts`; do not duplicate token or 401 handling.
2. Build authenticated pages with `.page-container`, `PageHeader`, and existing UI primitives.
3. Use semantic theme tokens (`background`, `foreground`, `surface`, `muted`, `border`, `brand-*`) and verify light and dark modes. Avoid hard-coded neutral palettes that bypass the theme.
4. Add lazy routes in `web/src/router/index.ts`. Set `requiresAdmin` for admin-only pages.
5. Update `mainNav` or `adminNav` and `titleMap` in `web/src/layouts/MainLayout.vue`; registry metadata does not do this automatically.
6. Prefer metadata-driven `ConfigGroupList` for registered settings. Add human labels only when a new group or select option needs a friendly frontend translation.
7. Represent loading, empty, error, and permission states. Do not silently swallow an error if the user needs to act on it.

## Test the feature

Add the smallest tests that prove the new contract:

- handler/service unit tests for validation and failure branches;
- `httptest` integration tests for route, envelope, auth/admin boundaries, pagination, and persistence;
- upgrade tests for apply-once, rollback on failure, and version gating when migration logic changes;
- scheduler tests with short controllable intervals or direct job invocation;
- frontend type-checking for API and component contracts.

When production behavior depends on `apps.MigrateAll`, ensure the relevant test setup invokes the same lifecycle or explicitly initializes the dependency. The current full-router test helper does not automatically prove app migration state.

Run focused checks while iterating, then finish with:

```bash
cd server && go test ./...
cd server && go vet ./...
cd web && npx vue-tsc --noEmit
```

Run `cd web && npm run build` when changing routing, Vite integration, styles, or production-facing UI. Do not run `npm ci` merely to type-check when the existing lockfile installation is usable.

## Completion check

Before reporting completion, trace one representative user flow from frontend action to API route, authorization, database effect, response envelope, and refreshed UI. Recheck `git diff --check` and `git status --short`, and report any checks not run.
