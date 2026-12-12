# VM outage recovery

DogGO now keeps its own coverage history separately from client heartbeat evidence. It assumes PostgreSQL's volume survives the restart; it cannot recover requests that never reached the VM or data from a lost disk.

## Restart sequence

1. The API binds its listener and takes a dedicated PostgreSQL session lock. DogGO runs one API per database: if another process already holds the lock, startup fails with `recovery.ErrAnotherOwner` instead of running alongside it.
2. In a transaction, it locks the persisted service checkpoint and, if the time since the last saved checkpoint is at least `RECOVERY_MIN_GAP` (required; `60s` in Compose and the deploy workflow), records a conservative gap, flags affected active monitors, and atomically records a gap event and queues a coverage notice. Shorter outages, such as a deploy restart, record none of these, so they show no outage notice.
3. The transaction publishes readiness with the current PostgreSQL boot timestamp and owner PID. The API starts serving; stale scans and alert dequeue can proceed.
4. Every five seconds the API refreshes its checkpoint. Workers require a live owner lock, matching database boot identity, and a checkpoint newer than fifteen seconds. Losing the owner session (e.g. an API crash), lease expiry, or PostgreSQL restart closes the gate. On a checkpoint error, the API closes its dedicated session and reacquires the lock with a new connection on the next tick, reconciling the gap. Acquisition errors also discard the session, because a lost reply could conceal a successfully acquired lock.

Reacquiring after a lost session waits for PostgreSQL to release the old session's advisory lock, then reconciles under the existing exclusive barrier before publishing readiness. Five seconds is the checkpoint interval, not a guaranteed recovery bound: network failure detection, connection timeouts and reconciliation can add delay. Initial database connection and migration failures still require process restart; automatic reconnection here applies after startup.

Worker queries acquire the runtime row's `FOR KEY SHARE` lock before changing monitor evidence. Heartbeats take no readiness gate: they lock only their own monitor row. Reconciliation instead locks every monitor row, active or not, before choosing the gap end, so a heartbeat either commits before recovery reaches its row or waits for recovery to commit; a pending or down monitor cannot turn active mid-reconciliation. Heartbeats are therefore accepted while no owner is live, and the next reconciliation records the gap after them. Healthy checkpoints acquire `FOR NO KEY UPDATE`, then recheck ownership, database boot identity, readiness and lease freshness in a separate statement before renewing. This allows renewal alongside gate readers and prevents a lease that expires during the lock wait from being silently renewed. Startup and invalid or expired leases still require `FOR UPDATE` before reconciliation locks monitor evidence.

Heartbeats used to take the gate as well, until load tests showed it was most of each heartbeat's database time at capacity: Postgres records concurrent shared row locks in the row itself, so every heartbeat rewrote the one runtime row's lock-holder list, and the cost grew with connection count. Locking every monitor row is paid only on the rare reconciliation instead.

## Monitor behavior

- Keep `last_ping_at`, `trigger_at`, and confirmed down/pending/paused states. For affected monitors, use the latest recovery timestamp as the timeout baseline without fabricating a heartbeat.
- Active monitors whose deadline is at or after the gap boundary receive separate coverage fields. A deadline before the gap remains eligible for ordinary stale detection.
- Before an affected deadline expires, the API still reports `active` with a coverage notice. After expiry it reports `unknown`. Storage retains the previous confirmed status until a fresh ping or until it has been `unknown` for 24 minutes without a fresh ping. At that point stale checking marks it down and queues the normal down alert.
- A fresh accepted heartbeat clears unresolved coverage and records `monitoring_resumed`. It does not create a fake down/recovery pair. A previously confirmed down monitor still recovers normally on a newer heartbeat.
- Older concurrent requests never rewind evidence. Requests received before the gap ends cannot clear that gap or revive a monitor that timed out after recovery. The heartbeat protocol remains receipt-time based: it does not accept client-supplied event timestamps or promise to reconstruct missed cron runs.
- Each restart has its own `monitoring_gaps` row. Monitor gap fields span unresolved uncertainty, potentially containing several separate outages. They do not assert continuous downtime. Historical gap/resumption events remain after current uncertainty clears.

## Notifications and unresolved policy

Send one `monitoring_gap` notice per affected monitor per detected gap using existing configured email, Discord, and Slack channels. Its wording reports missing coverage and does not claim service failure. Existing real down/recovery jobs survive; dequeue waits until reconciliation commits. No synthetic down/recovery jobs are created for uncertain monitors, so none need to be discarded during restart.

After the bounded exponential backoff budget is exhausted, heartbeat clients are expected to send one fresh request every 10 minutes until a request succeeds, then resume their normal schedule. Honor a longer `Retry-After` delay and do not replay old heartbeats.

Notification delivery retains the existing retry and per-channel completion behavior. A process crash after sending but before recording completion can still produce duplicate external delivery; this is not an exactly-once delivery guarantee.

An affected monitor becomes unknown at the later of its original heartbeat deadline and the latest recovery time. Its down deadline is `max(trigger_at, monitoring_gap_ended_at) + 24 minutes`, independent of its interval or grace setting. The stale checker marks it down on its first scan at or after that deadline while recovery is ready. A fresh ping before expiry clears coverage and returns to ordinary timing; no ping before expiry causes a normal down alert. Coverage history/fields remain until a fresh ping, even after the service is confirmed down. The yellow outage banner is shown for at most 24 hours after the latest recovery and expires while the page is open; this display limit does not clear coverage fields, change monitor status, or remove event history. Editing the interval or grace still recalculates the original heartbeat deadline; the unknown allowance remains 24 minutes.

A normal deployment restart also records a conservative gap, including a short graceful restart. It does not instantly make every monitor unknown: original deadlines still determine active versus unknown before a worker confirms down. Every new gap restarts the observation window; repeated deployments can postpone down detection. This is the intentional conservative policy, not an exactly-once or zero-downtime deployment guarantee.

## Deployment and limits

Deploy API, stalechecker, alertworker, and frontend together. Migration 000014 is applied by the API; new workers wait for its schema and then for coverage readiness. Existing Compose and deployment scripts already restart the three backend processes as a unit. No new service, secret, or environment variable is required.

Migration 000016 changes only the readiness function's row lock for healthy checkpoint renewal. Its down migration restores `FOR SHARE`. Before starting an older API image that lacks migration 000016, roll that migration back with the migration tooling; the older image cannot resolve the newer schema version. Rolling back this optimization restores the previous contention behavior.

DogGO runs one API per PostgreSQL database; application-node redundancy (leader election with serving followers) was removed because load tests showed the database, not the API, is the bottleneck. A second API against the same database refuses to start. First installation establishes a baseline; it cannot infer outages from before the first saved checkpoint. Recovery tracks API/database coverage, not separate nginx/network failures while the API remains healthy. PostgreSQL remains a shared failure point; this is not database high availability.

Do not roll back to old worker/API images against this migrated schema: old workers lack the barrier and do not understand new alert types. Roll forward to a compatible fix. The down migration refuses to restore old CHECK constraints while new event/alert types remain; never delete historical records just to force a rollback.

## Verification

Local container E2E verification used the real API, both workers, PostgreSQL 17, and SMTP capture. Application processes and the database were stopped and restarted. A thirty-minute outage was modeled with aged persisted fixtures. The local test harness is not included in this repository.

This verified workers before the API, unchanged timestamps and six-hour deadline, unknown state, preserved down/paused/pending states and pre-gap alerts, honest notifications, fresh-ping resumption, subsequent genuine down/recovery, and concurrent pings across repeated restart. Under the previous interval-based policy, the E2E also recreated the API container against the existing database and observed a real 20-second post-recovery window expiring into down and recovery email. Go database tests also cover lease/owner/boot identity, timestamp ordering, the 24-minute unknown timeout across different intervals and grace settings, deadlines after recovery, repeated-deployment windows, and separate historical gap records. Frontend tests cover gap visibility and truthful wording for multiple outages.

Rebased on staging public monitor sharing: the unified owner/public monitor page reports the same coverage fields and unknown status. Sharing authorization and the explicit minimal public response remain intact. Recovery uses migration 000014 after staging's public-access migration 000013.
