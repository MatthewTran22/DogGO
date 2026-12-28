# Architecture Decisions

## Routing & Auth
- **Go is API-only.** It serves `/api/*`, `/auth/*`, and `/health*` only. The SPA at `/` and all assets are served by nginx (which bakes the React build into its image — see Docker containers section). The Go server has no `/`, `/static/`, or asset handlers.
- **SPA routes:** `/` is the public landing page (signed-in visitors are forwarded to `/dashboard`; OAuth `?linked=` / `?link_error=` returns are forwarded with their state), and sign-in lives at `/login`. An expired session (a 401 from any API call not marked `skipUnauthorizedRedirect`) goes to `/login`. Public endpoints such as `/api/config` skip that redirect. Every route except the landing page is a lazily loaded chunk.
- **Prerendered public pages:** `/`, `/docs`, `/terms`, `/privacy`, `/refunds` and `/accessibility` are rendered to HTML at build time (`frontend/src/entry-server.tsx`, run by `frontend/scripts/prerender.mjs` as part of `pnpm run build`) into `dist/<page>.html`, and the build also writes `dist/sitemap.xml` from the same `PAGES` list. nginx serves `home.html` for `/` and `$uri.html` for the rest; every other route gets the empty `index.html` shell. `main.tsx` hydrates prerendered HTML (`hydrateRoot`) and renders the shell from scratch (`createRoot`). Rules: a new public page goes in `PAGES`; components on prerendered routes must not touch `window`/`document` during render (effects and handlers only) and must render the same output on the server and on first client render. That is why the landing page no longer renders nothing while `/api/me` loads. Canonical URLs point at `https://doggo.ink`.
- **Policy pages:** `/terms`, `/privacy`, `/refunds`, `/accessibility` are static SPA routes (`frontend/src/routes/legal/`, lazy-loaded). Terms, Privacy and Refunds are adapted from Basecamp's open-source policies (CC BY 4.0, attribution on each page); Accessibility follows the W3C WAI statement template. Contact points live in `frontend/src/siteLinks.ts`: GitHub issues for general/accessibility questions, a private email for personal-data requests. `/login` shows the sign-up consent notice linking Terms and Privacy. When the app starts collecting new data or adds a processor, update the Privacy Policy and its date.
- Go 1.22+ enhanced `http.ServeMux` with `r.PathValue()` — no manual string parsing or third-party router.
- Every route is registered in `newMux(appDeps)` (main.go); `newHandler` adds CSRF and the mock-mode block. `main()` only does startup and shutdown, reading env into `appDeps`, so the router depends only on its arguments. `TestNewMuxRegistersEveryRoute` lists the full route table: add new routes there.
- `auth.WithProvider()` clones the request before injecting the `provider` query param for gothic (used by login, logout and unlink). Never mutate `r.URL` directly. `auth.ClearSession()` expires the `auth.SessionName` cookie even when it cannot be decoded (logout and account deletion).
- Auth routes: `/auth/{provider}`, `/auth/{provider}/callback`, `/auth/{provider}/logout`, `/auth/verify`.
- `auth.RequireUser` wraps owner-only APIs; `auth.OptionalUser` wraps unified monitor-page reads whose handlers enforce owner-or-public access in SQL. Sessions store the **DB UUID** as `user_id`, not the OAuth provider's ID.

## Handler Pattern
- Handler structs hold interface dependencies (e.g., `Querier`, `HeartbeatQuerier`, `DiscordQuerier`) — enables unit testing with mocks, no database or third-party mock library needed. Same pattern in workers: `AlertQuerier`, `StaleQuerier`, `Notifier` interfaces in alertworker/stalechecker.
- Tests inject `auth.SessionUser` via `auth.ContextWithUser` and set path params via `r.SetPathValue()`.
- **Transaction seam (`handlers/tx.go`):** `TxRunner[Q]` runs a unit of work atomically and hands it the handler's own querier interface `Q`. `WithTx` is the single begin/commit/rollback helper (rollback on error or panic); the production `PgTx[Q]` is `WithTx` plus a bind that narrows the tx-bound `*sqlc.Queries` to `Q`. Handlers that need a transaction (`ServerHandler.Create`, `ProviderHandler.Unlink`, `HeartbeatHandler` service messages) are built with `NewServerHandler` / `NewProviderHandler` / `NewHeartbeatHandler(db TxDB, ...)`, used by both `main.go` and the race integration test; `pgUserStore.CreateUserTx` calls `WithTx` directly. Handler unit tests use a pass-through `recordingTx` that runs the work on the mock querier and records commit vs rollback. There is no nil-pool fallback.

## User & Account Linking
- `callbackHandler` branches on session state: existing session = account-linking flow; no session = login/signup.
- Email is never used for auto-linking — linking is always an explicit user action.
- Unlinking last provider prevented by the SQL guard (`DELETE ... WHERE (SELECT COUNT(*) ...) > 1`), run in a transaction after `LockUser` (a separate `SELECT ... FOR UPDATE` on the user row). The guard alone is not race-safe: two concurrent unlinks each saw the other's row in their snapshot and removed the user's last two providers.
- Handler disambiguates 0 rows: if provider in list → last-provider guard (409); if not → wasn't linked (404).
- Linking: the callback inserts with `LinkProvider` (`ON CONFLICT DO NOTHING`), then reads who owns the identity: this user → linked, and tokens are stored (so reconnecting an identity the user already has refreshes its tokens, e.g. after `discord_reauth_required`); another user → `link_error=provider_taken`; nobody → the user already has a different account at that provider → `link_error=already_linked`. Tokens are stored only on a real link, never over an existing one.

## Heartbeat & Monitoring
- One API per database owns recovery through a session-level advisory lock on a dedicated connection; a second API against the same database refuses to start (`recovery.ErrAnotherOwner`). The lock doubles as the liveness signal `monitoring_is_ready()` checks, so a crashed API closes the worker gate at once rather than after the 15s lease. Checkpoint errors discard the session; later ticks reconnect and reconcile a conservative gap. Application-node redundancy (leader election, followers) was removed: load tests showed the database, not the API, is the bottleneck. Database HA and proxy failover are separate concerns.
- `POST /api/heartbeat` — unauthenticated, API key via `Authorization: Bearer <uuid>` header (not in URL path — keeps keys out of logs).
- **Rate limiting handled by OpenResty Lua** (see below) — not in the heartbeat handler itself. OpenResty checks a Redis-backed counter before forwarding to watchemgo.
- `api_key` only returned on Create and Rotate. List/Get/Update use `monitorResponse` which omits `api_key`.
- `RecordHeartbeat` atomically locks the monitor, updates the heartbeat, and enqueues recovery when `previous_status == "down"`.
- Every attempt reuses the request timestamp, preventing jitter and retry drift. Failed recoveries retry five times; other heartbeat errors do not retry.
- Enqueue failure rolls back the heartbeat. Row locking ensures concurrent recoveries enqueue once.
- **Database trouble returns 503, not 500.** All database work for one heartbeat (retries included) is bounded by `heartbeatDBTimeout` (3 s, inside nginx's 10 s), so a hung database can't hold a pool connection per request until every endpoint queues. `db.IsUnavailable` classifies outages (time limit, never-sent/refused, network errors, SQLSTATE class 08, 57P01/02/03, 53300) → `503` + `Retry-After: 5`; anything else (SQL bugs, constraint errors) stays 500. A request that provably never reached Postgres (`pgconn.SafeToRetry`) is retried once after 100 ms; errors that may have reached it are not re-run blindly.
- **Durable connections (`db.poolConfig`):** connect timeout 3 s unless the URL sets `connect_timeout`, pgx ping timeout 2 s (pgx already pings connections idle >1 s before handing them out), TCP keepalive 10 s idle / 5 s interval / 3 probes (~25 s to drop a dead in-use connection).
- **Patient startup:** the API (before migrations) and both workers call `db.WaitForConnection`, which retries outages with 1 s → 10 s backoff and logs every 30 s instead of exiting into a Docker restart loop. Errors waiting can't fix (wrong password, missing database, bad URL) still fail immediately.

## Unified Monitor Pages
- `/monitor/{id}` uses the stable `monitors.id` primary UUID for both owner analytics and optional public viewing; there is no separate public token.
- `monitors.is_public` defaults to `false`. Owners always have read access; anonymous and signed-in non-owners only have access while it is true. Private, malformed, and nonexistent IDs share a generic 404.
- `GET /api/monitors/{id}` returns only the safe page projection. `GET /api/monitors/{id}/events` repeats the same owner-or-public predicate in SQL. Neither exposes heartbeat credentials, owner IDs, or notification configuration. The page projection does include the schedule (`interval_sec`, `grace_period`) for the deadline countdown, public viewers included.
- `GET /api/monitors/{id}/uptime?tz=Area/City` returns 30 days of per-day `monitored_seconds`/`down_seconds` plus `uptime_percent` (null when nothing was monitored: no data is not 100%). Same owner-or-public access and generic 404 as the page. Days are local to the viewer's IANA time zone (validated by Go, default UTC; a name only Go knows still gets 400 via SQLSTATE 22023). Computed in SQL (`GetMonitorUptimeDays`) from down/recovery transitions: a down period runs to the next transition or now(); time before the first event is no data. Monitoring gaps are not subtracted. The monitor page draws it as a 30-bar strip.
- `GET` and `PUT /api/monitors/{id}/public-access` require the owner session and ownership-scoped SQL. Public viewers never receive the setting or mutation controls.
- Disabling access does not change the URL; it immediately makes non-owner reads return 404. Heartbeat-key rotation does not change either the URL or `is_public`.
- Dashboard cards navigate in the same tab to the unified page; owner-only sharing controls live on that page. Nginx limits page-data/event/uptime reads to 30 requests/minute per IP (burst 10). Responses are `no-store`, and `/monitor/` HTML/JSON are `noindex`.

## Event Log (`monitor_events`)
- One row per state transition: `first_ping` (pending→active), `down` (active→down), `recovery` (down→active). No row for active→active heartbeats — the table tracks transitions, not pings, so storage scales with incidents not with traffic. Plus `custom` (see Service-Reported Messages below), the one event type that is *not* a transition. Retention/cleanup is a future concern (tracked separately) — a flapping monitor still grows the table unboundedly.
- `ON DELETE CASCADE` from `monitors` — events disappear with their monitor. Different policy than `alert_history` (which survives) because event logs are user-facing per-monitor data, not system-internal debugging.
- **Heartbeat writes are atomic:** `RecordHeartbeat` inserts `first_ping` and `recovery` events with the heartbeat update and recovery alert; event failure rolls the statement back. Stalechecker still batch-inserts `down` events after `FindMarkStaleAndEnqueueAlerts`; a failure preserves the status change and increments `watchemgo_monitor_event_insert_failed_total{event_type="down"}` by `len(ids)`. The one exception is the `custom` event, written by the heartbeat handler after the heartbeat commits (see Service-Reported Messages): it is best-effort and a failure never rolls back the heartbeat; event and alert are one transaction (`recordServiceMessage`).
- Rows also carry nullable `service_message` / `service_status`, non-NULL only on `custom` events.
- API: `GET /api/monitors/{id}/events?limit=N&before=T&before_id=U` — keyset pagination via the tuple cursor `(before, before_id)`, default 50, max 200. The monitor page asks for 10 at a time (`EVENTS_PAGE_SIZE`) with a "Show more" button. Both cursor fields must be supplied together; a bare timestamp would silently drop rows when two events share the same `occurred_at`. Owner-or-public access is repeated in SQL.
- **Service text is owner-only.** `custom` rows (the only ones carrying `service_message` / `service_status`) are excluded in SQL for non-owner viewers (`event_type <> 'custom' OR m.user_id = viewer_user_id`) — in SQL, not Go, so `LIMIT` and the cursor stay correct. `EventsHandler.List` also uses `GetMonitorPage`'s `IsOwner` to serialize non-owners via `publicEvent` (`id`, `event_type`, `occurred_at` only), so the two keys are absent from the JSON, not `null`. Frontend `MonitorEvent` marks both fields optional for that reason.
- **Deadline countdown:** dashboard rows and the monitor page show the last ping against its deadline (`frontend/src/components/deadline.ts`, mirroring the backend's `interval + min(interval × grace, 1 h)`), ticking every second client-side; only for `active` monitors without an open coverage gap.
- Frontend: the per-monitor analytics page is opened by clicking the dashboard card in the same tab and includes a back link, event log, uptime placeholder, and owner-only public-access controls.
- **Backfill on migration 000012:** Only seeds `first_ping` rows for monitors with `last_ping_at`. No synthetic `down` row for currently-down monitors — `trigger_at` is the stale-check deadline and `last_ping_at + interval` is approximate, so seeding either would mislead the analytics page. Pre-existing down monitors get their first event row at the next real recovery or re-down.

## Service-Reported Messages (optional heartbeat body)
- `POST /api/heartbeat` accepts an **optional** JSON body, `handlers.ServiceMonitorMSG` — `{"message": "...", "status": "..."}`. It lets a service report a problem inside itself (DB pool exhausted, upstream quota) while still pinging successfully.
- **Both fields optional and independent:** either one non-empty triggers; neither does nothing. The predicate is `ServiceMonitorMSG.reported()` — a bare `!= ""` check with no trimming, so whitespace counts as reported.
- **One transaction:** the `custom` event insert and `custom` alert enqueue run in a single transaction (`recordServiceMessage`, via `HeartbeatHandler.Tx`) — both commit or neither does. Still best-effort relative to the heartbeat: a failure is logged and counted (both failure metrics) but never rolls back the heartbeat or fails the response.
- **Fires independently of the transition switch**, `active`→`active` included — that is precisely the case a still-healthy monitor needs to report through. Additive: a heartbeat that both transitions *and* reports writes two event rows and enqueues two alerts.
- **Content is never validated.** `status` is free text in the service's own vocabulary, deliberately not an enum — only the `event_type`/`alert_type` columns are CHECK-constrained, to the single canonical value `custom`. This keeps arbitrary user strings out of the constrained columns while still displaying them.
- **Size:** each field truncated (never rejected) at 2000 bytes on a rune boundary via `truncateUTF8`; the body reader is capped at the shared `maxBodySize` (1 MB), which does reject. An absent body is not an error — `io.EOF` from the decoder means "nothing reported", so the decoder must not treat it as malformed.
- **Discord's 2000-char message cap** is enforced separately in `notify.sendMessage` (`truncateRunes`), since the ingest cap plus template overhead can exceed it. This also protects the pre-existing down/recovery templates.
- **Service-reported text cannot ping (custom alerts only).** Down/recovery alerts are unchanged: Discord channel alerts keep their `@here` prefix and Slack down alerts keep `<!channel>`. The custom alert has no ping prefix on either channel, and its monitor name, status and message are untrusted. Discord: `allowed_mentions` parses `everyone` only for down/recovery to a channel (our own `@here`); custom alerts and DMs send `parse: []`, so `@everyone`, `@here`, `<@user>`, `<@&role>` render as text and the text is unmodified. These rules live in each adapter's private template table (`discordTemplates`, `slackTemplates`, `smtpTemplates`). Slack: `slackEscaper` escapes `& < >` in custom alerts so `<!channel>`, `<@U…>` and `<url|label>` render as plain text (Slack has no `allowed_mentions` equivalent). **Known gap:** the monitor name in down/recovery alerts is still unescaped, as before. SMTP already strips CR/LF from header values and sends `text/plain`.
- **Column naming:** `service_message` / `service_status` on all three tables. A bare `status` would collide with `alert_queue.status` (dispatch state), and the prefix separates user-reported text from `error_detail` (watchemgo's own dispatch-failure text). The heartbeat *request* body still uses bare `message`/`status`; only the stored/response shape is prefixed.
- **Archival:** `CompleteAlert` / `FailAlertFinal` enumerate columns rather than `SELECT *`, so both service columns are listed explicitly — omitting them silently drops the reported text on the move to `alert_history`.
- **`AlertContext.ServiceMessage`/`.ServiceStatus`/`.OccurredAt`** are the only fields not built from `GetUserNotificationInfo`; `alertContext` in the alertworker takes them from the alert row (`OccurredAt` = `created_at`), since they are per-alert data rather than monitor config.

## Status & Event Constants
- `db/sqlc/constants.go` exports `MonitorStatus*`, `MonitorEvent*` (incl. `MonitorEventCustom`), `AlertType*` (incl. `AlertTypeCustom`) for type-safe Go usage. **The migrations `CHECK` constraints are the single source of truth**; both Go constants and SQL string literals (in `db/queries/*.sql`) mirror them. Renaming a status requires updating all three places. Generating the Go consts from the migration would close the gap but is not worth the codegen complexity at current scale.

## Rate Limiter (OpenResty Lua)
- Rate limiting runs as Lua scripts inside OpenResty (the nginx container), not a separate process.
- **Flow:** `nginx/OpenResty:443 (Lua rate check) → watchemgo:8080` (heartbeat only). All other traffic goes directly to watchemgo. No extra hop — rate limiting happens in the proxy layer itself.
- **Latency tradeoff:** Eliminated. The previous Go ratelimiter proxy added an extra network hop (`nginx → ratelimiter → watchemgo`). With OpenResty, rate limiting runs in-process before `proxy_pass`.
- **Redis-backed rate limiter:** Keys stored as `rl:<sha256_hex>` with 60-second TTL. Raw API keys are never stored — only their SHA-256 hash.
- **Atomic increment via Lua-in-Redis script:** `INCR` + `EXPIRE` in a single Redis Lua script ensures the key always gets a TTL, even if the process crashes between operations.
- **Fixed 60-second window:** Per-key counter in Redis with a 60-second TTL set on the first `INCR` (see `INCR_WITH_EXPIRE` in `nginx/lua/ratelimit.lua`). When the key expires the counter resets. Limit is the required `RATE_LIMIT` env var (reference value `10`/min per API key). See `docs/api-design.md` § Rate limiter for env sourcing.
- **Fail-open on Redis error:** If Redis is unreachable, the request is forwarded (legitimate heartbeats should not be blocked by rate limiter infrastructure issues).
- **Metrics on port 9300:** `lua-resty-prometheus` exposes `watchemgo_ratelimit_checks_total`, `watchemgo_ratelimit_exceeded_total`, `watchemgo_ratelimit_forwarded_total`. Prometheus scrape config and firewall rules unchanged.
- **Connection pooling:** `lua-resty-redis` uses cosocket connection pooling (keepalive). No separate transport tuning needed.
- **nginx → app keepalive:** every app route proxies to `upstream watchemgo_app { server watchemgo:8080; keepalive 32; }` with HTTP/1.1 and an empty `Connection` header, so nginx reuses connections instead of opening one per request (heartbeats included).
- **Compression:** nginx gzips text responses ≥ 1 KB (JS/CSS/JSON/SVG/HTML; level 5). The SPA's main bundle drops ~350 KB → ~108 KB. Heartbeat responses are below the threshold.
- **Shared state across instances:** Currently each VM runs its own Redis instance (per-VM rate limiting only). Consolidating to a shared Redis instance so rate limits apply across all VMs is planned for a future PR.

## DB-Driven Stale Checking (stalechecker process)
- Replaced in-process `StaleTimerManager` (per-monitor `time.AfterFunc` timers).
- **Liveness rules live in Postgres functions** (migration 000019, `docs/adr/0001-liveness-rules-in-postgres.md`, terms in `GLOSSARY.md`): `monitor_due_at` (last ping + interval), `monitor_grace_end` (+ grace, capped at 1 hour: a 24h-interval monitor with `grace_period=3` goes down 25h after the last ping, not 96h), `monitor_deadline` (grace end; after a monitoring gap, 24 minutes after the later of grace end and gap end) and `monitor_effective_status` (`unknown` for an active monitor whose grace ended during an unresolved gap). They are pure: the moment is an argument, callers pass `now()`. Heartbeat and edit store `trigger_at` via `monitor_grace_end`; the stalechecker marks down when `monitor_deadline(...) <= now()`; the `monitors_live` view adds `due_at`, `deadline_at` and `effective_status` to every monitor column, and list, owner get, monitor page, create and update all go through it (create and update via `INSERT`/`UPDATE monitors_live … RETURNING *`, one statement), so sqlc generates one `MonitorsLive` type and the projection is written once. Responses return `status` (effective), `due_at` and `deadline_at` (NULL before the first heartbeat). Go and TypeScript only read these values; never restate the formulas or the projection. The timestamp functions return the `liveness_time` domain so sqlc maps them to a nullable type, and a migration that adds a column to `monitors` must recreate `monitors_live` (see gotchas).
- `FindMarkStaleAndEnqueueAlerts` atomically marks stale monitors as "down" and enqueues "down" alerts in a single CTE query using `UPDATE ... FROM (SELECT ... FOR UPDATE SKIP LOCKED LIMIT @batch_size)`.
- **Batched processing:** Processes up to `batch_size` monitors per tick (default 100, set in `cmd/stalechecker/main.go`). Prevents a single tick from holding locks on all stale monitors at once.
- **`FOR UPDATE SKIP LOCKED`:** Row-level locking allows multiple stalechecker instances to run concurrently without contention — each instance locks and processes a disjoint batch.
- **TOCTOU re-check:** The outer `UPDATE` includes `AND m.trigger_at < now()` to guard against races where a heartbeat arrives between the subquery SELECT and the UPDATE, resetting `trigger_at` to the future.
- Polls every POLL_INTERVAL (default 10s). 30-second context timeout per tick.
- **No index on `trigger_at`** (dropped in migration 000018): the stale check filters on a `CASE`/`GREATEST` expression and scans `monitors` sequentially (~1 ms at 10k monitors), and indexing a column every heartbeat changes blocked HOT updates. `monitors` has `fillfactor = 90`; heartbeat updates are ~100% HOT and write ~63% less WAL (580 → 215 bytes per update at 10k monitors). Only add an index on a heartbeat-updated column with a measured reason.

## Alert Queue (alertworker process)
- `alert_queue` table holds only in-flight alerts: pending and processing (CHECK narrowed to exactly these by migration 000020). No terminal-state rows accumulate.
- Heartbeat handler (recovery/custom), stale checker (down) and recovery (monitoring_gap) enqueue into `alert_queue` rather than dispatching directly.
- **Polling and batch draining.** The worker polls at `POLL_INTERVAL` (default 5 seconds). Each tick runs stale-processing recovery once and opens a five-second window for starting dequeue calls. `DequeueAlerts` atomically claims up to 10 eligible pending alerts, oldest first, with `FOR UPDATE SKIP LOCKED`. After a full batch finishes, the worker claims again while its parent context is active and the window is open. A short batch or dequeue error ends the tick.
- **Delivery concurrency.** Within a claimed batch, workers group alerts by monitor and deliver each group in ascending `created_at` order, breaking ties by alert ID. All groups finish before the next claim. At most five alerts are active per process. This cap bounds resources. Provider call rates depend on delivery timing and the channels used. Ordering is scoped to one batch within one worker, with no guarantee across retries or processes.
- **Retry scope and timing.** Each worker excludes the IDs it already claimed or recovered during the tick, including alerts returned to pending. The next tick starts with an empty exclusion list. Other processes can claim retried alerts, and a queued ticker event can start the next tick immediately after the synchronous callback returns.
- **Context limits.** A claim that starts inside the admission window may finish after it. A claimed batch is processed with the parent context and the existing 30-second per-alert timeout. SMTP checks cancellation before sending, and an SMTP send already in progress can outlast its context.
- **Delivery is an explicit state machine** in `cmd/alertworker/delivery.go`. Each attempt is: dequeue → load notification info → `notify.Send` (per-channel outcomes) → pure `decide(attempt) step` → `apply` runs exactly one transition query. The queries (`RetryAlert`, `CompleteAlert`, `FailAlertFinal`) only perform the transition; each matches only a row still in `processing`, so 0 rows means another worker already moved it.

```
 alert_queue                               alert_history
 pending ──dequeue──▶ processing ──complete──▶ completed
    ▲                   │    │
    └────── retry ──────┘    └────fail──────▶ failed
```

- **Per-channel outcomes** (`sqlc.ChannelOutcome` in `db/sqlc/constants.go`, defined once and mirrored by the `channel_results` domain CHECK). Each alerter tags its own errors at its call sites with the helpers in `notify/outcome.go` (`classifyDiscordStatus`, `classifySlack`, `classifySMTP`); `Send` reads the tag with `notify.Classify`, and untagged errors default to transient. Shared HTTP plumbing (`DiscordHTTP.do`, `SlackHTTP.call`, also used by the channel pickers) returns plain errors — `SlackHTTP.call` returns `*slackAPIError{Code}` / `*slackStatusError` — and only `SlackAlerter.send` classifies them:

| Outcome | Email (SMTP) | Discord | Slack |
|---|---|---|---|
| `sent` | accepted | 200 | `ok:true` |
| `transient` | 4xx reply, network error | network error, 429, 5xx, other statuses | network error, non-200 HTTP (429/5xx), `ratelimited`, unknown codes |
| `permanent` | 5xx reply, invalid address | 400/401/403/404, malformed channel ID | `channel_not_found`, `not_in_channel`, `is_archived`, `invalid_auth`, `not_authed`, `account_inactive`, `token_revoked`, `token_expired`, `missing_scope`, `no_permission`, malformed channel ID, undecryptable token |
| `unavailable` | — | no channel and no linked Discord user | no bot token |

  A cancelled/timed-out context is transient. An unknown alert kind makes `Send` return `notify.ErrUnknownAlertType` before any adapter runs; the worker sets the attempt's abort to permanent directly. Mock-mode log adapters always report `sent`. A channel with no configured adapter (e.g. no SMTP) is not attempted and not recorded. Unavailable channels are recorded, counted and logged once, then skipped — there is no fallback to email.
- **Transition table** (`decide`; retries left means `retry_count + 1 < max_retries`, default 3):

| This attempt | Retries left | Next state |
|---|---|---|
| any channel transient, or the whole attempt aborted transiently (notification-info lookup failed, alert stuck in processing) | yes | `pending` (retry_count + 1) |
| otherwise, at least one channel ever `sent` | — | `completed` |
| otherwise, no channel applied at all (nothing attempted or unavailable) | — | `completed` |
| otherwise (permanent / unavailable / transient out of retries / unknown kind) | — | `failed` |

  Retry timing is unchanged: every poll tick, no backoff. A channel stored as transient and then switched off on the monitor is not attempted again and does not keep the alert retrying: it ends `failed` unless another channel was sent.
- **`channel_results`** (JSONB domain `channel_results`, `{channel: outcome}`, on both `alert_queue` and `alert_history`) stores the merged outcomes. Channels whose outcome is final (`sent`, `permanent`, `unavailable`) are skipped on later attempts; transient ones are retried. The domain CHECK requires an object whose values are all one of the four outcome strings (a `strict` jsonpath, since CHECK forbids subqueries). Maps to `sqlc.ChannelResults` (`map[string]sqlc.ChannelOutcome`; sqlc override on the domain; the type implements `driver.Valuer`/`sql.Scanner` because pgx has no codec for the domain OID).
- **`channels_completed` (legacy):** kept and still written (sent channels, comma-separated) by `RetryAlert` so a deploy rollback to a pre-000020 worker still skips sent channels; new workers also read it as `sent`. Dropping it is tracked in a follow-up issue.
- **`error_detail`** on retry and terminal transitions lists every non-sent channel as `channel (outcome): error` (abort reasons first), capped by `sanitizeErrorDetail` at 256 runes; NULL when everything was sent.
- **Terminal-state archival:** `CompleteAlert` / `FailAlertFinal` atomically move the row from `alert_queue` to `alert_history` with a CTE (`WITH moved AS (DELETE ... RETURNING ...) INSERT INTO alert_history ...`). They enumerate columns, so a new column — `channel_results` included — must be listed in both (see gotchas).
- **`alert_history` table:** Same columns as `alert_queue` (minus `channels_completed`) plus `moved_at`. `monitor_id` has no FK to monitors — history survives monitor deletion. Indexed on `(monitor_id, created_at DESC)` and `(alert_type, created_at DESC)`. Retention/cleanup of `alert_history` is a future concern (tracked separately).
- **Stuck processing:** each poll tick (every POLL_INTERVAL, default 5s) first runs `ClaimStaleProcessing` (`FOR UPDATE SKIP LOCKED`, refreshes `processed_at`), claiming alerts in `processing` for > 5 minutes. Each is a transient attempt through `decide`: retried (retry_count + 1) while retries remain, otherwise archived (`completed` if a channel was already sent, else `failed`).
- **Metrics:** `watchemgo_alert_channel_outcomes_total{channel,outcome}` per channel attempt; `watchemgo_alerts_processed_total{alert_type}` counts `completed` archivals; `watchemgo_alerts_failed_total` counts `failed` archivals.

## Multi-Channel Notifications
- `NotificationService.Send(ctx, kind, ac, completed)` is the single entry point; `kind` is a `sqlc.AlertType*` value. An unknown kind returns `notify.ErrUnknownAlertType` before any channel is sent; the alertworker has no check of its own and routes that error through the normal retry/archive path.
- Each channel is one `notify.Adapter` (`Channel() string`, `Deliver(ctx, kind, ac) error`): `SMTPAlerter`, `DiscordAlerter`, `SlackAlerter`, plus the mock-mode log adapters. An adapter keeps its templates, mention rules and escaping private, in a positional `byKind[...]` template table.
- **Known kinds live in one place:** `notify.byKind` (notify.go) has one field per alert kind and its `get` is the only kind switch (it builds `ErrUnknownAlertType`). Template tables are positional literals, so adding a field fails to compile until every adapter renders the new kind.
- `NewNotificationService(on, adapters...)` takes at most one adapter per channel (nil skipped; unknown or duplicate channel panics). `Send` visits them in `notify.Channels` order, so the succeeded list order is fixed regardless of argument order. Tests pass fake adapters for any channel.
- **Alert time:** templates render `AlertContext.OccurredAt` (the alert row's `created_at`) as "Detected at"/"Recovered at"/"Reported at", never the send time, so a retried or backlogged alert shows when it actually happened.
- Per-monitor opt-in via `notify_email` (default true), `notify_discord` (default false), `notify_slack` (default false).
- `GetUserNotificationInfo` joins users + monitors + user_providers + slack_installations in one query. Also returns `monitor_name` — alertworker uses this single query instead of separate `GetMonitorByID` + notification info calls.
- Adding a new channel: (1) implement `notify.Adapter` with a positional `byKind` template table, (2) construct it in `buildNotifier` (cmd/alertworker) when its env is configured, (3) see Feature Flags "Adding a channel" for the name/switch/schema side. `LogAdapters()` covers it in mock mode automatically. Adding a new alert type: add a field to `byKind` and its case to `byKind.get`; the compiler then points at every template table. `notify.serviceDetail`/`customAlertBody` render the reported status/message for all three channels, omitting whichever field is empty.

## Feature Flags (`features.AlertChannels`)
- `backend_go/features/features.go` holds `AlertChannels`, a Go map switching every alert channel on or off (today: email and Discord on, Slack off). Email is switchable too. Changing a switch is a reviewed PR plus deploy; it's compiled in, so every process agrees. `TestAlertChannelsListsEveryChannel` requires every channel to be listed and at least one to be on. Discord *login* is not a channel switch.
- `notify` owns the channel names (`ChannelEmail`, `ChannelDiscord`, `ChannelSlack`), their order (`notify.Channels`) and the one name→opt-in mapping (`AlertContext.switches()`, used by `Restrict` and `Send`). The switches are a plain `map[string]bool` keyed by those names; `notify.ChannelsOn` lists the ones on.
- One gate per boundary. **API:** `/api/config` `features` lists the channels that are on (the UI shows only those); `validate` rejects a turned-off channel with 400 `notification channel "x" is turned off` (unknown names: `unknown notification channel`), and omitting `notify_channels` picks the first channel that is on; `newMux` leaves a turned-off channel's `/api/<channel>/*` routes unregistered (404). **Worker:** `NewNotificationService(on, …)`; `Send` applies `AlertContext.Restrict`.
- `Restrict` drops turned-off channels; if that leaves a monitor with none, it falls back to the first channel that is on (email, then Discord, then Slack). With email off, a Discord fallback for a user who never linked Discord fails and retries. A monitor that chose nothing stays that way, matching the frontend's `restrictChannels`.
- Stored settings survive: `UpdateMonitor` takes `email_on`/`discord_on`/`slack_on` and keeps a turned-off channel's `notify_*` and target columns as stored. Caveat: editing a monitor whose only channel is off saves the fallback channel the form showed (e.g. email), so turning the channel back on gives both.
- Adding a channel: its constant in `notify.Channels`, an `AlertContext` field plus its `switches()` entry, its `notify.Adapter` and its construction in `buildNotifier`, its columns and `UpdateMonitor` CASE, its routes in `newMux`, its key in `features.AlertChannels`, and the frontend `CHANNELS` entry with its picker.

## Discord Integration
- Reuses OAuth application as bot. `DiscordHTTP` embedded struct shared by alerter and client (DRY).
- Bot guild/channel results cached 60s. User guild lists cached per-user 30s.
- Token refresh: automatic on 401, persisted to DB (non-fatal on failure). If refresh fails → 403 `discord_reauth_required`.
- Snowflake IDs validated as numeric-only before URL interpolation.
- Channel picker filtered to guilds where both bot AND user are members.

## Slack Integration
- Per-workspace bot token (unlike Discord's single global token). Stored in `slack_installations` table.
- Monitors reference specific workspace via `slack_workspace_id`.
- Slack always returns HTTP 200 — must parse response body for `{"ok": false, "error": "..."}`.
- Channel IDs validated: `^[A-Z0-9]{9,15}$`. Workspace IDs: `^[A-Z0-9]{1,20}$`.

## Query-Level Ownership
- User-facing mutating queries include `AND user_id = $N` — defense in depth at data layer.
- `DeleteMonitor` uses `:execresult` for `RowsAffected()` to distinguish "not found" from "deleted".

## Per-User Monitor Limit
- `users.monitor_limit` column (nullable INTEGER, default 5). NULL = unlimited (grandfathered users).
- Create runs `LockUser` (its own `SELECT ... FOR UPDATE` statement) and then `CheckMonitorLimit` + insert in one transaction. The lock must be a separate statement: a `FOR UPDATE` inside the counting query serialised callers but the waiter still counted from its pre-wait snapshot, so concurrent creates exceeded the limit.

## Migrations
- Embedded SQL migrations via `golang-migrate`, applied on app startup. No manual init.sql on deploy.
- 000001 is idempotent (`IF NOT EXISTS`) because prod originally used manual init.sql.
- `WaitForReady` dynamically determines the latest migration version from the embedded FS and polls `schema_migrations` (version + dirty) — no hardcoded table names tied to specific migrations.

## CI/CD & Deployment
- Local mock mode uses the normal `docker-compose.yml` and `.env` with
  `MOCK_MODE=true`; no separate script, config overrides, or database name is
  required. Unset, empty or false leaves it disabled. It reuses real
  SQL/workers and uses the existing login callback with a demo identity and
  CSRF-protected session. The alertworker's `buildNotifier` installs
  `notify.LogAdapters()` (one per channel) instead of provider adapters, so
  the normal dispatch loop and delivery state machine run
  unchanged (every log adapter reports `sent`) while each enabled channel only logs a `MOCK ALERT channel=…
  type=…` line; no provider config is read and nothing is sent externally.
  Use a local development database; demo data is stored in that database.
  Existing deployments need no new env
  variable. See the notes in `impl.yaml` for commands and isolation details.
- Staging (`staging` branch): build → images (`:staging`) → deploy to Martin's VM (smoke tests + auto-rollback).
- Production (`main` branch): build → images (`:latest`) → `deploy-production` (Viet's VM, smoke tests + auto-rollback). There is no separate canary: staging, which runs the same code before each release, plays that role.
- `utilities.yml` reusable workflow: accepts `image_prefix`, `rollback_on_failure`, `run_health_check`, and `deploy_nginx` inputs. Deploys watchemgo + stalechecker + alertworker + (optional nginx + redis).
- Path filters: CI runs only when `backend_go/**`,  `frontend/**`,`nginx/**`, `db/**`, or `.github/workflows/**` changes.
- **nginx config parity:** `TestNginxConfigsAgree` (`backend_go/tests/config/nginx_parity_test.go`) fails if `nginx.conf` and `nginx.local.conf` disagree on proxy/gzip/keepalive/rate-limit settings in any shared location. The Go `build` job runs on `backend` **or** `nginx` changes so the check always runs; the app image build stays backend-only.
- **Go coverage gate:** the Go `build` job runs `go test -race -p 1 -coverpkg=./...` against its Postgres service (packages one at a time, since their database tests truncate shared tables) and fails below 80% total statement coverage.
- **Test layout:** frontend unit/integration tests live in `frontend/tests/`, mirroring `src/`, and import app code through the `@/` alias (Vite + tsconfig `paths`); Selenium e2e lives in `frontend/e2e/`. Backend: black-box tests that use only exported APIs live in `backend_go/tests/` (`tests/db/`: Postgres system tests for the sqlc queries and recovery; `tests/integration/`: HTTP + Postgres race tests; `tests/config/`: nginx config parity). Unit tests that need unexported identifiers stay as `_test.go` beside their package, which Go requires. `go test ./...` (and CI) runs both.
- **Frontend gate:** `build-frontend` job runs `pnpm run lint` + `pnpm test` (Vitest) in parallel with the Go `build` job. Both must pass before `build-images` runs. Node 20 + pnpm 10.33.0 via corepack to match `frontend/Dockerfile`.
- `concurrency` group prevents overlapping deploys.
- Firewall rules in DOCKER-USER iptables chain restrict monitoring ports (9090, 9091, 3000) to internal + monitoring VM only.
- **`deploy_nginx` input (default `true`)** — when `false`, the deploy and rollback steps skip the nginx + redis containers and the smoke test omits `SMOKE_NGINX_URL`/`SMOKE_NGINX_METRICS_URL` (smoketest skips the nginx-related checks when those env vars are empty). No job sets it to `false` since the canary was removed; it is kept as the prototype for the next-semester nginx-on-its-own-VM split, where app VMs run watchemgo + workers only.
- **Rollback gate (`utilities.yml` Rollback step):** requires `PREV_APP` (mandatory) and only consults `PREV_NGINX` when `deploy_nginx=true` *and* a previous nginx image was actually recorded. An empty `PREV_NGINX` (e.g., nginx was crash-looping at deploy time so `docker inspect` came back blank) no longer blocks rolling back the app/workers. Migrations are *not* rolled back — the workflow only swaps container images and relies on schema changes being forward-compatible.

**Docker containers** — each VM runs these on the `watchemgo-net` network:
- **watchemgo** — main HTTP server (port 8080 internal, 9090 Prometheus metrics)
- **nginx** — OpenResty: SSL termination + reverse proxy + rate limiting via Lua/Redis +  + serves the React SPA. The Vite SPA is built by `frontend/Dockerfile` as its own image; `nginx/Dockerfile` accepts a `FRONTEND_IMAGE` build arg and pulls the built `dist/` via `COPY --from=${FRONTEND_IMAGE}`. CI builds frontend + app in parallel, then nginx sequentially after (so the frontend image exists in the registry to be referenced). SPA fallback (`try_files ... /index.html`) handles client-side deep links. The app upstream re-resolves `watchemgo` through Docker DNS every 5 s (`resolve`; see gotchas.md), so nginx follows the app to a new IP after a restart and can start before the app. (Ports 80, 443, 9300 Prometheus metrics) — *skipped on VMs deployed with `deploy_nginx: false`*
- **stalechecker** — polls DB for expired monitors, marks down, enqueues alerts (POLL_INTERVAL=10s, 9100 Prometheus metrics)
- **alertworker** — consumes alert queue, dispatches email/Discord/Slack notifications (POLL_INTERVAL=5s, 9200 Prometheus metrics)
- **redis** — Redis 7-alpine for rate limiting (ephemeral, no persistent volume) — *lifecycle tied to nginx; skipped when `deploy_nginx: false`*
- **postgres** — PostgreSQL 17-alpine (persistent volume `pgdata`)
- **No Prometheus or Grafana on the VMs.** Deploys stopped running them (the 956 MB production VM ran out of memory). `docker-compose.monitoring.yml` and `monitoring/` remain for running them locally, e.g. against an SSH tunnel to the VM's metrics ports (9090 API, 9300 nginx; the workers' 9100/9200 are not published).

## VM Recovery and Coverage Gaps
- Migration 000014 adds `monitoring_runtime`, `monitoring_gaps`, and nullable per-monitor coverage fields. See `docs/design/vm-recovery.md` for the full contract.
- `recovery.Manager` owns a dedicated session advisory lock (one owner per database), checkpoints every 5s, and reconciles on startup, reconnection or a missed 15s lease. A second API is refused at startup. Failed sessions are discarded before reconnecting. The database boot timestamp invalidates old readiness immediately after PostgreSQL restart.
- Stale and dequeue queries take `FOR KEY SHARE` on the runtime row (migration 000016). Heartbeats take no gate and are never refused for recovery; reconciliation locks every monitor row (not just active ones), so a ping commits before it or waits on its own row. The per-heartbeat gate was removed because its shared row lock dominated heartbeat database time at capacity. Healthy checkpoints take `FOR NO KEY UPDATE` and recheck lease freshness after acquiring it, allowing renewal alongside gate readers. Startup and invalid/expired leases still take `FOR UPDATE` before reconciliation locks monitor evidence. Workers cannot process before reconciliation commits.
- Preserve stored status and actual ping/deadline timestamps. Public status becomes `unknown` when an active monitor has an expired original deadline and unresolved gap fields. Stale checks give these monitors until 24 minutes after the later of their grace end and the latest gap end (`monitor_deadline`), then enqueue the ordinary down alert. Fresh heartbeats clear coverage, never fabricate service recovery, and cannot rewind newer evidence.
- Gap events, gap flags and gap notices commit together. `monitoring_resumed`, `first_ping`, and `recovery` events are also atomic with the fresh heartbeat; down-event logging retains its best-effort pattern.
- New constants/check constraints: event types `monitoring_gap`, `monitoring_resumed`; alert type `monitoring_gap`. Public `unknown` is derived, not a new stored monitor status.
- Per-monitor gap bounds may span multiple distinct outages while awaiting a ping; UI must not describe the entire span as continuous downtime. Global gaps retain separate intervals.
- Existing deployment restarts all three backend processes together; deploy frontend too for new status/events. Do not roll back to pre-000014 workers against the new schema. No new environment variables or services.
- Recovery time is the effective timeout baseline; actual last-ping evidence stays untouched. A restart records a gap only if DogGO was down for at least `RECOVERY_MIN_GAP` (required env var, `60s` in Compose and the deploy workflow); shorter outages such as deploys (~8–14 s measured) record nothing: no gap row, monitor flags, events, alerts or outage notice. Recorded gaps reset the timeout window, so frequent long outages can postpone down detection. Trade-off: a monitor whose interval is shorter than an unrecorded gap can lose enough pings during it to be marked down afterwards. Recovery assumes persistent PostgreSQL storage and does not capture requests during downtime.
