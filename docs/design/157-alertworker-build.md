# Build instructions for DogGO #157

Implement [issue #157](https://github.com/MatthewTran22/DogGO/issues/157) in this checkout. Deliver both batch draining and bounded concurrent delivery. Follow the repository instructions. Do not run Git commands, deploy, or send real notifications.

## Goal

Today the worker claims 10 alerts once every 5 seconds and dispatches them sequentially. Even a fast provider leaves a backlog waiting for the next poll. With a fast fake provider, one tick must process 25 eligible alerts in batches of 10, 10 and 5. At most five independent alerts may be in flight per worker process.

Keep the existing polling schedule, batch size, 30-second per-alert context, retry limits, channel outcomes, metrics and archival transitions. Use Go standard library primitives. No schema migration, new dependencies, environment variables, dynamic scaling, frontend or deployment changes.

## Expected files

Paths below are relative to the repository root.

| Files | Work |
| --- | --- |
| `backend_go/cmd/alertworker/main.go` | Tick loop, query interface and bounded batch dispatch |
| `backend_go/cmd/alertworker/main_test.go` | Race-safe fakes, regression tests and benchmarks |
| `backend_go/db/queries/alert_queue.sql` | Exclude IDs already claimed this tick from DequeueAlerts |
| `backend_go/db/sqlc/alert_queue.sql.go` | Regenerate with `sqlc generate` from `backend_go/`. Never edit generated files by hand. |
| `backend_go/tests/db/queries_test.go` | Exercise real dequeue and retry behavior, update query calls |
| `backend_go/tests/db/recovery_test.go`, `backend_go/tests/db/monitors_more_test.go` | Adapt existing calls to the generated signature |
| `.claude/rules/architecture.md`, `docs/api-design.md` | Document polling, concurrency, ordering and retry scope |

Recheck call sites before editing. Reuse `dispatchAlert`, `decide` and `apply`. Leave the stale checker, shared ticker and channel adapters unchanged unless a demonstrated correctness issue requires revisiting scope.

## Implementation checklist

Check each item after verifying it. Leave blocked items unchecked and explain the blocker in the handoff.

### Stage 1 — Reproduce and drain

- [x] Add a failing backlog test before changing production code. Use a fake queue that consumes rows and assigns distinct alert IDs. Verify the current worker leaves 15 of 25 pending. Capture the sequential baseline.
- [x] At tick entry, start a five-second budget for admitting new batches. Run stale-processing recovery once. Keep a tick-local list of IDs from recovered rows and each newly claimed batch. Only the coordinator updates this list.
- [x] Extend DequeueAlerts with a UUID array exclusion before the limit. Treat nil and empty arrays as no exclusions, for example with `id <> ALL(COALESCE(sqlc.arg(excluded_ids)::uuid[], '{}'::uuid[]))`. Preserve readiness, oldest-first selection, atomic claiming and `FOR UPDATE SKIP LOCKED`. Regenerate sqlc and update callers and mocks.
- [x] Process the entire claimed batch. Fetch again only after a full batch while the parent context is active and the budget remains. Stop on a short or empty batch or dequeue error. Never abandon claimed work just because the admission budget expired. Avoid cancelling a claim mid-update with the admission timer.
- [x] Verify a transient failure returns to pending without another attempt in this tick. A fresh tick starts with an empty exclusion list. This is per worker and per tick. It provides no cross-process cooldown or guaranteed five-second retry delay. A ticker can already have another tick waiting.

### Stage 2 — Deliver concurrently

- [x] First prove the sequential implementation fails a concurrent-start test. Protect shared mock counters, maps and slices. Release locks before blocking or calling fake provider callbacks.
- [x] Group each batch by monitor ID. Deliver each monitor's alerts sequentially in ascending creation time, breaking ties by alert ID. SQL UPDATE RETURNING does not guarantee result order. Limit active groups to five using a bounded set of goroutines and wait for all groups before the next dequeue. Keep channel delivery within an alert unchanged.
- [x] Verify independent monitors can overlap while one monitor's down and recovery sends cannot overlap within a batch. Do not promise global ordering across retries or processes. A failed attempt must not cancel unrelated deliveries.
- [x] Keep the admission deadline separate from the delivery context. The shared ticker invokes callbacks synchronously. SMTP checks cancellation before sending and can outlast the context. Document these limits. Five concurrent alerts is a resource cap, not a provider rate limit.

### Acceptance checks

- [x] Cover 0, 3, 10 and 25 eligible rows. An exact multiple can require one final empty fetch. Count attempts by alert ID and verify stale recovery runs once per tick.
- [x] Use barriers and counters with bounded test timeouts to demonstrate five simultaneous sends and no sixth until a slot opens. Avoid timing-only assertions. Check same-monitor ordering with shuffled input.
- [x] Cover a second dequeue error, cancellation, an expired admission budget with work in flight, and a continuously full queue. Confirm no new claims after stopping and no goroutine leaks.
- [x] In isolated PostgreSQL, retry an old alert, exclude it while selecting later pending rows, then reclaim it on a fresh tick. Include recovered stuck rows, empty exclusions and existing readiness tests. Preserve final channel outcomes.
- [x] Compare the original worker, sequential draining and concurrent draining with the same mock latency and independent monitors. Record batch count, completed alerts, elapsed time and peak concurrency. Distinguish simulated polling waits from measured wall time. Do not present mock results as production throughput.

### Verification and handoff

Follow [the verification checklist](../development.md#verification-checklist). Database tests truncate tables. Never inherit an unverified database URL. From `backend_go/`, run these checks without a database first.

```sh
env -u DATABASE_URL SESSION_SECRET=test go test -race ./cmd/alertworker ./notify
env -u DATABASE_URL SESSION_SECRET=test go test -race ./...
golangci-lint run ./...
```

- [x] Pass the backend race tests and lint checks above.
- [x] Run the [isolated PostgreSQL suite](../development.md) with `-race -p 1` and verify at least 80% total coverage.
- [x] Run frontend lint, tests and build from `frontend/` as specified in the verification checklist.
- [x] Update `.claude/rules/architecture.md` and `docs/api-design.md` to match the verified behavior.
- [x] Report changed files, failing tests before the fix, final results, benchmark conditions and anything skipped or unverified.

### 500-user burst test

`TestLocal500UserBurst` passed on December 27, 2026 with Go's race detector and
an isolated PostgreSQL 17 instance. The test created 500 distinct users with
one monitor each, recorded heartbeats with a shared deadline, and ran the
stale-check query to enqueue all 500 down alerts before starting the alertworker
tick. The worker used a fake email adapter with 5 ms latency per send.

| Measure | Result |
| --- | ---: |
| Alerts completed in one tick | 500 |
| Dequeue batches | 50 batches of 10, then one empty fetch |
| Peak concurrent sends | 5 |
| Send attempts | 500 |
| Failed or left in the queue | 0 |
| Elapsed time for the worker tick | 1.04 seconds |

The timing covers a single worker tick against the prepared backlog, including
database claims, fake sends, and archival. Fixture setup and alert enqueueing
occurred before the timer started. The result measures local burst draining
with a fake provider. No real notifications were sent.

Stop before committing or pushing.
