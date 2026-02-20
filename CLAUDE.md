# CLAUDE.md

## Project Overview

**WatchEmGo** is a server monitoring system using a heartbeat/dead-man's-switch pattern. Registered servers must ping WatchEmGo within a configurable interval. If a server goes silent, the system sends alert notifications.

- **Domain:** doggo.ink
- **Go version:** 1.23 (uses Go 1.22+ `http.ServeMux` pattern matching)
- **Routing:** Go 1.22+ enhanced `http.ServeMux` with `r.PathValue()` — no manual string parsing
- **Auth:** OAuth via `goth`/`gothic` (Google, GitHub, Discord)
- **Encryption:** AES-256-GCM tokens via `encrypt` package
- **Deployment:** Docker containers on 3 VMs via GitHub Actions matrix strategy

## Project Structure

```
backend_go/
├── main.go                  # Route registration (Go 1.22+ ServeMux), http.Server with timeouts
├── auth/
│   ├── auth.go              # OAuth setup (Google, GitHub, Discord). Requires SESSION_SECRET env var.
│   └── auth_test.go         # Provider registration + session option tests
├── db/
│   ├── pool.go              # pgxpool.Pool connection helper
│   ├── migrate.go           # Embedded migrations via golang-migrate (runs on app startup)
│   ├── migrations/
│   │   ├── 000001_init_schema.{up,down}.sql
│   │   └── 000002_add_monitor_status_check.{up,down}.sql
│   ├── sqlc/
│   │   ├── db.go            # Generated DBTX interface + Queries struct
│   │   ├── models.go        # Generated model types (User, Monitor, UserProvider)
│   │   ├── users.sql.go     # Generated user queries
│   │   ├── user_providers.sql.go  # Generated provider queries
│   │   ├── monitors.sql.go  # Generated monitor queries
│   │   └── queries_test.go  # Integration tests (requires running Postgres)
│   └── sqlc.yaml            # sqlc codegen config
├── encrypt/
│   └── encrypt.go           # AES-256-GCM encrypt/decrypt with TTL. Requires ENCRYPT_KEY or SESSION_SECRET.
├── static/
│   └── index.html           # Frontend login UI (vanilla JS, dark theme)
├── Dockerfile               # Multi-stage Go build → Alpine runtime
├── go.mod / go.sum
├── revive.toml              # Linter config
└── .env                     # Local env vars (not committed)

nginx/
├── Dockerfile               # Nginx Alpine with custom config
└── nginx.conf               # SSL termination, reverse proxy to watchemgo:8080

.github/workflows/
└── deploy.yml               # CI/CD: lint, test, build Docker images, deploy via matrix strategy

docs/
└── api-design.md            # API specification for planned heartbeat monitoring service
```

## Build & Test Commands

```bash
# Run locally (from backend_go/)
go run .

# Run tests (auth + encrypt — no Postgres needed)
SESSION_SECRET=test go test -v -race ./...

# Run sqlc integration tests (requires Postgres on localhost:5432)
docker compose up -d postgres
DATABASE_URL="postgres://watchemgo:localdev@localhost:5432/watchemgo?sslmode=disable" \
  SESSION_SECRET=test go test -v -race ./db/sqlc/

# Lint
go install github.com/mgechev/revive@latest
revive -config revive.toml -set_exit_status ./...

# Docker compose (local)
docker compose up --build
```

## Key Architecture Decisions

- **Secrets are required:** `SESSION_SECRET` must be set or the app crashes on startup. No hardcoded fallbacks.
- **Request immutability:** `withProvider()` in main.go clones the request before injecting the `provider` query param for gothic. Never mutate `r.URL` directly.
- **Route pattern:** Auth routes are `/auth/{provider}`, `/auth/{provider}/callback`, `/auth/{provider}/logout`, `/auth/verify`. All provider-specific routes nest under `/auth/{provider}/`.
- **CI/CD:** Single deploy job with `strategy.matrix` over team members. Adding a new VM = one matrix entry. Secrets accessed dynamically via `secrets[format('{0}_VM_IP', matrix.env)]`.
- **Migrations:** Schema is managed by embedded SQL migrations (`golang-migrate`), applied automatically on app startup via `db.RunMigrations()`. No manual `init.sql` needed on deploy. Note: prod originally used a manual `init.sql`, so 000001 is idempotent (`IF NOT EXISTS`) and 000002+ carry incremental changes.
- **Query-level ownership:** User-facing mutating queries (`UpdateMonitor`, `DeleteMonitor`, `RotateAPIKey`) include `AND user_id = $N` in the WHERE clause. This enforces ownership at the data layer as defense in depth — even a handler bug can't allow cross-user mutation. `DeleteMonitor` uses `:execresult` so handlers can check `RowsAffected()` to distinguish "not found" from "deleted." `UpdateMonitorStatus` is intentionally unscoped — it's called by the background monitor loop (a system action, not a user action).
- **Path filters:** CI only runs when `backend_go/**`, `nginx/**`, or the workflow file itself changes.

## Environment Variables

Required:
- `SESSION_SECRET` — used for session cookies and as fallback encryption key
- `POSTGRES_PASSWORD` — used by Docker Compose to configure Postgres and build `DATABASE_URL` automatically

Optional:
- `PORT` — defaults to 8080
- `ENCRYPT_KEY` — separate encryption key (falls back to SESSION_SECRET)
- `GOOGLE_CLIENT_ID`, `GOOGLE_CLIENT_SECRET`, `GOOGLE_CALLBACK_URL`
- `GH_CLIENT_ID`, `GH_CLIENT_SECRET`, `GH_CALLBACK_URL`
- `DISCORD_CLIENT_ID`, `DISCORD_CLIENT_SECRET`, `DISCORD_CALLBACK_URL`

---

## Engineering Preferences

These preferences apply to ALL code changes, reviews, and recommendations.

### Core Values

- **DRY is important** — flag repetition aggressively.
- **Well-tested code is non-negotiable** — I'd rather have too many tests than too few.
- **"Engineered enough"** — not under-engineered (fragile, hacky) and not over-engineered (premature abstraction, unnecessary complexity).
- **Handle more edge cases, not fewer** — thoughtfulness > speed.
- **Bias toward explicit over clever.**

### Review Process

Before making code changes, review the plan thoroughly. For every issue or recommendation, explain the concrete tradeoffs, give an opinionated recommendation, and ask for input before assuming a direction.

**Before starting any task, ask:**

1. **BIG CHANGE:** Work through interactively, one section at a time (Architecture → Code Quality → Tests → Performance) with at most 4 top issues per section.
2. **SMALL CHANGE:** Work through interactively, ONE question per review section.

**For each stage of review:**

1. **Architecture review** — system design, component boundaries, dependency graph, coupling, data flow, bottlenecks, scaling, single points of failure, security architecture (auth, data access, API boundaries).
2. **Code quality review** — code organization, module structure, DRY violations (be aggressive), error handling patterns, missing edge cases (call out explicitly), technical debt hotspots, over/under-engineering.
3. **Test review** — coverage gaps (unit, integration, e2e), test quality, assertion strength, missing edge case coverage, untested failure modes and error paths.
4. **Performance review** — N+1 queries, database access patterns, memory usage, caching opportunities, slow or high-complexity code paths.

**For every specific issue found:**

- Describe the problem concretely, with file and line references.
- Present 2-3 options, including "do nothing" where reasonable.
- For each option: implementation effort, risk, impact on other code, maintenance burden.
- Give a recommended option and why, mapped to the engineering preferences above.
- NUMBER issues and give LETTERS for options. Recommended option is always listed first.
- Ask whether I agree or want a different direction before proceeding.

**Workflow rules:**

- Do not assume priorities on timeline or scale.
- After each section, pause and ask for feedback before moving on.
