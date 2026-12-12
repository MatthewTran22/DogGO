# Gotchas & Lessons Learned

Past mistakes that must not be repeated.

## CI/CD
- **No sleep in CI** — never use any sleep function in GitHub Actions workflows.
- **Quote `-e` values in `docker run`** — always use `-e "VAR=${{ secrets.VAR }}"` (quoted). Unquoted values break when secrets contain spaces or shell metacharacters.

## Frontend prerendering
- **Prerendered pages must render identically on the server and on first client render** — otherwise hydration fails and React re-renders the page. No `window`/`document` reads during render, no output that depends on async data (e.g. returning `null` while a query loads), no dates or random values that differ. Check new pages for hydration errors in the browser console.
- **Clear the QueryClient after rendering in Node** — its garbage-collection timers (`gcTime`, 5 min) keep the build process alive; `entry-server.tsx` calls `queryClient.clear()` for that reason.

## nginx
- **Never resolve the app's hostname only at startup.** A plain `server watchemgo:8080;` in an `upstream` is looked up once when nginx starts. Docker can give a restarted container a different IP (its old one taken meanwhile, e.g. the app crash-looping while Postgres boots after a VM reboot), and nginx then 502s indefinitely while the app is healthy. The upstream uses `zone` + `server watchemgo:8080 resolve;` with `resolver 127.0.0.11 valid=5s`, which re-resolves and keeps keepalive. Verified by forcing the app onto a new IP: old config stuck on 502 for 30+ s, new config recovered in ~6 s.
- **The CSP starts from `default-src 'none'`** — every resource type the page loads needs its own directive. The landing page's hero video was blocked on staging ("Media load rejected by URL safety check") because there was no `media-src`; it looked fine locally only because the Vite dev server sends no CSP. Check new asset types through nginx (Docker Compose), not `pnpm dev`, and update the CSP in both nginx configs.
- **Change both nginx configs** — `nginx/nginx.conf` (staging/prod) and `nginx/nginx.local.conf` (Docker Compose) are maintained by hand. A `/auth/` proxy-buffer fix went into the local file only, so Google sign-in returned 502 ("upstream sent too big header") on staging for months while working locally. `TestNginxConfigsAgree` (`backend_go/tests/config/nginx_parity_test.go`, part of `go test ./...`; CI's Go job also runs on `nginx/**` changes) now fails when their proxy/gzip/keepalive/rate-limit settings differ.

## sqlc
- **sqlc assumes a custom SQL function's result is never NULL.** A function returning `timestamptz` became a non-nullable `time.Time` even though it returns NULL before a monitor's first heartbeat, so scanning failed. `NULLIF(...)` produced `bool` and `CASE` produced `interface{}`. Fix: return a named domain (`liveness_time`) and map it to `pgtype.Timestamptz` in `sqlc.yaml`.
- **`monitors_live` freezes its column list.** `CREATE VIEW … AS SELECT m.*` expands `m.*` when the view is created, so a column added to `monitors` later is missing from every read, create and update until the view is rebuilt. The migration adding the column must `DROP VIEW monitors_live` and create it again (`CREATE OR REPLACE VIEW` can only append columns, and the new column would sit before the computed ones). `TestMonitorsLiveHasEveryMonitorColumn` fails CI if this is forgotten.
- **Never hand-edit generated types — fix the query instead.** sqlc can't tell that columns from a `LEFT JOIN (subquery)` may be NULL and emits `time.Time`; someone hand-edited `GetMonitorPageRow` to `pgtype.Timestamptz`, and the next `sqlc generate` silently reverted it (and broke `tests/db/recovery_test.go`). `LEFT JOIN` the table itself (filter in the `ON` clause) and sqlc emits the nullable type.
- **Comments in generated `.sql.go` files get wiped on `sqlc generate`** — only comments in the `.sql` source files survive regeneration. Do not add explanatory comments directly to generated code; put them in the `.sql` query files (as `-- ` comments above the query) or in `docs/`.

## Environment Variables
- **No hardcoded fallbacks for env vars** — never use patterns like `os.getenv("X") or "default"`. Env vars are the single source of truth. If a required env var is missing or invalid, log an error and fail — don't silently default.

## PostgreSQL
- **A lock doesn't refresh the snapshot of the statement that waited for it** — in READ COMMITTED, `SELECT (SELECT count(*) ...) FROM users ... FOR UPDATE` and `DELETE ... WHERE (SELECT COUNT(*) ...) > 1` both evaluate their subqueries on the snapshot taken *before* waiting, so concurrent check-then-act requests all pass (monitor limit exceeded; last two providers unlinked). Take the lock in its own statement (`LockUser`), then run the check in the next statement of the same transaction, which gets a fresh snapshot.
- **INTEGER × INTEGER overflows before `LEAST` caps apply** — `LEAST(interval_sec * grace_period, 3600)` raised `integer out of range` for large values, failing every heartbeat for that monitor. Cast to `bigint` before multiplying, and bound user input at the API.
- **CTE refs in RETURNING are NULL** — PostgreSQL CTE subqueries referenced in `RETURNING` clauses of DML statements return NULL. The CTE result is not accessible from RETURNING. Use `UPDATE ... FROM (subquery) ... RETURNING` instead to capture pre-update column values (e.g., `previous_status`). The `FROM` subquery's columns are directly available in RETURNING as real column references.

## gorilla/sessions
- **`Store.New` returns both a session and a decode error** — the returned session is **always** a usable fresh session (`IsNew=true`, empty `Values`); the error only signals that an *existing* cookie couldn't be decoded (expired codec timestamp, rotated `SESSION_SECRET`, or corrupted value). At the OAuth callback we overwrite `session.Values` anyway, so aborting on this error locks affected users out of login until they manually clear cookies. Log the decode error and continue; do not treat it as fatal. PR #106 had this wrong and stranded prod users with cookies that predated the new 7-day codec `MaxAge`.

## Alert archival
- **Archival queries enumerate columns** — `CompleteAlert` and `FailAlertFinal` (and migration 000020's stray-row move) list every column they copy from `alert_queue` to `alert_history`, including `service_message`, `service_status` and `channel_results`. A new `alert_queue` column must be added to each, or it is silently dropped on archival.

## Database role
- **The app is not the superuser.** Every process connects as `doggo_app`, which owns schema `public` but cannot create roles, read server files or run programs. A migration that needs a superuser-only feature (an untrusted extension, `ALTER SYSTEM`, a new role) now fails at API startup; do such things in `db/provision` (run by `dbsetup` as the superuser) instead. Objects created by hand as the superuser are handed to `doggo_app` on the next `dbsetup`.
- **Database tests reset `doggo_app`'s password** on the server `DATABASE_URL` names (roles are per server, not per database). Never point them at the server your local Compose stack or any deployment uses; a reset there locks the running app out until the next `dbsetup`.
- **`DOGGO_APP_DB_PASSWORD` is placed in URLs unescaped** (Compose and the deploy workflow), so `dbsetup` accepts only `[A-Za-z0-9._~-]`; use `openssl rand -hex 32`.

## Migrations
- **No large-table backfills inside migrations** — `golang-migrate` runs migrations on app startup and serializes via the `schema_migrations` lock. A backfill `INSERT ... SELECT` over a large table holds the lock for the duration, blocking other instances' startup and the readiness probe. Migration 000012 backfills `first_ping` rows from `monitors` and is sub-second at current scale, but anything larger should run as a separate post-deploy job, not in a `.up.sql`.
