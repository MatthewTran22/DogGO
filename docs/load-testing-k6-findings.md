# k6 Breakpoint Test: Staging Findings

## Summary
- **Why this test exists:** we want to load test the server to find how many users it can support before we need to add another server to distribute the load.
- Server starts timing out heartbeats at roughly **65-70 requests/second**, about 3 minutes into the ramp. k6 aborted at about **74-77 requests/second** because more than 1% of requests had failed.
- The failures were **`504` gateway timeouts**: nginx waited its 10s limit for `watchemgo` and gave up.
- The cause looks like **CPU throttling by Oracle**, not the app, memory, or the database. The staging VM is the free-tier `VM.Standard.E2.1.Micro` shape (1GB RAM, a small share of one core). Under load the hypervisor held the VM back for 25-62% of the time (steal time). Later per-second captures showed short freezes with steal peaking at 73-76% (see "Host CPU steal").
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

## CPU consumption by area
**Question:** which part of the stack uses the most CPU on the VM? Measured by sampling `docker stats` every ~2s on the VM (and `vmstat -t 1` for host steal) while k6 ran.

**How to read the numbers**
- `docker stats` counts one core as 100%. `nproc` reports **2 cores** on this VM, so every figure below is divided by 2 to give a **share of the whole VM**. Example: Postgres at 42.84% of one core is about 21% of the VM.
- "Peak" is the single highest sample, not a sustained level. "Avg" is the mean over the whole capture window.
- Only the containers are measured. Anything outside Docker (the host, k6 if it shares the VM) is not in these tables.

### At about 50 req/s (healthy run, 12 min window)
| Area | Peak CPU (% of one core) | Peak CPU (% of VM) |
|---|---|---|
| **postgres** | 42.84% | **about 21%** |
| nginx | 12.58% | about 6% |
| watchemgo | 12.41% | about 6% |
| alertworker | 9.96% | about 5% |
| redis | 6.35% | about 3% |
| load-testing-db-duplicate (unused leftover) | 1.29% | about 1% |
| stalechecker | 0.09% | about 0% |

- **Postgres is the largest CPU consumer at 50 req/s**, peaking at about 21% of the VM. nginx and watchemgo are next at about 6% each.
- **No failures:** nginx returned 30,002 `200`s (about 42 req/s averaged over the window) with 0 `504`s and 0 `499`s.
- **Postgres active connections peaked at 6** (19 in the failing run).
- The two `vmstat` rows printed for this run showed 3% and 8% steal and 85-87% idle. They were not verified maximums.

### At the breakpoint (ramp to failure)
`breakpoint.js` with no cap. k6 stopped at 3m23s at about **74 req/s** with **1.28% failed** (105 of 8,142), at 17:06:07 -08:00 (01:06:07 UTC). Third run in a row to stop in the 74-77 req/s range.

| Area | Avg CPU (% of VM) | Peak CPU (% of VM) |
|---|---|---|
| nginx | 3.4% | 17.2% |
| **postgres** | 2.1% | **32.7%** (65.46% of one core) |
| watchemgo | 1.1% | 3.7% |
| alertworker | 0.6% | 3.4% |
| redis | 0.3% | 0.7% |
| load-testing-db-duplicate (unused leftover) | 0.0% | 0.4% |
| stalechecker | 0.0% | 0.1% |

- **nginx is highest on average** (steady work on every request). **Postgres is highest at the peak** (bursty). All containers together averaged roughly 7-8% of the VM.
- Averages cover the whole logger window, which started before and ended after the 3.5-minute test, so they are diluted. The peaks are the more telling numbers.
- **Postgres's peak and the host steal peak fell in the same second: 01:04:17 UTC.** Postgres read 65.46% of one core while `vmstat` showed **76% steal**. That is about 1m50s before k6 aborted, which by the ramp schedule was roughly 40 req/s (k6's start time is inferred from its 3m23s run time). This does not show which caused which.
- An earlier capture (started 23:09:19) showed the same pattern: steal peaked at 76% (23:12:31, about 3 min in), averaged 7.2%, idle fell to 1% and the run queue reached 17. Its averages were postgres 5.8%, nginx 4.5%, watchemgo 1.6%, alertworker 0.6%, redis 0.4% (% of VM). Its Postgres peak read 234.7% of the VM, which is impossible, so it is discarded.

### Whole-VM view (`vmstat`, earlier breakpoint run)
That run stopped at 3m31s (about 77 req/s, 1.22% failed, 107 of 8,710) at 00:54:14 UTC. Only `vmstat` was recorded, so there is no per-container data for it. The VM clock is UTC.

| Whole VM | Avg | Peak |
|---|---|---|
| Busy (100 - idle) | 11.6% | **97%** (at 00:53:17) |
| Your programs (user + sys) | 8.2% | 25% |
| Steal (CPU the host took) | 2.5% | **73%** |

Per second around the peak:

| Time (UTC) | Run queue | Idle | Steal |
|---|---|---|---|
| 00:53:15 | 1 | 83% | 4% |
| 00:53:16 | 12 | 72% | 11% |
| **00:53:17** | **28** | **3%** | **73%** |
| 00:53:18 | 0 | 70% | 14% |
| 00:53:19 | 0 | 83% | 2% |

- **The VM froze for about 1-2 seconds, then recovered.** Before it, the VM was about 85% idle with 1-3% steal at roughly 60 req/s, so the programs were not overloaded. The programs' own peak was only 25%. The other roughly 73 points of the 97% were CPU the host took away, which belongs to no container.
- Smaller steal blips followed (8% at 00:53:25, 20% at 00:53:29), so the host takes CPU in short bursts.
- The freeze was about 57 seconds before k6 aborted. Requests that are in flight or arrive during a freeze wait. On top of the app's 0-5s jitter, some pass nginx's 10s limit and return `504`. One freeze may not explain all 107 failures, and the failures were not matched to specific seconds.
- Two calmer recordings of about 4 minutes each (not tied to a specific rate) showed busy avg 9.6% and 11.1%, busy peak 32% and 42%, steal peak 14% and 22%.

### Host CPU steal
**What steal is:** the VM is a slice of a larger physical machine that is shared with other VMs. Steal (`st` in `vmstat`) is time the VM was ready to run but the host ran something else instead. It is not CPU used by any container.

| | At the breakpoint |
|---|---|
| Largest container peak | **Postgres, 32.7% of the VM** (65.46% of one core) |
| Host steal peak | **76%** (73% in the other captured freeze) |
| When | Same second, 01:04:17 UTC |

- The containers used a small share of the VM, while the host took most of the rest for 1-2 seconds. Requests stalled during those moments and some timed out.
- **What is not known:** what the host ran instead, and whether the shape is capped or other VMs on the same machine are busy. That cannot be seen from inside the VM. Testing steal on an idle VM (is it near 0?) and under a short CPU burn (does it climb?) would separate the two.
- Steal is a **separate cause of failure from Postgres**. Postgres being the largest container does not mean it caused the failures.

### What this shows
- At the safe 50 req/s level the VM has plenty of CPU headroom, and Postgres is the heaviest area.
- No area is close to saturating the VM at 50 req/s.
- At the breakpoint, the containers still used only a small share of the VM. The failures came together with short freezes where the host took 73-76% of the CPU. This supports the throttling explanation below.
- Postgres is the largest consumer at the peak and nginx on average, but neither is what pushes the VM over. No container accounts for the steal.

### Limits of these figures
- **Peaks are single samples.** The 234.7% Postgres reading is almost certainly a bad sample taken while the VM was stalled. Do not quote it. `docker stats` can read oddly during a stall, so the Postgres reading at the same second as the 76% steal may be affected too.
- **The 50 req/s figures are peaks, not averages.** The average over the last 10 minutes of the run was not captured.
- **The second-by-second view covers one freeze in one run.** Failures were not matched to freezes, and whether load triggers the freezes or the host does it regardless was not tested (an idle-VM recording would show this).
- **Times assume the k6 server and the VM clocks agree.** The VM is UTC and k6 logs -08:00.
- **Unexplained failures at 50 req/s.** A separate "steady" 50 req/s k6 run (stopped by hand at 4m43s, script not in this repo) showed 2.44% failed (343 of 14,009), while the matching `vmstat` recording averaged about 10% busy (not verified to be the same window). Its slowest connection setup took 19.68s. This conflicts with the clean validation run above and is not explained.
- `nproc` reports 2 cores, but the shape is a fraction of an OCPU (see Root cause), so "% of VM" is relative to 2 cores that the hypervisor can take time away from.
- One VM, and only a few runs.

## Conclusion
- The staging VM (`VM.Standard.E2.1.Micro`, similar to prod) starts failing at about 65-70 req/s and handled 50 req/s with no failures.
- Safe working level: **50 req/s**, about **3,000 users** at 1 monitor each and a 60s ping interval before a second VM is needed (600 at 5 monitors, 30 at 100).
- Likely cause of the ceiling is CPU throttling on the small VM shape (inferred, not proven). Tested on this one server only, so the figures carry over to prod only if its shape matches.
- Biggest CPU consumer at 50 req/s is **Postgres** (about 21% of the VM at peak), ahead of nginx and watchemgo (about 6% each). See "CPU consumption by area".
- At the breakpoint the failures line up with short host-steal freezes (73-76%), not with the containers using their CPU. Matching `504` timestamps to freezes would confirm it.
- Next steps: capture the average CPU over a steady 50 req/s soak (only peaks were recorded), match `504` times to steal spikes, investigate the 2.44% failures in the steady 50 req/s run, and retest on a larger shape.
