# k6 Breakpoint Test: Staging Findings

## Summary
- **Why this test exists:** we want to load test the server to find how many users it can support before we need to add another server to distribute the load.
- Server starts timing out heartbeats at roughly **65-70 requests/second**, about 3 minutes into the ramp. k6 aborted at about **74-77 requests/second** because more than 1% of requests had failed.
- The failures were **`504` gateway timeouts**: nginx waited its 10s limit for `watchemgo` and gave up.
- The cause looks like **CPU throttling by Oracle**, not the app, memory, or the database. The staging VM is the free-tier `VM.Standard.E2.1.Micro` shape (1GB RAM, a small share of one core). Under load the hypervisor held the VM back for 25-62% of the time (steal time).
- This ceiling describes the smallest free-tier VM. A larger shape should handle more.

## About k6
- **What it is:** k6 is an open-source load testing tool. You write a short script that says what requests to send and how fast, and k6 sends them and reports how the server held up (errors, response times).
- **How we use it:** we made a k6 script for this test. It simulates real traffic by sending `POST /api/heartbeat` pings to staging, the same call real monitored servers make. It starts slow and ramps up the number of requests per second until the server starts failing.
- **What we learn:** the request rate where heartbeats start timing out. That tells us how many users can ping our endpoint concurrently before we need a second VM.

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

## Conclusion
- The staging VM (`VM.Standard.E2.1.Micro`, similar to prod) starts failing at about 65-70 req/s and handled 50 req/s with no failures.
- Safe working level: **50 req/s**, about **3,000 users** at 1 monitor each and a 60s ping interval before a second VM is needed (600 at 5 monitors, 30 at 100).
- Likely cause of the ceiling is CPU throttling on the small VM shape (inferred, not proven). Tested on this one server only, so the figures carry over to prod only if its shape matches.
- Next steps: capture server metrics during a steady 50 req/s soak, and retest on a larger shape.
