# Two-server heartbeat load test

Measures how much heartbeat load the API and database handle, sized like
production: each API node and PostgreSQL get 1 CPU and 2 GB RAM.

| Server | Runs |
|---|---|
| **APP** | two API stacks, `node1` and `node2` (API capped at 1 CPU / 2 GB, plus nginx with the Lua rate limiter, and Redis) |
| **DB** | PostgreSQL (1 CPU / 2 GB), the load generator (k6), Prometheus and Grafana |
| **Mac** | only starts things over SSH and collects results. It is never in the request or database path. |

k6 reaches nginx and the APIs reach PostgreSQL directly over the servers' own
network. No SSH tunnel, VPN or laptop sits between the load and the app, so a
result reflects the app and its database. Each request opens a new TCP
connection, like a cron job running `curl`.

The test runs as a background job on the DB server, so your Mac can sleep or
disconnect once it has started.

## Commands

From the repository root:

```sh
# Read-only preflight: SSH to both servers, cached images, ports, and which
# addresses the servers can reach each other on. Changes nothing.
node loadtest/run-k6.mjs --setup --check

# Deploy and prove a heartbeat through each node reaches the database, then tear down.
node loadtest/run-k6.mjs --setup --smoke-only

# Find the maximum sustainable rate. Returns once the job has started.
node loadtest/run-k6.mjs --setup

node loadtest/run-k6.mjs --status    # progress, any time
node loadtest/run-k6.mjs --collect   # after it ends: copy results here, tear down the APP stacks
node loadtest/run-k6.mjs --stop      # end early (then --collect)
node loadtest/run-k6.mjs --cancel    # stop + collect + tear down in one step
```

Add `--single-node` to any `--setup` command to deploy and test `node1` only.
The other commands read the layout from the job, so they never need it.

### Live dashboard

```sh
node loadtest/tunnel.mjs grafana <run-id>
```

This opens an SSH forward to the DB server and prints the Grafana URL
(`http://127.0.0.1:13100/...`). Prometheus is at `http://127.0.0.1:19190`.
Close the tunnel with Ctrl-C at any time. Prometheus keeps recording on the DB
server either way (30-day retention), so you can open the dashboard later and
still see the whole run. The dashboard shows k6's rate, failures, p95 and VUs,
plus each API node's CPU and memory, all on one dashboard.

## How the search finds the maximum (`capacity_job.py`, driving `breakpoint.js`)

1. **Open ramp:** starts at 10 RPS and grows 25% per minute until the first
   failed request.
2. **Holds:** after a 20-second cooldown, a fixed rate is held for 2 minutes,
   starting 20% below the failure and stepping down until a hold passes. Then it
   bisects between the passing and failing rates until they are within 5%.
3. **Result:** written to `capacity.json` and shown by `--status`. It gives the
   highest rate held without a single failure, and the lowest rate that failed.

Rules that keep the number honest:

- **A phase fails** when:
  - a request fails (a non-200 response, a transport error or a timeout), or
  - p95 latency is over **1,000 ms** (`P95_LIMIT_MS` in `capacity_job.py`), or
  - k6 had to skip requests because all its VUs were waiting on slow responses
    (p95 over the limit). That means the system could not keep up.

  So "max sustainable" means the highest rate held for 2 minutes with no errors
  and p95 under 1 s. The ramp's p95 covers the whole climb, so it may stop a bit
  past that point; each hold is checked precisely.
- **INCONCLUSIVE** is reserved for k6 skipping requests while responses are
  still fast. That means the load generator itself fell behind, which says
  nothing about the app, so no number is reported.
- **All 2,000 VUs exist before load starts,** so k6 never creates VUs mid-spike.
- **Ceiling:** the ramp never goes above the lower of two limits, each with 10% headroom:
  - **Keys:** what the seeded keys can carry under the per-key rate limiter
    (keys × `REMOTE_RATE_LIMIT` / 60). Above it, 429s would be the limiter, not
    capacity.
  - **Client ports:** what the load generator's TCP ports allow with a new
    connection per request (local port range ÷ 60 s TIME_WAIT × 2 targets; about
    846 RPS with Linux defaults).

  If the ramp and a hold at the ceiling both pass, the result is
  `ceiling_reached`: the app's real maximum is higher than this setup can test.

A typical search takes 20–40 minutes. The result is a rate demonstrated for
this workload and hold length, not a guaranteed production limit.

### Repeating the search for an average (`RUNS`)

```sh
RUNS=100 node loadtest/run-k6.mjs --setup
```

Or put `RUNS=100` in `.env`. The job runs the whole search
N times back to back, with a 60-second gap between searches. At about 30 minutes
each, 100 runs takes roughly 2 days; the Mac is not needed.

- **The average uses only searches that found a limit.** `capacity.json` reports
  the mean, median, range and standard deviation of the stable rate, the same
  for the failing rate, and how many searches ended `ceiling_reached` (a lower
  bound), inconclusive or failed. Those are counted, never averaged in.
- **Saved after every search,** along with each search's own result in
  `searches`. `--stop` on day 2 still leaves the average so far.
- **A search that breaks** (k6 crashes, or a node is briefly unreachable) is
  recorded as `failed` and the next one starts. Three in a row end the job, so a
  dead node cannot burn through the remaining searches.
- **Phase names carry the search number** (`s001-ramp`, `s042-hold-3`) in the
  logs, the summaries and the Grafana `phase` label. `--status` shows `Trial i of N`.
- **The API stacks keep running across all searches** (no restart in between),
  so later searches run against a warm system with more stored data.
- **Logs are capped:** each container keeps at most about 1 GB (5 × 200 MB), so
  for a long run `--collect` returns the most recent part of the nginx and API
  logs. k6 runs with `--quiet`. Prometheus keeps 30 days.

### Splitting trials across both servers (`--split`)

```sh
RUNS=100 node loadtest/run-k6.mjs --setup --check --split   # preflight first
RUNS=100 node loadtest/run-k6.mjs --setup --split
```

Two independent sides run at the same time, one per server, each with half of
`RUNS` (100 is 50 per side, about a day). `--status`, `--stop`, `--collect` and
`--cancel` work as before and cover both sides.

```
 SERVER 4 (APP)                          SERVER 5 (DB)
 side A: nginx -> API node1      <------  k6 A (side A's job)
         PostgreSQL A
 k6 B (side B's job)             ------>  side B: nginx -> API node1
                                                  PostgreSQL B
                                          Prometheus, Grafana
```

- **Each side** has its own PostgreSQL and two API nodes (`node1`, `node2`), or
  one with `--single-node`, with the usual limits (1 CPU / 2 GB each) and no
  core pinning. Both layouts are identical apart from the node count.
- **Each side's k6 runs on the other server,** so both sides' requests cross
  the server network (as in the baseline and in production), and each server
  runs exactly one load generator next to one stack.
- **Four proxy ports per side.** k6 opens a new connection per request, and
  each closed client port waits 60 s (TIME_WAIT) before it can reach the same
  destination again. nginx listens on four ports and k6 spreads requests over
  them, raising that ceiling from about 423 to about 1,690 RPS per side.
- **Names and ports:** side A is slot 1 (`~/doggo-k6-s1-node1`, `s1-db`, and
  its job in `~/doggo-k6-s1-job` on server 5); side B is slot 2 (its job in
  `~/doggo-k6-s2-job` on server 4). Ports are offset by slot × 1000, and
  PostgreSQL is at `DB_PORT` + slot × 1000 on its server's network address.
- **Each job queries its database over the network** (the password is kept in
  a private file beside the job and never collected). Each side's PostgreSQL
  keeps up to 10 GB of log, and `--collect` cuts it into per-trial
  `sNNN/postgres.log.gz` files. Collecting takes longer for that.
- **Results:** `results/<run-id>/side-a/` and `side-b/` each have the usual
  files, and the top-level `capacity.json` averages every trial from both
  sides, with each trial labelled by side.
- **Prometheus** also listens on server 5's network address during a split
  run, so k6 on server 4 can send it results (never on every interface).

An earlier `PARALLEL=N` mode ran several trials per server. They slowed each
other down (shared caches, memory bandwidth and disk) and underreported
capacity, so it was removed.

### Faster searches

The defaults are the standard method behind the published results: ramp from
10 RPS +25% per minute, 2-minute holds, within 5%, about 28 minutes per trial.
For a quicker run, override any of these (shell or `.env`):

| Setting | Default | Example |
|---|---|---|
| `START_RPS` | 10 | 100 |
| `GROWTH_PERCENT` | 25 | 50 |
| `STAGE_SECONDS` (length of each ramp step) | 60 | 30 |
| `HOLD_SECONDS` | 120 | 30 |
| `TOLERANCE` (percent) | 5 | 15 |
| `COOLDOWN_SECONDS` (between phases) | 20 | 5 |
| `GAP_SECONDS` (between trials) | 60 | 10 |

```sh
START_RPS=100 GROWTH_PERCENT=50 STAGE_SECONDS=30 HOLD_SECONDS=30 TOLERANCE=15 \
  COOLDOWN_SECONDS=5 GAP_SECONDS=10 RUNS=50 node loadtest/run-k6.mjs --setup --split
```

That example takes about 5 minutes per trial. Shorter holds are more lenient,
so results from different settings are not directly comparable. The settings
are recorded in each `capacity.json` (`search`).

## Results

The 100-trial two-node results are written up in [REPORT.md](REPORT.md).

`--setup` writes `run.log`. `--collect` adds everything else to
`results/<run-id>/` (gitignored). The run ID is also the Grafana/Prometheus
`testid`.

```text
results/remote-2026-11-23T22-00-00.000Z/
  run.log               setup console: preflight, discovery, deploy, smoke, job start
  job.log               the job's decisions and verdict
  status.json           final job state
  capacity.json         ramp: stable/failing RPS, status, ceiling and its reason
                        (RUNS > 1: averages, counts and every search's result)
  phases.jsonl          ramp: one line per ramp/hold phase
  <phase>-summary.json  k6 summary per phase
  <phase>.log           k6 console output per phase
  config.json           the job's settings (no keys or secrets)
  node1/ node2/
    api.log.gz nginx.log.gz redis.log.gz   timestamped logs, including shutdown
                        (nginx: every line except successful 200 access lines)
    containers.json     image, exit code, OOM flag, health (environment omitted)
    metrics-api.txt metrics-nginx.txt      final /metrics scrape before stopping
  db/
    pg-statements.csv   per-query calls and mean/max/stddev ms (pg_stat_statements)
    postgres.log.gz     statements and lock waits of 100 ms or more, tagged node1/node2
```

To locate a slow request, compare its nginx `rt=` (total) with `urt=` (time
waiting on the API), then check `db/postgres.log.gz` at that time. Query
statistics are reset just before load, so they cover the k6 traffic only. They
contain query shapes (`$1`), never parameter values or API keys.

## Configuration

Two files, both gitignored:

- **`.env`** (copy from `.env.example`): the database name, user and password,
  `DB_PORT` and `REMOTE_RATE_LIMIT`, plus the run settings `REQUEST_TIMEOUT` and
  `RUNS`. A shell variable with the same name overrides a run setting for one run.
- **`.env.ssh`** (copy from `.env.ssh.example`): the SSH logins for the `APP_*`
  and `DB_*` servers. Use whichever hostnames reach them from where you are.

The job chooses every rate, VU count and duration itself.

**No IP addresses are configured.** On each `--setup`, the runner lists both
servers' addresses (skipping loopback, Docker and VPN interfaces) and tests
real TCP connections in both directions with short-lived listeners. It uses a
working pair, preferring two addresses on the same subnet, and prints it
(`Server network: APP … <-> DB …`). If no pair works it stops before deploying
anything. PostgreSQL is published only on the chosen DB address. Prometheus and
Grafana listen on the DB server's loopback only.

Images are pinned in `remote-stack.mjs`, and the runner never pulls them. Each
server must already have them cached:
- **APP:** the backend and nginx images, and `redis:7-alpine`.
- **DB:** `postgres:17-alpine`, `grafana/k6:2.4.0`, `prom/prometheus:v3.5.0` and
  `grafana/grafana:12.1.1`.

`--check` reports anything missing. To test a new staging build, update the
backend tag in `remote-stack.mjs` and pull that image on the APP server.

## What stays running

- **DB server:** PostgreSQL (data persists across runs; seeding is additive),
  Prometheus and Grafana stay up between runs. Each job keeps its folder under
  `~/doggo-k6-db/jobs/`.
- **APP server:** the two API stacks run from `--setup` until `--collect`.
  Teardown stops and removes only the runner's own containers, verified by
  Compose labels, and never images, volumes or anything else.

Everything the runner creates lives in `~/doggo-k6-node1`, `~/doggo-k6-node2`,
`~/doggo-k6-db` and `~/doggo-k6-monitoring`. Each holds an ownership marker,
and the runner refuses to touch a folder without one.

## Tests

```sh
cd loadtest
node --test
python3 -m unittest test_remote_run test_capacity_job
```

These use fake Docker, SSH and k6, and documentation-range addresses
(`192.0.2.x`, `198.51.100.x`, `203.0.113.x`). Nothing touches the servers.

## History

The earlier setup ran PostgreSQL on the Mac and reached it through reverse SSH
tunnels. Individual connections through that path stalled for about 10 seconds
while Postgres showed nothing slow, and k6 on the Mac fell behind at around 120
RPS while the servers answered within 90 ms. Both made capacity results
meaningless, so that setup was retired (its files are not part of the repository).
An earlier local two-API experiment and a standalone local ramp were retired too:
this runner covers both on real servers.
