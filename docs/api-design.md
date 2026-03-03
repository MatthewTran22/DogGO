# WatchEmGo API Design

## Project Overview

WatchEmGo is a server monitoring system using a **heartbeat/dead-man's-switch** pattern. Registered servers must ping WatchEmGo within a configurable interval. If a server goes silent, the system sends alert notifications.

## Architecture Decisions

- **Heartbeat model:** Servers ping us (we do NOT ping them). The token is the server's identity — no need to know IPs. Works behind NAT, VPNs, firewalls, dynamic IPs.
- **Routing:** Go 1.22+ enhanced `http.ServeMux` (project is on Go 1.23). Supports `GET /path/{id}` natively, zero dependencies. Replaces the current manual `strings.Split` routing.
- **Notifications:** Email via SMTP (`net/smtp` with `PlainAuth`). Configured via `SMTP_HOST`, `SMTP_PORT`, `SMTP_USER`, `SMTP_PASS`, `SMTP_FROM` env vars — nil-safe if not set. Discord webhooks and Slack are future additions. The `notify_email` boolean column on `monitors` controls per-monitor opt-in (default true). The UI sends `notify_channels` in the payload; the backend extracts the email flag.
- **Database:** PostgreSQL 17 (Alpine) in Docker. Schema managed by embedded migrations (`golang-migrate`) applied on app startup. `DATABASE_URL` is constructed by Docker Compose from `POSTGRES_PASSWORD`. No replicas for now — single instance per VM.
- **Heartbeat endpoint:** UUID v4 API keys as Bearer tokens, supports both GET and POST, path is `/api/heartbeat`.
- **Ownership verification:** First-heartbeat model — server stays `pending` until first ping arrives. Installing the token requires server access, which IS the proof. No DNS/HTTP challenges needed.

---

## Database Schema

Three tables, defined in `backend_go/db/migrations/`:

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
| `provider` | `TEXT NOT NULL` | `"github"`, `"google"`, or `"discord"` |
| `provider_id` | `TEXT NOT NULL` | The OAuth user ID from that provider |

- **Primary key:** `(user_id, provider)` — one entry per provider per user
- **Unique constraint:** `(provider, provider_id)` — each OAuth identity maps to exactly one user

Account linking is an explicit user action (while logged in). Email is NOT used for auto-linking — an attacker who creates an OAuth account with a stolen email must not gain access to another user's monitors.

### `monitors` — one per monitored server

| Column | Type | Purpose |
|---|---|---|
| `id` | `UUID` (PK, auto-generated) | Stable internal identifier |
| `api_key` | `UUID` (UNIQUE, auto-generated) | Bearer token for heartbeat auth (rotatable) |
| `user_id` | `UUID` (FK → `users.id`, CASCADE) | Owner |
| `name` | `TEXT NOT NULL` | Human label (e.g. "prod-api", "db-replica-2") |
| `interval_sec` | `INTEGER` (default 60) | Expected heartbeat interval in seconds |
| `grace_period` | `INTEGER` (default 3) | Additional missed intervals tolerated after the first (total window = `interval_sec * (grace_period + 1)`) |
| `status` | `TEXT` (default `'pending'`, CHECK constraint) | `pending` / `active` / `down` / `paused` |
| `notify_email` | `BOOLEAN` (default `true`) | Send email alerts for this monitor (down + recovery) |
| `last_ping_at` | `TIMESTAMPTZ` | Timestamp of most recent heartbeat |
| `created_at` | `TIMESTAMPTZ` | Registration timestamp |

Indexes: `idx_monitors_user_id` on `monitors(user_id)` for per-user lookups, `idx_monitors_api_key` on `monitors(api_key)` for heartbeat lookups.

Key rotation: `api_key` is separate from the PK, so `POST /api/servers/{id}/rotate` just regenerates the API key without changing the monitor's identity.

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
* * * * * curl -s -H "Authorization: Bearer a3f8b2c1-..." https://doggo.ink/api/heartbeat

# on db-replica-2
*/2 * * * * curl -s -H "Authorization: Bearer 7e1d4f92-..." https://doggo.ink/api/heartbeat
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
GET/POST  /api/heartbeat    Record a heartbeat (Authorization: Bearer <api_key>)
```

- Authenticated via `Authorization: Bearer <api_key>` header
- API key identifies the specific monitor
- First heartbeat transitions monitor status from `pending` → `active`

### Server Management (Authenticated — requires OAuth session)

```
POST      /api/servers               Register a new server to monitor (403 if monitor limit reached)
GET       /api/servers?page=N&sort=S&search=Q  List the authenticated user's servers (paginated, 5 per page, optional search)
GET       /api/servers/{id}          Get server details + current status
PUT       /api/servers/{id}          Update server config (name, interval)
DELETE    /api/servers/{id}          Unregister a server
POST      /api/servers/{id}/rotate   Regenerate the heartbeat token
```

- All routes require a valid session cookie (from existing OAuth flow)
- Users can only access their own servers (filter by UserID from session)
- `GET /api/servers` returns a paginated envelope: `{ servers: [...], total: N, page: N, per_page: 5, monitor_count: N, monitor_limit: N|null }`. Defaults to page 1 if `?page` is omitted. Supports `?sort=` with values: `created` (default, newest first), `name` (A-Z), `status` (down first). Invalid sort values default to `created`. Supports `?search=` for case-insensitive substring matching on monitor name (empty string returns all). The search parameter is trimmed of whitespace. Implemented as 3 separate sqlc queries (one per sort order) dispatched by the handler, each with an optional search filter via SQL `ILIKE`. `monitor_count` is the user's total monitor count (unfiltered by search) and `monitor_limit` is their cap (null = unlimited). These are fetched via the read-only `GetMonitorUsage` query.
- **Ownership enforced at query level:** User-facing mutating queries (`UpdateMonitor`, `DeleteMonitor`, `RotateAPIKey`) include `AND user_id = ?` in the WHERE clause, so the database itself prevents cross-user access even if a handler has a bug. `DeleteMonitor` returns rows affected so the handler can return 404 when nothing matched (wrong ID or wrong owner). `UpdateMonitorStatus` is intentionally unscoped — it's used by the per-monitor stale timer as a system action, not a user request.
- **Per-user monitor limit:** `POST /api/servers` checks `users.monitor_limit` before creating a monitor. NULL = unlimited (grandfathered existing users), default 5 for new users. The limit check and INSERT are wrapped in a single transaction. `CheckMonitorLimit` uses a correlated subquery with `FOR UPDATE OF u` to lock the user row, serializing concurrent creates and preventing TOCTOU races. Returns 403 "monitor limit reached" if at or over the limit.

---

## File Structure

```
backend_go/
├── main.go                  # Route registration (Go 1.22+ ServeMux), OAuth callback with user upsert
├── auth/
│   ├── auth.go              # OAuth setup (Google, GitHub, Discord)
│   ├── middleware.go         # RequireUser middleware, SessionUser type, UserFromContext
│   └── middleware_test.go    # Middleware unit tests
├── encrypt/encrypt.go       # AES-256-GCM encrypt/decrypt with TTL
├── db/
│   ├── pool.go              # pgxpool.Pool connection helper
│   ├── migrate.go           # Embedded migrations via golang-migrate
│   ├── migrations/          # SQL migration files
│   └── sqlc/                # Generated query code (models, queries)
├── notify/
│   ├── notify.go            # Alerter interface (SendDownAlert, SendRecoveryAlert)
│   ├── smtp.go              # SMTPAlerter — sends email alerts via net/smtp with PlainAuth
│   └── smtp_test.go         # SMTP alerter unit tests
├── handlers/
│   ├── servers.go           # Server CRUD + key rotation (ServerHandler struct, Querier interface)
│   ├── servers_test.go      # Handler unit tests (mock Querier)
│   ├── heartbeat.go         # Heartbeat endpoint (HeartbeatHandler, HeartbeatQuerier interface, recovery alerts)
│   ├── heartbeat_test.go    # Heartbeat handler unit tests (mock HeartbeatQuerier, recovery alert tests)
│   ├── timers.go            # Per-monitor stale timers (StaleTimerManager, TimerQuerier interface, down alerts)
│   └── timers_test.go       # Timer manager unit tests (fire, reset, cancel, retry, concurrency, email alerts)
├── static/
│   ├── index.html           # Frontend HTML (login, dashboard, add/edit/delete/rotate-confirm/rotate modals, notification channel checkboxes)
│   ├── app.js               # Frontend logic (auth, server CRUD, kebab menu, edit/rotate/delete flows, pagination, keyboard shortcuts, channel selector)
│   └── style.css            # Dark theme styles (includes .channel-group/.channel-option for notification checkboxes)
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
- `down`: missed heartbeat window (`interval_sec * (grace_period + 1)` seconds after last ping) — alerts fire. The first interval is the normal heartbeat window; `grace_period` is the number of additional missed intervals tolerated.
- `paused`: user manually paused monitoring — no alerts fire

---

## Per-Monitor Stale Timers

`StaleTimerManager` in `handlers/timers.go` maintains a per-monitor `time.AfterFunc` timer that fires when a monitor's heartbeat window expires:

- **Deadline formula:** `interval_sec * (grace_period + 1)` seconds after `last_ping_at`. The first interval is the normal heartbeat window; `grace_period` is the number of additional missed intervals tolerated. Example: interval=60s, grace=3 → deadline is 240s (4 minutes) after last ping.
- **Timer lifecycle:**
  - **Scheduled on heartbeat:** `Ping` handler calls `ScheduleOrReset` with the full deadline after `RecordHeartbeat` updates `last_ping_at`.
  - **Rescheduled on update:** `Update` handler recalculates remaining time from the current `last_ping_at` with the new interval/grace values.
  - **Cancelled on delete:** `Delete` handler calls `Cancel` to remove the timer.
  - **Hydrated on startup:** `LoadExisting` queries `GetActiveMonitorsWithPing` and schedules timers for all active monitors. Already-stale monitors fire immediately (duration ≤ 0).
- **On expiry:** Calls `UpdateMonitorStatus` to transition to `"down"`, passing `LastPingAt` for the TOCTOU race guard (prevents overwriting a heartbeat that arrived between the timer firing and the status update). If the DB call fails, retries up to 3 times with 30s backoff; a heartbeat arriving between retries cancels the retry.
- **Recovery:** Handled by the heartbeat endpoint — `RecordHeartbeat` transitions `down` → `active` on the next ping, and a new timer is scheduled.
- **Email alerts:** On expiry, if the monitor has `notify_email = true`, a down alert is sent to the owning user's email via SMTP. On recovery (next heartbeat after down), a recovery alert is sent. Alerts are best-effort — errors are logged but not retried.

**Graceful shutdown:** On SIGINT/SIGTERM, `timerMgr.StopAll()` cancels all timers and prevents new ones from being scheduled, then `srv.Shutdown()` drains HTTP requests, then `pool.Close()` releases DB connections.

---

## Email Notifications

Implemented via the `notify` package (`SMTPAlerter` using `net/smtp` with `PlainAuth`). Configured via `SMTP_HOST`, `SMTP_PORT`, `SMTP_USER`, `SMTP_PASS`, `SMTP_FROM` env vars. Nil-safe — if not configured, no emails are sent.

- **Down alert:** Sent by `StaleTimerManager` when a monitor's heartbeat window expires. Subject: "WatchEmGo Alert: {name} is DOWN".
- **Recovery alert:** Sent by `HeartbeatHandler` when a previously-down monitor receives a heartbeat. `RecordHeartbeat` uses a CTE to capture `previous_status` before the UPDATE. Subject: "WatchEmGo Recovery: {name} is back online".
- Alerts are sent to the owning user's email (`users.email` via `GetUserEmailByMonitorID` JOIN query), not a per-monitor address.
- Only sent if the monitor's `notify_email` column is `true` (default).
- Best-effort delivery — errors are logged but not retried.

---

## Example User Flow

```
1. User logs in via Google/GitHub/Discord OAuth
2. User navigates to dashboard, clicks "Add Server"
3. User enters: name="prod-api", interval=60s, grace=3, notification channels (Email checked by default)
4. System creates monitor, shows API key once in modal (one-time view)
5. User copies the API key and configures their server's crontab:
   * * * * * curl -s -H "Authorization: Bearer <api_key>" https://doggo.ink/api/heartbeat
6. First heartbeat arrives → status becomes "active"
7. Server goes down → no heartbeat for 4 minutes (60s × (3+1)) → email alert sent
8. Server comes back → heartbeat resumes → recovery email sent
```

Notes:
- The API key is only shown at creation and on rotate — it's stripped from List/Get/Update responses
- If the key is lost, the user must rotate it via `POST /api/servers/{id}/rotate`
- Server list updates in real-time behind the modal after creation

### Server Management Actions

Each server card has a kebab menu (three-dot icon) with three actions:

- **Edit:** Opens a modal to update the server name, interval, grace period, and notification channels. Calls `PUT /api/servers/{id}` and refreshes the server list on success. The email checkbox maps to the `notify_email` column on `monitors` (persisted server-side). Discord and Slack checkboxes are present in the UI but not yet wired to the backend.
- **Rotate Key:** Opens a confirmation modal warning that the current key will be invalidated. On confirm, calls `POST /api/servers/{id}/rotate` and shows the new API key in a one-time-view modal with a copy button.
- **Delete:** Opens a GitHub-style confirmation modal — the user must type the exact server name to enable the Delete button. Calls `DELETE /api/servers/{id}` and refreshes the server list on success.
