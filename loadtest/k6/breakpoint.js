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
//
// Server-side heartbeat jitter is 0-5s, so a healthy p95 is already ~4.75s and
// in-flight requests are ~2.5x the request rate. Hence the 8s p95 threshold.
import http from 'k6/http';
import exec from 'k6/execution';
import { check } from 'k6';
import { Counter } from 'k6/metrics';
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

// Fractions of MAX_RPS reached at the end of each stage.
const STAGES = [
  { duration: '5m', fraction: 0.07 },
  { duration: '10m', fraction: 0.2 },
  { duration: '10m', fraction: 0.4 },
  { duration: '10m', fraction: 0.67 },
  { duration: '10m', fraction: 1 },
];

export const options = {
  insecureSkipTLSVerify: __ENV.INSECURE_TLS === 'true',
  scenarios: {
    breakpoint: {
      executor: 'ramping-arrival-rate',
      startRate: 10,
      timeUnit: '1s',
      preAllocatedVUs: PRE_VUS,
      maxVUs: MAX_VUS,
      stages: STAGES.map((s) => ({
        duration: s.duration,
        target: Math.max(1, Math.round(MAX_RPS * s.fraction)),
      })),
    },
  },
  thresholds: {
    http_req_failed: [{ threshold: 'rate<0.01', abortOnFail: true, delayAbortEval: '30s' }],
    http_req_duration: [{ threshold: 'p(95)<8000', abortOnFail: true, delayAbortEval: '30s' }],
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
