# Code Review — `add-event-logs` vs `origin/staging`

Diff scope: ~1500 LOC across migration, queries, handlers, stalechecker, frontend, tests.
Review follows `.claude/rules/review-process.md` — BIG CHANGE, up to 4 top issues per section.
For each issue, options are lettered with the recommended option first.

---

## 1. Architecture

### Issue 1 — Backfill `down` rows use `trigger_at` as `occurred_at`
**File:** `backend_go/db/migrations/000012_add_monitor_events.up.sql:23`

`trigger_at` is the *deadline* the stalechecker uses, not when the monitor actually went down. The real transition was earlier (around `last_ping_at + interval_sec`). For a 24h-interval monitor with `grace_period=3`, the seeded "down" timestamp is ~25h after the real down moment, throwing off the very first row of the analytics page for grandfathered monitors.

- **A (recommended):** Use `last_ping_at + interval_sec * INTERVAL '1 second'` as the synthetic `occurred_at` — closer to the true transition. Effort: 1 line. Risk: still synthetic; mark with a comment.
- **B:** Leave as-is and document in `docs/api-design.md` that pre-migration `down` rows are approximate. Effort: zero. Risk: subtly misleading; users may file bugs.
- **C:** Skip the backfill entirely for `down` rows — analytics page is empty until the next real transition. Effort: delete one INSERT. Risk: grandfathered down monitors look "fine" until they recover.

---

### Issue 2 — Inconsistent context handling between heartbeat and stalechecker event-log writes
**Files:** `backend_go/cmd/stalechecker/main.go:63` vs `backend_go/handlers/heartbeat.go:96`

Heartbeat detaches with `context.Background()` + 5s timeout (so a client disconnect can't cancel the log write). Stalechecker uses the tick's 30s context (so a tick timeout cancels the insert). Same "best-effort" goal, two different policies.

- **A (recommended):** Make stalechecker also use a detached `context.Background()` with its own short timeout. Best-effort writes shouldn't be tied to the tick deadline — the status flip already committed. Effort: ~3 lines. Risk: very low.
- **B:** Make the heartbeat path use `r.Context()` instead of detached. Less surprising — failed handlers don't fan out background work. Risk: a client disconnect drops the log row, which is also fine since it's best-effort.
- **C:** Leave inconsistent; document the two policies in `architecture.md`. Lowest effort, biggest cognitive tax.

---

### Issue 3 — `monitor.html` served unauthenticated
**Files:** `backend_go/static/monitor.html`, `backend_go/main.go:202`

The HTML is served without `auth.RequireUser`; auth is enforced at the API layer, and the JS redirects to `/` on 401. Deliberate (commented in `main.go:200`) but means any user can hit `/monitor.html?id=<random-uuid>` and see "Loading…" + a brief flash of page chrome before the redirect. Minor info leak (page exists, monitor analytics is a feature) but not a security boundary.

- **A (recommended):** Keep public — matches existing `index.html` pattern, lowest friction, comment is already there. Add a small loading state so the flash is less jarring.
- **B:** Gate the HTML behind `auth.RequireUser`. Cleaner — unauth users see the login redirect immediately. Effort: 1 line. Cost: deviates from the static `ServeFile` pattern.
- **C:** Server-side render the monitor name/status into the HTML. Highest effort, breaks the static-file pattern entirely.

---

### Issue 4 — Stacked unbounded-growth tables with no retention plan
**File:** `.claude/rules/architecture.md` Event Log section

Two retention warnings ("flapping monitor still grows the table unboundedly") with no concrete plan or ticket reference. Same caveat exists for `alert_history`. We're stacking unbounded-growth tables without a retention strategy.

- **A (recommended):** File a follow-up issue (or a `TODO` comment in the migration) tracking a unified retention job (event log + alert history + alert queue terminal states). Don't build it — just commit to a plan. Effort: 5 min. Risk: zero.
- **B:** Add a per-monitor cap (e.g. keep last N events) via a trigger or scheduled job in this PR. Effort: half a day. Risk: scope creep; trigger-based cleanup hides logic from the Go side.
- **C:** Defer entirely (current state). Risk: storage surprise in 6–12 months on flap-prone monitors.

---

## 2. Code Quality

### Issue 1 — `util.js` extraction not smoke-tested
**Files:** `backend_go/static/util.js` (new), `backend_go/static/index.html:435`

`escapeHTML` and `timeAgo` were moved out of `app.js` into `util.js`, and `index.html` now loads `util.js` first. Good DRY win — but no test that `app.js` callers (e.g. dashboard rendering) still work. Functions are now globals on two pages.

- **A (recommended):** Verify the dashboard still renders by running the dev server and loading `/`. Add a brief comment in `util.js` noting "shared by app.js and monitor.js" so it doesn't get re-inlined. Effort: 5 min smoke test.
- **B:** Convert `util.js` to an ES module (`export function …`) and update both consumers to `<script type="module">`. Cleaner namespace, but adds module/CORS friction with the static handler.
- **C:** Inline duplicates back into both files. Reverses the DRY win. Don't.

---

### Issue 2 — Cursor validation XOR is opaque
**File:** `backend_go/handlers/events.go:78`

`(rawBefore == "") != (rawBeforeID == "")` is clever but takes a beat to parse. The `if rawBefore != ""` branch right below parses both. Two reads of the same precondition.

- **A (recommended):** Pull both reads into a single boolean check: `hasBefore := rawBefore != ""`, `hasID := rawBeforeID != ""`, then `if hasBefore != hasID { … }` and `if hasBefore { … }`. Effort: 4 lines.
- **B:** Leave as-is. The XOR is concise and the comment above explains the intent.
- **C:** Combine into a single helper `parseCursor(r) (pgtype.Timestamptz, pgtype.UUID, bool, error)`. Over-engineered for one call site.

---

### Issue 3 — Constants extraction is partial (Go side only)
**File:** `backend_go/db/sqlc/constants.go` (new) — `MonitorStatus*`, `MonitorEvent*`, `AlertType*`

Constants are great, but `RecordHeartbeat` and `FindMarkStaleAndEnqueueAlerts` SQL files still embed `'pending'`, `'active'`, `'down'` as string literals. Go side is type-safe; SQL side isn't. Two mirrors (Go consts + SQL string literals) of the migration CHECK.

- **A (recommended):** Accept the partial DRY win. SQL literals match the CHECK constraint that defines them — single source of truth is the migration, both Go and SQL mirror it. Document this in `architecture.md`.
- **B:** Replace SQL literals with sqlc parameters and pass the Go constants from call sites. Pure but invasive — touches every status transition query. Defer.
- **C:** Generate the constants from the migration via a codegen step. Over-engineered.

---

### Issue 4 — `monitor.js` page-load races
**File:** `backend_go/static/monitor.js:88`

`loadMonitor()` and `loadEvents(false)` fire concurrently at module load (line 122–123). If `loadMonitor` 401s and redirects, `loadEvents` may still be in-flight and call `showError` after the redirect kicks in (mostly harmless, just a wasted XHR). Also no spinner — page sits at "Loading…" until both resolve.

- **A (recommended):** Sequence them: `await loadMonitor(); await loadEvents(false);` — events call doesn't need to start before the name renders, and a 401 short-circuits the second call. Effort: 2 lines.
- **B:** Add `Promise.all` and a real loading spinner. More polish, more code.
- **C:** Leave as-is. Race is benign and the page is cheap.

---

## 3. Tests

### Issue 1 — No test that event-log latency doesn't block recovery enqueue
**File:** `backend_go/handlers/heartbeat_test.go`

`logMonitorEvent` runs synchronously *before* `EnqueueAlert` (heartbeat.go:66–82). If the event insert hangs for 5s, the recovery alert is delayed by 5s while the user waits. Current `TestPing_EventLogFailure_StillReturns200` only covers the immediate-error path.

- **A (recommended):** Add a test where `insertMonitorEventFn` blocks until ctx.Done(), assert the handler still returns 200 within ~6s and the enqueue *was* attempted. Catches a regression where someone removes the `WithTimeout` or reorders the calls. Effort: ~25 lines.
- **B:** Make the event-log call fully async (`go h.logMonitorEvent(...)`). Removes latency coupling but introduces fire-and-forget goroutines that complicate shutdown and metrics.
- **C:** Accept the gap and document the ordering choice. Risk: someone reorders without realizing.

---

### Issue 2 — No handler-level test for "non-owner returns empty page"
**File:** `backend_go/handlers/events_test.go`

Behavior described in the comment at `events.go:44`. The query-level `TestListMonitorEvents_OwnershipScoping` covers the SQL but not the handler shape (e.g. that the handler doesn't accidentally return a 404 instead of an empty page if the JOIN drops the row).

- **A (recommended):** Add a handler test where the mock returns `[]` and assert the response is `200 {events: [], next_before: null, next_before_id: null}` — codifies the "no leak via 404" contract at the handler boundary. Effort: ~15 lines.
- **B:** Rely on the existing `TestEvents_List_EmptyResult` (tests the same JSON shape but doesn't tie to the ownership-leak rationale). Cheaper but less self-documenting.
- **C:** Add a comment-only assertion (no test). Don't.

---

### Issue 3 — No system test that the migration backfill runs
**File:** `backend_go/db/sqlc/queries_test.go`

If someone changes the SELECTs in the up migration, no test catches it. Backfill seeds `first_ping` for monitors with `last_ping_at`, `down` for monitors with `status='down'`.

- **A (recommended):** Skip — backfill is a one-shot, low-risk for regression because the migration file is immutable once shipped. Pragmatic.
- **B:** Test against a fresh DB with `migrate.Migrate(downTo: 11)` then `Migrate(up)`, with monitors created in known states via raw SQL beforehand. Effort: medium (~30 min). Real safety, but only catches a regression in an immutable file.
- **C:** Snapshot the SQL string in the `.up.sql` file. Brittle and uninformative.

---

### Issue 4 — Stalechecker batch-insert failure metric assertion missing
**File:** `backend_go/cmd/stalechecker/main_test.go:156`

`TestProcessStaleMonitors_BatchInsertError_DoesNotPanic` only asserts no-panic and call count. Doesn't verify the metric was incremented by `len(ids)` (the documented behavior in `architecture.md`: "stalechecker batch failures increment by len(ids)").

- **A (recommended):** Add a metric assertion: capture `MonitorEventInsertFailedTotal` value before/after and assert delta == `len(staleMonitors)` for the failure case. Effort: ~8 lines. Catches the "incremented by 1 not len(ids)" off-by-one.
- **B:** Trust the implementation — the line is one `Add(float64(len(ids)))`. Cheaper.
- **C:** Move the assertion to a system test against a real Prometheus registry. Over-engineered for a counter.

---

## 4. Performance

### Issue 1 — Backfill INSERTs run inside the migration transaction at app startup
**File:** `backend_go/db/migrations/000012_add_monitor_events.up.sql:18-25`

With three watchemgo instances starting simultaneously on deploy, `golang-migrate` serializes via `schema_migrations` lock — only one wins, but it holds the migration lock for the duration of two full-table SELECT-INSERTs over `monitors`. At current scale (low hundreds of monitors) this is sub-second. At ~100k monitors it'd block the readiness probe.

- **A (recommended):** Accept for current scale. Note in `gotchas.md` that future large-table backfills should run as a separate post-deploy job, not in a migration. Effort: 5 min doc update.
- **B:** Move backfill to a one-shot job triggered manually after deploy. Effort: a script + runbook entry. Worth it only if monitor count grows.
- **C:** Add `LIMIT` + repeat — partial backfills inside migrations create state confusion. Don't.

---

### Issue 2 — `ListMonitorEvents` JOIN on every page request
**File:** `backend_go/db/queries/monitor_events.sql`

The `JOIN monitors m ON m.id = e.monitor_id` adds a PK lookup. Cheap (planner does it once, then index-only scan on `idx_monitor_events_monitor_occurred` for the rest), but worth verifying with `EXPLAIN ANALYZE`.

- **A (recommended):** Leave as-is — the JOIN is the defense-in-depth pattern used elsewhere (per `architecture.md` "Query-Level Ownership"). Optimize only if `EXPLAIN ANALYZE` shows it's a hotspot.
- **B:** Pre-check ownership in a separate `GetMonitorByIDForUser` call, then issue the events query without the JOIN. One extra round-trip per page; loses query-layer ownership. Worse.
- **C:** Cache ownership in a per-request middleware. Overengineered.

---

### Issue 3 — Synchronous event-log write on heartbeat hot path
**File:** `backend_go/handlers/heartbeat.go:64-71`

Only fires on transitions, so impact is small — heartbeats are dominated by active→active which skips the insert. But during a recovery storm (down→active for many monitors at once), each request does 2 DB writes (RecordHeartbeat + InsertMonitorEvent) plus a 3rd for EnqueueAlert.

- **A (recommended):** Accept — transitions are rare, recovery storms are bounded by the user's monitor count, the additional write is a single-row insert with no contention.
- **B:** Batch the recovery-event inserts in alertworker (which already processes recovery alerts). Decouples heartbeat latency from event-log writes; adds complexity (event log written partly by handler, partly by worker).
- **C:** Make the event insert fully async via goroutine. Fire-and-forget complicates shutdown.

---

### Issue 4 — `monitor.js` issues two XHRs on page load
**File:** `backend_go/static/monitor.js`

`loadMonitor()` and `loadEvents(false)` issue two XHRs, neither cached. The monitor-detail XHR returns a payload that already contains the data the page needs (name, status).

- **A (recommended):** Accept — extra XHR is ~50ms; matches the explicit-API pattern.
- **B:** Inline the monitor name/status server-side (see Architecture #3-C). Eliminates the XHR but breaks the static-page pattern.
- **C:** Cache `/api/servers/{id}` response in `sessionStorage` with stale-while-revalidate. Premature; needs cache-invalidation discipline.

---

## Cross-cutting note

The constants extraction in `db/sqlc/constants.go` and the shared `static/util.js` are both good DRY wins worth calling out positively.

## Next step

Direction check before proceeding:
1. Walk through any specific issue's options in more depth?
2. Prioritize which issues to address now vs. defer?
3. Move on?
