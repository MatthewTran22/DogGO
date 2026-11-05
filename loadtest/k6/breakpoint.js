// k6 breakpoint test for POST /api/heartbeat (~45 min).
//
// Ramps the heartbeat rate until a threshold fails; k6 then aborts. The rate
// reached at the abort is the server's ceiling. Copy this file (plus keys.json)
// to the load-generator machine and run:
//
//   k6 run -e BASE_URL=https://<staging-host> breakpoint.js
//
// keys.json: JSON array of monitor API-key UUIDs, produced by seed.sql, e.g.
//   ["0b3f...-uuid", "9c1d...-uuid"]
// The rate limit is per API key, so use at least MAX_RPS * 60 / RATE_LIMIT keys.
//
// Env (all optional):
//   BASE_URL      target origin (default: dummy placeholder below, replace it)
//   KEYS_FILE     path to keys.json (default ./keys.json)
//   MAX_RPS       peak requests/second of the final stage (default 1500)
//   PRE_VUS       pre-allocated VUs (default MAX_RPS * 1.5)
//   MAX_VUS       VU cap (default MAX_RPS * 5)
//   INSECURE_TLS  "true" to skip TLS verification (e.g. when hitting an IP)
//   HOST_HEADER   Host header override (nginx server_name is hardcoded)
//   CADVISOR_URL  cAdvisor origin, enables the per-container CPU readout (below)
//   CPU_CONTAINERS  comma list of name fragments to track
//                   (default: watchemgo,nginx,postgres,stalechecker,alertworker,redis)
//   CPU_INTERVAL  seconds between CPU samples (default 5)
//
// Per-container CPU (finds which container uses the most CPU at a given rate):
//   Run k6 ON the staging VM (or anywhere that can reach cAdvisor) and start
//   cAdvisor on the VM first:
//     docker run -d --name=cadvisor -p 127.0.0.1:8081:8080 \
//       -v /:/rootfs:ro -v /var/run:/var/run:ro -v /sys:/sys:ro \
//       -v /var/lib/docker/:/var/lib/docker:ro \
//       gcr.io/cadvisor/cadvisor:v0.49.1 --docker_only=true --housekeeping_interval=5s
//   then add:  -e CADVISOR_URL=http://127.0.0.1:8081
//   Every CPU_INTERVAL seconds k6 prints e.g.
//     [cpu] rps~50 | VM=47% | postgres=29% nginx=12% watchemgo=4% other=2%
//   Each number is that container's share of the WHOLE VM's CPU capacity
//   (cores from cAdvisor's machine_cpu_cores), so they add up to VM=. "other" is
//   VM usage outside the tracked containers. The end-of-test summary shows
//   avg/max per container: container_vm_cpu_pct{container:...} (% of VM) and
//   container_cpu_pct{container:...} (% of one core, same as docker stats).
//   Caveat: this is CPU the VM actually got. Hypervisor steal (the free-tier
//   throttling) is not included, so check `vmstat` `st` alongside it.
//   Unset CADVISOR_URL and the CPU sampler is skipped entirely.
//
// Server-side heartbeat jitter is 0-5s, so a healthy p95 is already ~4.75s and
// in-flight requests are ~2.5x the request rate. Hence the 8s p95 threshold.
import http from 'k6/http';
import exec from 'k6/execution';
import { check, sleep } from 'k6';
import { Counter, Trend } from 'k6/metrics';
import { SharedArray } from 'k6/data';

// TODO: replace with the real staging URL.
const PLACEHOLDER_URL = 'https://staging.example.invalid';
const BASE_URL = __ENV.BASE_URL || PLACEHOLDER_URL;
const KEYS_FILE = __ENV.KEYS_FILE || './keys.json';
const MAX_RPS = Number(__ENV.MAX_RPS || 1500);
const PRE_VUS = Number(__ENV.PRE_VUS || Math.ceil(MAX_RPS * 1.5));
const MAX_VUS = Number(__ENV.MAX_VUS || Math.ceil(MAX_RPS * 5));

const keys = new SharedArray('api_keys', () => JSON.parse(open(KEYS_FILE)));

const rateLimited = new Counter('heartbeat_rate_limited');

// Per-container CPU sampling (optional, see header).
const CADVISOR_URL = __ENV.CADVISOR_URL || '';
const CPU_CONTAINERS = (__ENV.CPU_CONTAINERS || 'watchemgo,nginx,postgres,stalechecker,alertworker,redis')
  .split(',')
  .map((s) => s.trim())
  .filter(Boolean);
const CPU_INTERVAL = Number(__ENV.CPU_INTERVAL || 5);
const START_RATE = 10;
const containerCpu = new Trend('container_cpu_pct'); // % of one core
const containerVmShare = new Trend('container_vm_cpu_pct'); // % of the whole VM's CPU capacity
const VM_TOTAL = 'vm_total'; // tag value for the whole-VM usage line
const OTHER = 'other'; // VM usage not in any tracked container (host, k6, sshd...)

// Fractions of MAX_RPS reached at the end of each stage.
const STAGES = [
  { duration: '5m', fraction: 0.07 },
  { duration: '10m', fraction: 0.2 },
  { duration: '10m', fraction: 0.4 },
  { duration: '10m', fraction: 0.67 },
  { duration: '10m', fraction: 1 },
];
const STAGE_TARGETS = STAGES.map((s) => ({
  seconds: parseInt(s.duration, 10) * 60,
  target: Math.max(1, Math.round(MAX_RPS * s.fraction)),
}));

// Request rate the ramp is aiming for `elapsedSec` into the test (linear per stage).
function expectedRps(elapsedSec) {
  let from = START_RATE;
  let left = elapsedSec;
  for (const st of STAGE_TARGETS) {
    if (left <= st.seconds) {
      return Math.round(from + ((st.target - from) * left) / st.seconds);
    }
    left -= st.seconds;
    from = st.target;
  }
  return from;
}

// Empty-ish threshold (always passes) so k6 prints a per-container submetric
// in the end-of-test summary.
const cpuThresholds = {};
if (CADVISOR_URL) {
  for (const c of [...CPU_CONTAINERS, OTHER, VM_TOTAL]) {
    cpuThresholds[`container_vm_cpu_pct{container:${c}}`] = ['max>=0'];
  }
  for (const c of CPU_CONTAINERS) {
    cpuThresholds[`container_cpu_pct{container:${c}}`] = ['max>=0'];
  }
}

export const options = {
  insecureSkipTLSVerify: __ENV.INSECURE_TLS === 'true',
  scenarios: {
    ...(CADVISOR_URL
      ? {
          cpu_monitor: {
            executor: 'constant-vus',
            vus: 1,
            duration: `${STAGE_TARGETS.reduce((n, s) => n + s.seconds, 0)}s`,
            exec: 'sampleCpu',
          },
        }
      : {}),
    breakpoint: {
      executor: 'ramping-arrival-rate',
      startRate: START_RATE,
      timeUnit: '1s',
      preAllocatedVUs: PRE_VUS,
      maxVUs: MAX_VUS,
      stages: STAGES.map((s, i) => ({
        duration: s.duration,
        target: STAGE_TARGETS[i].target,
      })),
    },
  },
  thresholds: {
    // Scoped to the breakpoint scenario so the cAdvisor polling requests
    // don't count toward the abort conditions.
    'http_req_failed{scenario:breakpoint}': [{ threshold: 'rate<0.01', abortOnFail: true, delayAbortEval: '30s' }],
    'http_req_duration{scenario:breakpoint}': [{ threshold: 'p(95)<8000', abortOnFail: true, delayAbortEval: '30s' }],
    ...cpuThresholds,
  },
};

export function setup() {
  if (keys.length === 0) {
    exec.test.abort(`no API keys found in ${KEYS_FILE}`);
  }
  if (BASE_URL === PLACEHOLDER_URL) {
    console.warn(`BASE_URL is the dummy placeholder (${PLACEHOLDER_URL}); pass -e BASE_URL=...`);
  }
  console.log(`target=${BASE_URL} keys=${keys.length} max_rps=${MAX_RPS}`);
  if (CADVISOR_URL) {
    const probe = http.get(`${CADVISOR_URL}/metrics`);
    if (probe.status !== 200) {
      console.warn(`cAdvisor at ${CADVISOR_URL} returned ${probe.status}; CPU readout will be empty`);
    } else {
      console.log(`cpu sampling on: ${CADVISOR_URL} containers=${CPU_CONTAINERS.join(',')}`);
    }
  } else {
    console.log('CADVISOR_URL not set: per-container CPU readout disabled');
  }
}

// Last cumulative CPU seconds per container + wall time (per-VU state; only the
// single cpu_monitor VU uses it).
let prevCpu = null;
let prevAt = 0;

// Maps a cAdvisor container name to the first CPU_CONTAINERS fragment it contains.
function trackedName(name) {
  return CPU_CONTAINERS.find((c) => name.includes(c));
}

// Sums container_cpu_usage_seconds_total per tracked container from cAdvisor's
// Prometheus text output. Returns { fragment: cumulativeCpuSeconds }.
// The root cgroup (id="/") is the whole VM and is stored under VM_TOTAL.
function readCumulativeCpu(body) {
  const totals = {};
  const re = /^container_cpu_usage_seconds_total\{([^}]*)\}\s+([0-9.eE+-]+)/;
  for (const line of body.split('\n')) {
    const m = re.exec(line);
    if (!m) continue;
    if (/(^|,)id="\/"/.test(m[1])) {
      totals[VM_TOTAL] = Number(m[2]);
      continue;
    }
    const nameMatch = /name="([^"]*)"/.exec(m[1]);
    if (!nameMatch) continue;
    const key = trackedName(nameMatch[1]);
    if (key) totals[key] = (totals[key] || 0) + Number(m[2]);
  }
  return totals;
}

// Number of CPU cores the VM has, from cAdvisor (1 if it isn't reported).
function readCores(body) {
  const m = /^machine_cpu_cores\s+([0-9.]+)/m.exec(body);
  return m && Number(m[1]) > 0 ? Number(m[1]) : 1;
}

export function sampleCpu() {
  sleep(CPU_INTERVAL);
  const res = http.get(`${CADVISOR_URL}/metrics`);
  const now = Date.now();
  if (res.status !== 200) {
    console.warn(`[cpu] cAdvisor returned ${res.status}`);
    return;
  }
  const body = res.body || '';
  const cur = readCumulativeCpu(body);
  const cores = readCores(body);
  if (prevCpu !== null) {
    const wallSec = (now - prevAt) / 1000;
    // % of ONE core used since the last sample (100 = one full core).
    const corePct = (name) => (Math.max(0, cur[name] - prevCpu[name]) / wallSec) * 100;
    const tracked = CPU_CONTAINERS.filter((c) => cur[c] !== undefined && prevCpu[c] !== undefined);
    if (tracked.length > 0 && cur[VM_TOTAL] !== undefined && prevCpu[VM_TOTAL] !== undefined) {
      // Convert to % of the whole VM (all cores) so the numbers add up to VM total.
      const rows = tracked.map((c) => ({ name: c, core: corePct(c), vm: corePct(c) / cores }));
      const vmTotal = corePct(VM_TOTAL) / cores;
      const other = Math.max(0, vmTotal - rows.reduce((n, r) => n + r.vm, 0));
      rows.sort((a, b) => b.vm - a.vm);
      for (const r of rows) {
        containerCpu.add(r.core, { container: r.name });
        containerVmShare.add(r.vm, { container: r.name });
      }
      containerVmShare.add(other, { container: OTHER });
      containerVmShare.add(vmTotal, { container: VM_TOTAL });
      const elapsed = (now - exec.scenario.startTime) / 1000;
      const cells = rows.map((r) => `${r.name}=${r.vm.toFixed(0)}%`).join(' ');
      console.log(`[cpu] rps~${expectedRps(elapsed)} | VM=${vmTotal.toFixed(0)}% | ${cells} other=${other.toFixed(0)}%`);
    } else {
      console.warn(`[cpu] no containers matched ${CPU_CONTAINERS.join(',')} (or no VM total); check cAdvisor container names`);
    }
  }
  prevCpu = cur;
  prevAt = now;
}

export default function () {
  const key = keys[exec.scenario.iterationInTest % keys.length];
  const headers = { Authorization: `Bearer ${key}` };
  if (__ENV.HOST_HEADER) {
    headers.Host = __ENV.HOST_HEADER;
  }

  const res = http.post(`${BASE_URL}/api/heartbeat`, null, { headers });

  if (res.status === 429) {
    rateLimited.add(1);
  }
  check(res, {
    'status is 200': (r) => r.status === 200,
    'monitor is active': (r) => r.status !== 200 || (r.body || '').includes('"status":"active"'),
  });
}
