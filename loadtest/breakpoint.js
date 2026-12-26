// k6 heartbeat contention test: gradually ramp until the first failed request.
// In this folder capacity_job.py drives it (RAMP=open, then fixed-rate holds); see README.md.
//
// Ramps until a transport error, non-200 response, or failed response check; k6 then aborts. The rate
// reached at abort is offered load, not measured successful throughput. Copy this file (plus keys.json)
// to the load-generator machine and run:
//
//   k6 run -e BASE_URL=https://<staging-host> breakpoint.js
//
// Fixed local comparisons (run both before/after with the same settings):
//   k6 run -e BASE_URL=http://localhost:8080 -e RPS=110 -e KEY_MODE=single --out json=single.json breakpoint.js
//   k6 run -e BASE_URL=http://localhost:8080 -e RPS=110 -e KEY_MODE=distributed --out json=distributed.json breakpoint.js
//   k6 run -e BASE_URL=http://localhost --summary-export=results/ramp-summary.json --out json=results/ramp.json breakpoint.js
//
// keys.json: JSON array of existing test-monitor API-key UUIDs, e.g.
//   ["0b3f...-uuid", "9c1d...-uuid"]
// The rate limit is per API key, so use at least peak RPS * 60 / RATE_LIMIT keys.
//
// Env (all optional):
//   BASE_URL      target origin (default: dummy placeholder below, replace it)
//   BASE_URLS     comma-separated origins, overrides BASE_URL; total RPS is split across them
//   KEYS_FILE     path to keys.json (default ./keys.json)
//   KEY_MODE      distributed (default) or single (always the first key)
//   RPS           optional fixed arrival rate for matched comparisons; omit for the ramp
//   DURATION      fixed-rate run duration (default 5m)
//   REQUEST_TIMEOUT explicit per-request timeout (default 60s, k6's original default)
//   ABORT_ON_FAIL false to continue after failures; by default the first one aborts
//   MAX_RPS       peak requests/second of the final stage (default 1500)
//   RAMP          staged (default: the 45-minute ramp to MAX_RPS) or open
//   CEILING_RPS   open ramp only: stop growing here (required with RAMP=open)
//   GROWTH_PERCENT open ramp only: offered RPS growth per one-minute stage (default 25)
//   PRE_VUS       pre-allocated VUs (default (RPS or MAX_RPS) * 1.5; open ramp 100)
//   MAX_VUS       VU cap (default (RPS or MAX_RPS) * 5; open ramp 2000)
//   INSECURE_TLS  "true" to skip TLS verification (e.g. when hitting an IP)
//   HOST_HEADER   Host header override (nginx server_name is hardcoded)
//   MARK_INTERVAL seconds between "[mark] <UTC time> t=.. target_rps~.." log
//                 lines (default 5), for lining up with database snapshots
//
// Use --out json=run.json for time-series counts, statuses, errors and latency.
// Compare heartbeat_started vs heartbeat_completed vs heartbeat_succeeded, and
// dropped_iterations. Counter summary rates average over the entire test.
// Single-key tests through nginx may hit per-key rate limits; use the same local
// direct API URL for both contention workloads, then validate through nginx.
// Never print the key file or use API keys as metric tags.
//
// Stability is judged by request errors and dropped iterations.
import http from 'k6/http';
import exec from 'k6/execution';
import { check, sleep } from 'k6';
import { Counter, Gauge } from 'k6/metrics';
import { SharedArray } from 'k6/data';

// TODO: replace with the real staging URL.
const PLACEHOLDER_URL = 'https://staging.example.invalid';
const BASE_URL = __ENV.BASE_URL || PLACEHOLDER_URL;
const BASE_URLS = (__ENV.BASE_URLS === undefined ? BASE_URL : __ENV.BASE_URLS)
  .split(',').map((url) => url.trim().replace(/\/+$/, ''));
const KEYS_FILE = __ENV.KEYS_FILE || './keys.json';
const MAX_RPS = Number(__ENV.MAX_RPS || 1500);
const KEY_MODE = __ENV.KEY_MODE || 'distributed';
const RPS = __ENV.RPS === undefined ? null : Number(__ENV.RPS);
const DURATION = __ENV.DURATION || '5m';
const REQUEST_TIMEOUT = __ENV.REQUEST_TIMEOUT || '60s';
const ABORT_ON_FAIL = __ENV.ABORT_ON_FAIL !== 'false';
// Open ramp: no guessed peak. Grow geometrically until the first failure, capped
// only by CEILING_RPS (e.g. what the key set can carry under the rate limiter).
const RAMP = __ENV.RAMP || 'staged';
const OPEN = RPS === null && RAMP === 'open';
const CEILING_RPS = Number(__ENV.CEILING_RPS);
const GROWTH_PERCENT = Number(__ENV.GROWTH_PERCENT || 25);
const PRE_VUS = Number(__ENV.PRE_VUS || (OPEN ? 100 : Math.ceil((RPS ?? MAX_RPS) * 1.5)));
const MAX_VUS = Number(__ENV.MAX_VUS || (OPEN ? 2000 : Math.ceil((RPS ?? MAX_RPS) * 5)));

const keys = new SharedArray('api_keys', () => {
  const values = JSON.parse(open(KEYS_FILE));
  const uuid = /^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/i;
  if (!Array.isArray(values) || values.some((v) => typeof v !== 'string' || !uuid.test(v))) {
    throw new Error('KEYS_FILE must contain an array of UUID strings');
  }
  const normalized = values.map((v) => v.toLowerCase());
  if (new Set(normalized).size !== normalized.length) {
    throw new Error('KEYS_FILE contains duplicate keys; use KEY_MODE=single for repeated updates');
  }
  return normalized;
});

const rateLimited = new Counter('heartbeat_rate_limited');
const started = new Counter('heartbeat_started');
const completed = new Counter('heartbeat_completed');
const succeeded = new Counter('heartbeat_succeeded');
const failed = new Counter('heartbeat_failed');
const transportErrors = new Counter('heartbeat_transport_errors');
const timeouts = new Counter('heartbeat_timeouts');
const connectionResets = new Counter('heartbeat_connection_resets');
const otherTransportErrors = new Counter('heartbeat_other_transport_errors');
const gatewayTimeouts = new Counter('heartbeat_gateway_timeouts');
const offeredRps = new Gauge('heartbeat_offered_rps');
const failureOfferedRps = new Gauge('heartbeat_failure_offered_rps');

// Fractions of MAX_RPS reached at the end of each stage.
const STAGES = [
  { duration: '5m', fraction: 0.07 },
  { duration: '10m', fraction: 0.2 },
  { duration: '10m', fraction: 0.4 },
  { duration: '10m', fraction: 0.67 },
  { duration: '10m', fraction: 1 },
];

// Rate markers: a 1-VU scenario that logs the rate the ramp is aiming for with
// a UTC timestamp, so k6's output can be lined up with database snapshots.
const MARK_INTERVAL = Number(__ENV.MARK_INTERVAL || 5);
// Open ramp start; START_RPS lets a quick run skip the low end (default 10).
// STAGE_SECONDS: length of each growth step (default 60).
const STAGE_SECONDS = Number(__ENV.STAGE_SECONDS || 60);
const START_RATE = Number(__ENV.START_RPS || 10);
function openStages() {
  const stages = [];
  // Bounded even if validation in setup() has not run yet (options are built first).
  if (!(CEILING_RPS > START_RATE) || !(GROWTH_PERCENT >= 1 && GROWTH_PERCENT <= 100)) return [{ seconds: STAGE_SECONDS, target: START_RATE }];
  for (let target = START_RATE; target < CEILING_RPS;) {
    target = Math.min(CEILING_RPS, Math.ceil(target * (1 + GROWTH_PERCENT / 100)));
    stages.push({ seconds: STAGE_SECONDS, target });
  }
  return stages;
}
const STAGE_TARGETS = OPEN ? openStages() : STAGES.map((s) => ({
  seconds: parseInt(s.duration, 10) * 60,
  target: Math.max(1, Math.round(MAX_RPS * s.fraction)),
}));
const RAMP_SECONDS = STAGE_TARGETS.reduce((n, s) => n + s.seconds, 0);

// Request rate the ramp is aiming for `elapsedSec` into the test (linear per stage).
function expectedRps(elapsedSec) {
  if (RPS !== null) return RPS;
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

export function mark() {
  const elapsed = Math.round(exec.instance.currentTestRunDuration / 1000);
  offeredRps.add(expectedRps(elapsed));
  console.log(`[mark] ${new Date().toISOString()} t=${elapsed}s target_rps~${expectedRps(elapsed)}`);
  sleep(MARK_INTERVAL);
}

export const options = {
  insecureSkipTLSVerify: __ENV.INSECURE_TLS === 'true',
  summaryTrendStats: ['avg', 'med', 'max'],
  tags: { workload: KEY_MODE },
  scenarios: {
    marker: {
      executor: 'constant-vus',
      vus: 1,
      duration: RPS === null ? `${RAMP_SECONDS}s` : DURATION,
      exec: 'mark',
    },
    breakpoint: RPS === null ? {
      executor: 'ramping-arrival-rate',
      startRate: START_RATE,
      timeUnit: '1s',
      preAllocatedVUs: PRE_VUS,
      maxVUs: MAX_VUS,
      stages: STAGE_TARGETS.map((s) => ({ duration: `${s.seconds}s`, target: s.target })),
    } : {
      executor: 'constant-arrival-rate',
      rate: RPS,
      timeUnit: '1s',
      duration: DURATION,
      preAllocatedVUs: PRE_VUS,
      maxVUs: MAX_VUS,
    },
  },
  thresholds: {
    // Record the first failure before aborting. Dropped iterations also stop
    // the run at the next threshold evaluation: the offered load was not met.
    http_req_failed: ['rate<0.01'],
    heartbeat_failed: ['count==0'],
    dropped_iterations: [{ threshold: 'count==0', abortOnFail: ABORT_ON_FAIL }],
    heartbeat_timeouts: ['count==0'],
    heartbeat_gateway_timeouts: ['count==0'],
  },
};

export function setup() {
  if (!['single', 'distributed'].includes(KEY_MODE)) {
    exec.test.abort('KEY_MODE must be single or distributed');
  }
  if (RPS !== null && (!Number.isInteger(RPS) || RPS <= 0)) {
    exec.test.abort('RPS must be a positive integer');
  }
  if (!['staged', 'open'].includes(RAMP)) {
    exec.test.abort('RAMP must be staged or open');
  }
  if (OPEN && (!Number.isInteger(CEILING_RPS) || CEILING_RPS <= START_RATE)) {
    exec.test.abort(`RAMP=open requires an integer CEILING_RPS above ${START_RATE}`);
  }
  if (OPEN && (!Number.isInteger(GROWTH_PERCENT) || GROWTH_PERCENT < 1 || GROWTH_PERCENT > 100)) {
    exec.test.abort('GROWTH_PERCENT must be an integer from 1 to 100');
  }
  if (KEY_MODE === 'distributed' && keys.length < 2) {
    exec.test.abort('distributed mode requires at least two distinct keys; use KEY_MODE=single otherwise');
  }
  if (keys.length === 0) {
    exec.test.abort(`no API keys found in ${KEYS_FILE}`);
  }
  if (BASE_URLS.some((url) => url === PLACEHOLDER_URL || !/^https?:\/\/[^/\s?#]+$/.test(url))) {
    exec.test.abort('Set BASE_URL or BASE_URLS to http(s) origins without paths or empty entries');
  }
  console.log(`targets=${BASE_URLS.join(',')} key_mode=${KEY_MODE} unique_keys=${keys.length} used_keys=${KEY_MODE === 'single' ? 1 : keys.length} offered_rps=${RPS ?? (OPEN ? `open_ramp_${GROWTH_PERCENT}pct_per_min_ceiling_${CEILING_RPS}` : `ramp_to_${MAX_RPS}`)} duration=${RPS === null ? `${Math.round(RAMP_SECONDS / 60)}m max ramp` : DURATION} timeout=${REQUEST_TIMEOUT} pre_vus=${PRE_VUS} max_vus=${MAX_VUS} stop_on_failure=${ABORT_ON_FAIL}`);
}

export default function () {
  const targetIndex = exec.scenario.iterationInTest % BASE_URLS.length;
  const baseUrl = BASE_URLS[targetIndex];
  exec.vu.metrics.tags.target = `node${targetIndex + 1}`;
  const key = keys[KEY_MODE === 'single' ? 0 : exec.scenario.iterationInTest % keys.length];
  const headers = { Authorization: `Bearer ${key}` };
  if (__ENV.HOST_HEADER) {
    headers.Host = __ENV.HOST_HEADER;
  }

  started.add(1);
  const sentAtSeconds = exec.instance.currentTestRunDuration / 1000;
  const res = http.post(`${baseUrl}/api/heartbeat`, null, { headers, timeout: REQUEST_TIMEOUT });
  const valid = check(res, {
    'status is 200': (r) => r.status === 200,
    'monitor is active': (r) => r.status !== 200 || (r.body || '').includes('"status":"active"'),
  });
  completed.add(1, { status: String(res.status) });
  succeeded.add(valid ? 1 : 0);
  failed.add(valid ? 0 : 1);
  transportErrors.add(res.status === 0 ? 1 : 0);
  // k6 error codes: 1050 = HTTP request deadline, 1220 = TCP reset by peer.
  // HTTP 504 is a response from a gateway, not a client transport timeout.
  timeouts.add(res.error_code === 1050 ? 1 : 0);
  connectionResets.add(res.error_code === 1220 ? 1 : 0);
  otherTransportErrors.add(res.status === 0 && res.error_code !== 1050 && res.error_code !== 1220 ? 1 : 0);
  gatewayTimeouts.add(res.status === 504 ? 1 : 0);
  rateLimited.add(res.status === 429 ? 1 : 0);
  if (ABORT_ON_FAIL && !valid) {
    const elapsed = exec.instance.currentTestRunDuration / 1000;
    failureOfferedRps.add(expectedRps(sentAtSeconds));
    const kind = res.status === 0 ? `transport error ${res.error_code}`
      : res.status === 200 ? 'invalid heartbeat response' : `HTTP ${res.status}`;
    exec.test.abort(`${kind}: elapsed_s=${elapsed.toFixed(2)} offered_rps_at_send~${expectedRps(sentAtSeconds)} offered_rps_now~${expectedRps(elapsed)} request_ms=${res.timings.duration.toFixed(2)}. Other in-flight requests are interrupted, not counted as additional failures.`);
  }
}
