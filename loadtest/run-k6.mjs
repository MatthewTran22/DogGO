// Two-server capacity test, driven from the Mac. See README.md.
//   node run-k6.mjs --setup                 deploy, smoke-check, seed, start the job(s)
//   node run-k6.mjs --setup --smoke-only    deploy, smoke-check, tear down (no load)
//   node run-k6.mjs --setup --check         read-only preflight on both servers
//   add --single-node to any --setup form   deploy and test node1 only
//   add --split to any --setup form         two sides, one per server, RUNS split between them
//   node run-k6.mjs --status | --stop | --collect   manage the running job(s)
//   node run-k6.mjs --cancel                stop the job(s) and tear everything down (keeps logs)
// Baseline: APP host runs the API stacks; DB host runs PostgreSQL, Prometheus/Grafana and
// the job (k6), detached so the Mac can sleep. --split: each server runs its own
// PostgreSQL and one API node (see slots.mjs); both sides' k6 jobs run on the DB host.
import { createHash, randomBytes } from 'node:crypto';
import { createWriteStream, existsSync, readFileSync, readdirSync, renameSync, rmSync, writeFileSync, mkdtempSync } from 'node:fs';
import { spawnSync } from 'node:child_process';
import { tmpdir } from 'node:os';
import { dirname, resolve } from 'node:path';
import { fileURLToPath } from 'node:url';
import { sshCapture, sshStream } from './ssh.mjs';
import { loadConfig, setting, hostSsh, database, nodeDatabaseUrl } from './connection.mjs';
import { images, stackImages, nodePorts, proxyPorts, slotNode, projectName, stack, nginxConfig, nginxMain, dbStack, dbEnvironment } from './remote-stack.mjs';
import { monitoringFiles, grafanaUrl, PROMETHEUS_PORT, GRAFANA_PORT, LOCAL_GRAFANA_PORT } from './monitoring.mjs';
import { SIDES, splitRuns, hostPorts } from './slots.mjs';
import { discover } from './network.mjs';
import { newRunId, runDirectory, parseArtifact, unpackArtifact, sliceLogByTrial } from './artifacts.mjs';

const USAGE = 'Usage: node run-k6.mjs --setup [--check | --smoke-only] [--single-node | --split]\n       node run-k6.mjs --status | --stop | --collect | --cancel';
// Layout flags may appear anywhere after --setup; the jobs remember them for --collect/--cancel.
const singleNode = process.argv.includes('--single-node');
const split = process.argv.includes('--split');
const args = process.argv.slice(2).filter(arg => !['--single-node', '--split'].includes(arg));
const setup = args[0] === '--setup';
const mode = setup ? (args[1] || '--start') : args[0];
if (args.length > 2 || (setup ? !['--start', '--check', '--smoke-only'].includes(mode) || (args[1] && args.length !== 2)
  : args.length !== 1 || !['--status', '--stop', '--collect', '--cancel'].includes(mode))) {
  console.error(USAGE);
  process.exit(2);
}
if ((singleNode || split) && !setup) {
  console.error('--single-node and --split only apply to --setup; --status, --stop, --collect and --cancel read the layout from the job.');
  process.exit(2);
}

const directory = dirname(fileURLToPath(import.meta.url));
const { config, credentials } = loadConfig(directory);
// Addresses between the servers are discovered during setup, never configured.
let appIp;
let dbIp;
const hostIp = host => (host === 'app' ? appIp : dbIp);
const app = hostSsh(credentials, 'app');
const dbSsh = hostSsh(credentials, 'db');
if (app.host === dbSsh.host && app.port === dbSsh.port) throw Error('APP and DB must be different servers');
const rateLimit = config.REMOTE_RATE_LIMIT;
if (!/^[1-9]\d*$/.test(rateLimit || '')) throw Error('REMOTE_RATE_LIMIT must be a positive integer in .env');
const ALL_NODES = ['node1', 'node2'];
// --split sides run two API nodes like the baseline, or one with --single-node.
const setupNodes = singleNode ? ['node1'] : ALL_NODES;
// A job started before node counts were recorded always used both nodes.
const jobNodes = status => (Array.isArray(status.nodes) && status.nodes.length && status.nodes.every(node => ALL_NODES.includes(node)) ? status.nodes : ALL_NODES);
const temporary = mkdtempSync(resolve(tmpdir(), 'doggo-k6-run-'));

// A unit is one independent trial stack. Baseline (slot 0): APIs on APP; PostgreSQL and
// the job (k6) on DB. --split side: one API and its own PostgreSQL on `host`; its job
// (k6) on the other server (`jobHost`), so its database is reached over the network.
function makeUnit({ slot = 0, name, host, jobHost, nodes }) {
  const apiHost = slot ? host : 'app';
  const dbHost = slot ? host : 'db';
  const job = slot ? jobHost : 'db';
  const dbAddress = slot && dbHost === job ? '127.0.0.1' : hostIp(dbHost);
  return { slot, name, nodes, apiHost, dbHost, jobHost: job, remoteDb: dbHost !== job, db: database(config, dbAddress, slot) };
}
// --split sides are named by the server they run on (the first label of its SSH host name),
// since both servers then run an API and a database.
const serverName = host => hostSsh(credentials, host).host.split('.')[0];
const unitLabel = unit => (unit.slot ? `${unit.name.replace('side-', 'side ').toUpperCase().replace('SIDE', 'side')} on ${serverName(unit.apiHost)} (k6 on ${serverName(unit.jobHost)})` : 'run');
// jobHost overrides the layout's for a run found on the servers: an earlier --split run
// may have used a different layout, and its job is wherever it was actually found.
const sideUnit = (slot, nodes, jobHost) => makeUnit({ ...SIDES.find(side => side.slot === slot), nodes, ...(jobHost ? { jobHost } : {}) });

// Ctrl-C reaches the running ssh step through the terminal and ends it; this flag
// stops further setup steps while still letting cleanup (collect) run.
let interrupted = false;
let cleaning = false;
process.on('SIGINT', () => { interrupted = true; });

const python = readFileSync(resolve(directory, 'remote-run.py'), 'utf8');
const remoteCommand = 'python3 -c ' + "'" + python.replaceAll("'", "'\\''") + "'";
let sequence = 0;
function payloadFile(payload) {
  const file = resolve(temporary, `${++sequence}.json`);
  writeFileSync(file, JSON.stringify(payload), { mode: 0o600 });
  return file;
}
const nodePayload = (unit, node, action, extra = {}) => {
  const p = nodePorts(node, unit.slot);
  return { node: slotNode(node, unit.slot), action, images: stackImages, ports: Object.values(p), proxy_port: p.proxy,
    metrics: { api: p.apiMetrics, nginx: p.nginxMetrics }, db_host: unit.db.host, db_port: unit.db.port, ...extra };
};
// Every host that runs a database also runs a job (k6) in these layouts, so it needs both images.
const dbPayload = (unit, action, extra = {}) => ({ node: slotNode('db', unit.slot), action,
  images: [images.postgres, images.k6],
  ports: [unit.db.port], bind_host: unit.db.host, db_name: unit.db.name, db_user: unit.db.user, ...extra });
// Baseline jobs live beside their database; a --split side's job has its own folder on DB.
const jobPayload = (unit, action, extra = {}) => (unit.slot ? { node: slotNode('job', unit.slot), action, ...extra } : dbPayload(unit, action, extra));
const monitoringPayload = (action, extra = {}) => ({ node: 'monitoring', action, images: [images.prometheus, images.grafana],
  ports: [PROMETHEUS_PORT, GRAFANA_PORT], bind_host: '127.0.0.1', ...extra });
// One remote-run.py step with its output streamed here. Long steps get a long timeout.
async function remote(host, payload) {
  if (interrupted && !cleaning) throw Error('Run interrupted');
  const file = payloadFile(payload);
  try {
    const timeoutSeconds = ['down', 'db-collect', 'db-up', 'up', 'mon-up'].includes(payload.action) ? 600 : 150;
    const code = await sshStream(host, remoteCommand, file, { timeoutSeconds });
    if (code !== 0) throw Error(`${payload.node} ${payload.action} failed (exit ${code})`);
  } finally { rmSync(file, { force: true }); }
}
// One remote-run.py step whose framed, digest-verified output is returned.
function captured(host, payload, timeoutSeconds = 300) {
  const file = payloadFile(payload);
  try {
    const result = sshCapture(host, remoteCommand, file, { timeoutSeconds, maxBuffer: 512 * 1024 * 1024 });
    if (result.status !== 0) throw Error(result.stderr.trim().split('\n').pop() || result.stdout.trim().split('\n').pop() || `ssh exited ${result.status}`);
    return parseArtifact(result.stdout);
  } finally { rmSync(file, { force: true }); }
}
const capturedJson = (host, payload) => JSON.parse(captured(host, payload).toString('utf8') || 'null');
const sql = (unit, text) => captured(unit.dbHost, dbPayload(unit, 'db-sql', { sql: text })).toString('utf8').trim();
// Pull an archive back to the Mac, then delete the remote copy only after its digest
// verifies. On failure the remote copy stays for manual retrieval.
const CHUNK_BYTES = 64 * 1024 * 1024;
function fetchArchive(host, node, runId) {
  const { size, sha256 } = capturedJson(host, { node, action: 'fetch-info', run_id: runId });
  const parts = [];
  for (let offset = 0; offset < size; offset += CHUNK_BYTES) {
    parts.push(captured(host, { node, action: 'fetch', run_id: runId, offset, length: CHUNK_BYTES }, 900));
  }
  const data = Buffer.concat(parts);
  if (data.length !== size || createHash('sha256').update(data).digest('hex') !== sha256) throw Error('archive changed or was corrupted in transfer');
  return data;
}
async function retrieve(host, node, runId, target) {
  try {
    unpackArtifact(fetchArchive(host, node, runId), target);
    await remote(host, { node, action: 'discard', run_id: runId });
    console.log(`${node}: artifacts saved to ${target}`);
  } catch (error) {
    if (error.message.startsWith('No artifact archive')) console.error(`${node}: no artifacts to retrieve (nothing was collected on the ${host.toUpperCase()} host)`);
    else console.error(`${node}: artifacts not retrieved (${error.message}); remote copy kept at ~/doggo-k6-${node}/artifacts/${runId}.tar on the ${host.toUpperCase()} host`);
  }
}
// Normalized query text only ($1, $2...): parameter values such as API keys are never stored.
const STATS_SQL = `COPY (SELECT calls, round(total_exec_time::numeric, 1) AS total_ms, round(mean_exec_time::numeric, 3) AS mean_ms,
    round(min_exec_time::numeric, 3) AS min_ms, round(max_exec_time::numeric, 3) AS max_ms,
    round(stddev_exec_time::numeric, 3) AS stddev_ms, rows, shared_blks_hit, shared_blks_read,
    regexp_replace(query, '\\s+', ' ', 'g') AS query
  FROM pg_stat_statements JOIN pg_database d ON d.oid = dbid
  WHERE d.datname = current_database() ORDER BY total_exec_time DESC) TO STDOUT WITH CSV HEADER`;
// The job sets rates, VUs and durations itself; these are the only user-tunable k6 settings.
const K6_SCRIPT_KEYS = ['REQUEST_TIMEOUT', 'MARK_INTERVAL'];
// Prometheus runs on the DB host: a job there remote-writes over loopback, a job on the APP
// host (--split side B) over the server network.
const k6Options = jobHost => ({
  K6_PROMETHEUS_RW_SERVER_URL: `http://${jobHost === 'db' ? '127.0.0.1' : dbIp}:${PROMETHEUS_PORT}/api/v1/write`,
  K6_PROMETHEUS_RW_TREND_STATS: 'avg,max,p(95),p(99)',
  K6_PROMETHEUS_RW_PUSH_INTERVAL: '5s',
  K6_PROMETHEUS_RW_STALE_MARKERS: 'true',
  K6_SUMMARY_TREND_STATS: 'avg,min,med,max,p(90),p(95),p(99)',
  // Like a real cron/curl client: a new TCP connection for every heartbeat.
  K6_NO_CONNECTION_REUSE: 'true',
});

// --split: one combined capacity.json from both sides', averaged by capacity_job.py
// itself (the same summarize() a single job uses). Returns the merged report.
function mergeReports(reports, outPath) {
  const files = reports.map((report, index) => {
    const file = resolve(temporary, `report-${index}.json`);
    writeFileSync(file, JSON.stringify(report));
    return file;
  });
  const result = spawnSync('python3', [resolve(directory, 'capacity_job.py'), '--merge', outPath, ...files], { encoding: 'utf8' });
  if (result.status !== 0) throw Error(`merging side results failed: ${(result.stderr || '').trim().split('\n').pop()}`);
  return JSON.parse(readFileSync(outPath, 'utf8'));
}

// Moves an unpacked archive's job/ folder (capacity.json, phases.jsonl, summaries, k6
// logs, sNNN/ snapshots) to the unit's top level.
function moveJobUp(job, target) {
  if (!existsSync(job)) return;
  for (const name of readdirSync(job)) renameSync(resolve(job, name), resolve(target, name));
  rmSync(job, { recursive: true, force: true });
}

// Tear down the run's API stacks and bring every log and result back to results/<runId>
// (--split: results/<runId>/side-a|side-b/, plus a merged capacity.json at the top).
async function collect(runId, since, results, units) {
  cleaning = true;
  for (const unit of units) {
    const target = unit.slot ? resolve(results, unit.name) : results;
    for (const node of unit.nodes) {
      try { await remote(unit.apiHost, nodePayload(unit, node, 'down', { collect: runId })); }
      catch {
        console.error(`${slotNode(node, unit.slot)}: teardown failed; inspect ${projectName(node, unit.slot)} on the ${unit.apiHost.toUpperCase()} host. Unrelated containers were not targeted.`);
        process.exitCode = 1;
      }
    }
    for (const node of unit.nodes) await retrieve(unit.apiHost, slotNode(node, unit.slot), runId, resolve(target, node));
    try {
      // Query statistics and the PostgreSQL log (baseline: also the job, which runs beside it).
      await remote(unit.dbHost, dbPayload(unit, 'db-collect', { run_id: runId, since, stats_sql: STATS_SQL }));
      await retrieve(unit.dbHost, slotNode('db', unit.slot), runId, resolve(target, 'db'));
      moveJobUp(resolve(target, 'db', 'job'), target);
    } catch (error) { console.error(`${unitLabel(unit)}: database artifacts not collected (${error.message})`); }
    if (!unit.slot) continue;
    try {
      await remote(unit.jobHost, jobPayload(unit, 'job-collect', { run_id: runId }));
      await retrieve(unit.jobHost, slotNode('job', unit.slot), runId, resolve(target, 'job-archive'));
      moveJobUp(resolve(target, 'job-archive', 'job'), target);
      rmSync(resolve(target, 'job-archive'), { recursive: true, force: true });
    } catch (error) { console.error(`${unitLabel(unit)}: job artifacts not collected (${error.message})`); }
    const log = resolve(target, 'db', 'postgres.log.gz');
    const report = resolve(target, 'capacity.json');
    if (unit.remoteDb && existsSync(log) && existsSync(report)) {
      // Its job could not slice a log on another server; cut the full log per search here.
      const counts = await sliceLogByTrial(log, JSON.parse(readFileSync(report, 'utf8')).searches || [], target);
      console.log(`${unitLabel(unit)}: PostgreSQL log sliced into ${Object.keys(counts).length} per-search files`);
    }
  }
  const sideReports = units.filter(unit => unit.slot).map(unit => resolve(results, unit.name, 'capacity.json')).filter(existsSync);
  if (sideReports.length) {
    const merged = mergeReports(sideReports.map(file => JSON.parse(readFileSync(file, 'utf8'))), resolve(results, 'capacity.json'));
    console.log(`RESULT: ${merged.verdict}`);
  }
  console.log(`Run artifacts: ${results}`);
}

// The latest run, baseline or --split, as the hosts report it (no local state, so any
// Mac with the .env files can manage it): { runId, since, units, statuses }.
function currentRun() {
  const baseline = capturedJson('db', dbPayload(makeUnit({ nodes: ALL_NODES }), 'job-status')) || {};
  const candidates = baseline.run_id ? [{ ...baseline, slot: 0 }] : [];
  for (const host of ['app', 'db']) for (const job of capturedJson(host, { node: 'net', action: 'net-jobs' }) || []) candidates.push({ ...job, jobHost: host });
  if (!candidates.length) return null;
  const started = status => status.setup_started || status.started || '';
  const latest = candidates.reduce((a, b) => (started(b) > started(a) ? b : a));
  const statuses = candidates.filter(status => status.run_id === latest.run_id).sort((a, b) => (a.slot || 0) - (b.slot || 0));
  const units = statuses.map(status => (status.slot ? sideUnit(status.slot, jobNodes(status), status.jobHost) : makeUnit({ nodes: jobNodes(status) })));
  return { runId: latest.run_id, since: started(latest), units, statuses };
}
const anyAlive = run => run.statuses.some(status => status.state === 'running' && status.alive);

function printStatus(run) {
  if (!run) { console.log('No load-test job has been started.'); return; }
  const [first] = run.statuses;
  const tail = status => (status.log_tail?.length ? `--- job.log (last ${status.log_tail.length} lines) ---\n${status.log_tail.join('\n')}` : '');
  const state = status => `${status.state}${status.state === 'running' && !status.alive ? ' — process not running; it ended unexpectedly' : ''}`;
  if (!first.slot) {
    console.log(`Job ${run.runId}: ${state(first)}${jobNodes(first).length === 1 ? ' (single node)' : ''}`);
    if (first.searches > 1) console.log(`Trial ${first.search} of ${first.searches}`);
    if (first.phase) console.log(`Current phase: ${first.phase}${first.rps ? ` at ${first.rps} RPS` : ' (open ramp)'}`);
    if (first.result?.verdict) console.log(`RESULT: ${first.result.verdict}`);
    if (first.error) console.log(`Error: ${first.error}`);
    if (tail(first)) console.log(tail(first));
  } else {
    console.log(`Job ${run.runId}: --split, ${run.statuses.length} sides, ${jobNodes(first).length} API node(s) each`);
    for (const [index, status] of run.statuses.entries()) {
      const progress = status.searches ? `trial ${status.search} of ${status.searches}` : 'starting';
      const phase = status.phase ? `, ${status.phase}${status.rps ? ` at ${status.rps} RPS` : ' (open ramp)'}` : '';
      console.log(`  ${unitLabel(run.units[index])}: ${state(status)}, ${progress}${phase}${status.error ? `, error: ${status.error}` : ''}`);
    }
    const reports = run.statuses.map(status => status.report).filter(report => report?.searches?.length);
    if (reports.length) console.log(`SO FAR: ${mergeReports(reports, resolve(temporary, 'merged.json')).verdict}`);
  }
  console.log(`Dashboard: node loadtest/tunnel.mjs grafana ${run.runId}`);
}

const fail = error => {
  console.error(`Stopped: ${error.message}. No automatic Docker/network repairs were attempted.`);
  process.exitCode = 1;
};

// Setup output is also written to results/<runId>/run.log. Returns a function that
// restores the console and closes the log.
function teeTo(path) {
  const log = createWriteStream(path, { mode: 0o600 });
  const originals = [process.stdout, process.stderr].map(stream => {
    const write = stream.write;
    stream.write = (chunk, ...rest) => { log.write(chunk); return write.call(stream, chunk, ...rest); };
    return [stream, write];
  });
  return () => {
    for (const [stream, write] of originals) stream.write = write;
    return new Promise(done => log.end(done));
  };
}

async function setupAndStart() {
  const runId = newRunId();
  const results = runDirectory(directory, runId);
  const stopLogging = teeTo(resolve(results, 'run.log'));
  try { await deploy(runId, results); }
  catch (error) { fail(error); }  // reported here so it also lands in run.log
  finally { await stopLogging(); }
}

// Validated before anything is deployed. The search picks every rate itself.
function runSettings() {
  const get = name => setting(config, name);
  if (get('TEST_SUITE') !== undefined && get('TEST_SUITE') !== 'ramp') throw Error('The standard suite was removed; the capacity search is the only test. Unset TEST_SUITE.');
  for (const name of ['RPS', 'MAX_RPS']) {
    if (get(name) !== undefined) throw Error(`${name} is not used: the capacity search finds the max on its own. Unset it.`);
  }
  if ((get('KEY_MODE') || 'distributed') !== 'distributed') throw Error('The capacity search requires KEY_MODE=distributed');
  // RUNS=N repeats the whole capacity search N times and averages the results.
  const runs = get('RUNS') === undefined ? 1 : Number(get('RUNS'));
  if (!Number.isInteger(runs) || runs < 1 || runs > 1000) throw Error('RUNS must be a whole number from 1 to 1000');
  if (get('PARALLEL') !== undefined) throw Error('PARALLEL was removed: parallel trials on one server slowed each other down. Use --split instead.');
  const shares = split ? splitRuns(runs) : [runs];
  // Optional faster search. Unset means the standard method (10 RPS start, +25%/min,
  // 2-minute holds, within 5%); results from different settings are not comparable.
  const number = (name, min, max) => {
    if (get(name) === undefined) return undefined;
    const value = Number(get(name));
    if (!Number.isInteger(value) || value < min || value > max) throw Error(`${name} must be a whole number from ${min} to ${max}`);
    return value;
  };
  const search = Object.fromEntries(Object.entries({
    start_rps: number('START_RPS', 1, 400),
    growth_percent: number('GROWTH_PERCENT', 1, 100),
    hold_seconds: number('HOLD_SECONDS', 20, 600),
    tolerance: number('TOLERANCE', 1, 25) === undefined ? undefined : number('TOLERANCE', 1, 25) / 100,
    stage_seconds: number('STAGE_SECONDS', 10, 120),
    cooldown_seconds: number('COOLDOWN_SECONDS', 0, 120),
    gap_seconds: number('GAP_SECONDS', 0, 600),
  }).filter(([, value]) => value !== undefined));
  const scriptEnv = Object.fromEntries(K6_SCRIPT_KEYS.filter(name => get(name) !== undefined).map(name => [name, String(get(name))]));
  return { runs, shares, scriptEnv, search };
}

async function deploy(runId, results) {
  const setupStarted = new Date().toISOString();
  console.log(`Run ${runId}: artifacts in ${results}`);
  const { runs, shares, scriptEnv, search } = runSettings();
  if (Object.keys(search).length) console.log(`Faster search settings: ${JSON.stringify(search)}`);
  // Read-only first: which addresses connect the servers. All load and scraping crosses them.
  const path = discover(captured);
  appIp = path.appHost;
  dbIp = path.dbHost;
  console.log(`Server network: APP ${path.appHost} (${path.appInterface}) <-> DB ${path.dbHost} (${path.dbInterface}), ${path.ms} ms`);
  let units;
  if (!split) {
    units = [makeUnit({ nodes: setupNodes })];
    console.log(`APP nodes: ${setupNodes.join(', ')}${singleNode ? ' (--single-node)' : ''}`);
  } else {
    units = SIDES.map(side => sideUnit(side.slot, setupNodes));
    console.log(`--split: trials per side ${shares.join(', ')}; ${setupNodes.length} API node(s) and their own PostgreSQL per side; each side's k6 on the other server`);
    for (const unit of units) console.log(`  ${unitLabel(unit)}: ${unit.nodes.join(', ')} + PostgreSQL ${unit.db.host}:${unit.db.port}`);
    // Every stack on a host shares its network namespace: no two may share a port.
    for (const host of ['app', 'db']) {
      hostPorts(units.filter(unit => unit.dbHost === host).map(unit => ({ slot: unit.slot, nodes: unit.nodes, db: true })),
        { dbBasePort: config.DB_PORT, extra: host === 'db' ? { prometheus: PROMETHEUS_PORT, grafana: GRAFANA_PORT, 'baseline PostgreSQL': Number(config.DB_PORT) } : {} });
    }
  }
  // Read-only checks on every host before any deployment.
  for (const unit of units) {
    for (const node of unit.nodes) await remote(unit.apiHost, nodePayload(unit, node, 'check'));
    await remote(unit.dbHost, dbPayload(unit, 'db-check'));
  }
  await remote('db', monitoringPayload('mon-check'));
  if (mode === '--check') {
    console.log('Preflight passed. No containers, images, or configuration changed.');
    return;
  }
  const running = currentRun();
  if (running && anyAlive(running)) throw Error(`Job ${running.runId} is still running; use --status, or --stop then --collect`);
  const started = [];
  try {
    const secretPath = resolve(directory, '.session-secret');
    if (!existsSync(secretPath)) writeFileSync(secretPath, randomBytes(32).toString('hex'), { mode: 0o600, flag: 'wx' });
    const secret = readFileSync(secretPath, 'utf8').trim();
    if (!/^[a-f0-9]{64}$/.test(secret)) throw Error('Invalid local .session-secret');
    const localNginx = readFileSync(resolve(directory, '../nginx/nginx.local.conf'), 'utf8');
    const keysByUnit = new Map();
    for (const unit of units) {
      // The database persists across runs; db-up only recreates it when its config changed.
      // Side A's log must hold the whole run (sliced at --collect): 100 x 100 MB.
      await remote(unit.dbHost, dbPayload(unit, 'db-up', { compose: dbStack(unit.db, { slot: unit.slot, logFiles: unit.remoteDb ? 100 : 5 }),
        environment: dbEnvironment(config) }));
      for (const node of unit.nodes) {
        // The first API applies migrations; a second joins as a recovery follower.
        // k6 on the DB server reaches APP-server nginx over the server network, DB-server nginx on loopback.
        await remote(unit.apiHost, nodePayload(unit, node, 'up', { compose: stack(node, unit),
          nginx: nginxConfig(localNginx, node, hostIp(unit.apiHost), unit.slot), nginx_main: nginxMain,
          environment: `DATABASE_URL=${nodeDatabaseUrl(unit.db.url, node)}\nSESSION_SECRET=${secret}\nMOCK_MODE=false\nRATE_LIMIT=${rateLimit}\n` }));
      }
      sql(unit, readFileSync(resolve(directory, 'smoke-seed.sql'), 'utf8'));
      const monitor = '00000000-0000-4000-8000-000000000003';
      const key = sql(unit, `SELECT api_key FROM monitors WHERE id='${monitor}'`);
      if (!/^[0-9a-f-]{36}$/i.test(key)) throw Error('Smoke fixture API key missing');
      const lastPing = () => sql(unit, `SELECT extract(epoch FROM last_ping_at) FROM monitors WHERE id='${monitor}'`);
      for (const node of unit.nodes) {
        const before = lastPing();
        await remote(unit.apiHost, nodePayload(unit, node, 'heartbeat', { key, monitor }));
        const after = lastPing();
        if (!after || Number(after) <= Number(before || 0)) throw Error(`${slotNode(node, unit.slot)}: heartbeat did not advance the test DB timestamp`);
        console.log(`${slotNode(node, unit.slot)}: PASS — heartbeat advanced last_ping_at in its test database`);
      }
      if (mode === '--smoke-only') continue;
      sql(unit, readFileSync(resolve(directory, 'seed.sql'), 'utf8'));
      const keys = sql(unit, "SELECT COALESCE(json_agg(api_key ORDER BY id),'[]'::json) FROM monitors WHERE user_id='00000000-0000-4000-8000-000000000002'");
      if (JSON.parse(keys).length < 2) throw Error('No seeded keys');
      // Reset right before load so the statistics cover the k6 traffic, not setup/seeding.
      sql(unit, 'CREATE EXTENSION IF NOT EXISTS pg_stat_statements; SELECT pg_stat_statements_reset();');
      keysByUnit.set(unit, keys);
    }
    if (mode === '--smoke-only') return;

    if (runs > 1) console.log(`Running ${runs} trials${split ? ' split across both sides' : ''}${Object.keys(search).length ? '' : ` (roughly ${Math.round(Math.max(...shares) * 30 / 60)} hours at ~30 min each)`}.`);
    const scrapes = units.flatMap(unit => unit.nodes.map(node => ({ address: hostIp(unit.apiHost), node, slot: unit.slot })));
    // A job on the APP host remote-writes across the server network, so Prometheus then also
    // listens on the DB host's server address (never every interface).
    const remoteWriteHost = units.some(unit => unit.jobHost === 'app') ? dbIp : undefined;
    await remote('db', monitoringPayload('mon-up', { files: monitoringFiles(directory, scrapes, remoteWriteHost) }));
    for (const [index, unit] of units.entries()) {
      // The job reaches its APIs on their server's network address; a --split side spreads
      // load over every proxy port (more client ports before TIME_WAIT caps the generator).
      const apiAddress = unit.apiHost === unit.jobHost ? '127.0.0.1' : hostIp(unit.apiHost);
      const targets = unit.nodes.flatMap(node => proxyPorts(node, unit.slot).map(port => `http://${apiAddress}:${port}`));
      const keys = keysByUnit.get(unit);
      const jobConfig = { run_id: runId, runs: shares[index], nodes: unit.nodes, setup_started: setupStarted, image: images.k6, search,
        script: 'breakpoint.js', targets, key_count: JSON.parse(keys).length, rate_limit: Number(rateLimit),
        env: { ...scriptEnv, BASE_URLS: targets.join(','), KEYS_FILE: '/scripts/keys.json' },
        k6_env: k6Options(unit.jobHost),
        // For the per-trial snapshots the job takes itself (query stats, slow log, API metrics, table sizes).
        db_user: unit.db.user, db_name: unit.db.name, stats_sql: STATS_SQL,
        metrics_targets: Object.fromEntries(unit.nodes.map(node => [node, `http://${apiAddress}:${nodePorts(node, unit.slot).apiMetrics}/metrics`])),
        ...(unit.slot ? { slot: unit.slot, host: unit.apiHost, k6_container: `${projectName('k6', unit.slot)}-load` } : {}),
        // Side A's database is on the other server: queried over the network (password sent
        // separately, never in config.json). Otherwise the job uses its local container.
        ...(unit.remoteDb ? { db_host: unit.db.host, db_port: unit.db.port, psql_image: images.postgres }
          : unit.slot ? { db_container: `${projectName('db', unit.slot)}-postgres-1` } : {}) };
      await remote(unit.jobHost, jobPayload(unit, 'job-start', { config: jobConfig, keys,
        ...(unit.remoteDb ? { db_password: config.POSTGRES_PASSWORD } : {}),
        job_script: readFileSync(resolve(directory, 'capacity_job.py'), 'utf8'),
        scripts: { 'breakpoint.js': readFileSync(resolve(directory, 'breakpoint.js'), 'utf8') } }));
      started.push(unit);
    }
    console.log(`
The load test is running on the server${split ? 's' : ''} and no longer needs this Mac.
  Progress:   node loadtest/run-k6.mjs --status
  Dashboard:  node loadtest/tunnel.mjs grafana ${runId}
              then open ${grafanaUrl(LOCAL_GRAFANA_PORT, runId)}
  When done:  node loadtest/run-k6.mjs --collect   (copies results here and tears down)
  Stop early: node loadtest/run-k6.mjs --stop`);
  } finally {
    // Anything short of every job started is stopped and torn down now, with its logs collected.
    if (started.length !== units.length) {
      for (const unit of started) await remote(unit.jobHost, jobPayload(unit, 'job-stop')).catch(() => {});
      await collect(runId, setupStarted, results, units);
    }
  }
}

const stopAll = async run => { for (const unit of run.units) await remote(unit.jobHost, jobPayload(unit, 'job-stop')); };

try {
  if (mode === '--status') {
    printStatus(currentRun());
  } else if (mode === '--stop') {
    const run = currentRun();
    if (!run) throw Error('No load-test job to stop');
    await stopAll(run);
    console.log('Then copy results and tear down with: node loadtest/run-k6.mjs --collect');
  } else if (mode === '--cancel') {
    // One step: stop the job(s) if running, wait for them to exit, then collect and tear down.
    let run = currentRun();
    if (!run) throw Error('No load-test job to cancel');
    if (anyAlive(run)) {
      await stopAll(run);
      for (let attempt = 0; attempt < 30 && anyAlive(run); attempt++) {
        await new Promise(done => setTimeout(done, 2000));
        run = currentRun();
      }
      if (anyAlive(run)) throw Error(`Job ${run.runId} did not stop within 60 s; nothing was torn down. Check --status and retry.`);
    }
    printStatus(run);
    await collect(run.runId, run.since, runDirectory(directory, run.runId), run.units);
  } else if (mode === '--collect') {
    const run = currentRun();
    if (!run) throw Error('No load-test job to collect');
    if (anyAlive(run)) throw Error(`Job ${run.runId} is still running; wait, or stop it with --stop first`);
    printStatus(run);
    await collect(run.runId, run.since, runDirectory(directory, run.runId), run.units);
  } else {
    await setupAndStart();
  }
} catch (error) {
  fail(error);
} finally {
  rmSync(temporary, { recursive: true, force: true });
}
