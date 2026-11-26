# Heartbeat capacity: results

Run `remote-2026-11-23T23-55-01.832Z`: 100 capacity trials over 48.9 hours
(2026-11-23 23:56 to 2026-11-26 00:48 UTC), using the two-server harness in
this folder ([README.md](README.md)).

## Summary

| Metric | Result (n = 100 trials) |
|---|---|
| Max sustainable rate | **232.9 RPS** mean, 233.5 median, sd 27.6, range 163–268 |
| Lowest failing rate | 240.5 RPS mean, 240.0 median, sd 28.7, range 168–280 |
| p95 at the max sustainable rate | 4 ms median (worst trial 375 ms) |
| Trials that found a limit | 100 of 100 |

"Max sustainable" means a 2-minute hold with no failed requests and p95 under
1 s. These numbers apply to this workload and sizing, not to production in
general.

## Setup

```mermaid
flowchart LR
  subgraph DB["DB server"]
    k6["k6 load generator"]
    pg[("PostgreSQL 17<br/>1 CPU, 2 GB")]
    prom["Prometheus"] --> graf["Grafana"]
  end

  subgraph APP["APP server"]
    subgraph n1["node1"]
      ng1["nginx/OpenResty<br/>rate limit"] --> api1["API<br/>1 CPU, 2 GB"]
      ng1 <--> r1[("Redis")]
    end
    subgraph n2["node2"]
      ng2["nginx/OpenResty<br/>rate limit"] --> api2["API<br/>1 CPU, 2 GB"]
      ng2 <--> r2[("Redis")]
    end
  end

  mac["Laptop<br/>start, status, collect"]

  k6 -- "POST /api/heartbeat" --> ng1
  k6 -- "POST /api/heartbeat" --> ng2
  api1 -- SQL --> pg
  api2 -- SQL --> pg
  k6 -. results .-> prom
  prom -. scrape metrics .-> n1
  prom -. scrape metrics .-> n2
  mac -. SSH .-> DB
  mac -. SSH .-> APP
```

Solid lines carry test traffic. Dotted lines are monitoring and control,
never in the request path.

| Component | Server | Resources |
|---|---|---|
| API `node1`, `node2` (staging image), each with nginx/OpenResty and Redis | APP | each API: 1 CPU, 2 GB |
| PostgreSQL 17 | DB | 1 CPU, 2 GB |
| k6 2.4.0, Prometheus, Grafana | DB | uncapped |

- Traffic runs over the servers' own network. No laptop, VPN or tunnel is in
  the path.
- Each request is `POST /api/heartbeat` on a new TCP connection, split
  across both nodes.
- 9,000 seeded monitors at a 60/min per-key limit, so there were no 429s.
- stalechecker and alertworker were not deployed.
- The stacks were not restarted between trials.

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
successful requests.

| Failure reason | Phases |
|---|---|
| p95 over 1 s | 99 |
| Overloaded (slow responses, skipped requests) | 45 |
| At least one failed request | 19 |

## Findings

### 1. Stability over time

Average max sustainable rate for each block of 10 trials:

| Trials | 1–10 | 11–20 | 21–30 | 31–40 | 41–50 | 51–60 | 61–70 | 71–80 | 81–90 | 91–100 |
|---|---|---|---|---|---|---|---|---|---|---|
| RPS | 232.0 | 234.3 | 237.9 | 245.3 | 216.2 | 221.8 | 247.8 | 228.9 | 228.6 | 236.4 |

- No trend over time (correlation −0.02), after about 11 million heartbeats
  per node.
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

- Trials with a slower `RecordHeartbeat` found lower capacity (correlation
  −0.71). Its mean ranged from 10 to 54 ms.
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

- Only the heartbeat path was tested; workers in production would compete
  for database CPU.
- The results are for a 1-CPU database and shouldn't be scaled linearly.
- New connections per request are a worst case; clients that reuse
  connections would add less load.
- Each result has ±5% resolution, for a 2-minute hold.

## Next steps

1. Test a cheaper readiness gate (a shared advisory lock or a cached check)
   against this baseline.
2. Confirm the MultiXact cause with `pg_stat_slru` and wait-event sampling.
3. Add checkpoint and autovacuum activity to each snapshot, to explain the
   variation between trials.
4. Add per-container CPU to each snapshot.

## Data

Raw results are in `results/remote-2026-11-23T23-55-01.832Z/` on the
collecting machine (gitignored, 858 MB):
- `capacity.json`: the summary and each trial's result
- `phases.jsonl`: one line per phase
- `sNNN/`: per-trial query statistics, table sizes, PostgreSQL log and node
  metrics
- `node1/`, `node2/`: container logs and state

Reproduce with `RUNS=100 node loadtest/run-k6.mjs --setup`.
