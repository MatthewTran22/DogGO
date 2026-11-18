# Local multinode emulation

This experiment emulates multiple nodes on a **single machine** using Docker
containers. It still needs **true multi-node testing on separate machines**
before drawing conclusions about distributed reliability or deployment capacity.
Real network latency, partitions, independent host failures, and resource
contention must be validated in that environment.

Requires the recovery-leader failover changes from PR #122.

This standalone Compose project groups PostgreSQL, one stalechecker, and one
alertworker on a private database network. Two identical API nodes connect to
both that network and an application network. Each API has a dedicated Nginx
proxy container on the application network, forwarding only to its paired API.
k6 alternates between the two proxies. PostgreSQL has
no published host port. The local endpoints are:

- API 1 through its proxy: `http://localhost:18101`.
- API 2 through its proxy: `http://localhost:18102`.

The APIs have no published host ports. Inside the application network, use
`http://proxy1` and `http://proxy2`.

This models placing the database and workers on one VM, with separate API VMs.
All containers actually run on the same Docker host; separate networks do not
simulate separate machines, network latency, or an OCI CPU allocation. No CPU
quotas are applied. The simple HTTP proxy omits the production TLS, frontend,
and Lua/Redis rate limiter. This is a topology and recovery check, not a capacity
comparison with the earlier proxy tests.

The seeded monitors have every notification channel disabled. The private
network is internal-only, so the alert worker also has no external egress in
this experiment. On a real database/worker VM, give the notification worker
outbound access for its configured delivery providers.

## Start and seed

From the repository root:

```sh
docker compose --env-file loadtest/multinode/.env.example -p doggo-multinode \
  -f loadtest/multinode/compose.yml up -d --build postgres api1 stalechecker alertworker proxy1 proxy2
```

Alternatively set `BACKEND_IMAGE` to an already-built local backend image and
omit `--build`. Wait for API 1 readiness, then try starting API 2 separately:

```sh
curl --fail http://localhost:18101/health/ready
docker compose --env-file loadtest/multinode/.env.example -p doggo-multinode \
  -f loadtest/multinode/compose.yml up -d api2
docker logs doggo-multinode-api2-1
```

Both APIs serve concurrently. One holds the recovery advisory lock; the other
retries election every five seconds. Failed leader sessions are discarded and
replaced on later ticks. `restart: "no"` makes process exits visible, allowing
these tests to distinguish in-process recovery from container restarts.

Seed only this project's isolated `doggo_multinode` database:

```sh
docker exec -i doggo-multinode-postgres-1 \
  psql -X -U watchemgo -d doggo_multinode -v ON_ERROR_STOP=1 \
  < loadtest/multinode/seed.sql
mkdir -p loadtest/multinode/results
docker exec doggo-multinode-postgres-1 \
  psql -X -U watchemgo -d doggo_multinode -tA -c \
  "SELECT json_agg(api_key ORDER BY id) FROM monitors WHERE user_id='00000000-0000-4000-8000-000000000001';" \
  > loadtest/multinode/results/keys.json
```

There are 9,000 fake monitors, interval 60 seconds and grace 3, matching the
previous local workload. The seed is additive; rerunning it does not reset
existing monitor state. Use a new Compose project/volume for a fresh fixture.

## Exercise both proxies

Use the existing native k6 script for a short functional run:

```sh
docker run --rm --network doggo-multinode_app \
  --user "$(id -u):$(id -g)" \
  -v "$PWD/loadtest/multinode:/scripts:ro" \
  -v "$PWD/loadtest/multinode/results:/results" \
  grafana/k6:0.55.0 run \
  -e BASE_URLS=http://proxy1,http://proxy2 -e KEYS_FILE=/results/keys.json \
  -e RPS=10 -e DURATION=20s -e PRE_VUS=100 -e MAX_VUS=100 \
  -e REQUEST_TIMEOUT=20s --summary-export=/results/topology-summary.json \
  /scripts/breakpoint.js
```

`BASE_URLS` overrides `BASE_URL`. Heartbeat iterations alternate origins using
their global scenario iteration number. RPS is the total across both origins;
concurrent requests may arrive or finish out of order. Metrics have a `target`
tag (`node1` or `node2`). For native k6 on the host, use
`BASE_URLS=http://localhost:18101,http://localhost:18102`. For separate machines,
substitute their proxy IPs and ports. Single-origin `BASE_URL` still works.

Nginx logs and the local-only `X-DogGO-Upstream` response header identify the
serving API. Dynamic Docker DNS permits proxies to start without their APIs.
Neither proxy nor k6 reroutes a failed request to the other node. Default k6
behavior aborts on the first failure; `ABORT_ON_FAIL=false` allows continued
observation, but failed requests still fail the test thresholds.

After starting both APIs and seeding, run the repeatable local fault test:

```sh
node loadtest/multinode/failover.mjs
```

It runs a 20-second two-proxy baseline, then 60 seconds of traffic while killing
the elected leader, checking follower takeover, restarting the old leader,
terminating the owner database session, and restarting Postgres. A final
20-second run verifies both nodes recover. Each recovery interval must include
successful k6 heartbeats before the next fault, and fault traffic must remain
active through the full sequence. It writes timestamped event logs,
k6 samples, summaries, and fixture keys under ignored `results/` subdirectories.
It requires Node with built-in fetch and the `grafana/k6:0.55.0` Docker image.
Only this project's containers are faulted; the database volume is preserved.

Failures during fault injection are expected: half the traffic continues to
target a stopped node, and all gated traffic can fail until leadership and
database readiness recover. The harness accepts k6's threshold-failure exit
code only for this phase. Baseline and recovered runs must pass.

## Observed failover run, 2026-11-18

The updated harness passed against the locally built backend. Evidence is in
`results/2026-11-18T19-00-50-351Z/` (ignored local artifacts).

- Baseline: 200 successful heartbeats, 100 per proxy, no failures or dropped iterations.
- Killing API 2: API 1 acquired leadership after 4.835 seconds of polling.
  k6 confirmed successful heartbeats on the survivor before API 2 restarted.
- Returning API 2 joined without replacing API 1; both served heartbeats.
- Terminating the owner's database session: readiness returned after 1.426
  seconds of polling, followed by successful heartbeats through both proxies.
- Restarting Postgres: both APIs became ready after 3.437 seconds of polling
  after the Docker restart command returned, then both served heartbeats.
- Fault phase: 493 successes and 107 expected failures across 600 requests,
  with zero dropped iterations. k6 returned threshold-failure code 99.
- Final clean run: 201 successful heartbeats, zero failures. One recovery lock
  owner remained. Timing is specific to this run, not a failover guarantee.

Go race tests passed against a separate disposable database, including
simultaneous election, follower takeover, session replacement, single ownership,
and existing monitoring-gap/evidence checks. Go lint reported zero issues.

## Observed run, 2026-11-08

Historical results below used the previous shared load balancer (`lb`, port
18100), not the current per-API proxies. If that old container still exists,
remove it with Compose's `--remove-orphans` option when updating this project.

The backend was the same `doggo-heartbeat-after:local` image used in the earlier
SQL-change benchmark (image ID beginning `db60defe07fb`), with PostgreSQL 17 and
nginx 1.28.3. Results were captured locally in
`/private/tmp/doggo-multinode-results`; native k6 metrics use Grafana run ID
`heartbeat-multinode-20261108T184533Z`.

- API 1 became ready. API 2 logged `another API owns monitoring recovery` and
  exited with code 0. Neither process was resource-limited by this configuration.
- Through nginx, API 1 passed a 10 RPS / 20-second run: 201 successful heartbeats,
  zero failed requests or dropped iterations, p95 4.677s and p99 4.815s.
- Stopping API 1 closed database readiness. The balancer returned 504 while
  waiting on the old upstream. Explicitly starting API 2 acquired ownership and
  recorded one coverage gap. An immediate heartbeat test still received a 502
  while the balancer was rediscovering its backend and aborted on that first
  failed request; this failure was retained as a separate phase.
- After the balancer was ready, API 2 passed the same short run: 201 successful
  heartbeats, zero failed requests or dropped iterations, p95 4.734s and p99
  4.978s. Both latency summaries include the application's existing jitter.
- Terminating only API 2's dedicated recovery database session left its process
  running, with `/health` returning 200 and `/health/ready` returning 503 at
  four probes over 15 seconds. Three checkpoint attempts logged the terminated
  connection and then `conn closed`. A heartbeat through nginx returned 503.
  Restarting API 2 restored readiness, recorded a second coverage gap, and a
  heartbeat returned 200.
- Network inspection showed PostgreSQL and the workers only on the private
  database network; both API services are configured for both networks. A direct
  TCP connection from the balancer to PostgreSQL's private address failed.

These historical checks demonstrated the former single-owner limitation and
connection-loss behavior. The current recovery manager separates serving from
leadership and replaces failed sessions; use the fault harness above to verify
the new behavior. Neither version promises seamless failover.

Stop this project while retaining its isolated database data:

```sh
docker compose --env-file loadtest/multinode/.env.example -p doggo-multinode \
  -f loadtest/multinode/compose.yml stop
```
