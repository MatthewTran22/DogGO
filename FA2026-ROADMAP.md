# FA2026 Roadmap

## Initiatives

### 1. Isolate Database to Dedicated VM

Move Postgres off the app VMs onto its own dedicated VM instance. All three app VMs connect to this single isolated DB.

- Provision dedicated DB VM
- Migrate Postgres data to new instance
- Update `DATABASE_URL` on all app VMs to point at the new DB host
- Update CI/CD workflows (`utilities.yml`, `docker-compose.yml`) for new DB topology
- Verify migrations still run correctly against remote DB
- Test failover / connection handling when DB VM is unreachable

### 2. Decouple Nginx Reverse Proxy

Pull nginx out of the per-VM app containers into its own dedicated layer.

- Decide topology: single nginx VM or nginx on each app VM fronting a shared config
- Move SSL termination and reverse proxy config to the decoupled nginx layer
- Co-locate rate limiting with nginx (see initiative 5)
- Update deployment workflows

### 3. Load Balancing

Distribute traffic across watchemgo instances on all app VMs.

- **Requires research:** Evaluate options (nginx upstream LB, cloud LB, DNS round-robin, etc.)
- Determine health check strategy for backend instances
- Decide on session affinity requirements (sticky sessions vs stateless)
- Implement and test failover behavior when a VM goes down

### 4. Leader Table for Stalechecker & Alertworker

Add a leader election table so only one stalechecker and one alertworker instance actively processes work across all VMs. Prevents duplicate stale checks and duplicate alert dispatches.

- Design `leader_election` table schema (process name, holder ID, lease expiry, etc.)
- Implement lease acquisition and renewal logic
- Stalechecker and alertworker skip processing when not the leader
- Handle leader failover when the holding instance goes down (lease expiry)
- Add tests for election, renewal, and failover scenarios

### 5. Decouple Rate Limiting with Redis

Introduce Redis for distributed rate limiting, co-located with the nginx reverse proxy layer.

- Provision Redis instance alongside nginx
- Implement rate limiting at the nginx/proxy layer backed by Redis
- Define rate limit rules (per-IP, per-API-key, per-endpoint)
- Ensure rate limiting works consistently across all app VMs via shared Redis
- Add monitoring/metrics for rate limit hits

## Dependencies & Parallelism

Most initiatives can be worked in parallel. Known dependencies:

- **Initiative 2 (nginx) before 5 (rate limiting)** — rate limiting lives with nginx, so nginx decoupling should land first or be done together
- **Initiative 1 (DB isolation) before 4 (leader table)** — leader table migration should target the new isolated DB. Can be developed in parallel but deployed after DB migration
- **Initiative 3 (load balancing)** — independent research track; implementation depends on nginx topology decisions from initiative 2

## Open Questions

- Load balancing approach (needs research)
- Exact VM topology after decoupling (how many VMs, what runs where)
- Redis sizing and high-availability needs
- Timeline and sprint assignments TBD
