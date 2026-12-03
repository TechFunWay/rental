---
name: smallgo-release-build
description: Prepare, validate, build, or review a SmallGo release across VERSION and database upgrade compatibility, packaged frontend assets, native binaries, Docker images, multi-platform archives, and fnOS .fpk packages. Use for version bumps, release readiness, migration compatibility checks, Docker or cross-compilation work, fnOS packaging, release artifact verification, and diagnosing differences between local, container, and NAS builds.
---

# Build and Release SmallGo

Treat a release as a compatibility operation, not only a compilation command. The binary version gates the database upgrade ladder.

## Establish scope

1. Read `AGENTS.md`, `VERSION`, `Makefile`, and the build script for the requested target.
2. Run `git status --short`. Preserve unrelated changes and distinguish source changes from generated artifacts.
3. Read [references/build-matrix.md](references/build-matrix.md) before changing version propagation, Docker stages, cross-compilation, or fnOS packaging.
4. Confirm the requested output: local binary, Docker image, platform archives, fnOS packages, or release-readiness report. Do not build every target by default.

## Align version and migrations

1. Treat the root `VERSION` file as the release version source.
2. Inspect every registered `database.Upgrade` and applied-version test.
3. Ensure each new upgrade version is unique, dotted-numeric, and not greater than the target binary version.
4. Never rewrite or reuse an upgrade version that may already exist in a deployed database.
5. Preserve downgrade protection: a binary must refuse a database whose recorded version is newer.
6. Test upgrade execution, apply-once behavior, transaction rollback, and any `NoTx` retry behavior.

Leading `v` is tolerated by `RunUpgrades`, but build paths normalize it differently. Preserve the current behavior unless intentionally standardizing all targets:

- `Makefile`: injects `VERSION` as written;
- `scripts/build-all.sh`: strips `v` and newline;
- `scripts/build-fnpack.sh`: injects `VERSION` as written and strips `v` only for the manifest.

## Run release gates

Run:

```bash
cd server && go test ./...
cd server && go vet ./...
cd web && npx vue-tsc --noEmit
cd web && npm run build
```

Also run `git diff --check`. If dependencies or lockfiles changed, use the lockfile-preserving install/build path (`npm ci`) before claiming reproducibility.

Do not hide skipped checks. Docker, cross-platform, and fnOS builds may require Docker Desktop, emulation, network access, or `fnpack`; report those prerequisites explicitly.

## Build only the requested artifact

- local production-style binary: `make build`
- local simulated production run: `make dev`
- linux/amd64 binary: `make build-linux`
- Docker image: `make build-docker`
- all platform archives: `make build-all`
- fnOS packages: `make fnpack`

The frontend must be built before a complete local release because production serves generated static files at runtime. The Go binary does not currently embed them. Do not claim an artifact includes the latest UI unless its build path packages the current `web/dist` and its runtime `-web-dir` points to that location.

When producing both platform archives and fnOS packages for the same normalized release directory, run `make build-all` before `make fnpack`; `build-all.sh` removes its target version directory before rebuilding.

## Verify artifacts

For every requested target:

1. Confirm the file or image exists at the expected path and is non-empty.
2. Inspect embedded version output or `/api/version`.
3. Start a smoke instance with a temporary data directory when feasible.
4. Check `/api/health` and one representative static frontend route.
5. For an upgrade release, start against a copied representative database when available; never test destructive migrations on the only production data copy.
6. For Docker, verify the non-root runtime user, data volume, port `8910`, and health behavior.
7. For fnOS, inspect both `amd64` and `arm64` package metadata and ensure no `.DS_Store`, backup manifest, or unpacked staging directory leaked into the package.

Do not run `make clean`, remove release directories, commit, tag, push, or publish unless the user requests that action. Build outputs can coexist with user work.

## Report the release

State:

- target version and artifact types;
- exact validation and build commands that passed;
- artifact paths and, when useful, sizes or checksums;
- migration compatibility conclusion;
- checks skipped because of unavailable tools or environment;
- remaining manual smoke or deployment steps.
