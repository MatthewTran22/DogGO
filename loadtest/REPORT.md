# Heartbeat capacity: results

Run `remote-2026-11-23T23-55-01.832Z`: 100 capacity trials over 48.9 hours
(2026-11-23 23:56 to 2026-11-26 00:48 UTC) on two servers.

## Summary

| Metric | Result (n = 100 trials) |
|---|---|
| Max sustainable rate | **232.9 RPS** mean, 233.5 median, sd 27.6, range 163–268 |
| Lowest failing rate | 240.5 RPS mean, 240.0 median, sd 28.7, range 168–280 |
| p95 at the max sustainable rate | 4 ms median (worst trial 375 ms) |
| Trials that found a limit | 100 of 100 |

![Max sustainable RPS for each of the 100 trials, mean 232.9](capacity-per-trial.svg)

"Max sustainable" means a 2-minute hold with no failed requests and p95 under
1 s. The p95 above is measured during that hold only; the query times in the
findings cover each whole trial, overload included. These numbers apply to
this workload and sizing, not to production in general.

## Setup

![Test setup: k6 on the DB server sends heartbeats to node1 and node2 on the APP server, whose APIs write to PostgreSQL on the DB server](setup-diagram.svg)

The APIs run the staging image; k6 is version 2.4.0.

- Each request opens a new TCP connection, like real heartbeat clients (a
  cron job running `curl` starts fresh every ping). The test uses plain HTTP,
  so nginx's TLS handshake, which production clients also pay, is not
  included.
- 9,000 seeded monitors at a 60/min per-key limit, so there were no 429s.
- stalechecker and alertworker were not deployed.
- Nothing was restarted between trials.

## Method

Each trial:

1. Ramps from 10 RPS, adding 25% per minute until the first failure.
2. Holds fixed rates for 2 minutes each, starting 20% below the failing rate
   and stepping down until one passes.
3. Bisects until the passing and failing rates are within 5%.

On average a trial took 27.7 minutes and 5.4 holds.

A phase fails on any failed request (error, non-200 or 10 s timeout), p95
over 1 s, or k6 skipping requests while responses are slow.

There were 643 phases in all: 380 passed and 263 failed, with 22.7 million
successful requests. Every ramp ends in a failure by design, so 100 of the
failures are ramps.

| Failure reason | Phases |
|---|---|
| Overloaded (slow responses, skipped requests) | 145 (100 ramps, 45 holds) |
| p95 over 1 s | 99 |
| At least one failed request | 19 |

## Findings

### 1. Stability over time

![Two panels over the 49-hour run: each trial's max sustainable RPS, and its average database time per heartbeat; the lowest-capacity trials line up with the slowest database times](capacity-vs-db.svg)

- No trend over time (correlation −0.02), after about 11 million heartbeats
  per node.
- Single trials swing between 163 and 268 RPS. The 9 trials below 200 RPS
  fall between trials 1 and 71, not at the end.
- No container restarted or ran out of memory.

### 2. Failure point

- The lowest failing rate is only about 8 RPS (3%) above the max sustainable
  rate.
- Latency jumps from milliseconds to seconds. In trial 100, 222 RPS passed
  (p95 under 1 s) and 228 RPS failed (p95 2,469 ms).
- There is little warning before failure, so leave headroom below the
  measured maximum.

### 3. Bottleneck

- The readiness gate takes a median 89% of `RecordHeartbeat`'s database time
  (range 84–95%).
- The gate's `FOR KEY SHARE` lock on `monitoring_runtime` alone is 39% of all
  statement time (range 34–44%).
- There were no lock waits in any trial, so heartbeats are not queuing. The
  likely cost is MultiXact bookkeeping for the shared row lock; this is
  unconfirmed.

### 4. Variation between trials

- Trials where the database ran slower found lower capacity (correlation
  −0.71; see the chart in Finding 1). "Slower" is the average time PostgreSQL spent on each heartbeat
  query over the whole trial, overload included: 10 ms in the fastest trial,
  54 ms in the slowest.
- That is database time, not the 4 ms p95 in the Summary, which is the
  response time clients saw during the passing hold only.
- Why the same query ran slower in some trials is not yet known (see Next
  steps).

### 5. Behavior under overload

- No monitoring gaps were recorded and no alerts were queued.
- `node1` held recovery leadership for the whole run with no failed renewals.
- `node2` logged 197 election retries that timed out against the busy
  database, with no effect.
- PostgreSQL's 1,525 `canceling statement` errors are timed-out requests
  being cancelled, not crashes.

## Limitations

- Each result has ±5% resolution, for a 2-minute hold.

## Next steps

1. Test a cheaper readiness gate (a shared advisory lock or a cached check)
   against this baseline.
2. Confirm the MultiXact cause with `pg_stat_slru` and wait-event sampling.
3. Add checkpoint and autovacuum activity to each snapshot, to explain the
   variation between trials.
4. Add per-container CPU to each snapshot.

## Data

The raw results (858 MB of logs, query statistics and per-trial snapshots)
are too large for the repository. They are not published; ask the test's
author for a copy. Every figure in this report comes from them.
