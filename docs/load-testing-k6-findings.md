# k6 Breakpoint Test: Staging Findings

## Summary
- **Why this test exists:** we want to load test the server to find how many users it can support before we need to add another server to distribute the load.
- **Local server rerun after #119:** the lock fix worked. The ceiling moved from about 110 to about **210 requests/second**. The run then ended on a new, different error: client-side `EOF` transport errors (nginx logged `499`). See [Local server rerun after #119](#local-server-rerun-after-119).
- **Local server run (`cs-reed-04`):** with more CPU available than the staging VM, the server reached about **110 requests/second** before failing. The cause was **not CPU** but **lock contention** on the `monitoring_runtime` row. See [Local server run](#local-server-run-cs-reed-04).
- **Staging VM:** the server starts timing out heartbeats at roughly **65-70 requests/second**, about 3 minutes into the ramp. k6 aborted at about **74-77 requests/second** because more than 1% of requests had failed.
- The failures were **`504` gateway timeouts**: nginx waited its 10s limit for `watchemgo` and gave up.
- The cause looks like **CPU throttling by Oracle**, not the app, memory, or the database. The staging VM is the free-tier `VM.Standard.E2.1.Micro` shape (1GB RAM, a small share of one core). Under load the hypervisor held the VM back for 25-62% of the time (steal time).
- This ceiling describes the smallest free-tier VM. A larger shape should handle more.

## About k6
- **What it is:** k6 is an open-source load testing tool. You write a short script that says what requests to send and how fast, and k6 sends them and reports how the server held up (errors, response times).
- **How we use it:** we made a k6 script for this test. It simulates real traffic by sending `POST /api/heartbeat` pings to staging, the same call real monitored servers make. It starts slow and ramps up the number of requests per second until the server starts failing.
- **What we learn:** the request rate where heartbeats start timing out. That tells us how many users can ping our endpoint concurrently before we need a second VM.

## Local server rerun after #119
Same server (`cs-reed-04`), same k6 script, run after the lock-renewal fix in #119. k6 hit `localhost:8080`. Failure logged at about 642s (10m42s) into the run; nginx log window 2026-11-09 03:18:30 to 03:19:10 UTC.

### Short answer
- The `monitoring_runtime` lock problem is **gone**. Offered load reached about **210 req/s** (`heartbeat_offered_rps` max 216), up from about 110 req/s before #119.
- The run stopped on a **different** error: `Post "http://localhost:8080/api/heartbeat": EOF` (k6 `WARN[0642] Request Failed`).
- No `55000` / `503` "monitoring recovery" rejections were reported in the k6 counters. The failures were all transport errors.

### What k6 reported
| Metric | Value |
|---|---|
| `heartbeat_started` | 71,694 |
| `heartbeat_completed` | 69,041 |
| `heartbeat_succeeded` | 68,825 |
| `heartbeat_failed` | **216** (0.31% of 69,041, under the 1% abort threshold) |
| `heartbeat_transport_errors` / `heartbeat_other_transport_errors` | **216** / 216 |
| `heartbeat_timeouts` | 0 |
| `heartbeat_connection_resets` | 0 |
| `heartbeat_gateway_timeouts` | 0 |
| `heartbeat_rate_limited` | 0 |
| `dropped_iterations` | 407 |
| `http_req_duration` | avg 3.79s, med 3.18s, p95 11.26s, p99 14.04s, max 16.09s |
| VUs | 2,639 in use (max 2,646 allocated) |

- **All 216 failures are the same kind:** an `EOF` transport error. Every other failure counter is 0.
- **This is not the 1% failure threshold.** 0.31% is well under it. The run stopped because the script aborts on a client timeout or transport error (per the k6 script), not because of the failure rate.
- **Latency was far above the healthy baseline.** A healthy run averages about 2.5s (0-5s server jitter, p95 about 4.8s). Here avg was 3.79s and p95 11.26s, so requests were queueing before the failure.
- **Reading the rates:** `checks_total` shows 215/s because each request has 2 checks. It is not the request rate. The average request rate over the whole run was about 107.6 req/s. The 210 figure is the peak offered rate at the end of the ramp.

### Grafana dashboard
The Grafana dashboard for this run showed **both a transport error and a client timeout error** around the failure. The end-of-run k6 summary above reports `heartbeat_timeouts` as **0**, so the two sources disagree.

### nginx evidence
`docker logs doggo-loadtest-nginx-1` for 03:18:30 to 03:19:10 UTC, filtered for `499`, `50x`, and `error`, showed `POST /api/heartbeat` returning **`499`** (client closed the request) from the k6 host, with `0` bytes sent. The log excerpt captured here is truncated, so the exact count of `499`s is not recorded.

- `499` is nginx's code for "the client closed the connection before nginx answered". It is the same event k6 saw as `EOF`, seen from the other side.
- No `504` and no `429` were seen. This is not the staging failure mode (nginx timing out on `watchemgo`).

### Current explanation
1. At about 210 req/s k6 had thousands of requests in flight (2,639 VUs).
2. The connections broke under that many simultaneous requests (connection pool pressure), so k6 got `EOF` and nginx logged `499`.
3. The client timeout (shown in Grafana) and the transport error ended the run, because the script treats them as a stop condition.

### Result
- The #119 lock fix **roughly doubled** the usable ceiling on the local server (about 110 to about 210 req/s). The lock-contention failure no longer appears.
- The new limit is a connection-level failure, not the `monitoring_runtime` lock and not (as far as shown) CPU.
- The staging capacity guidance (50 req/s) is unchanged. It was measured on a different, smaller VM.

## Local server run (`cs-reed-04`)
> **Note:** these results were recorded and documented before #119.

A separate run against the local server (containers `doggo-postgres-1` and `doggo-watchemgo-1`), using the same `breakpoint.js` script. Sampled 2026-11-07 03:02:45 to 03:09:12 UTC.

### Short answer
- Heartbeats started failing at about **110 requests/second**, and k6 aborted soon after.
- **CPU was not the problem.** Postgres used only 7-20% of one core during the failure window.
- The cause was **lock contention on the single `monitoring_runtime` row**. The heartbeats' read locks blocked the app's "I'm alive" write. The write timed out, and after that every heartbeat was **rejected** (not dropped).
- No Postgres crash or restart, and no evidence of running out of DB connections.

### Background: the "I'm alive" row
`monitoring_runtime` is a one-row table (from migration 000014, VM recovery). It is how the system knows the API is up and tracking monitors correctly.

| Who | Action | Lock |
|---|---|---|
| Main container (`watchemgo`) | Every 5s it writes "I'm alive" (`last_seen_at`) to the row (`recovery/recovery.go:57`, `:88`). 5s time limit (`main.go:210`) | Exclusive (`FOR UPDATE`) |
| Every heartbeat | Before saving the ping, `RecordHeartbeat` calls `monitoring_require_ready()`, which reads the row (`db/queries/monitors.sql:106`) | Shared (`FOR SHARE`), held until the heartbeat's transaction commits |
| Stalechecker, alertworker, `/health/ready` | Same readiness check through `monitoring_is_ready()` | Shared (`FOR SHARE`) |

- **Ready** means: the row says ready, Postgres has not restarted, the last check-in is under 15s old, and the main container still holds its advisory lock (`87023145`) on a dedicated DB connection.
- If not ready, the heartbeat fails with Postgres error `55000` and the app returns **`503` "monitoring recovery in progress"** (`handlers/heartbeat.go:104`).
- **Readers don't block each other.** Many heartbeats can hold the shared lock at once. Only the exclusive write has to wait for **all** of them to finish.
- **No priority.** Postgres doesn't put the writer first. New heartbeats can keep taking the shared lock while the writer waits.

### What happened, in order
1. About 110 heartbeats/s arrive. Each takes a shared lock on the `monitoring_runtime` row and holds it until it commits. Slow disk commits (`IO:WalSync`, `LWLock:WALWrite`) stretch that time.
2. With that many overlapping heartbeats, the row is almost never free. The main container's 5s check-in waits on the heartbeats' locks (`Lock:transactionid`).
3. The check-in hits its 5s limit and is cancelled. Cancelling closes its dedicated DB connection, so the advisory lock (the "alive" proof) is lost.
4. The readiness check now says **not ready**, and every heartbeat is rejected with `55000` / `503`.
5. k6 sees `http_req_failed` above 1% and aborts.
6. The dead connection is never replaced, so every later check-in fails and the system stays "not ready" until the app restarts.

**In one line:** the app didn't crash. It couldn't write its "I'm alive" row because the heartbeat locks kept it waiting, so it rejected every heartbeat after that.

### Evidence
| # | Finding | Source |
|---|---|---|
| 1 | Check-in timed out at 03:08:25 | App log: `Coverage checkpoint failed: timeout: context deadline exceeded` |
| 2 | Its connection was dead afterwards and never recovered | App log: `failed to deallocate cached statement(s): conn closed`, every 5s |
| 3 | Heartbeats were refused with `monitoring recovery is not ready` (`55000`) | Postgres log, first seen 03:08:37 |
| 4 | The check-in was waiting on heartbeat transactions | `pg_stat_activity` at 03:08:21: `Lock:transactionid` on the check-in's `SELECT ... FOR UPDATE` |
| 5 | Heartbeats were slow to commit and contended for the same page | 03:08:17: 15 heartbeats on `LWLock:BufferContent`, others on `IO:WalSync` / `LWLock:WALWrite` |
| 6 | Postgres was not CPU-bound | 7-20% of one core in the failure window |
| 7 | Postgres did not crash or restart | Same checkpointer process all run, no FATAL/terminate lines |
| 8 | Without a restart the system stayed broken | About 360 failed check-ins at 5s intervals (about 30 minutes) |

### Query timings (`pg_stat_statements`, 03:02:45 to 03:09:12)
| Query | Calls | Total ms | Mean ms |
|---|---|---|---|
| `RecordHeartbeat` | 19,580 | 256,047 | 13.08 |
| Readiness check (`monitoring_is_ready` body) | 143,224 | 87,128 | 0.61 |
| `SELECT * FROM monitoring_runtime ... FOR SHARE` | 143,223 | 60,798 | 0.42 |
| Check-in lock step (`SELECT ... FOR UPDATE`) | 66 | 4,766 | **72.21** |
| Check-in write (`INSERT INTO monitoring_runtime`) | 66 | 8 | 0.12 |

- The check-in's **write** takes 0.12 ms, but **waiting for the lock** averages 72 ms. The problem is the wait, not the work. Timed-out calls aren't counted, so the real worst case is worse.
- The readiness check ran **about 7 times per heartbeat** (143,224 vs 19,580). That multiplies the shared-lock traffic. The cause isn't known yet.

### Lock-wait rerun (2026-11-07, sampler started 19:27:51 UTC)
Same server and script, with Postgres `log_lock_waits = on` and `deadlock_timeout = 100ms`, so every lock wait over 0.1s was logged. k6 hit `localhost:8080`, so nginx was bypassed.

- k6 aborted at 5m41s (about 118 req/s). 250 of 20,566 requests failed (1.21%). p95 was 4.88s and max 13.35s. 1,324 requests were still in flight at the abort.
- It is the same failure as the first local run, now with lock timings.

| Time (UTC) | What happened |
|---|---|
| 19:30:44 to 19:30:47 | Check-in waits about 2.5s on 9 different holders, then gets through (near miss) |
| 19:32:49 | Check-in holds the row for 0.2s or more while 12 processes queue behind it |
| 19:33:49.4 | Check-in starts its final attempt |
| 19:33:54 | 5s limit hit (`Coverage checkpoint failed: timeout`), connection closed |
| 19:33:54.508 | Heartbeats start failing with `55000` / `monitoring recovery is not ready` |

- **The check-in never found a gap.** Its final attempt made 12 waits in a row, each on a different heartbeat transaction. The 11 that finished lasted 0.1 to 0.4s each (about 2.3s in total). The rest of the 5s was waits under 0.1s, which are not logged.
- **No single slow holder.** The 11 holders were all different. About 2.0s of the 2.3s was behind connections in the heartbeat number range (2266 to 2284, plus 1806). 2266, 2274 and 1806 are confirmed heartbeats because they got the `55000` error. Two holders (1283, 1294, about 0.3s) are unidentified.
- **Holds were 100 to 400 ms at the failure, against a 9.25 ms mean** for `RecordHeartbeat` over the whole run. These are minimums, because the clock starts when the check-in begins waiting.
- **About 13 heartbeats overlapped** in the `samples.log` snapshot at 19:33:53 (one snapshot only). Postgres used 11% of one core, so it was not CPU-bound.
- **The check-in also blocks heartbeats.** Its own write takes 0.12 ms, but at 19:32:49 it held the row for at least 0.2s.
- **Alert worker:** `DequeueAlerts` averaged 548 ms (76 calls) and calls `monitoring_is_ready()` in its `WHERE` clause (`db/queries/alert_queue.sql:15`). It was **not** seen holding the lock in the final 5s, so it is not shown to be the cause of this freeze.
- The readiness check ran about 10 times per heartbeat in this run (152,882 vs 15,431).

### How this differs from the staging result
| | Staging (`VM.Standard.E2.1.Micro`) | Local server (`cs-reed-04`) |
|---|---|---|
| Failure onset | about 65-70 req/s | about **110 req/s** |
| Error type | `504` (nginx timed out waiting) | `55000` / `503` (heartbeats rejected as not ready) |
| Cause | CPU steal from the hypervisor (inferred) | Lock contention on `monitoring_runtime` |
| Postgres CPU | Inflated `docker stats` readings during freezes | 7-20% of one core |
| Recovers on its own | Yes, once load drops | **No**, needs an app restart |

- The two results don't contradict each other. On the small staging VM, CPU runs out first. On a host with more CPU, the next limit is this lock.
- **Implication (inferred):** a bigger VM shape alone probably won't go much past about 110 req/s until the lock issue is fixed.
- The staging capacity guidance (50 req/s) is unchanged.


## Test setup
- **Target:** `POST /api/heartbeat` on the staging VM, through nginx (TLS, Lua/Redis rate limit) to `watchemgo` to Postgres.
- **Load generator:** a separate server running k6 v0.55.0.
- **Keys:** 9,000 test monitors with 9,000 API keys, all owned by **one** fake user (`k6-loadtest`). They are not 9,000 users. k6 rotates through the keys so no single key hits the per-key rate limit (`RATE_LIMIT=10`/min).
- **Ramp:** up to 45 minutes (5/10/10/10/10 minute stages, 10 to 1500 requests/second). 45 minutes is only the maximum. The test aborts earlier when a threshold fails.
- **Abort thresholds:** `http_req_failed` above 1%, or p95 latency above 8s. The server adds 0-5s of jitter per heartbeat, so a healthy p95 is already about 4.8s.

## Results

### What each run showed
| | Run 1 | Run 2 |
|---|---|---|
| Aborted at | 3m21s (about 74 req/s) | 3m31s (about 77 req/s) |
| Completed | 8,066 | 8,711 |
| Interrupted | 381 | 492 |
| Non-200 | 83 (1.02%) | 91 |

- **Completed** means got a response, good or bad. **Interrupted** means still waiting when k6 stopped. Interrupted requests are not errors.
- The 9,000 figure is the number of API keys, not the number of requests sent.

### nginx status codes (runs 1 and 2 combined)
| Status | Count | Meaning |
|---|---|---|
| `200` | 16,986 | Succeeded, some slowly |
| `504` | 174 | Timed out waiting for `watchemgo`. These are the real failures (about 1%). |
| `499` | 481 | k6 closed the connection when it stopped the test. Not a server failure. |

No `429` (rate limit) or `404` (bad key) responses. The rate limiter and the seeded keys were not the problem.

### Timeline of failure
- The first stalled requests were sent about **3:00-3:10** into each run, at roughly **65-70 requests/second**.
- All the `504`s fell in the last ~12-15 seconds before each abort. The per-second count climbed from 1-4 up to about 10-15 and then levelled off. It was a noisy climb, not exponential.
- Both runs failed at about the same point, so it is repeatable.

## Resource usage during the runs
| Resource | Observed |
|---|---|
| VM CPU (Oracle chart, 1-minute mean) | Peaks about 12.7%, 15.5%, 18.7% |
| **CPU steal (`st` in `vmstat`)** | **25-62% under load, 0% idle** |
| Run queue (`r`) | up to 20 |
| Postgres CPU | spike of 94% for one sample |
| nginx CPU | spike of 70% for one sample |
| Memory | about 57-62% baseline, 72-75% at peaks |
| Swap (`si`/`so`/`swpd`) | 0 |
| Database connections | at most 8 active of about 26 |
| Disk wait (`wa`) | 0-7% |

## Root cause
The staging VM is a `VM.Standard.E2.1.Micro` with 1GB RAM, which I recall Oracle documenting as 1/8 of an OCPU (not verified, so check Oracle's Always Free docs). At low load it stays within its CPU share, but past about 65-70 requests/second it asks for more than it is allowed. The hypervisor denies it CPU time, so `watchemgo` and Postgres cannot finish in time and requests queue up. After 10 seconds nginx gives up and returns `504`.

## Corrections to common misreadings
- 9,000 keys are one user's monitors, not 9,000 users.
- 77 requests/second is where k6 aborted, not exactly where failures began (about 65-70). The failure rate is counted over the whole run, so the true onset is slightly lower.
- Postgres reaching 94% means CPU, not storage.
- The VM was not wasting CPU. The hypervisor was taking it away.
- Interrupted requests (about 380-490 per run) are not errors.

## Capacity guidance
- At a 60s ping interval, monitors is about requests/second times 60. 65 requests/second is about 3,900 monitors.
- A safe working level on this VM is about **50 requests/second, about 3,000 monitors** (roughly 75% of the failure onset).
- To measure the real application limit, repeat the test on a larger shape with the same scripts.

## Capacity formula: users before a second VM
Heartbeat load is monitors divided by ping interval, so users follow from requests/second.

```
Safe RPS   = 0.75 × 65               ≈ 50 req/s   (75% of the failure onset)
Users_max  = Safe RPS × T ÷ M                     (T = ping interval in seconds, M = monitors per user)
Servers    = ceil( Σ(monitors_i ÷ T_i) ÷ 50 )     (mixed intervals)
```

With **1 monitor per user (M = 1)** and a 60s interval: 50 × 60 = **3,000 users** on the current staging VM before a second VM is needed.

With **every user at the legacy 5-monitor limit (M = 5)** and a 60s interval: 50 × 60 ÷ 5 = **600 users** (3,000 monitors) before a second VM is needed. The monitor count is the same either way, only the number of users changes. Without the margin (65 req/s) it is 780 users.

With **every user at the 100-monitor limit (M = 100)** and a 60s interval: 50 × 60 ÷ 100 = **30 users** before a second VM is needed.

| Ping interval (T) | Max users (M = 1) | Max users (M = 5) | Max users (M = 100) |
|---|---|---|---|
| 60s | 3,000 | 600 | 30 |
| 300s | 15,000 | 3,000 | 150 |
| 600s | 30,000 | 6,000 | 300 |

- **Add a VM when** total monitors ÷ T approaches about 50 req/s. Read the live rate from Prometheus.
- **Without the margin** (65 req/s) the 60s figure is 3,900 users. The 75% margin is a chosen value, not a measured one.
- **Assumptions:** every monitor pings at the same interval, and heartbeat traffic is the only load. Dashboard and login traffic were not tested.
- **Scope:** the 65 req/s figure is for the free-tier `VM.Standard.E2.1.Micro` only. Rerun k6 on any new shape and replace it.
- **Reading the counts:** the 17k nginx log lines are both runs combined, not a peak rate. The real failures were 174 `504`s.

## Validation run at 50 req/s
Same script with `MAX_RPS=50` (45 min ramp, peak 50 req/s in the final stage). **It passed with no abort.**

| | Runs 1-2 (`MAX_RPS=1500`) | Validation run (`MAX_RPS=50`) |
|---|---|---|
| Peak rate reached | about 74-77 req/s (aborted) | 50 req/s (finished all 45 min) |
| Failed requests | 83-91 (over 1%), all `504` | **0 of 56,635 (0.00%)** |
| Checks passed | not recorded | 100% (113,270 of 113,270) |
| p95 latency | over 8s (abort threshold) | **4.76s** (max 5.07s) |
| Outcome | timeouts, CPU steal 25-62% | healthy |

- **Latency matches the server's built-in 0-5s jitter** (avg 2.5s, max about 5s). Nothing waited longer than the jitter, so nothing was queueing.
- **`dropped_iterations: 64`** (0.11% of 56,699 planned): k6 had no free worker for those and never sent them. They are not server failures, and k6 peaked at 139 of 250 allowed workers.
- **Connections were reused** (TLS handshake time about 0). Clients that open a new connection per ping would cost more CPU.

**Result for this VM (`VM.Standard.E2.1.Micro`), 60s ping interval:** 50 req/s is safe, which supports about **3,000 users at 1 monitor each, 600 at 5 each, and 30 at 100 each** before a second VM is needed.
