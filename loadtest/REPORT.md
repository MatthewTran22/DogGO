# Heartbeat capacity: results

Run `remote-2026-11-23T23-55-01.832Z`: 100 repeated capacity searches over
48.9 hours (2026-11-23 23:56 to 2026-11-26 00:48 UTC), using the two-server
harness in this folder (see [README.md](README.md) for how it works).

## Summary

| Metric | Result (n = 100 searches) |
|---|---|
| Max sustainable rate | **232.9 RPS** mean, 233.5 median, sd 27.6, range 163–268 |
| Lowest failing rate | 240.5 RPS mean, 240.0 median, sd 28.7, range 168–280 |
| p95 at the max sustainable rate | 4 ms median (worst search 375 ms) |
| Searches that found a limit | 100 of 100 (none inconclusive, none failed) |

"Max sustainable" means a 2-minute hold at a fixed rate with no failed requests
and a p95 under 1 second. These numbers apply to this workload and this
sizing. They are not a guaranteed production limit.

The database is the limit, not the API. Most of each heartbeat's database
time goes to the shared readiness-gate lock. When the system is overloaded,
heartbeats slow down and some time out, but monitoring state stays correct.

## Setup

| Component | Placement | Resources |
|---|---|---|
| API `node1`, `node2` (staging image, each with nginx/OpenResty and Redis) | APP server | each API capped at 1 CPU, 2 GB |
| PostgreSQL 17 | DB server | 1 CPU, 2 GB |
| k6 2.4.0 (load generator), Prometheus, Grafana | DB server | uncapped |

- **Network:** k6 reaches nginx and the APIs reach PostgreSQL over the
  servers' own network. No laptop, VPN or SSH tunnel is in the path.
- **Requests:** each heartbeat is `POST /api/heartbeat` on a new TCP
  connection, like a cron job running `curl`. The load is split across both
  nodes.
- **Data:** 9,000 seeded monitors with distinct keys. The per-key rate limit
  is 60/min, so the limiter never caused a 429. The ceiling the setup could
  test was 846 RPS, set by client ports.
- **Not deployed:** stalechecker and alertworker. The test measures only the
  heartbeat path.
- **No restarts:** the stacks stayed up across all 100 searches. Later
  searches ran on a warm system with more stored history.

## Method

Each search works in three steps:

1. **Open ramp:** starts at 10 RPS and grows 25% per minute until the first
   failure.
2. **Holds:** after a 20-second cooldown, it holds a fixed rate for 2 minutes.
   It starts 20% below the failing rate and steps down until a hold passes.
3. **Bisection:** it narrows the gap between the passing and failing rates
   until they are within 5%.

On average a search took 27.7 minutes and 5.4 holds. There was a 60-second
gap between searches.

A phase fails when any of these happen:
- a request fails (an error, a non-200 response, or the 10 s timeout),
- p95 is over 1,000 ms, or
- k6 has to skip requests while responses are slow, which means the system
  could not keep up.

The search reports a result as inconclusive only when k6 skips requests while
responses are still fast, because that means the load generator itself fell
behind. That never happened in this run.

Across all phases there were 643 phases in total: 380 passed and 263 failed.
In total, k6 completed 22.7 million successful requests. The failed phases
broke down like this:

| Failure reason | Phases |
|---|---|
| p95 over 1 s | 99 |
| Overloaded (slow responses and skipped requests) | 45 |
| At least one failed request | 19 |

## Findings

### 1. Capacity stayed steady for two days

Average max sustainable rate for each block of 10 searches:

| Searches | 1–10 | 11–20 | 21–30 | 31–40 | 41–50 | 51–60 | 61–70 | 71–80 | 81–90 | 91–100 |
|---|---|---|---|---|---|---|---|---|---|---|
| RPS | 232.0 | 234.3 | 237.9 | 245.3 | 216.2 | 221.8 | 247.8 | 228.9 | 228.6 | 236.4 |

- **No trend:** the correlation with search number is −0.02. The system did
  not degrade after about 11 million heartbeats per node or with growing
  history.
- **No container problems:** none of the six containers restarted or ran
  out of memory, and all of them exited cleanly at teardown.

### 2. Failure is a cliff, not gradual degradation

- **Small gap:** on average, the highest passing rate was only about 8 RPS
  (3%) below the lowest failing rate.
- **Fast until it isn't:** at the max sustainable rate, the median p95 is
  4 ms. A few percent higher, p95 jumps into the seconds. For example, in the
  final search 222 RPS passed, while 228 RPS failed with p95 2,469 ms.
- **For operators:** there is almost no warning zone, so plan capacity with
  headroom below the measured maximum. Database CPU is a better alert signal
  than API latency.

### 3. The database is the bottleneck, specifically the readiness-gate lock

- **The gate dominates:** in every search's `pg_stat_statements` snapshot,
  the readiness gate accounts for a **median 89%** of `RecordHeartbeat`'s
  database time (range 84–95%). That is the `FOR KEY SHARE` lock on the single
  `monitoring_runtime` row plus the readiness check.
- **Most time is spent on the lock:** the shared-lock statement by itself
  takes 34–44% of all statement time (median 39%). The heartbeat's own monitor update
  takes most of the rest.
- **No queueing:** there were zero lock waits in 100 searches
  (`log_lock_waits` with `deadlock_timeout=100ms`). Heartbeats are not queuing
  behind each other. The cost is the overhead of many sessions sharing a lock
  on one row. Postgres tracks that with MultiXact bookkeeping, which fits the
  data but has not been confirmed directly.
- **The earlier single-search run showed the same picture:**
  - PostgreSQL was CPU-throttled at its 1-CPU cap (960 throttled periods,
    about 9.4 minutes).
  - Each API used about 0.12 of a CPU.
  - At light load the same gate statement took 0.06 ms; at the cliff it took
    17.5 ms.

### 4. Most of the run-to-run spread comes from the database

- **Database speed predicts capacity:** the max sustainable rate ranged from
  163 to 268 RPS. Searches where `RecordHeartbeat` was slower found lower
  capacity (correlation −0.71). Its mean ranged from 10 ms to 54 ms per search.
  The number of slow statements logged per search correlates the same way
  (−0.71).
- **The ramp doesn't predict it:** where the ramp first failed (326–387 RPS)
  barely predicts the final result (−0.25). The spread is mainly the
  database's speed during that search, not search noise.
- **Cause not found:** what makes some searches slower is not identified.
  Dead rows in `monitors` do not explain it. Checkpoint or autovacuum timing
  is a possible cause that has not been checked.
- **Resolution:** each result can be up to 5% off, because bisection stops
  once the passing and failing rates are within 5%.

### 5. Overload stays safe: no false gaps or alerts

Repeated overload holds pushed the database to its cliff, and monitoring
state stayed correct:

- **No false gaps:** `monitoring_gaps` stayed at 0 rows, so the system never
  recorded a monitoring gap.
- **No false alerts:** `alert_queue` stayed empty.
- **Leader kept its lease:** `node1` held recovery leadership from start to
  teardown and never logged a failed renewal or a release.
- **Follower attempts timed out harmlessly:** `node2` logged 197 timed-out
  election attempts (`Coverage checkpoint failed: context deadline
  exceeded`). That is the follower's 5-second retry timing out against an
  overloaded database, and it had no effect.
- **Leadership moved only at teardown:** `node2` took over only once `node1`
  was stopped.
- **Timeouts were cancellations, not crashes:** PostgreSQL logged 1,525
  `canceling statement due to user request` errors. These are heartbeats
  whose request timed out, so the API cancelled the query. Nothing crashed.

### 6. When overloaded, health checks fail before heartbeats

The nginx and API logs cover only the last 19 hours of the run (see
Limitations). In that window:

| Event | node1 | node2 |
|---|---|---|
| Heartbeats `200` | 4,513,355 | 4,529,946 |
| Heartbeats where the client gave up (`499`) | 70,344 | 53,740 |
| `/health/ready` returning `503` after its 3 s timeout | 434 | 311 |

- **Client timeouts:** about 1.4% of heartbeats in that window ended with
  the client giving up. Every one of them fell inside a phase that failed (a ramp
  past the cliff, or a hold above capacity). The search runs those phases on
  purpose. None fell inside a passing hold.
- **Readiness failures:** both nodes' readiness probes failed in the same
  overloaded periods. Over the full run, the API logs show 4,414
  readiness-check timeouts across both nodes.
- **In production:** a load balancer would remove both nodes at once, since
  they share the overloaded database. So a readiness-based failover would not
  help, and it could turn slow responses into a full outage.

## Limitations

- **Workload:** only the heartbeat path was tested, with no service-message
  bodies, stalechecker or alertworker. The real system also has workers
  competing for the same database CPU.
- **Sizing:** one CPU for PostgreSQL and one per API. Results should not be
  scaled up linearly to larger machines.
- **Logs:** each container's log is capped at about 1 GB, so the nginx logs
  cover only the last 19 hours. The API logs, database statistics and
  per-search snapshots cover all 100 searches.
- **Connections:** every request opens a new TCP connection. Clients that
  reuse connections would put less load on the system.
- **Resolution:** a result is a rate demonstrated for a 2-minute hold, with
  ±5% resolution.

## Next steps

1. **Cheaper readiness gate:** test a cheaper option, such as a shared
   advisory lock or a cached readiness check, against this baseline. Recovery
   must still not overlap with heartbeats.
2. **Confirm the MultiXact explanation:** look at `pg_stat_slru` and
   wait-event sampling during a hold.
3. **Explain the spread:** record PostgreSQL checkpoint and autovacuum
   activity in each snapshot, and correlate it with each search's result.
4. **Record per-container CPU in each snapshot:** PostgreSQL, API, nginx and
   Redis.

## Data

The raw results are in `results/remote-2026-11-23T23-55-01.832Z/` on the
machine that collected them (gitignored, 858 MB):
- `capacity.json`: the summary and each search's result
- `phases.jsonl`: one line per phase
- `sNNN/`: per-search snapshots of query statistics, table sizes, the
  PostgreSQL log and node metrics
- `node1/`, `node2/`: container logs and state

To reproduce, run `RUNS=100 node loadtest/run-k6.mjs --setup` (see
[README.md](README.md)).
