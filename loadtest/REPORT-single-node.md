# Heartbeat capacity: single node

Run `remote-2026-11-29T03-52-04.431Z`, server 4 side only: 46 capacity trials
over 23.1 hours (2026-11-29 03:54 to 2026-11-30 02:58 UTC). 50 were planned; the
run was stopped after 46 to meet a deadline.

## Summary

| Metric | Result |
|---|---|
| Max sustainable rate | **265.9 RPS** mean (95% CI 250.5–281.4), 263 median, sd 50.5, range 210–412 (41 trials) |
| Lowest failing rate | 273.2 RPS mean, 270 median, sd 51.8, range 216–423 |
| Trials at the load generator's ceiling | 5 held 423 RPS without failing, so their true maximum is higher |
| p95 at the max sustainable rate | 3.9 ms median (worst trial 552 ms) |
| Two-node result, for comparison | 232.9 RPS mean (95% CI 227.5–238.3), 100 trials |

![Max sustainable RPS for each of the 46 trials, mean 265.9; five trials held the 423 RPS ceiling](capacity-per-trial-single-node.svg)

"Max sustainable" means a 2-minute hold with no failed requests and p95 under
1 s. The p95 above is measured during that hold only; the query times in the
findings cover each whole trial, overload included. The 5 ceiling trials are
not averaged; counting them as 423 gives a lower-bound mean of 283.0 RPS. These
numbers apply to this workload and sizing, not to production in general.

## Setup

![Test setup: k6 on the DB server sends heartbeats across the server network to node1 on the APP server, whose API writes to its own PostgreSQL on the APP server](setup-diagram-single-node.svg)

The API runs the staging image; k6 is version 2.4.0.

- One API node and its own PostgreSQL, both on server 4, each capped at 1 CPU
  and 2 GB. k6 runs on server 5, so requests cross the server network.
- Each request opens a new TCP connection, like real heartbeat clients. The
  test uses plain HTTP, so nginx's TLS handshake is not included.
- 9,000 seeded monitors at a 60/min per-key limit, so there were no 429s.
- stalechecker and alertworker were not deployed.
- Nothing was restarted between trials.

## Method

Same method as the two-node test. Each trial:

1. Ramps from 10 RPS, adding 25% per minute until the first failure.
2. Holds fixed rates for 2 minutes each, starting 20% below the failing rate
   and stepping down until one passes.
3. Bisects until the passing and failing rates are within 5%.

On average a trial took 29.1 minutes and 5.8 holds.

A phase fails on any failed request (error, non-200 or 10 s timeout), p95
over 1 s, or k6 skipping requests while responses are slow.

There were 311 phases in all: 187 passed and 124 failed, with 13.1 million
successful requests. 18 of the 46 ramps reached the load generator's 423 RPS
ceiling without failing; the other 28 ended in a failure by design.

| Failure reason | Phases |
|---|---|
| At least one failed request | 86 (20 ramps, 66 holds) |
| p95 over 1 s | 26 (7 ramps, 19 holds) |
| Overloaded (slow responses, skipped requests) | 12 (1 ramp, 11 holds) |

## Findings

### 1. Stability over time

- No trend over time (correlation −0.09), after 13.1 million heartbeats.
- Single trials swing between 210 and 412 RPS; no trial fell below 200.
- No container restarted or ran out of memory.

### 2. Failure point

- The lowest failing rate is only about 7 RPS (3%) above the max sustainable
  rate, the same cliff as with two nodes.
- In trial 46, 263 RPS passed and 270 RPS failed with p95 6,747 ms.
- There is little warning before failure, so leave headroom below the
  measured maximum.

### 3. Bottleneck

- The readiness gate takes a median 86% of `RecordHeartbeat`'s database time
  (range 39–90%).
- The gate's `FOR KEY SHARE` lock on `monitoring_runtime` alone is a median 41%
  of all statement time (range 8–44%).
- There were no lock waits in any trial, so heartbeats are not queuing.

### 4. Variation between trials

- The average database time per heartbeat query largely set each trial's max sustainable RPS (correlation −0.85).
- The slowest trial (19 ms) held 210 RPS; the fastest that found a limit (2.6 ms) held 329 RPS.
- The 5 ceiling trials ran at 0.6–2.8 ms, so in those trials the database never became the limit.

### 5. Behavior under overload

- No monitoring gaps were recorded and no alerts were queued.
- `node1` held recovery leadership for the whole run with no failed checkpoints.
- PostgreSQL's 526 `canceling statement` errors are timed-out requests being
  cancelled, not crashes.

### 6. Compared with two nodes

- One node sustained 265.9 RPS against two nodes' 232.9, about 14% more, with
  non-overlapping confidence intervals.
- One node opens at most 25 database connections against two nodes' 50. Under
  overload both pools fill, so twice as many sessions hold the gate's shared
  row lock at once.
- The setups also differ in where PostgreSQL ran: on the API's own server here,
  across the network for two nodes. Part of the difference may come from that.

## Limitations

- Each result has ±5% resolution, for a 2-minute hold.
- 5 trials reached the load generator's 423 RPS ceiling (one new connection per
  request to one port), so the mean understates the true capacity.
- 46 of 50 planned trials ran.

## Next steps

1. Remove the readiness gate from the heartbeat path (#129) and rerun.
2. Raise the load generator ceiling by spreading load over several nginx ports.
3. Add checkpoint and autovacuum activity to each snapshot, to explain the
   variation between trials.

## Data

The raw results (192 MB of logs, query statistics and per-trial snapshots)
are too large for the repository. They are not published; ask the test's
author for a copy. Every figure in this report comes from them.
