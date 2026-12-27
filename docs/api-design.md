# WatchEmGo API Design

## Local demo mode

Demo login is disabled unless `MOCK_MODE=true` is explicitly set in the normal
local configuration. It uses the configured local database and the same Compose
services; existing environments need no changes when the flag is absent. In that mode,
`GET /api/config` includes `"mock_mode":"true"`, and `POST /api/mock/login`
uses the existing login callback with a demo identity to create/reuse the local
account and return 204 with a signed session.
The POST requires the normal CSRF header, using the local HTTP cookie
`doggo_mock_csrf_token`; normal mode retains `__Host-csrf_token` and secure
cookies. Monitor/heartbeat APIs and SQL queries are unchanged. External auth
and provider discovery are disabled. The existing notification dispatch loop
logs deliveries instead of calling providers, keeping channel/retry tracking.
See the [notes in impl.yaml](../impl.yaml) for startup and a full lifecycle demo.

## Project Overview

WatchEmGo is a server monitoring system using a **heartbeat/dead-man's-switch** pattern. Registered servers must ping WatchEmGo within a configurable interval. If a server goes silent, the system sends alert notifications.

## Architecture Decisions

- **Heartbeat model:** Servers ping us (we do NOT ping them). The token is the server's identity — no need to know IPs. Works behind NAT, VPNs, firewalls, dynamic IPs.
- **Routing:** Go 1.22+ enhanced `http.ServeMux` (project is on Go 1.27). Supports `GET /path/{id}` natively, zero dependencies. Replaces the current manual `strings.Split` routing.
- **Notifications:** Multi-channel via `NotificationService` (instantiated by the `alertworker` process only) — dispatches to email (SMTP), Discord (Bot API), and Slack (Bot API). Email configured via `SMTP_HOST/PORT/USER/PASS/FROM` env vars. Discord configured via `DISCORD_BOT_TOKEN` (reuses the OAuth application as a bot). Slack configured via `SLACK_CLIENT_ID`/`SLACK_CLIENT_SECRET`/`SLACK_CALLBACK_URL` env vars — each user installs the bot to their own workspace via OAuth v2, receiving a per-workspace bot token stored encrypted in `slack_installations`. All three are nil-safe — unconfigured channels are silently skipped. Per-monitor opt-in via `notify_email` (default true), `notify_discord` (default false), and `notify_slack` (default false) columns. Discord supports DMs (via user's linked Discord ID from `user_providers`) and channel messages (via `discord_channel_id`). Slack sends to a selected channel (via `slack_channel_id`). Channel messages include `@here` pings (Discord) on down/recovery alerts and `<!channel>` on Slack down alerts; custom (service-reported) alerts never ping. The main server and stale checker enqueue alerts into `alert_queue`; the alertworker dequeues and dispatches them.
- **Database:** PostgreSQL 17 (Alpine) in Docker. Schema managed by embedded migrations (`golang-migrate`) applied on app startup. `DATABASE_URL` is constructed by Docker Compose from `POSTGRES_PASSWORD`. No replicas for now — single instance per VM.
- **Heartbeat endpoint:** UUID v4 API keys as Bearer tokens, POST-only, path is `/api/heartbeat`.
- **Ownership verification:** First-heartbeat model — server stays `pending` until first ping arrives. Installing the token requires server access, which IS the proof. No DNS/HTTP challenges needed.

---

## Process Architecture

The system runs as 3 independent processes sharing a PostgreSQL database, plus a rate limiter embedded in the nginx/OpenResty proxy:

### 1. `watchemgo` (main HTTP server)

The user-facing web server. Handles OAuth login, server CRUD, channel pickers, heartbeat recording, and static file serving. On heartbeat, if the monitor was previously `down`, enqueues a `recovery` alert into `alert_queue`. Does **not** instantiate `NotificationService` or dispatch alerts directly.

- **Port:** `PORT` env var (default `8080`)
- **Metrics port:** `METRICS_PORT` env var (default `9090`) — Prometheus metrics at `/metrics`
- **Migrations:** Runs `db.RunMigrations()` on startup
- **Key env vars:** `SESSION_SECRET` (also used by `encrypt.Init()` as fallback), `DATABASE_URL`, `ENCRYPT_KEY` (optional override), OAuth provider credentials (`GOOGLE_*`, `GH_*`, `DISCORD_*`, `SLACK_*`)
- **Graceful shutdown:** On SIGINT/SIGTERM, shuts down the metrics server, then drains HTTP requests via `srv.Shutdown()`, then closes the DB pool.

### 2. `stalechecker` (`cmd/stalechecker/main.go`)

A headless worker that polls the database for monitors whose `trigger_at` deadline has expired. Marks them as `down` and enqueues `down` alerts into `alert_queue` — all in a single atomic query (`FindMarkStaleAndEnqueueAlerts`). Replaces the former in-process `StaleTimerManager` (per-monitor `time.AfterFunc` timers) with a DB-driven polling approach.

- **Poll interval:** `POLL_INTERVAL` env var (default `10s`)
- **Metrics port:** `METRICS_PORT` env var (default `9100`) — exposes `watchemgo_stale_checks_total`, `watchemgo_alerts_enqueued_total`, `watchemgo_monitor_event_insert_failed_total{event_type="down"}`
- **Batch size:** 100 monitors per tick, with a 30-second context timeout per tick
- **Key env vars:** `DATABASE_URL`
- **Concurrency safe:** Uses `FOR UPDATE SKIP LOCKED` so multiple instances can run without contention
- **No migrations:** Waits for schema readiness via `db.WaitForReady()` (60s timeout) instead of running migrations itself

### 3. `alertworker` (`cmd/alertworker/main.go`)

A headless worker that consumes the `alert_queue` table and dispatches notifications via `NotificationService` (email, Discord, Slack). This is the **only** process that instantiates `NotificationService` and sends actual alert messages.

- **Poll interval:** `POLL_INTERVAL` env var (default `5s`)
- **Metrics port:** `METRICS_PORT` env var (default `9200`) — exposes `watchemgo_alerts_processed_total`, `watchemgo_alerts_failed_total`, `watchemgo_alert_channel_outcomes_total{channel,outcome}`
- **Batch size:** Up to 10 alerts per claim. A tick can drain multiple batches, with up to five alerts in flight per worker.
- **Key env vars:** `DATABASE_URL`, `SESSION_SECRET` (for `encrypt.Init()`), `SMTP_HOST`/`SMTP_PORT`/`SMTP_USER`/`SMTP_PASS`/`SMTP_FROM`, `DISCORD_BOT_TOKEN`, `SLACK_CLIENT_ID`
- **Retry logic:** Each attempt classifies every channel as `sent` / `transient` / `permanent` / `unavailable`, and the delivery state machine (`cmd/alertworker/delivery.go`; see `.claude/rules/architecture.md` § Alert Queue) picks one transition. Only transient outcomes are retried (up to `max_retries`, default 3); each retry increments `retry_count` and stores the per-channel problems in `error_detail`. Terminal alerts move to `alert_history` as `completed` (some channel was sent, or none applied) or `failed` (none was ever sent).
- **Stale processing recovery:** Each tick first runs `ClaimStaleProcessing`, claiming alerts stuck in `processing` for >5 min; each is treated as a transient attempt (retried while retries remain, archived otherwise).
- **No migrations:** Waits for schema readiness via `db.WaitForReady()` (60s timeout) instead of running migrations itself

### 4. Rate limiter (OpenResty Lua, `nginx/lua/ratelimit.lua`)

Rate limiting runs as a Lua module inside the nginx/OpenResty container — **not a separate process**. The `access_by_lua_block` phase checks a Redis-backed counter before `proxy_pass` forwards the request to watchemgo. Only `/api/heartbeat` is rate limited; all other traffic passes through untouched. Replaces the former standalone Go `ratelimiter` process — eliminates the extra network hop and container.

- **Metrics port:** `9300` (hardcoded in `nginx.conf`) — exposes `watchemgo_ratelimit_checks_total`, `watchemgo_ratelimit_exceeded_total`, `watchemgo_ratelimit_forwarded_total`
- **Redis:** `REDIS_URL` env var on the nginx container. **Required** — no code-level default. Nginx startup fails if missing or malformed. Local dev sources it from the top-level `.env` file (interpolated by `docker-compose.yml`); CI/CD sources it from GitHub Actions repo variable `vars.REDIS_URL` (injected in `.github/workflows/utilities.yml`). Reference value: `redis://redis:6379/0`. See `.env.example`.
- **Rate limit:** `RATE_LIMIT` env var on the nginx container. **Required** — no code-level default. Nginx startup fails if missing or invalid. Local dev sources it from the top-level `.env` file; CI/CD sources it from GitHub Actions repo variable `vars.RATE_LIMIT`. Reference value: `10` (requests per minute per API key). See `.env.example`.
- **Key hashing:** Bearer tokens are SHA-256 hashed — stored as Redis keys `rl:<sha256_hex>` with 60-second TTL. Raw API keys never touch Redis.
- **Atomic increment:** Redis-side Lua script (`INCR` + `EXPIRE`) ensures the key always gets a TTL, even if nginx crashes between operations. No cleanup goroutine needed — Redis TTL handles expiration natively.
- **Fail-open:** On Redis connect or eval error, the request is forwarded (legitimate heartbeats should not be blocked by rate limiter infrastructure issues).
- **Connection pooling:** `lua-resty-redis` cosocket keepalive pool — no per-request connect overhead.
- **Per-VM scope:** Each VM currently runs its own Redis instance, so rate limits apply per-VM only. Consolidating to a shared Redis for cross-VM enforcement is a future PR.

### Shared Worker Scaffolding (`workerutil/workerutil.go`)

Both `stalechecker` and `alertworker` use the `workerutil.Run()` function, which provides the common lifecycle: environment validation (`DATABASE_URL` required), DB connection, schema readiness wait, metrics server startup, signal handling (SIGINT/SIGTERM), and the ticker loop. Each worker supplies a `Config` with its name, default poll interval, default metrics port, and a `Setup` function that returns the per-tick callback.

---

## Database Schema

Eight active tables (plus one deprecated), defined in `backend_go/db/migrations/`:

### `users` — created on first OAuth login

| Column | Type | Purpose |
|---|---|---|
| `id` | `UUID` (PK, auto-generated) | Stable internal identifier |
| `email` | `TEXT NOT NULL` | Used for alert notifications (not unique — see security note) |
| `name` | `TEXT` | Display name from OAuth provider |
| `avatar_url` | `TEXT` | Profile image from OAuth provider |
| `created_at` | `TIMESTAMPTZ` | Registration timestamp |
| `monitor_limit` | `INTEGER` (nullable, default 5) | Max monitors the user can create. NULL = unlimited (grandfathered existing users). New users get 5. |

### `user_providers` — links OAuth identities to users

| Column | Type | Purpose |
|---|---|---|
| `user_id` | `UUID` (FK → `users.id`, CASCADE) | The user this provider belongs to |
| `provider` | `TEXT NOT NULL` | `"github"`, `"google"`, or `"discord"` (Slack was removed in migration 000008) |
| `provider_id` | `TEXT NOT NULL` | The OAuth user ID from that provider |
| `access_token` | `TEXT` (nullable) | AES-256-GCM encrypted OAuth access token (used for Discord guild filtering) |
| `refresh_token` | `TEXT` (nullable) | AES-256-GCM encrypted OAuth refresh token (used for Discord token refresh) |

- **Primary key:** `(user_id, provider)` — one entry per provider per user
- **Unique constraint:** `(provider, provider_id)` — each OAuth identity maps to exactly one user
- **Token storage:** Discord OAuth tokens are stored encrypted at rest using the `encrypt` package. Tokens are written on OAuth callback and refreshed automatically when expired. Slack bot tokens are stored in the dedicated `slack_installations` table (see below).

Account linking is an explicit user action (while logged in). Email is NOT used for auto-linking — an attacker who creates an OAuth account with a stolen email must not gain access to another user's monitors.

### `monitors` — one per monitored server

| Column | Type | Purpose |
|---|---|---|
| `id` | `UUID` (PK, auto-generated) | Stable internal identifier |
| `api_key` | `UUID` (UNIQUE, auto-generated) | Bearer token for heartbeat auth (rotatable) |
| `is_public` | `BOOLEAN NOT NULL DEFAULT FALSE` | Controls whether non-owners may read the monitor analytics page and event log. |
| `user_id` | `UUID` (FK → `users.id`, CASCADE) | Owner |
| `name` | `TEXT NOT NULL` | Human label (e.g. "prod-api", "db-replica-2") |
| `interval_sec` | `INTEGER` (default 60) | Expected heartbeat interval in seconds. The API accepts 10 s to 24 hours (86,400 s) on create and update; 400 otherwise. 10 s matches the stale checker's poll and stays under the 10-per-minute heartbeat rate limit. Rows stored before these limits keep working until next edited. |
| `grace_period` | `INTEGER` (default 3) | Additional missed intervals tolerated after the first; the API accepts 1–100 (more changes nothing, as grace is capped at 1 hour). Total window = `interval_sec + LEAST(interval_sec * grace_period, 3600)` — the grace portion is capped at 1 hour so long-interval monitors aren't silent for days. |
| `status` | `TEXT` (default `'pending'`, CHECK constraint) | `pending` / `active` / `down` / `paused` |
| `notify_email` | `BOOLEAN` (default `true`) | Send email alerts for this monitor (down + recovery) |
| `notify_discord` | `BOOLEAN` (default `false`) | Send Discord alerts for this monitor (down + recovery) |
| `discord_channel_id` | `TEXT` (nullable) | Discord channel ID for channel alerts. NULL = DM the user instead. |
| `notify_slack` | `BOOLEAN` (default `false`) | Send Slack alerts for this monitor (down + recovery) |
| `slack_channel_id` | `TEXT` (nullable) | Slack channel ID for alerts. Required when `notify_slack` is true. |
| `slack_workspace_id` | `TEXT` (nullable) | Slack workspace (team) ID. Links to `slack_installations.team_id` for per-workspace bot token lookup. |
| `last_ping_at` | `TIMESTAMPTZ` | Timestamp of most recent heartbeat |
| `trigger_at` | `TIMESTAMPTZ` (nullable) | Computed stale-check deadline: `last_ping_at + interval_sec + LEAST(interval_sec * grace_period, 3600)`. Updated on heartbeat and monitor config changes. Polled by the stale checker process. |
| `created_at` | `TIMESTAMPTZ` | Registration timestamp |

Indexes: `idx_monitors_user_id` on `monitors(user_id)` for per-user lookups; heartbeat lookups use the `UNIQUE (api_key)` constraint's index. No index on `trigger_at` or other heartbeat-updated columns; see `.claude/rules/architecture.md` (Stale Checking).

Key rotation: `api_key` is separate from the monitor primary key, so `POST /api/servers/{id}/rotate` regenerates the heartbeat credential without changing the monitor's analytics URL or public/private setting.

### `alert_queue` — in-flight alert notifications (pending/processing only)

| Column | Type | Purpose |
|---|---|---|
| `id` | `UUID` (PK, auto-generated) | Stable internal identifier |
| `monitor_id` | `UUID` (FK → `monitors.id`, CASCADE) | The monitor this alert is for |
| `alert_type` | `TEXT NOT NULL` | `"down"`, `"recovery"`, or `"custom"` |
| `status` | `TEXT NOT NULL` (default `'pending'`) | `pending` / `processing` only (CHECK since 000020; terminal states move to `alert_history`) |
| `retry_count` | `INTEGER` (default 0) | Current retry attempt |
| `max_retries` | `INTEGER` (default 3) | Maximum retry attempts before marking failed |
| `error_detail` | `TEXT` (nullable) | Every non-sent channel's problem from the last attempt (`channel (outcome): error`), capped at 256 runes |
| `created_at` | `TIMESTAMPTZ` | When the alert was enqueued |
| `processed_at` | `TIMESTAMPTZ` (nullable) | When the alert entered its current `processing` attempt (set by `DequeueAlerts` and `ClaimStaleProcessing`, cleared by `RetryAlert`); used by the stale-processing claim to detect rows stuck in `processing` |
| `channel_results` | `channel_results` (domain over `JSONB`: an object whose values are `sent`/`transient`/`permanent`/`unavailable`), `NOT NULL DEFAULT '{}'` | Per-channel outcome of the latest attempt on that channel: `{"email": "sent", "discord": "transient"}`. Channels with a final outcome (`sent`/`permanent`/`unavailable`) are skipped on retry |
| `channels_completed` | `TEXT NOT NULL DEFAULT ''` | **Legacy** (pre-000020): comma-separated sent channels, still written for deploy-rollback compatibility and read as `sent`. Dropping it is tracked in a follow-up issue |
| `service_message` | `TEXT` (nullable) | Free text the monitored service reported on its heartbeat. `NULL` except on `custom` alerts |
| `service_status` | `TEXT` (nullable) | Free-text status the service reported (`error`, `warning`, anything). `NULL` except on `custom` alerts |

- **Partial index:** On `created_at` where `status IN ('pending', 'processing')` for efficient polling by the alert worker.
- **Producers:** The stale checker enqueues "down" alerts; the heartbeat handler enqueues "recovery" alerts and "custom" alerts (the latter whenever a heartbeat body carries a service-reported message/status).
- **`service_*` naming:** prefixed to avoid colliding with `status` (the dispatch state) and to distinguish the user's reported text from `error_detail`, which is WatchEmGo's own dispatch-failure message.
- **Consumer:** The alert worker process polls for pending alerts, dispatches notifications via `NotificationService`, then applies the one transition the delivery state machine (`cmd/alertworker/delivery.go`; see `.claude/rules/architecture.md` § Alert Queue) chose: back to `pending` with incremented `retry_count`, or an atomic move to `alert_history` as `completed` or `failed`.

### `alert_history` — completed and permanently failed alerts

| Column | Type | Purpose |
|---|---|---|
| `id` | `UUID` (PK) | Original alert ID (from `alert_queue`) |
| `monitor_id` | `UUID NOT NULL` | The monitor this alert was for (no FK — survives monitor deletion) |
| `alert_type` | `TEXT NOT NULL` | `"down"`, `"recovery"`, or `"custom"` |
| `status` | `TEXT NOT NULL` | `"completed"` (at least one channel sent, or no channel applied) or `"failed"` (no channel ever sent) |
| `retry_count` | `INTEGER` | Final retry count |
| `max_retries` | `INTEGER` | Maximum retry attempts |
| `error_detail` | `TEXT` (nullable) | Every channel that was not sent, and why (NULL when all were sent) |
| `created_at` | `TIMESTAMPTZ` | When the alert was originally enqueued |
| `processed_at` | `TIMESTAMPTZ` (nullable) | When the alert reached its terminal state |
| `channel_results` | `channel_results` (domain over `JSONB`), `NOT NULL DEFAULT '{}'` | Final per-channel outcomes. Rows archived before 000020 have `{}` |
| `moved_at` | `TIMESTAMPTZ` | When the row was moved from `alert_queue` |
| `service_message` | `TEXT` (nullable) | Carried over from `alert_queue` so a `custom` alert's reported text survives archival |
| `service_status` | `TEXT` (nullable) | Carried over from `alert_queue` |

- **Indexes:** `(monitor_id, created_at DESC)` for per-monitor history, `(alert_type, created_at DESC)` for filtering by type.
- **No FK on `monitor_id`:** History is preserved even when monitors are deleted.
- **Retention:** Cleanup/retention of `alert_history` is a future concern (tracked separately).

### `monitor_events` — per-monitor state-transition log

| Column | Type | Purpose |
|---|---|---|
| `id` | `UUID` (PK, auto-generated) | Stable internal identifier |
| `monitor_id` | `UUID` (FK → `monitors.id`, CASCADE) | The monitor this event belongs to |
| `event_type` | `TEXT NOT NULL` (CHECK in `'first_ping'`, `'down'`, `'recovery'`, `'custom'`) | Kind of event |
| `occurred_at` | `TIMESTAMPTZ NOT NULL` (default `now()`) | When the event happened |
| `service_message` | `TEXT` (nullable) | Free text the monitored service reported on its heartbeat. `NULL` except on `custom` events |
| `service_status` | `TEXT` (nullable) | Free-text status the service reported. `NULL` except on `custom` events |

- **Index:** `(monitor_id, occurred_at DESC)` — matches the per-monitor newest-first read pattern.
- **Cascade on monitor delete:** events disappear with their monitor (unlike `alert_history`, which deliberately survives).
- **Producers:** `RecordHeartbeat` inserts `first_ping` (on `pending → active`) and `recovery` (on `down → active`); stalechecker batch-inserts `down` rows after marking monitors stale. The heartbeat handler separately inserts `custom` rows whenever a heartbeat body carries a service-reported message/status.
- **`custom` is not a state transition:** the monitor's status is unchanged. It records what the service said about itself, so it can occur on an `active → active` heartbeat where no other event type would. It is additive — a heartbeat that both transitions state *and* carries a report writes two rows.
- **Write semantics:** heartbeat transition events, the monitor update, and any recovery alert commit in the same `RecordHeartbeat` statement. An event insertion failure rolls everything back for a later retry. Events use the heartbeat receive timestamp. Down-event logging remains best-effort after the stale check commits. `custom` rows are the exception: they are written in their own transaction (event + alert) after the heartbeat commits, so a failure is logged and counted but never rolls back the heartbeat.
- **Backfill:** migration 000012 seeds `first_ping` for every existing monitor with `last_ping_at`. No synthetic `down` row for currently-down monitors — `trigger_at` is the stale-check deadline (not the actual transition moment) and `last_ping_at + interval` is also approximate, so seeding either would mislead the analytics page. Pre-existing down monitors get their first event row at the next real recovery or re-down.
- **Retention:** Cleanup/retention of `monitor_events` is a future concern (tracked separately). Storage scales with state-transition incidents rather than traffic, but a flapping monitor (frequent down↔recovery cycles) will still grow the table over time.

### `slack_installations` — per-workspace Slack bot installations

| Column | Type | Purpose |
|---|---|---|
| `id` | `UUID` (PK, auto-generated) | Stable internal identifier |
| `user_id` | `UUID` (FK → `users.id`, CASCADE) | The user who installed the bot |
| `team_id` | `TEXT NOT NULL` | Slack workspace/team ID (e.g. `T12345ABC`) |
| `team_name` | `TEXT NOT NULL` (default `''`) | Human-readable workspace name |
| `bot_token` | `TEXT NOT NULL` | AES-256-GCM encrypted bot token from OAuth v2 |
| `created_at` | `TIMESTAMPTZ` | Installation timestamp |

- **Unique constraint:** `(user_id, team_id)` — one installation per workspace per user
- **Multi-workspace:** A single user can install the bot in multiple Slack workspaces. Each workspace gets its own bot token. The `GetUserNotificationInfo` query joins `slack_installations` via `monitors.slack_workspace_id` to look up the correct per-workspace token for alerts.
- **Migration 000008:** Migrated existing Slack data from `user_providers` (provider=`slack`) into this table, then removed Slack entries from `user_providers`.

### `rate_limits` — deprecated (migration 000012)

> **Note:** This table is no longer used. The ratelimiter process was migrated from Postgres to Redis. The table remains in the schema because the migration has already been applied in production.

### Multi-Server Per User

API keys live on the **monitor**, not the user. A single user registers multiple monitors via `POST /api/servers`, and each gets its own independent UUID API key.

| Monitor | Name | API Key | Interval |
|---------|------|---------|----------|
| 1 | `prod-api` | `a3f8b2c1-...` | 60s |
| 2 | `db-replica-2` | `7e1d4f92-...` | 120s |
| 3 | `staging-web` | `c9a2b3e8-...` | 300s |

Each server's crontab sends a heartbeat with its API key as a Bearer token:

```
# on prod-api
* * * * * curl -fsS --retry 3 --retry-max-time 30 --max-time 10 -X POST -H "Authorization: Bearer a3f8b2c1-..." https://doggo.ink/api/heartbeat

# on db-replica-2
*/2 * * * * curl -fsS --retry 3 --retry-max-time 30 --max-time 10 -X POST -H "Authorization: Bearer 7e1d4f92-..." https://doggo.ink/api/heartbeat
```

Why per-monitor API keys (not per-user):

- Each server can have different intervals and grace periods
- Rotating one key doesn't affect the others
- If one key leaks, only that monitor is compromised
- Alerts go to the owning user's email (from `users.email`)
- The user relationship is handled entirely through the OAuth session on the management endpoints (`/api/servers/*`)

---

## Security

### Threat Model

| Attack Vector | Likelihood | Impact | Mitigation |
|---|---|---|---|
| Brute force API key guess | Near zero | High | UUID v4 = 122 bits of entropy |
| MITM / network sniffing | Low | High | HTTPS via nginx + Let's Encrypt |
| API key leaked in logs/git/config | **Most likely** | High | Key rotation via API |
| Compromised server | Medium | High | Out of scope |

### Security Stack (Layered)

```
Layer 1: UUID v4 API keys            → unguessable
Layer 2: HTTPS                       → can't sniff (already done)
Layer 3: Bearer token auth            → standard HTTP auth header
Layer 4: Key rotation via API         → limit exposure window
```

**Rejected approaches:** HMAC-signed heartbeats and agent-based challenge-response were both rejected because they kill the core simplicity (`curl` one-liner). Documented as future options if the threat model changes.

---

## API Routes

### Heartbeat (Bearer token auth — external servers call this)

```
POST  /api/heartbeat    Record a heartbeat (Authorization: Bearer <api_key>)
```

- Authenticated via `Authorization: Bearer <api_key>` header
- API key identifies the specific monitor
- First heartbeat transitions monitor status from `pending` → `active`
- Responses: `200` recorded; `400` malformed header or body; `401`/`429` from the nginx rate limiter; `404` unknown key; **`503` + `Retry-After: 5`** when the database is unreachable, restarting, overloaded or slower than the 3 s time limit (clients retry); `500` only for unexpected errors. Clients follow the docs' retry policy: up to 4 attempts in 30 s (1 → 2 → 4 s with jitter), honouring a longer `Retry-After`. The docs' code samples implement exactly that (cURL via `--retry 3 --retry-max-time 30 --max-time 10`).

**Optional service-reported message/status.** The request body is optional. A service may report a problem inside itself while still pinging successfully:

```json
{ "message": "db connection pool exhausted", "status": "error" }
```

- Both fields are optional and independent — sending **either** one is enough. Sending neither (no body, `{}`, or empty strings) is an ordinary heartbeat with no extra behaviour.
- When either is non-empty, the heartbeat additionally writes a `custom` row to `monitor_events` and enqueues a `custom` alert, dispatched to the monitor's configured channels (email/Discord/Slack) like any other alert.
- This is **independent of the status transition**: it fires on any heartbeat carrying a report, `active`→`active` included, since that is the case where a still-healthy monitor needs to surface a problem the dead-man's-switch cannot see.
- **WatchEmGo never validates the content of either field.** `status` is free text in the service's own vocabulary (`error`, `warning`, `db_timeout`, anything) — it is not a fixed enum, and unrecognized values are stored and displayed as-is rather than rejected. Whitespace is not trimmed.
- Each field is capped at 2000 bytes (Discord's message limit) and **truncated, not rejected**, on a UTF-8 rune boundary. A body over 1 MB returns 400, as does a body that was sent but is not valid JSON. A request with no body at all is never an error.
- Content is never validated, but it cannot ping: custom alerts send Discord `allowed_mentions: {parse: []}` and escape Slack `<`, `>`, `&`. Text is otherwise shown verbatim.

### Server Management (Authenticated — requires OAuth session)

```
POST      /api/servers               Register a new server to monitor (403 if monitor limit reached)
GET       /api/servers?page=N&sort=S&search=Q  List the authenticated user's servers (paginated, 5 per page, optional search)
GET       /api/servers/{id}          Get server details + current status
PUT       /api/servers/{id}          Update server config (name, interval)
DELETE    /api/servers/{id}          Unregister a server
POST      /api/servers/{id}/rotate   Regenerate the heartbeat token
```

### Unified Monitor Page and Public Access

The stable SPA URL is `/monitor/{id}`, where `id` is the monitor primary key.
Reads use optional authentication: owners always have access; anonymous and
signed-in non-owners have access only when `is_public=true`. New monitors are
private because `is_public` is `NOT NULL DEFAULT FALSE`; sharing requires an
explicit owner action.

```
GET       /api/monitors/{id}                       Read the safe monitor-page projection
GET       /api/monitors/{id}/events?limit=N&before=T&before_id=U
GET       /api/monitors/{id}/uptime?tz=Area/City     30 days of per-day uptime
GET       /api/monitors/{id}/public-access         Read sharing state (owner only)
PUT       /api/monitors/{id}/public-access         Set {"enabled": boolean} (owner only)
```

- Monitor-page responses contain only `id`, `name`, `status`, `last_heartbeat_at`, `due_at`, `deadline_at`, `observed_at`, `is_owner`, and the coverage-gap/outage timestamps; they never expose heartbeat keys, owner IDs, or notification configuration. `due_at` and `deadline_at` are visible to public viewers too, so the page can show the countdown to the next expected ping. Monitor responses from `GET /api/servers` and `GET`/`PUT /api/servers/{id}` include the same two fields. Both are computed in SQL (`monitor_due_at`, `monitor_deadline`) and are `null` before the first heartbeat; `status` is the effective status (`monitor_effective_status`).
- The monitor-page and event-history APIs are GET-only. The only write in this route family is the authenticated, owner-scoped `PUT .../public-access` setting.
- Public-access responses are `{"enabled", "public_url"}`. The URL is `/monitor/{id}` when enabled and `null` when disabled.
- Missing, malformed, and inaccessible private monitor IDs all return the same generic 404.
- Only the owner may read or change public-access settings. Public viewers receive 401 without a session or 404 when authenticated as a non-owner.
- Disabling public access leaves the stable URL unchanged but immediately makes non-owner reads return 404; re-enabling restores access at the same URL.
- Monitor page HTML and JSON are `noindex`; API responses are `no-store`.
- Monitor names and other user-controlled strings are rendered as text by React, never inserted as HTML. Production also applies a restrictive Content Security Policy.

### Monitor Uptime (Owner or public access)

- `tz` is an IANA time zone name (for example `America/Los_Angeles`); days start at local midnight there. Omitted means `UTC`. Unknown names, `Local`, and names longer than 64 characters return 400.
- Response: `{"time_zone": "<tz>", "days": [{"date": "YYYY-MM-DD", "monitored_seconds": N, "down_seconds": N}], "uptime_percent": <number|null>}`, 30 days oldest first, ending today.
- `monitored_seconds` counts time since the monitor's first recorded event, up to now; earlier time is "no data". `down_seconds` is time inside down periods (a `down` event until the next transition, or until now if still down).
- `uptime_percent` is `100 × (monitored − down) / monitored` over the 30 days, or `null` when nothing was monitored. DogGO's own monitoring gaps are not subtracted.
- Same access rule and generic 404 as the page; `no-store` and `noindex`.

### Monitor Events (Owner or public access)

- `limit` defaults to 50 when omitted; otherwise must be between 1 and 200 inclusive — out-of-range or non-numeric values return 400.
- The cursor is the tuple `(before, before_id)`: `before` is an RFC3339 timestamp, `before_id` is the row's UUID. Both must be supplied together — pass the previous response's `next_before` and `next_before_id` to fetch the next page. The tuple cursor avoids dropping rows when two events share the same `occurred_at`.
- Response shape (owner): `{"events": [{"id", "event_type", "occurred_at", "service_message", "service_status"}], "next_before": "<timestamp|null>", "next_before_id": "<uuid|null>"}`.
- Response shape (anyone else — anonymous or signed-in non-owner of a public monitor): same envelope, but each event is only `{"id", "event_type", "occurred_at"}`. The `service_message` / `service_status` keys are **absent**, not `null`, and `custom` rows are not returned at all.
- `event_type` is one of `first_ping`, `down`, `recovery`, `custom`.
- `service_message` and `service_status` are **owner-only**. They are the free text a service reported on its heartbeat (see POST /api/heartbeat above). Both are `null` on `first_ping`/`down`/`recovery` rows; on a `custom` row at least one is non-null, but either may be `null` on its own. Note the response field names are prefixed (`service_*`) while the heartbeat *request* body uses the bare `message`/`status`.
- Access is enforced at the query layer via `m.user_id = viewer_user_id OR m.is_public`. Inaccessible and nonexistent monitors return the same 404.
- `custom` rows are filtered in SQL (`event_type <> 'custom' OR m.user_id = viewer_user_id`) rather than in Go, so `limit` and the `next_before` cursor stay correct for non-owners. The handler additionally serializes non-owners through a struct with no service fields.
- `next_before` and `next_before_id` are both `null` when fewer than `limit` rows are returned (end of stream).

### Account Providers (Authenticated — requires OAuth session)

```
GET       /api/user/providers              List linked OAuth providers ([{provider, provider_id}])
DELETE    /api/user/providers/{provider}   Unlink a provider (204 success, 404 not linked, 409 last provider)
```

- Linking a new provider is done via the standard OAuth flow (`/auth/{provider}`). If the user has an active session, the callback links the provider instead of creating a new account.
- If the provider is already linked to a different user, the callback redirects with `?link_error=provider_taken` (also when another user claims the same identity concurrently).
- Reconnecting an identity the user already has linked redirects `?linked=<provider>` and stores the fresh tokens (this is how an expired Discord grant is renewed).
- If the user already has a different account at that provider (one per provider), it redirects with `?link_error=already_linked`; the existing link and its tokens are untouched. The user must disconnect it first.
- Unlinking the last provider is prevented at the DB level — returns 409 "cannot unlink last provider". The guarded `DELETE` runs in a transaction after `LockUser` locks the user row in a separate statement, so concurrent unlinks are serialised and the second one sees the first's deletion.

### Discord (Authenticated — requires OAuth session)

```
GET       /api/discord/channels      List guilds (with text channels) where both bot and user are members (cached)
```

### Slack (Authenticated — requires OAuth session)

Registered only when Slack is on in `features.AlertChannels` (`backend_go/features/features.go`); otherwise these routes return 404. The same applies to `/api/discord/channels` and `discord`.

```
GET       /api/slack/install                     Redirect to Slack OAuth v2 to install the bot in a workspace
GET       /api/slack/callback                    OAuth v2 callback — exchanges code for bot token, stores encrypted
GET       /api/slack/channels?workspace_id=T...  List channels available to the installed bot for a workspace ({installed: bool, channels: [...]})
GET       /api/slack/workspaces                  List the user's installed Slack workspaces ([{id, team_id, team_name, created_at}])
DELETE    /api/slack/workspaces/{workspace_id}   Remove a Slack workspace installation (204 on success, 404 if not found)
```

### Health (Unauthenticated)

```
GET       /health                    Liveness probe — always 200 if process is running
GET       /health/ready              Readiness probe — pings DB, returns 200 when ready, 503 when unreachable
```

### Configuration (Unauthenticated)

```
GET       /api/config                Public config: features (alert channels that are on, e.g. ["email","discord"]), discord_client_id, slack_client_id (if set), mock_mode
```

- All routes require a valid session cookie (from existing OAuth flow)
- Users can only access their own servers (filter by UserID from session)
- `GET /api/servers` returns a paginated envelope: `{ servers: [...], total: N, page: N, per_page: 5, monitor_count: N, monitor_limit: N|null }`. Defaults to page 1 if `?page` is omitted. Supports `?sort=` with values: `created` (default, newest first), `name` (A-Z), `status` (by the status users see: down, unknown, active, then pending). Invalid sort values default to `created`. Supports `?search=` for case-insensitive substring matching on monitor name (empty string returns all). The search parameter is trimmed of whitespace. Implemented as 3 separate sqlc queries (one per sort order) dispatched by the handler, each with an optional search filter via SQL `ILIKE`. `monitor_count` is the user's total monitor count (unfiltered by search) and `monitor_limit` is their cap (null = unlimited). These are fetched via the read-only `GetMonitorUsage` query.
- **Ownership enforced at query level:** User-facing mutating queries (`UpdateMonitor`, `DeleteMonitor`, `RotateAPIKey`) include `AND user_id = ?` in the WHERE clause, so the database itself prevents cross-user access even if a handler has a bug. `DeleteMonitor` returns rows affected so the handler can return 404 when nothing matched (wrong ID or wrong owner). `FindMarkStaleAndEnqueueAlerts` is intentionally unscoped — it's used by the stale checker process as a system action, not a user request.
- **Per-user monitor limit:** `POST /api/servers` checks `users.monitor_limit` before creating a monitor. NULL = unlimited (grandfathered existing users), default 5 for new users. The lock, limit check and INSERT run in a single transaction: `LockUser` first locks the user row in its own statement, then `CheckMonitorLimit` counts in the next statement — which takes a fresh snapshot and so sees monitors a concurrent create committed while this one waited. (A `FOR UPDATE` inside the counting query itself did not prevent the race: the waiter's count came from its pre-wait snapshot.) Returns 403 "monitor limit reached" if at or over the limit.

---

## File Structure

```
backend_go/
├── main.go                  # Route registration (Go 1.22+ ServeMux), OAuth callback with user upsert, readiness probe, metrics on :9090
├── cmd/
│   ├── smoketest/
│   │   └── main.go          # Post-deployment smoke test binary (15 endpoint checks)
│   ├── stalechecker/
│   │   └── main.go          # DB-driven stale monitor checker — polls for expired trigger_at, marks "down", enqueues alerts. Metrics on :9100
│   └── alertworker/
│       └── main.go          # Alert queue consumer — dispatches notifications via NotificationService (email/Discord/Slack). Metrics on :9200
├── workerutil/
│   └── workerutil.go        # Shared worker scaffolding (DB connect, schema readiness wait, ticker loop, signal handling, metrics server)
├── metrics/
│   ├── metrics.go           # Prometheus counter definitions (stale_checks_total, alerts_enqueued_total, alerts_processed_total, alerts_failed_total, alert_channel_outcomes_total, alerts_enqueue_failed_total, monitor_event_insert_failed_total). Rate-limit metrics live in nginx/lua/metrics.lua
│   └── server.go            # Dedicated Prometheus /metrics HTTP server (ServeMetrics)
├── auth/
│   ├── auth.go              # OAuth setup (Google, GitHub, Discord)
│   ├── middleware.go         # RequireUser middleware, SessionUser type, UserFromContext
│   └── middleware_test.go    # Middleware unit tests
├── encrypt/
│   ├── encrypt.go           # AES-256-GCM encrypt/decrypt with TTL + DecryptNoTTL for OAuth tokens
│   └── encrypt_test.go      # Encrypt/decrypt round-trip, expiry, tampering, no-TTL tests
├── db/
│   ├── pool.go              # pgxpool.Pool connection helper + WaitForReady (schema readiness polling for workers)
│   ├── migrate.go           # Embedded migrations via golang-migrate
│   ├── migrations/          # SQL migration files (000001-000012)
│   │   ├── ...
│   │   ├── 000009_alert_queue_and_trigger.{up,down}.sql  # trigger_at column + alert_queue table
│   │   └── 000010_alert_history.{up,down}.sql            # alert_history table
│   ├── queries/             # SQL query files for sqlc codegen
│   │   ├── monitors.sql     # Monitor CRUD, stale detection (FindMarkStaleAndEnqueueAlerts), heartbeat, usage
│   │   ├── alert_queue.sql  # Alert queue operations (enqueue, dequeue, state-machine transitions: complete, retry, fail; stale-processing claim)
│   │   ├── users.sql        # User queries
│   │   ├── user_providers.sql  # Provider linking queries
│   │   └── slack_installations.sql  # Slack workspace queries
│   └── sqlc/                # Generated query code (models, queries)
├── notify/
│   ├── notify.go            # Adapter interface (one per channel), byKind (the one list of alert kinds), shared alert text
│   ├── smtp.go              # SMTPAlerter — email Adapter via net/smtp with PlainAuth
│   ├── smtp_test.go         # SMTP alerter unit tests
│   ├── discord.go           # DiscordAlerter (DM/channel alerts), DiscordClient (guild/channel listing with cache)
│   ├── discord_test.go      # Discord alerter + client unit tests
│   ├── slack.go             # SlackAlerter (channel alerts with per-workspace bot tokens), SlackClient (channel listing)
│   ├── slack_test.go        # Slack alerter + client unit tests
│   ├── service.go           # NotificationService — dispatches to the channel adapters (instantiated by alertworker only); mock-mode LogAdapters
│   ├── service_test.go      # NotificationService unit tests (fake adapters, mock-mode log adapters)
│   ├── templates_test.go    # Per-channel template tests (alert time, Subject sanitizing, unknown kinds)
│   └── testmain_test.go     # TestMain — initializes encrypt for notify tests
├── handlers/
│   ├── servers.go           # Server CRUD + key rotation (ServerHandler struct, Querier interface)
│   ├── servers_test.go      # Handler unit tests (mock Querier)
│   ├── heartbeat.go         # Heartbeat endpoint (HeartbeatHandler, HeartbeatQuerier interface, recovery alert enqueueing)
│   ├── heartbeat_test.go    # Heartbeat handler unit tests (mock HeartbeatQuerier, recovery alert enqueueing tests)
│   ├── providers.go         # Account provider management (ProviderHandler, list/unlink providers)
│   ├── providers_test.go    # Provider handler unit tests (list, unlink, last-provider guard, disambiguation)
│   ├── discord.go           # Discord channel picker (DiscordHandler, token storage/refresh, user guild filtering, per-user cache)
│   ├── discord_test.go      # Discord handler unit tests (token refresh, cache isolation, intersection, StoreTokens)
│   ├── slack.go             # Slack OAuth install, callback, channel listing (SlackHandler, SlackQuerier)
│   ├── slack_test.go        # Slack handler unit tests (install redirect, callback exchange, channel listing)
│   └── testmain_test.go     # TestMain — initializes encrypt for handler tests
```

---

## Auth Middleware Split

```
/api/heartbeat           → Bearer token auth (API key identifies the monitor)
/api/me, /api/servers/*  → Session auth via auth.RequireUser middleware
```

- **Heartbeat:** The `Authorization: Bearer <api_key>` header authenticates and identifies the monitor in one step.
- **Server management:** `auth.RequireUser` wraps each handler individually (not a path-prefix middleware). It reads the `watchemgo_user` session cookie, parses `SessionUser` from stored JSON, and injects it into the request context via `context.WithValue`. Handlers retrieve it with `auth.UserFromContext(ctx)`. Unauthenticated requests get a 401.

---

## Server Status Lifecycle

```
pending  ──(first heartbeat)──►  active  ──(missed heartbeats)──►  down
   │                                │                                 │
   │                                ◄──(heartbeat received)───────────┘
   │
   └── (user deletes) ──► removed
```

- `pending`: registered but never pinged — no alerts fire
- `active`: heartbeats arriving on time
- `down`: missed heartbeat window (`interval_sec + LEAST(interval_sec * grace_period, 3600)` seconds after last ping) — alerts fire. The first interval is the normal heartbeat window; `grace_period` is the number of additional missed intervals tolerated, with the grace portion capped at 1 hour.
- `paused`: user manually paused monitoring — no alerts fire

---

## DB-Driven Stale Checking & Alert Queue

Monitoring logic is decoupled from the main HTTP server into two separate DB-driven processes:

### Stale Checker (`cmd/stalechecker/main.go`)

Replaces the in-process `StaleTimerManager` (per-monitor `time.AfterFunc` timers). Uses a DB-driven polling approach instead of in-memory timers.

- **Deadline formula** (`monitor_grace_end`, migration 000019): `trigger_at = last_ping_at + interval_sec + LEAST(interval_sec * grace_period, 3600)`. The first interval is the normal heartbeat window; `grace_period` is the number of additional missed intervals tolerated, with the grace portion capped at 1 hour to keep long-interval monitors from being silent for days. Examples: interval=60s, grace=3 → 240s (cap not hit); interval=86400s (24h), grace=3 → 90000s (25h after last ping; grace capped at 1h, was 96h pre-cap). Computed in `bigint`: `interval_sec * grace_period` can exceed the 32-bit range before `LEAST` caps it, which used to fail every heartbeat and edit for such a monitor with `integer out of range`.
- **`trigger_at` lifecycle:**
  - **Updated on heartbeat:** `RecordHeartbeat` recalculates `trigger_at` after updating `last_ping_at`.
  - **Updated on config change:** `UpdateMonitor` recalculates `trigger_at` when interval or grace period changes.
  - **Polled by stale checker:** Every `POLL_INTERVAL` (default 10s), queries for monitors where `trigger_at < NOW()` and `status = 'active'`.
- **On detection:** `FindMarkStaleAndEnqueueAlerts` atomically marks stale monitors as `"down"` and enqueues `"down"` alerts in a single CTE query. The `UPDATE` uses `FROM (SELECT ... FOR UPDATE SKIP LOCKED LIMIT @batch_size)` to select candidates; the `FOR UPDATE SKIP LOCKED` pattern allows multiple stalechecker instances to run concurrently without contention. The outer UPDATE re-checks `trigger_at < now()` as a TOCTOU guard against races with incoming heartbeats. A second CTE inserts the corresponding `"down"` alerts into `alert_queue` from the marked rows.
- **Batch size:** Configurable, default 100 (set in `cmd/stalechecker/main.go`). Each poll tick processes up to one batch. A 30-second context timeout bounds each tick.
- **Recovery:** Handled by the heartbeat endpoint — `RecordHeartbeat` transitions `down` → `active` on the next ping and enqueues a "recovery" alert.
- **Metrics:** Exposes `watchemgo_stale_checks_total`, `watchemgo_alerts_enqueued_total`, and `watchemgo_monitor_event_insert_failed_total{event_type="down"}` on `METRICS_PORT` (default 9100). The last counter increments by `len(ids)` when `BatchInsertDownEvents` fails — reflecting rows lost rather than call failures, since the status flip and alert enqueue have already committed.

### Alert Worker (`cmd/alertworker/main.go`)

Consumes the `alert_queue` table and dispatches notifications via `NotificationService` (email/Discord/Slack).

- **Polling:** Each `POLL_INTERVAL` tick (default 5s) can start claims within five seconds of tick entry. `DequeueAlerts` atomically claims up to 10 of the oldest eligible pending alerts using `FOR UPDATE SKIP LOCKED`. After completing a full batch, the worker checks the window and the parent context before claiming again. A short batch or dequeue error ends the tick.
- **Dispatch:** Up to five independent monitor groups deliver concurrently per worker. Within a batch, each monitor's alerts run sequentially by creation time, then alert ID. The worker waits for the whole batch before claiming again. This is a resource cap. Ordering applies within a batch, and provider call rates depend on delivery timing and enabled channels.
- **Admission and delivery timing:** The admission window controls when a claim starts. Claimed alerts use the existing 30-second per-alert context. SMTP checks cancellation before sending and can finish after the context expires. The ticker calls the worker synchronously, so a queued tick can run immediately after the current one.
- **Retry eligibility:** This tick excludes all IDs it has claimed or recovered. A requeued alert is eligible on a fresh tick or may be picked up by another process. The exclusion provides no cross-process cooldown, minimum retry delay, or ordering across retries or processes.
- **State machine:** Each attempt ends in exactly one transition chosen by the pure `decide` function in `cmd/alertworker/delivery.go` and applied by one query: `RetryAlert` (back to `pending`, `retry_count + 1`, while any channel is transient and retries remain), `CompleteAlert` (to `alert_history` as `completed`), or `FailAlertFinal` (as `failed`). Unknown alert kinds fail immediately; a failed notification-info lookup is a transient attempt. See `.claude/rules/architecture.md` § Alert Queue for the outcome classification and transition table.
- **Archival:** Terminal alerts are atomically moved from `alert_queue` to `alert_history` via CTE (`DELETE ... RETURNING` + `INSERT`), carrying `channel_results`. This keeps `alert_queue` small.
- **Stale processing recovery:** Each tick first runs `ClaimStaleProcessing` (`FOR UPDATE SKIP LOCKED`), claiming alerts stuck in `processing` for >5 minutes; each is a transient attempt through the same state machine.
- **Metrics:** Exposes `watchemgo_alerts_processed_total{alert_type}` (completed archivals), `watchemgo_alerts_failed_total` (failed archivals) and `watchemgo_alert_channel_outcomes_total{channel,outcome}` on `METRICS_PORT` (default 9200).
- **Env vars:** SMTP, Discord, and Slack configuration env vars are consumed by the alert worker (moved from main.go).

**Graceful shutdown:** On SIGINT/SIGTERM, the HTTP server calls `srv.Shutdown()` to drain requests, then `pool.Close()` releases DB connections. The stale checker and alert worker processes handle their own graceful shutdown independently.

---

## Notifications

Alerts are dispatched by `NotificationService` (in `notify/service.go`) to all configured channels. `NotificationService` is instantiated **only** by the `alertworker` process — the main HTTP server and stale checker do not send alerts directly; they enqueue alerts into `alert_queue` for the alertworker to consume. Each channel is one `notify.Adapter` (`Deliver(ctx, kind, ac)`) that owns its templates, mention rules and escaping; a channel with no configured adapter is silently skipped. `Send` returns a `notify.Result` per channel tried; each alerter tags its errors as `transient`, `permanent` or `unavailable` (`sqlc.ChannelOutcome`, helpers in `notify/outcome.go`) and `Send` reads them with `notify.Classify`. An unknown alert type makes `Send` return `notify.ErrUnknownAlertType` before anything is sent; the alertworker treats that attempt as permanent. In mock mode every channel gets a log adapter that logs a `MOCK ALERT` line instead of delivering. Templates render the alert's `created_at` (`AlertContext.OccurredAt`) as its "Detected at"/"Recovered at"/"Reported at" time, so retries keep the original time. Transient delivery errors are retried up to `max_retries` times via the alert queue (see Alert Worker above); permanent and unavailable channels are not retried.

### Email (SMTP)

Implemented via `SMTPAlerter` using `net/smtp` with `PlainAuth`. Configured via `SMTP_HOST`, `SMTP_PORT`, `SMTP_USER`, `SMTP_PASS`, `SMTP_FROM` env vars.

- **Down alert:** Subject: "dogGO Alert: {name} is DOWN".
- **Recovery alert:** Subject: "dogGO Recovery: {name} is back online".
- Sent to the owning user's email (`users.email`).
- Only sent if the monitor's `notify_email` column is `true` (default).

### Discord (Bot API)

Implemented via `DiscordAlerter` using the Discord Bot API v10. Configured via `DISCORD_BOT_TOKEN` env var (reuses the existing OAuth application as a bot).

- **DM mode (default):** If `discord_channel_id` is NULL, opens a DM channel with the user's linked Discord ID (from `user_providers`).
- **Channel mode:** If `discord_channel_id` is set, sends to that channel with an `@here` ping prefix (down/recovery only; custom alerts carry no ping).
- Only sent if the monitor's `notify_discord` column is `true` (default false).
- `GetUserNotificationInfo` (replaces `GetUserEmailByMonitorID`) joins users + monitors + user_providers + slack_installations to fetch all notification context in one query.

### Discord Channel Picker

`DiscordClient` (in `notify/discord.go`) provides `ListGuildChannels(ctx)` for the frontend:
- Fetches guilds via `GET /users/@me/guilds`, then channels per guild in parallel (capped at 5 concurrent requests).
- Filters to text (type 0) and announcement (type 5) channels.
- Bot guild/channel results cached in-memory with 60s TTL.
- Exposed via `GET /api/discord/channels` (authenticated). `GET /api/config` (unauthenticated) exposes `DISCORD_CLIENT_ID` for the invite button.
- Frontend renders cascading server/channel `<select>` dropdowns. Falls back to "Add Bot to Server" invite link if the bot isn't in any servers.
- **User guild filtering:** The channel picker only shows guilds where both the bot AND the authenticated user are members. The user's guild list is fetched via their stored Discord OAuth token (Bearer auth) and cached per-user with a 30s TTL. If the user's token is expired, `DiscordHandler` attempts an automatic refresh via Discord's OAuth2 token endpoint. If refresh fails (e.g., revoked token), returns 403 `discord_reauth_required` so the frontend can prompt re-authentication. Discord OAuth scope `guilds` is required.
- **Token lifecycle:** Discord OAuth tokens are encrypted (AES-256-GCM) and stored in `user_providers.access_token`/`refresh_token` on OAuth callback. Refreshed tokens are persisted back to the DB. Token persistence failure during refresh is non-fatal — the request continues with the in-memory tokens.
- **Snowflake validation:** Guild and channel IDs are validated as numeric-only strings before being interpolated into Discord API URL paths, preventing path traversal.

### Slack (Bot API via OAuth v2)

Implemented via `SlackAlerter` using the Slack Bot API. Unlike Discord (single global bot token), Slack provides a **per-workspace bot token** during OAuth v2 installation. Each user can install the bot to **multiple** Slack workspaces.

- **Multi-workspace support:** Bot tokens are stored in the dedicated `slack_installations` table (one row per user per workspace). Monitors reference a specific workspace via `slack_workspace_id`. The frontend renders cascading workspace→channel `<select>` dropdowns (mirroring the Discord server→channel pattern).
- **Installation flow:** `GET /api/slack/install` redirects to Slack's OAuth v2 authorize page with scopes `chat:write,channels:read,groups:read`. On callback, the authorization code is exchanged for a bot token, encrypted (AES-256-GCM), and stored in `slack_installations` via `UpsertSlackInstallation`. If the user reinstalls the same workspace, the existing entry is upserted. Users can install multiple workspaces.
- **Workspace listing:** `GET /api/slack/workspaces` returns all installed workspaces for the user. `DELETE /api/slack/workspaces/{workspace_id}` removes a workspace installation.
- **Channel picker:** `GET /api/slack/channels?workspace_id=T...` loads the encrypted bot token from `slack_installations` for the specified workspace, decrypts it, and calls `conversations.list` to return available channels. Returns 400 if `workspace_id` is missing, 404 if the workspace is not found.
- **Alert delivery:** `SlackAlerter.Deliver` receives the encrypted bot token per-call (`AlertContext.SlackBotToken`, looked up via `slack_installations` using `monitors.slack_workspace_id`), decrypts it via `encrypt.DecryptNoTTL`, and POSTs to `chat.postMessage`. Messages use Slack mrkdwn formatting. Slack always returns HTTP 200, so the response body is parsed for `{"ok": false, "error": "..."}`.
- **Validation:** Slack channel IDs are validated with regex `^[A-Z0-9]{9,15}$`. Workspace IDs are validated with regex `^[A-Z0-9]{1,20}$`.
- Only sent if the monitor's `notify_slack` column is `true` (default false).
- Configured via `SLACK_CLIENT_ID`, `SLACK_CLIENT_SECRET`, `SLACK_CALLBACK_URL` env vars. If `SLACK_CLIENT_ID` is not set, the `SlackAlerter`, `SlackClient`, and `SlackHandler` are all nil/not created.

### Alert Dispatch

- **Down alerts:** Enqueued by the stale checker when a monitor's `trigger_at` expires. Dispatched by the alert worker.
- **Recovery alerts:** Enqueued by the heartbeat handler when a previously-down monitor receives a heartbeat. `RecordHeartbeat` uses `UPDATE ... FROM (subquery)` to capture `previous_status` before the UPDATE. Dispatched by the alert worker.
- **Retries:** Only transient channel outcomes are retried, up to `max_retries` times, by the alert worker. Each retry increments `retry_count` and stores the per-channel problems in `error_detail`. Permanent and unavailable channels are not retried. A terminal alert moves to `alert_history` as `completed` if any channel was sent, else `failed`.

---

## Example User Flow

```
1. User logs in via Google/GitHub/Discord OAuth
2. User navigates to dashboard, clicks "Add Server"
3. User enters: name="prod-api", interval=60s, grace=3, notification channels (Email checked by default, optionally Discord with server/channel picker, optionally Slack with channel picker after workspace installation)
4. System creates monitor, shows API key once in modal (one-time view)
5. User copies the API key and configures their server's crontab:
   * * * * * curl -fsS --retry 3 --retry-max-time 30 --max-time 10 -X POST -H "Authorization: Bearer <api_key>" https://doggo.ink/api/heartbeat
6. First heartbeat arrives → status becomes "active"
7. Server goes down → no heartbeat for 4 minutes (60s × (3+1)) → alerts sent (email, Discord, and/or Slack based on config)
8. Server comes back → heartbeat resumes → recovery alerts sent
```

Notes:
- The API key is only shown at creation and on rotate — it's stripped from List/Get/Update responses
- If the key is lost, the user must rotate it via `POST /api/servers/{id}/rotate`
- Server list updates in real-time behind the modal after creation

### Server Management Actions

Each server card has a kebab menu (three-dot icon) with three actions:

- **Edit:** Opens a modal to update the server name, interval, grace period, and notification channels. Calls `PUT /api/servers/{id}` and refreshes the server list on success. Email checkbox maps to `notify_email`, Discord checkbox maps to `notify_discord` + `discord_channel_id` (with server/channel dropdown picker), Slack checkbox maps to `notify_slack` + `slack_channel_id` (with channel dropdown picker after OAuth installation).
- **Rotate Key:** Opens a warning that the current key will be invalidated, with `Cancel` and `Rotate` actions. Rotation calls `POST /api/servers/{id}/rotate` and shows the new API key in a one-time-view modal with a copy button.
- **Delete:** Opens a GitHub-style verification modal — the user must type the exact server name to enable the `Delete` action. The other action is `Cancel`. Deletion calls `DELETE /api/servers/{id}` and refreshes the server list on success.

## Recovery coverage (migration 000014)

`GET /api/servers`, `GET /api/servers/{id}`, the unified `GET /api/monitors/{id}` page and monitor update responses add nullable `monitoring_gap_started_at` and `monitoring_gap_ended_at` timestamps. They bound an unresolved uncertainty span that may contain multiple distinct outages. They are not necessarily the start and end of one continuous outage.

An active monitor with unresolved coverage reports `status: "unknown"` once its original deadline expires; before that it remains `active` with the same gap fields. Confirmed down, paused and pending states are preserved. Clients must accept `unknown`. No restart changes `last_ping_at`. For affected monitors, the 24-minute unknown countdown starts at the later of the original heartbeat deadline and the latest `monitoring_gap_ended_at`. Down detection uses `max(trigger_at, monitoring_gap_ended_at) + 24 minutes`, independent of the interval and grace setting, on the next eligible stale-check scan. Another restart resets this observation window; no fresh ping by expiry produces a normal down alert. Fresh heartbeats clear unresolved coverage; historical events remain.

After exhausting bounded exponential backoff for temporary heartbeat failures, clients are expected to send one fresh request every 10 minutes until a request succeeds, then resume their normal schedule. Honor any longer `Retry-After` delay. Do not replay old heartbeats.

The event API adds `monitoring_gap` and `monitoring_resumed`. These are coverage events, not service-down or service-recovery claims. The heartbeat endpoint keeps its existing Bearer-authenticated receipt-time contract. It is not refused while coverage recovery is unavailable: a heartbeat only waits, on its own monitor row, for a reconciliation that is in progress, and the next reconciliation records any gap after pings accepted while no leader was live. Delayed concurrent requests do not rewind newer stored timestamps.

`GET /health/ready` requires completed coverage recovery, a current checkpoint and a live API owner for the current database boot, rather than merely a successful database connection. Both leader and follower APIs use this shared gate. Followers retry leadership every five seconds; a leader checkpoint failure closes its dedicated session so subsequent ticks reconnect and retry election. `/health` remains process liveness. See [VM recovery](design/vm-recovery.md) for startup ordering, delivery semantics and deployment constraints.
