# WatchEmGo API Design

## Project Overview

WatchEmGo is a server monitoring system using a **heartbeat/dead-man's-switch** pattern. Registered servers must ping WatchEmGo within a configurable interval. If a server goes silent, the system sends alert notifications.

## Architecture Decisions

- **Heartbeat model:** Servers ping us (we do NOT ping them). The token is the server's identity — no need to know IPs. Works behind NAT, VPNs, firewalls, dynamic IPs.
- **Routing:** Go 1.22+ enhanced `http.ServeMux` (project is on Go 1.23). Supports `GET /path/{id}` natively, zero dependencies. Replaces the current manual `strings.Split` routing.
- **Notifications:** Multi-channel via `NotificationService` — dispatches to email (SMTP), Discord (Bot API), and Slack (Bot API). Email configured via `SMTP_HOST/PORT/USER/PASS/FROM` env vars. Discord configured via `DISCORD_BOT_TOKEN` (reuses the OAuth application as a bot). Slack configured via `SLACK_CLIENT_ID`/`SLACK_CLIENT_SECRET`/`SLACK_CALLBACK_URL` env vars — each user installs the bot to their own workspace via OAuth v2, receiving a per-workspace bot token stored encrypted in `user_providers`. All three are nil-safe — unconfigured channels are silently skipped. Per-monitor opt-in via `notify_email` (default true), `notify_discord` (default false), and `notify_slack` (default false) columns. Discord supports DMs (via user's linked Discord ID from `user_providers`) and channel messages (via `discord_channel_id`). Slack sends to a selected channel (via `slack_channel_id`). Channel messages include `@here` pings (Discord). The UI sends `notify_channels` in the payload; the backend extracts flags per channel.
- **Database:** PostgreSQL 17 (Alpine) in Docker. Schema managed by embedded migrations (`golang-migrate`) applied on app startup. `DATABASE_URL` is constructed by Docker Compose from `POSTGRES_PASSWORD`. No replicas for now — single instance per VM.
- **Heartbeat endpoint:** UUID v4 API keys as Bearer tokens, supports both GET and POST, path is `/api/heartbeat`.
- **Ownership verification:** First-heartbeat model — server stays `pending` until first ping arrives. Installing the token requires server access, which IS the proof. No DNS/HTTP challenges needed.

---

## Database Schema

Four tables, defined in `backend_go/db/migrations/`:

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
| `user_id` | `UUID` (FK → `users.id`, CASCADE) | Owner |
| `name` | `TEXT NOT NULL` | Human label (e.g. "prod-api", "db-replica-2") |
| `interval_sec` | `INTEGER` (default 60) | Expected heartbeat interval in seconds |
| `grace_period` | `INTEGER` (default 3) | Additional missed intervals tolerated after the first (total window = `interval_sec * (grace_period + 1)`) |
| `status` | `TEXT` (default `'pending'`, CHECK constraint) | `pending` / `active` / `down` / `paused` |
| `notify_email` | `BOOLEAN` (default `true`) | Send email alerts for this monitor (down + recovery) |
| `notify_discord` | `BOOLEAN` (default `false`) | Send Discord alerts for this monitor (down + recovery) |
| `discord_channel_id` | `TEXT` (nullable) | Discord channel ID for channel alerts. NULL = DM the user instead. |
| `notify_slack` | `BOOLEAN` (default `false`) | Send Slack alerts for this monitor (down + recovery) |
| `slack_channel_id` | `TEXT` (nullable) | Slack channel ID for alerts. Required when `notify_slack` is true. |
| `slack_workspace_id` | `TEXT` (nullable) | Slack workspace (team) ID. Links to `slack_installations.team_id` for per-workspace bot token lookup. |
| `last_ping_at` | `TIMESTAMPTZ` | Timestamp of most recent heartbeat |
| `created_at` | `TIMESTAMPTZ` | Registration timestamp |

Indexes: `idx_monitors_user_id` on `monitors(user_id)` for per-user lookups, `idx_monitors_api_key` on `monitors(api_key)` for heartbeat lookups.

Key rotation: `api_key` is separate from the PK, so `POST /api/servers/{id}/rotate` just regenerates the API key without changing the monitor's identity.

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

### Account Providers (Authenticated — requires OAuth session)

```
GET       /api/user/providers              List linked OAuth providers ([{provider, provider_id}])
DELETE    /api/user/providers/{provider}   Unlink a provider (204 success, 404 not linked, 409 last provider)
```

- Linking a new provider is done via the standard OAuth flow (`/auth/{provider}`). If the user has an active session, the callback links the provider instead of creating a new account.
- If the provider is already linked to a different user, the callback redirects with `?link_error=provider_taken`.
- Unlinking the last provider is prevented atomically at the DB level — returns 409 "cannot unlink last provider".

### Discord (Authenticated — requires OAuth session)

```
GET       /api/discord/channels      List guilds (with text channels) where both bot and user are members (cached)
```

### Slack (Authenticated — requires OAuth session)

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
GET       /api/config                Public config (discord_client_id, slack_client_id if set)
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
├── main.go                  # Route registration (Go 1.22+ ServeMux), OAuth callback with user upsert, readiness probe
├── cmd/
│   └── smoketest/
│       └── main.go          # Post-deployment smoke test binary (13 endpoint checks)
├── auth/
│   ├── auth.go              # OAuth setup (Google, GitHub, Discord)
│   ├── middleware.go         # RequireUser middleware, SessionUser type, UserFromContext
│   └── middleware_test.go    # Middleware unit tests
├── encrypt/
│   ├── encrypt.go           # AES-256-GCM encrypt/decrypt with TTL + DecryptNoTTL for OAuth tokens
│   └── encrypt_test.go      # Encrypt/decrypt round-trip, expiry, tampering, no-TTL tests
├── db/
│   ├── pool.go              # pgxpool.Pool connection helper
│   ├── migrate.go           # Embedded migrations via golang-migrate
│   ├── migrations/          # SQL migration files
│   └── sqlc/                # Generated query code (models, queries)
├── notify/
│   ├── notify.go            # Alerter interface (SendDownAlert, SendRecoveryAlert)
│   ├── smtp.go              # SMTPAlerter — sends email alerts via net/smtp with PlainAuth
│   ├── smtp_test.go         # SMTP alerter unit tests
│   ├── discord.go           # DiscordAlerter (DM/channel alerts), DiscordClient (guild/channel listing with cache)
│   ├── discord_test.go      # Discord alerter + client unit tests
│   ├── slack.go             # SlackAlerter (channel alerts with per-workspace bot tokens), SlackClient (channel listing)
│   ├── slack_test.go        # Slack alerter + client unit tests
│   ├── service.go           # NotificationService — dispatches to email + Discord + Slack
│   ├── service_test.go      # NotificationService unit tests
│   └── testmain_test.go     # TestMain — initializes encrypt for notify tests
├── handlers/
│   ├── servers.go           # Server CRUD + key rotation (ServerHandler struct, Querier interface)
│   ├── servers_test.go      # Handler unit tests (mock Querier)
│   ├── heartbeat.go         # Heartbeat endpoint (HeartbeatHandler, HeartbeatQuerier interface, recovery alerts)
│   ├── heartbeat_test.go    # Heartbeat handler unit tests (mock HeartbeatQuerier, recovery alert tests)
│   ├── timers.go            # Per-monitor stale timers (StaleTimerManager, TimerQuerier interface, down alerts)
│   ├── timers_test.go       # Timer manager unit tests (fire, reset, cancel, retry, concurrency, alerts)
│   ├── providers.go         # Account provider management (ProviderHandler, list/unlink providers)
│   ├── providers_test.go    # Provider handler unit tests (list, unlink, last-provider guard, disambiguation)
│   ├── discord.go           # Discord channel picker (DiscordHandler, token storage/refresh, user guild filtering, per-user cache)
│   ├── discord_test.go      # Discord handler unit tests (token refresh, cache isolation, intersection, StoreTokens)
│   ├── slack.go             # Slack OAuth install, callback, channel listing (SlackHandler, SlackQuerier)
│   ├── slack_test.go        # Slack handler unit tests (install redirect, callback exchange, channel listing)
│   └── testmain_test.go     # TestMain — initializes encrypt for handler tests
├── static/
│   ├── index.html           # Frontend HTML (login, dashboard, add/edit/delete/rotate-confirm/rotate modals, notification checkboxes, Discord server/channel picker, Slack channel picker)
│   ├── app.js               # Frontend logic (auth, server CRUD, kebab menu, edit/rotate/delete flows, pagination, keyboard shortcuts, channel selector, Discord guild/channel dropdown picker, Slack channel picker)
│   └── style.css            # Dark theme styles (includes .channel-group/.channel-option, .discord-picker/.discord-select, .slack-picker/.slack-select/.slack-install-btn)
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
- **Alerts:** On expiry, down alerts are dispatched via `NotificationService` to all enabled channels (email if `notify_email = true`, Discord if `notify_discord = true`, Slack if `notify_slack = true`). On recovery (next heartbeat after down), recovery alerts are sent. Alerts are best-effort — errors are logged but not retried.

**Graceful shutdown:** On SIGINT/SIGTERM, `timerMgr.StopAll()` cancels all timers and prevents new ones from being scheduled, then `srv.Shutdown()` drains HTTP requests, then `pool.Close()` releases DB connections.

---

## Notifications

Alerts are dispatched by `NotificationService` (in `notify/service.go`) to all configured channels. Each channel is independently nil-safe — if the alerter is not configured, that channel is silently skipped. Delivery is best-effort: errors are logged but not retried.

### Email (SMTP)

Implemented via `SMTPAlerter` using `net/smtp` with `PlainAuth`. Configured via `SMTP_HOST`, `SMTP_PORT`, `SMTP_USER`, `SMTP_PASS`, `SMTP_FROM` env vars.

- **Down alert:** Subject: "dogGO Alert: {name} is DOWN".
- **Recovery alert:** Subject: "dogGO Recovery: {name} is back online".
- Sent to the owning user's email (`users.email`).
- Only sent if the monitor's `notify_email` column is `true` (default).

### Discord (Bot API)

Implemented via `DiscordAlerter` using the Discord Bot API v10. Configured via `DISCORD_BOT_TOKEN` env var (reuses the existing OAuth application as a bot).

- **DM mode (default):** If `discord_channel_id` is NULL, opens a DM channel with the user's linked Discord ID (from `user_providers`).
- **Channel mode:** If `discord_channel_id` is set, sends to that channel with an `@here` ping prefix.
- Only sent if the monitor's `notify_discord` column is `true` (default false).
- `GetUserNotificationInfo` (replaces `GetUserEmailByMonitorID`) joins users + monitors + user_providers to fetch all notification context in one query.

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
- **Alert delivery:** `SlackAlerter.SendDownAlert`/`SendRecoveryAlert` receive the encrypted bot token per-call (looked up via `slack_installations` using `monitors.slack_workspace_id`), decrypt it via `encrypt.DecryptNoTTL`, and POST to `chat.postMessage`. Messages use Slack mrkdwn formatting. Slack always returns HTTP 200, so the response body is parsed for `{"ok": false, "error": "..."}`.
- **Validation:** Slack channel IDs are validated with regex `^[A-Z0-9]{9,15}$`. Workspace IDs are validated with regex `^[A-Z0-9]{1,20}$`.
- Only sent if the monitor's `notify_slack` column is `true` (default false).
- Configured via `SLACK_CLIENT_ID`, `SLACK_CLIENT_SECRET`, `SLACK_CALLBACK_URL` env vars. If `SLACK_CLIENT_ID` is not set, the `SlackAlerter`, `SlackClient`, and `SlackHandler` are all nil/not created.

### Alert Dispatch

- **Down alerts:** Sent by `StaleTimerManager` when a monitor's heartbeat window expires.
- **Recovery alerts:** Sent by `HeartbeatHandler` when a previously-down monitor receives a heartbeat. `RecordHeartbeat` uses a CTE to capture `previous_status` before the UPDATE.

---

## Example User Flow

```
1. User logs in via Google/GitHub/Discord OAuth
2. User navigates to dashboard, clicks "Add Server"
3. User enters: name="prod-api", interval=60s, grace=3, notification channels (Email checked by default, optionally Discord with server/channel picker, optionally Slack with channel picker after workspace installation)
4. System creates monitor, shows API key once in modal (one-time view)
5. User copies the API key and configures their server's crontab:
   * * * * * curl -s -H "Authorization: Bearer <api_key>" https://doggo.ink/api/heartbeat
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
- **Rotate Key:** Opens a confirmation modal warning that the current key will be invalidated. On confirm, calls `POST /api/servers/{id}/rotate` and shows the new API key in a one-time-view modal with a copy button.
- **Delete:** Opens a GitHub-style confirmation modal — the user must type the exact server name to enable the Delete button. Calls `DELETE /api/servers/{id}` and refreshes the server list on success.
