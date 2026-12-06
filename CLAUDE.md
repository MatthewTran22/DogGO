# CLAUDE.md

## Project Overview

**WatchEmGo** is a server monitoring system using a heartbeat/dead-man's-switch pattern. Registered servers must ping WatchEmGo within a configurable interval. If a server goes silent, the system sends alert notifications. Domain: doggo.ink. Go 1.27 with Go 1.22+ ServeMux pattern matching (`r.PathValue()`). OAuth via goth/gothic (Google, GitHub, Discord). AES-256-GCM encryption via `encrypt` package. Docker deployment on 3 VMs via GitHub Actions.

**Architecture:** 3 Go processes (watchemgo, stalechecker, alertworker share Postgres) + nginx/OpenResty with Lua rate limiting via Redis. See `.claude/rules/architecture.md` for details; env vars table below for ports and intervals.

## Build, Test & Verification

Commands, the throwaway test-database setup, the verification checklist and
what CI enforces live in `docs/development.md` (the human-facing guide),
imported here so there is one source:

@docs/development.md

After every code change, run that verification checklist before considering
the task complete, and update the relevant `.claude/rules/` files, `CLAUDE.md`
and `docs/api-design.md` if the change affects schema, API behavior,
architecture decisions or project structure.

## Environment Variables

**Required (all processes):**
- `SESSION_SECRET` — used for session cookies and as fallback encryption key
- `POSTGRES_PASSWORD` — used by Docker Compose to configure Postgres and build `DATABASE_URL`

Local configuration lives in the repository-root `.env`, copied from `.env.example`. Docker Compose injects that file into the Go services and uses it for Compose variable interpolation. Go entry points also load `../.env` when run directly from `backend_go/`.

**Per-process env vars:**

| Variable | watchemgo | stalechecker | alertworker |
|---|:---:|:---:|:---:|
| `PORT` (default 8080) | x | | |
| `FEATURES` (required: `discord`, `slack`, comma-separated, or `none`) | x | | x |
| `RECOVERY_MIN_GAP` (required, e.g. `60s`; shorter outages aren't recorded as gaps) | x | | |
| `ENCRYPT_KEY` (optional; falls back to `SESSION_SECRET`) | x | | x |
| `GOOGLE_CLIENT_ID`/`SECRET`/`CALLBACK_URL` | x | | |
| `GH_CLIENT_ID`/`SECRET`/`CALLBACK_URL` | x | | |
| `DISCORD_CLIENT_ID`/`SECRET`/`CALLBACK_URL` | x | | |
| `DISCORD_BOT_TOKEN` | x (channel picker) | | x (alerts) |
| `SLACK_CLIENT_ID`/`SECRET`/`CALLBACK_URL` | x (OAuth install) | | x (alerts) |
| `SMTP_HOST`/`PORT`/`USER`/`PASS`/`FROM` | | | x |
| `POLL_INTERVAL` | | x (default 10s) | x (default 5s) |
| `METRICS_PORT` | 9090 | 9100 | 9200 |

**Nginx/OpenResty env vars (Docker only, not Go):** Both are **required** — nginx startup fails if missing. Local dev sources them from the top-level `.env` (interpolated by `docker-compose.yml`); CI/CD sources them from GitHub Actions repo variables `vars.REDIS_URL` / `vars.RATE_LIMIT` (injected in `.github/workflows/utilities.yml`). Reference values in `.env.example`.
- `REDIS_URL` — Redis connection for rate limiting (reference: `redis://redis:6379/0`)
- `RATE_LIMIT` — Max heartbeat requests per minute per API key (reference: `10`)

## Documentation Structure

Detailed project knowledge is split across rule files that Claude loads automatically:

- **`.claude/rules/architecture.md`** — key architecture decisions, non-obvious patterns, and deployment topology
- **`.claude/rules/review-process.md`** — engineering preferences and code review workflow
- **`.claude/rules/gotchas.md`** — past mistakes and lessons learned
- **`.claude/rules/documentation.md`** — rules for keeping docs in sync
- **`GLOSSARY.md`** — domain terms (Due, Grace end, Deadline, Down, Unknown, Monitoring gap); use them in code and docs
- **`docs/adr/`** — architecture decisions and why (e.g. liveness rules in Postgres); don't re-suggest what an ADR rejects
- **`docs/development.md`** — running locally, all tests and checks, verification checklist, CI gates (imported above)
- **`docs/api-design.md`** — API specification

## Key Conventions

- **Secrets are required:** `SESSION_SECRET` must be set or the app crashes on startup. No hardcoded fallbacks.

## Recovery database tests

DogGO runs one API per database. The API owns recovery through an advisory
lock on one dedicated connection; a second API against the same database
refuses to start (`recovery.ErrAnotherOwner`). Failed checkpoint/acquisition
sessions are discarded and the next tick reconnects and reconciles a
conservative gap.

Explicit `DATABASE_URL` in Go system tests must identify an isolated test database; unavailable configured databases fail instead of silently skipping. Tests truncate fixture tables, so never use an application database.
