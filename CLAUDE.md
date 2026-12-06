# Shiori

Self-hosted team workspace: Boards, Docs, Sheets and Slides inside team-owned Projects. Released as **v1.0.0** (Docker Compose, Linux ARM64 + AMD64, image `ghcr.io/xiaotwu/shiori`, database schema 23); **v1.1.1** (v1.1.0 was tagged but never published) adds Shiori Lite (the one-machine install), administration, built-in backups, desktop app and automated releases (schema 24); **v1.1.2** turns on the React Compiler lint rules and keeps the Workshop New and Import menus above the page; **v1.1.3** adds encrypted offsite copies of built-in backups to S3-compatible storage such as Backblaze B2 (schema 25).

## Layout

- `app/` — React 19 + TypeScript + Vite frontend (Bun). `bun run dev | build | lint | test`.
- `server/` — Go API and worker. Embeds the built frontend from `static/`. `server/internal/*` holds handlers, db migrations, collaboration (`ws`), file formats (`docformat`, `sheetformat`, `slideformat`), storage, jobs, meetings.
- `server/tests/` — cluster/integration tests.
- `desktop/` — Tauri desktop shell (connect page in `src/`, `bun run build`); the web app is also an installable PWA (`app/public/sw.js`).
- `agent/` — Python Board Assistant service (prompt packs, providers); `python3 -B -m unittest discover -s agent -v`.
- `scripts/` — ops tooling (`shiori-ops.py`, offsite backup and scheduling, pilot acceptance); `python3 -B -m unittest discover -s scripts -v`.
- `contracts/` — board sync/review protocols and directory OpenAPI.
- `docs/` — VitePress site published to GitHub Pages (`.github/workflows/docs.yml`).
- `PRODUCT_PLAN.md` — product roadmap and increment specs (I01–I12).

## Develop

```bash
docker compose -f docker-compose.dev.yml up -d   # PostgreSQL, Redis, SeaweedFS
cd server && go run .                            # API
cd app && bun run dev                            # frontend
```

`make build` produces a single `shiori-server` binary with the frontend embedded. `docker compose up --build --wait` runs the full stack at http://localhost:8080.

`docker-compose.lite.yml` is the Lite install: Shiori in `all` mode (API + worker in one process) plus PostgreSQL, files on disk via `SHIORI_STORAGE_DIR`, a generated database password shared through `SHIORI_DATABASE_PASSWORD_FILE`, and `SHIORI_PUBLIC_URL` for the address people open (plain `http://` turns off Secure cookies). The first account on an empty instance becomes instance administrator (`users.instance_admin`, migration 024); `/admin` covers health, invite-only registration, built-in backups (`SHIORI_BACKUP_DIR`, `internal/backup`, `shiori backup` / `shiori restore --replace`) and admins. With `SHIORI_OFFSITE_*` set, each new backup is age-encrypted (post-quantum `age1pq1…` recipients) and copied to an S3 bucket, trimmed to `SHIORI_OFFSITE_KEEP` copies and under `SHIORI_OFFSITE_LIMIT` (default 9GB, all versions counted); `shiori offsite check|list|fetch` and `shiori restore --identity -` cover recovery (migration 025). See `docs/guide/lite.md`.

Releases: pushing a `v*` tag runs `.github/workflows/release.yml` (multi-arch GHCR image, Lite and full Compose bundles via `scripts/shiori_release.py`, desktop installers, a draft GitHub Release). See `docs/guide/releasing.md`.

CI (`.github/workflows/application.yml`) has two jobs:

- `test` builds the `frontend-test` (eslint, vitest) and `backend-test` (go vet, go test) Docker targets, runs the agent and scripts unittests, then boots Compose and checks the API and embedded frontend.
- `integration` starts PostgreSQL and SeaweedFS from `docker-compose.dev.yml`, runs `go test -race ./internal/...` with `SHIORI_TEST_*` set (it fails if any test skips), then runs staticcheck (`server/staticcheck.conf`) and govulncheck.

The two-replica cluster tests in `server/tests/` (`SHIORI_CLUSTER_*`) still run only by hand; see `docs/guide/getting-started.md`. Go is pinned to 1.27.4 in both the Dockerfile and the `integration` job (`GOTOOLCHAIN=local`); bump them together when govulncheck reports standard-library fixes.

## Conventions

- Active code, scripts, config and docs use `Shiori` / `shiori` / `SHIORI_*`. The project was formerly **OpenJam**: published protocols, DB migrations, existing instances and archives may still carry `openjam` names. When renaming touches sessions, offline queues, Redis collaboration keys, SQL identities, Compose storage or backups, keep read-back and rollback paths.
- Develop from `origin/main` on feature branches; merge via PR. `v1.0.0` tags release commit `bdc075e`.

## Status and next steps (as of 2026-11-15)

Tracked in Linear project "Shiori" (issues XW-xxx).

1. **Pilot acceptance (In Progress).** XW-151: stable domain, DNS/TLS and reverse proxy, two real client networks; verify HTTPS/WSS, two-client collaboration, reconnect after restart, live permission revocation, private images and export. XW-162: SeaweedFS 4.19 occasional startup failure, WSL keep-alive, short-lived write credentials, re-mount after sleep/logout.
2. **Backup and recovery sign-off.** XW-152: two scheduled backups 12 h apart (were disabled before first window, never ran), 20/24 h recovery-point alerts with manual acknowledgement, retention cleanup, independent key retrieval, empty-host restore, A→B→A cutover. Target RPO ≤ 24 h, RTO ≤ 30 min. Isolated rehearsal already passed: ~1 GiB restore from private Backblaze B2 via Cloudflare Workers Free to an empty Windows instance in 133.8 s.
3. **Regression suite** for core editing, collaboration, attachments, export and upgrade/rollback (XW-163).
4. **Roadmap:** I10 permission-aware knowledge retrieval with citations (XW-164) → I11 operations console (XW-165) → I12 Helm/kind delivery (XW-166).

Pilot host: Windows/WSL2 AMD64 machine; constraint is zero cost (no subscriptions, no cards). Alerts go to the owner's existing Gmail. Recovery key is kept on the Mac's FileVault disk.

The frozen RC2 pilot build (source `ae5686a`, handoff `a92c692`, schema 23) is not on GitHub; its source snapshot is at `~/Documents/Shiori-RC2-frozen` (no git history). See `docs/guide/pilot-handoff.md`.

## Open design questions

- Whether to use the welcome illustration in the first-run Workshop empty state.
- Whether to offer the Shiori character as an optional Board Assistant avatar preset (default is a ring).
