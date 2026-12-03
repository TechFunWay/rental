# SmallGo Build Matrix

## Source and output matrix

| Target | Entry point | Frontend handling | Primary output |
|---|---|---|---|
| local build | `make build` | `npm ci`, build, copy to `server/static/dist` | `server/smallgo` |
| simulated production | `make dev` | build and copy into `dev/static/dist` | `dev/smallgo` plus static assets |
| linux/amd64 | `make build-linux` | does not rebuild frontend | `server/smallgo-linux-amd64` |
| Docker | `make build-docker` | independent Node builder stage | image `smallgo:<VERSION>` |
| platform archives | `make build-all` | build once, bundle `www/` per target | `release/<version>/*.{tar.gz,zip}` |
| fnOS | `make fnpack` | build once, copy into package `app/ui` | `release/<version>/*.fpk` |

`make build-linux` produces only the binary. If the deployment expects adjacent static assets, build and package them separately.

`make build` copies assets to `server/static/dist`, but the binary does not embed them. Run it from `server/` with `-web-dir ./static/dist`, or pass the correct path from another working directory.

## Toolchain constraints

- SQLite uses `github.com/mattn/go-sqlite3`; keep `CGO_ENABLED=1`.
- Linux cross-compilation runs in Alpine Docker with `gcc` and `musl-dev`.
- Multi-architecture Docker builds may require host emulation.
- fnOS builds require both Docker and the `fnpack` CLI.
- Frontend reproducibility depends on `web/package-lock.json` and `npm ci`.

Check actual version requirements in `server/go.mod`, `web/package.json`, `Dockerfile`, and `AGENTS.md`; keep these surfaces synchronized when changing toolchains.

## Version propagation

`-ldflags` populate:

- `smallgo/server/version.Version`
- `smallgo/server/version.BuildTime`
- `smallgo/server/version.GitCommit`
- `smallgo/server/version.AppName`

Relevant sources:

- `VERSION`
- `Makefile`
- `scripts/build-docker.sh`
- `scripts/build-all.sh`
- `scripts/build-fnpack.sh`
- `Dockerfile`
- `server/version/version.go`
- `server/database/upgrade.go`

Changing only one build path can make `/api/version` disagree across artifacts. Search all assignments before editing:

```bash
rg -n "VERSION|LDFLAGS|ldflags|AppName|BuildTime|GitCommit" \
  Makefile Dockerfile scripts server/version
```

Also reconcile user-facing metadata in `app.json` and `fnpack/manifest`. The fnOS build rewrites the staged manifest version from root `VERSION`, but other consumers may still read the committed metadata files.

## Frontend delivery

Production paths serve built files, not Vite source:

- `make build` copies `web/dist` to `server/static/dist`;
- `make dev` copies it to `dev/static/dist`;
- Docker copies the Node stage output directly to `/app/static/dist`;
- platform archives package static output as `www/`;
- fnOS packages copy static output into `app/ui`.

After route changes, test a non-root SPA URL. `server.NewRouter` uses `NoRoute` to return `index.html`, so a missing or stale web directory can look like an API/server failure.

## Database release invariants

Startup order is `AutoMigrate` → `RunUpgrades` → app `Migrate`.

`RunUpgrades`:

- reads `upgrade_records`;
- refuses a recorded database version above the binary version;
- selects unapplied upgrades at or below the binary version;
- sorts them numerically by dotted segments;
- applies each in its own transaction unless `NoTx` is true;
- inserts the upgrade record only after the effect succeeds.

Release review must catch:

- an upgrade version above the target `VERSION`;
- duplicate upgrade versions;
- destructive DDL hidden in `AutoMigrate`;
- non-idempotent `NoTx` effects;
- a version normalization change that weakens downgrade protection.

## Packaging hygiene

`scripts/build-fnpack.sh` temporarily creates `fnpack/manifest.bak`. Because the script uses `set -e` without an exit trap, a mid-build failure can leave the backup behind or leave the manifest unrestored. Inspect both files after failures before retrying; preserve the user's intended manifest.

With a leading `v` in `VERSION`, current scripts choose different release directories: `build-all.sh` strips `v`, while `build-fnpack.sh` retains it for `BUILD_DIR`. Resolve or explicitly report the split before presenting a unified release.

In the current `build-all.sh`, the Linux container command expands `${APP_NAME}` inside the container but does not pass `APP_NAME` with `docker run -e`. Verify the actual output name before relying on the Linux archive path; update the script deliberately if this remains true.

`build-all.sh` removes `release/<normalized-version>` at startup. If fnOS and platform artifacts share that directory after version normalization, build platform archives first so they do not erase previously created `.fpk` files.

Generated locations include `web/dist`, `server/static/dist`, `dev/`, `release/`, and compiled binaries under `server/`. Treat them as build outputs, but do not delete them without checking whether the user placed anything important there.

## Smoke-test outline

Use a temporary data directory:

```bash
./server/smallgo -data-dir /tmp/smallgo-smoke-data -web-dir ./server/static/dist
```

Then check:

```bash
curl -fsS http://127.0.0.1:8910/api/version
curl -fsS http://127.0.0.1:8910/api/health
curl -fsS http://127.0.0.1:8910/
```

Choose a unique temporary directory and port when an existing development server may be running. Remove only the temporary directory created for the smoke test.
