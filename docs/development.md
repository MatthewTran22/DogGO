# Development and verification

How to run DogGO locally, run every test and check, and what CI enforces.
Run the [verification checklist](#verification-checklist) before opening a
pull request.

## Prerequisites

- Docker with Compose v2
- Go 1.27 (backend)
- Node 20 and pnpm 10.33 (frontend; `corepack enable` provides pnpm)
- golangci-lint v2, built with Go 1.27: `GOTOOLCHAIN=go1.27.0 go install github.com/golangci/golangci-lint/v2/cmd/golangci-lint@latest`. A linter built with an older Go refuses to run ("the Go language version used to build golangci-lint is lower than the targeted Go version"), and the old `golangci-lint/cmd/...` path installs v1, which can't read the v2 config.
- Chrome, only for the Selenium end-to-end tests

## Run the stack locally

Copy `.env.example` to `.env` at the repository root and fill in
`POSTGRES_PASSWORD`, `DOGGO_APP_DB_PASSWORD` (e.g. `openssl rand -hex 32`) and
`SESSION_SECRET`. Each `up` first runs the one-shot `db-setup` service, which
creates the non-superuser `doggo_app` role the app connects as (see
`docs/adr/0003-non-superuser-database-role.md`).

```bash
docker compose up --build        # all services (add -d to run in the background)
docker compose down              # stop
```

The app is at http://localhost. Without OAuth credentials, add
`MOCK_MODE=true` to `.env` for a local demo account (see `impl.yaml`).

## Backend (Go, from `backend_go/`)

Tests that call unexported functions sit beside their package as `_test.go`.
Black-box and database-backed tests live in `backend_go/tests/` (`db/`,
`integration/`, `config/`). `go test ./...` runs both.

```bash
# Unit tests (no database needed; database tests skip)
SESSION_SECRET=test go test -race ./...

# Lint
~/go/bin/golangci-lint run ./...
```

### Database-backed tests

These tests **truncate tables** and **reset the `doggo_app` role's password**
on the server they use (roles belong to the server, not the database), so give
them their own throwaway Postgres server, never the one your local app uses.
`DATABASE_URL` names the superuser: the tests create `doggo_app` with it and run
the code under test as `doggo_app`.

```bash
docker run -d --name doggo-test-pg -p 127.0.0.1:55432:5432 \
  -e POSTGRES_USER=watchemgo -e POSTGRES_PASSWORD=test -e POSTGRES_DB=watchemgo_test \
  postgres:17-alpine

DATABASE_URL="postgres://watchemgo:test@localhost:55432/watchemgo_test?sslmode=disable" \
  SESSION_SECRET=test go test -race -p 1 -coverpkg=./... -coverprofile=coverage.out ./...
go tool cover -func=coverage.out | tail -1    # CI fails below 80%

docker rm -f doggo-test-pg                     # when done
```

- `-p 1` is required: several packages' database tests share the database and
  must not run at the same time.
- With `DATABASE_URL` set, an unreachable database fails the run instead of
  skipping the tests.

### Mock-mode API suite (optional)

```bash
MOCK_MODE=true go test -race -run TestMock .
```

## Frontend (from `frontend/`)

Unit and integration tests live in `frontend/tests/`, mirroring `src/`, and
import app code as `@/...`.

```bash
pnpm install
pnpm run lint
pnpm test                 # unit + integration (Vitest)
pnpm test:coverage        # fails below 80% lines/statements/functions/branches
pnpm run build            # type-check + production build
```

### End-to-end tests (Selenium)

These drive Chrome against a running mock-mode stack. Start it with
`MOCK_MODE=true` in `.env`, then:

```bash
E2E_BASE_URL=http://localhost pnpm test:e2e
```

See `frontend/e2e/README.md` for details.

## Verification checklist

Before opening a pull request:

1. `SESSION_SECRET=test go test -race ./...` passes (from `backend_go/`).
2. `golangci-lint run ./...` reports no issues.
3. The database-backed run above passes, with coverage at 80% or more.
4. In `frontend/`: `pnpm run lint`, `pnpm test` and `pnpm run build` pass.
5. If the change touches the UI flows the Selenium suite covers, it passes too.
6. If the change affects the API, schema, architecture or deployment, update
   `docs/api-design.md` and the notes in `.claude/rules/`. If you add new data
   collection or a new third-party service, update the Privacy Policy
   (`frontend/src/routes/legal/Privacy.tsx`) and its date.
7. If you change one nginx config (`nginx/nginx.conf` or
   `nginx/nginx.local.conf`), make the same change to the other. A test fails
   otherwise.

## What CI enforces

On every pull request and push (`.github/workflows/deploy.yml`):

| Check | Runs when | Fails if |
|---|---|---|
| Go lint (golangci-lint) | backend, nginx or workflow changes | any lint issue |
| Go tests with Postgres (`-race -p 1`) | backend, nginx or workflow changes | any test fails |
| Go coverage gate | same job | total statement coverage below 80% |
| Frontend lint + tests (`pnpm run lint`, `pnpm test`) | frontend or workflow changes | any lint issue or test failure |

The frontend coverage threshold and the Selenium suite run locally only; they
are not yet part of CI.
