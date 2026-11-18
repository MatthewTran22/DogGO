// Run from the repository root: node loadtest/multinode/failover.mjs
// Faults are restricted to the doggo-multinode Compose project.
import assert from 'node:assert/strict';
import { execFileSync, spawn } from 'node:child_process';
import { mkdirSync, writeFileSync, readFileSync } from 'node:fs';
import { resolve } from 'node:path';

const results = resolve('loadtest/multinode/results', new Date().toISOString().replace(/[:.]/g, '-'));
mkdirSync(results, { recursive: true });
const docker = (...args) => execFileSync('docker', args, { encoding: 'utf8' }).trim();
const sql = (query) => docker('exec', 'doggo-multinode-postgres-1', 'psql', '-X', '-U', 'watchemgo', '-d', 'doggo_multinode', '-At', '-v', 'ON_ERROR_STOP=1', '-c', query);
const owner = () => sql("SELECT a.application_name || ':' || r.owner_pid FROM monitoring_runtime r JOIN pg_stat_activity a ON a.pid=r.owner_pid WHERE monitoring_is_ready()");
const pause = (ms) => new Promise(r => setTimeout(r, ms));
const evidence = [];
function record(event, details = {}) {
  const row = { event, at: new Date().toISOString(), ...details };
  evidence.push(row);
  writeFileSync(`${results}/events.json`, JSON.stringify(evidence, null, 2));
  console.log(JSON.stringify(row));
}
async function until(label, condition) {
  const start = Date.now();
  while (Date.now() - start < 30000) {
    try { if (await condition()) { record(label, { elapsed_ms: Date.now() - start }); return; } } catch {}
    await pause(250);
  }
  throw Error(`Timed out: ${label}`);
}
async function ready(node) {
  const response = await fetch(`http://127.0.0.1:${node === 'api1' ? 18101 : 18102}/health/ready`, { signal: AbortSignal.timeout(1500) });
  return response.status === 200;
}
function load(name, duration, keepGoing = false) {
  const child = spawn('docker', ['run', '--rm', '--network', 'doggo-multinode_app',
    '-v', `${resolve('loadtest/multinode')}:/scripts:ro`, '-v', `${results}:/results`,
    'grafana/k6:0.55.0', 'run', '--quiet', '--out', `json=/results/${name}-samples.json`,
    '--summary-export', `/results/${name}-summary.json`,
    '-e', 'BASE_URLS=http://proxy1,http://proxy2', '-e', 'KEYS_FILE=/results/keys.json',
    '-e', 'RPS=10', '-e', `DURATION=${duration}`, '-e', 'PRE_VUS=100', '-e', 'MAX_VUS=100',
    '-e', 'REQUEST_TIMEOUT=10s', '-e', `ABORT_ON_FAIL=${!keepGoing}`, '/scripts/breakpoint.js'], { stdio: ['ignore', 'pipe', 'pipe'] });
  let log = '';
  child.stdout.on('data', b => { log += b; });
  child.stderr.on('data', b => { log += b; });
  return new Promise((resolveRun, reject) => {
    child.on('error', reject);
    child.on('close', code => {
      writeFileSync(`${results}/${name}.log`, log);
      const counts = {};
      for (const line of readFileSync(`${results}/${name}-samples.json`, 'utf8').trim().split('\n')) {
        const sample = JSON.parse(line);
        if (sample.type !== 'Point' || !['heartbeat_succeeded', 'heartbeat_failed'].includes(sample.metric)) continue;
        const key = `${sample.data.tags.target}:${sample.metric}`;
        counts[key] = (counts[key] || 0) + sample.data.value;
      }
      record(name, { code, counts });
      resolveRun({ code, counts });
    });
  });
}

await until('both APIs ready', async () => await ready('api1') && await ready('api2'));
writeFileSync(`${results}/keys.json`, sql("SELECT json_agg(api_key ORDER BY id) FROM monitors WHERE user_id='00000000-0000-4000-8000-000000000001'"));
const baseline = await load('baseline', '20s');
assert.equal(baseline.code, 0);
for (const node of ['node1', 'node2']) assert.ok(baseline.counts[`${node}:heartbeat_succeeded`] > 0);

let trafficLive = true;
const faultRun = load('faults', '60s', true).finally(() => { trafficLive = false; });
async function proveTraffic(label, nodes) {
  const since = Date.now();
  await until(label, () => {
    assert.ok(trafficLive, 'fault workload ended before verification finished');
    const successful = new Set();
    // The final line may still be in flight from k6's JSON writer.
    const lines = readFileSync(`${results}/faults-samples.json`, 'utf8').split('\n').slice(0, -1);
    for (const line of lines) {
      const point = JSON.parse(line);
      if (point.type === 'Point' && point.metric === 'heartbeat_succeeded' && point.data.value === 1 && Date.parse(point.data.time) >= since) successful.add(point.data.tags.target);
    }
    return nodes.every(node => successful.has(node === 'api1' ? 'node1' : 'node2'));
  });
  assert.ok(trafficLive, 'fault workload must cover every recovery interval');
}
await pause(3000);
const first = owner();
const leader = first.split(':')[0];
assert.ok(['api1', 'api2'].includes(leader));
const follower = leader === 'api1' ? 'api2' : 'api1';
record('kill leader', { owner: first });
assert.ok(trafficLive);
docker('kill', '--signal=KILL', `doggo-multinode-${leader}-1`);
try {
  await until('follower took leadership', () => owner().startsWith(`${follower}:`));
  await proveTraffic('surviving API serves heartbeats', [follower]);
  docker('start', `doggo-multinode-${leader}-1`);
  await until('old leader rejoined', () => ready(leader));
  assert.ok(owner().startsWith(`${follower}:`));
  await proveTraffic('both APIs serve after rejoin', ['api1', 'api2']);
  const previous = owner();
  const pid = Number(previous.split(':')[1]);
  assert.ok(Number.isInteger(pid) && pid > 0);
  record('terminate owner DB session', { owner: previous });
  assert.equal(sql(`SELECT pg_terminate_backend(${pid})`), 't');
  await until('new session restored readiness', () => { const current = owner(); return current && current !== previous; });
  await proveTraffic('heartbeats recover after session loss', ['api1', 'api2']);
  record('restart Postgres');
  docker('restart', 'doggo-multinode-postgres-1');
  await until('both APIs recovered after DB restart', async () => owner() && await ready('api1') && await ready('api2'));
  await proveTraffic('heartbeats recover after DB restart', ['api1', 'api2']);
  assert.equal(sql("SELECT count(*) FROM pg_locks WHERE locktype='advisory' AND classid=0 AND objid=87023145 AND objsubid=1 AND granted"), '1');
} finally {
  docker('start', `doggo-multinode-${leader}-1`);
}
const faults = await faultRun;
assert.ok([0, 99].includes(faults.code), `unexpected k6 exit ${faults.code}`);
const recovered = await load('recovered', '20s');
assert.equal(recovered.code, 0);
for (const node of ['node1', 'node2']) assert.ok(recovered.counts[`${node}:heartbeat_succeeded`] > 0);
record('PASS', { results });
