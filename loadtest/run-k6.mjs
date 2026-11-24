// Two-server capacity test, driven from the Mac. See README.md.
//   node run-k6.mjs --setup                 deploy, smoke-check, seed, start the job on the DB host
//   node run-k6.mjs --setup --smoke-only    deploy, smoke-check, tear down (no load)
//   node run-k6.mjs --setup --check         read-only preflight on both servers
//   node run-k6.mjs --status | --stop | --collect   manage the running job
//   node run-k6.mjs --cancel                stop the job and tear everything down (keeps logs)
// APP host: both API stacks. DB host: PostgreSQL, Prometheus/Grafana and the job (k6),
// which runs detached so the Mac can sleep.
import { createHash, randomBytes } from 'node:crypto';
import { createWriteStream, existsSync, readFileSync, readdirSync, renameSync, rmSync, writeFileSync, mkdtempSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { dirname, resolve } from 'node:path';
import { fileURLToPath } from 'node:url';
import { sshCapture, sshStream } from './ssh.mjs';
import { loadConfig, setting, hostSsh, database, nodeDatabaseUrl } from './connection.mjs';
import { images, stackImages, nodePorts, stack, nginxConfig, nginxMain, dbStack, dbEnvironment } from './remote-stack.mjs';
import { monitoringFiles, grafanaUrl, PROMETHEUS_PORT, GRAFANA_PORT, LOCAL_GRAFANA_PORT } from './monitoring.mjs';
import { discover } from './network.mjs';
import { newRunId, runDirectory, parseArtifact, unpackArtifact } from './artifacts.mjs';

const USAGE = 'Usage: node run-k6.mjs --setup [--check | --smoke-only]\n       node run-k6.mjs --status | --stop | --collect | --cancel';
const args = process.argv.slice(2);
const setup = args[0] === '--setup';
const mode = setup ? (args[1] || '--start') : args[0];
if (args.length > 2 || (setup ? !['--start', '--check', '--smoke-only'].includes(mode) || (args[1] && args.length !== 2)
  : args.length !== 1 || !['--status', '--stop', '--collect', '--cancel'].includes(mode))) {
  console.error(USAGE);
  process.exit(2);
}

const directory = dirname(fileURLToPath(import.meta.url));
const { config, credentials } = loadConfig(directory);
// Addresses between the servers are discovered during setup, never configured.
let db = database(config);
let appIp;
let targets;
const app = hostSsh(credentials, 'app');
const dbSsh = hostSsh(credentials, 'db');
if (app.host === dbSsh.host && app.port === dbSsh.port) throw Error('APP and DB must be different servers');
const rateLimit = config.REMOTE_RATE_LIMIT;
if (!/^[1-9]\d*$/.test(rateLimit || '')) throw Error('REMOTE_RATE_LIMIT must be a positive integer in .env');
const nodes = ['node1', 'node2'];
const temporary = mkdtempSync(resolve(tmpdir(), 'doggo-k6-run-'));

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
const nodePayload = (node, action, extra = {}) => {
  const p = nodePorts(node);
  return { node, action, images: stackImages, ports: Object.values(p), proxy_port: p.proxy,
    metrics: { api: p.apiMetrics, nginx: p.nginxMetrics }, db_host: db.host, db_port: db.port, ...extra };
};
const dbPayload = (action, extra = {}) => ({ node: 'db', action, images: [images.postgres, images.k6], ports: [db.port],
  bind_host: db.host, db_name: db.name, db_user: db.user, ...extra });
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
const sql = text => captured('db', dbPayload('db-sql', { sql: text })).toString('utf8').trim();
const jobStatus = () => JSON.parse(captured('db', dbPayload('job-status')).toString('utf8') || '{}');
// Pull an archive back to the Mac, then delete the remote copy only after its digest
// verifies. On failure the remote copy stays for manual retrieval.
const CHUNK_BYTES = 64 * 1024 * 1024;
function fetchArchive(host, node, runId) {
  const { size, sha256 } = JSON.parse(captured(host, { node, action: 'fetch-info', run_id: runId }).toString('utf8'));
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
const K6_OPTIONS = {
  K6_PROMETHEUS_RW_SERVER_URL: `http://127.0.0.1:${PROMETHEUS_PORT}/api/v1/write`,
  K6_PROMETHEUS_RW_TREND_STATS: 'avg,max,p(95),p(99)',
  K6_PROMETHEUS_RW_PUSH_INTERVAL: '5s',
  K6_PROMETHEUS_RW_STALE_MARKERS: 'true',
  K6_SUMMARY_TREND_STATS: 'avg,min,med,max,p(90),p(95),p(99)',
  // Like a real cron/curl client: a new TCP connection for every heartbeat.
  K6_NO_CONNECTION_REUSE: 'true',
};

// Tear down both API stacks and bring every log and result back to results/<runId>.
async function collect(runId, since, results) {
  cleaning = true;
  for (const node of nodes) {
    try { await remote('app', nodePayload(node, 'down', { collect: runId })); }
    catch {
      console.error(`${node}: teardown failed; inspect doggo-k6-${node} on the APP host. Unrelated containers were not targeted.`);
      process.exitCode = 1;
    }
  }
  for (const node of nodes) await retrieve('app', node, runId, resolve(results, node));
  try {
    await remote('db', dbPayload('db-collect', { run_id: runId, since, stats_sql: STATS_SQL }));
    await retrieve('db', 'db', runId, resolve(results, 'db'));
    // Job results (capacity.json, phases.jsonl, summaries, k6 logs) belong at the run's top level.
    const job = resolve(results, 'db', 'job');
    if (existsSync(job)) {
      for (const name of readdirSync(job)) renameSync(resolve(job, name), resolve(results, name));
      rmSync(job, { recursive: true, force: true });
    }
  } catch (error) { console.error(`db: artifacts not collected (${error.message})`); }
  console.log(`Run artifacts: ${results}`);
}

function printStatus(status) {
  if (!status.run_id) { console.log('No load-test job has been started on the DB host.'); return; }
  console.log(`Job ${status.run_id}: ${status.state}${status.state === 'running' && !status.alive ? ' — process not running; it ended unexpectedly' : ''}`);
  if (status.searches > 1) console.log(`Search ${status.search} of ${status.searches}`);
  if (status.phase) console.log(`Current phase: ${status.phase}${status.rps ? ` at ${status.rps} RPS` : ' (open ramp)'}`);
  if (status.result?.verdict) console.log(`RESULT: ${status.result.verdict}`);
  if (status.error) console.log(`Error: ${status.error}`);
  if (status.log_tail?.length) console.log(`--- job.log (last ${status.log_tail.length} lines) ---\n${status.log_tail.join('\n')}`);
  console.log(`Dashboard: node loadtest/tunnel.mjs grafana ${status.run_id}`);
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

async function deploy(runId, results) {
  const setupStarted = new Date().toISOString();
  console.log(`Run ${runId}: artifacts in ${results}`);
  // Read-only checks on both hosts before any deployment.
  for (const node of nodes) await remote('app', nodePayload(node, 'check'));
  await remote('db', dbPayload('db-check'));
  await remote('db', monitoringPayload('mon-check'));
  const path = discover(captured);
  db = database(config, path.dbHost);
  appIp = path.appHost;
  targets = nodes.map(node => `http://${appIp}:${nodePorts(node).proxy}`);
  console.log(`Server network: APP ${path.appHost} (${path.appInterface}) <-> DB ${path.dbHost} (${path.dbInterface}), ${path.ms} ms`);
  if (mode === '--check') {
    console.log('Preflight passed. No containers, images, or configuration changed.');
    return;
  }
  // Validate run settings before deploying anything. The search picks every rate itself.
  const get = name => setting(config, name);
  if (get('TEST_SUITE') !== undefined && get('TEST_SUITE') !== 'ramp') throw Error('The standard suite was removed; the capacity search is the only test. Unset TEST_SUITE.');
  for (const name of ['RPS', 'MAX_RPS']) {
    if (get(name) !== undefined) throw Error(`${name} is not used: the capacity search finds the max on its own. Unset it.`);
  }
  if ((get('KEY_MODE') || 'distributed') !== 'distributed') throw Error('The capacity search requires KEY_MODE=distributed');
  // RUNS=N repeats the whole capacity search N times and averages the results.
  const runs = get('RUNS') === undefined ? 1 : Number(get('RUNS'));
  if (!Number.isInteger(runs) || runs < 1 || runs > 1000) throw Error('RUNS must be a whole number from 1 to 1000');
  const running = jobStatus();
  if (running.state === 'running' && running.alive) throw Error(`Job ${running.run_id} is still running on the DB host; use --status, or --stop then --collect`);
  let started = false;
  try {
    // The database persists across runs; db-up only recreates it when its config changed.
    await remote('db', dbPayload('db-up', { compose: dbStack(db), environment: dbEnvironment(config) }));
    const secretPath = resolve(directory, '.session-secret');
    if (!existsSync(secretPath)) writeFileSync(secretPath, randomBytes(32).toString('hex'), { mode: 0o600, flag: 'wx' });
    const secret = readFileSync(secretPath, 'utf8').trim();
    if (!/^[a-f0-9]{64}$/.test(secret)) throw Error('Invalid local .session-secret');
    const localNginx = readFileSync(resolve(directory, '../nginx/nginx.local.conf'), 'utf8');
    for (const node of nodes) {
      // The first API applies migrations; the second joins as a recovery follower.
      await remote('app', nodePayload(node, 'up', { compose: stack(node), nginx: nginxConfig(localNginx, node, appIp), nginx_main: nginxMain,
        environment: `DATABASE_URL=${nodeDatabaseUrl(db.url, node)}\nSESSION_SECRET=${secret}\nMOCK_MODE=false\nRATE_LIMIT=${rateLimit}\n` }));
    }
    sql(readFileSync(resolve(directory, 'smoke-seed.sql'), 'utf8'));
    const monitor = '00000000-0000-4000-8000-000000000003';
    const key = sql(`SELECT api_key FROM monitors WHERE id='${monitor}'`);
    if (!/^[0-9a-f-]{36}$/i.test(key)) throw Error('Smoke fixture API key missing');
    const lastPing = () => sql(`SELECT extract(epoch FROM last_ping_at) FROM monitors WHERE id='${monitor}'`);
    for (const node of nodes) {
      const before = lastPing();
      await remote('app', nodePayload(node, 'heartbeat', { key, monitor }));
      const after = lastPing();
      if (!after || Number(after) <= Number(before || 0)) throw Error(`${node}: heartbeat did not advance the test DB timestamp`);
      console.log(`${node}: PASS — heartbeat advanced last_ping_at in the DB host's test database`);
    }
    if (mode === '--smoke-only') return;

    if (runs > 1) console.log(`Repeating the capacity search ${runs} times (roughly ${Math.round(runs * 30 / 60)} hours at ~30 min each).`);
    sql(readFileSync(resolve(directory, 'seed.sql'), 'utf8'));
    const keys = sql("SELECT COALESCE(json_agg(api_key ORDER BY id),'[]'::json) FROM monitors WHERE user_id='00000000-0000-4000-8000-000000000002'");
    const keyCount = JSON.parse(keys).length;
    if (keyCount < 2) throw Error('No seeded keys');
    // Reset right before load so the statistics cover the k6 traffic, not setup/seeding.
    sql('CREATE EXTENSION IF NOT EXISTS pg_stat_statements; SELECT pg_stat_statements_reset();');
    await remote('db', monitoringPayload('mon-up', { files: monitoringFiles(directory, appIp) }));
    const scriptEnv = Object.fromEntries(K6_SCRIPT_KEYS.filter(name => get(name) !== undefined).map(name => [name, String(get(name))]));
    Object.assign(scriptEnv, { BASE_URLS: targets.join(','), KEYS_FILE: '/scripts/keys.json' });
    const jobConfig = { run_id: runId, runs, setup_started: setupStarted, image: images.k6,
      script: 'breakpoint.js', targets, key_count: keyCount, rate_limit: Number(rateLimit),
      env: scriptEnv, k6_env: K6_OPTIONS,
      // For the per-search snapshots the job takes itself (query stats, slow log, API metrics, table sizes).
      db_user: db.user, db_name: db.name, stats_sql: STATS_SQL,
      metrics_targets: Object.fromEntries(nodes.map(node => [node, `http://${appIp}:${nodePorts(node).apiMetrics}/metrics`])) };
    await remote('db', dbPayload('job-start', { config: jobConfig, keys,
      job_script: readFileSync(resolve(directory, 'capacity_job.py'), 'utf8'),
      scripts: { 'breakpoint.js': readFileSync(resolve(directory, 'breakpoint.js'), 'utf8') } }));
    started = true;
    console.log(`
The load test is running on the DB host and no longer needs this Mac.
  Progress:   node loadtest/run-k6.mjs --status
  Dashboard:  node loadtest/tunnel.mjs grafana ${runId}
              then open ${grafanaUrl(LOCAL_GRAFANA_PORT, runId)}
  When done:  node loadtest/run-k6.mjs --collect   (copies results here and tears down)
  Stop early: node loadtest/run-k6.mjs --stop`);
  } finally {
    // Anything short of a started job is torn down now, with its logs collected.
    if (!started) await collect(runId, setupStarted, results);
  }
}

try {
  if (mode === '--status') {
    printStatus(jobStatus());
  } else if (mode === '--stop') {
    await remote('db', dbPayload('job-stop'));
    console.log('Then copy results and tear down with: node loadtest/run-k6.mjs --collect');
  } else if (mode === '--cancel') {
    // One step: stop the job if it is running, wait for it to exit, then collect and tear down.
    let status = jobStatus();
    if (!status.run_id) throw Error('No load-test job to cancel');
    if (status.state === 'running' && status.alive) {
      await remote('db', dbPayload('job-stop'));
      for (let attempt = 0; attempt < 30 && status.state === 'running' && status.alive; attempt++) {
        await new Promise(done => setTimeout(done, 2000));
        status = jobStatus();
      }
      if (status.state === 'running' && status.alive) throw Error(`Job ${status.run_id} did not stop within 60 s; nothing was torn down. Check --status and retry.`);
    }
    printStatus(status);
    await collect(status.run_id, status.setup_started || status.started, runDirectory(directory, status.run_id));
  } else if (mode === '--collect') {
    const status = jobStatus();
    if (!status.run_id) throw Error('No load-test job to collect');
    if (status.state === 'running' && status.alive) throw Error(`Job ${status.run_id} is still running; wait, or stop it with --stop first`);
    printStatus(status);
    await collect(status.run_id, status.setup_started || status.started, runDirectory(directory, status.run_id));
  } else {
    await setupAndStart();
  }
} catch (error) {
  fail(error);
} finally {
  rmSync(temporary, { recursive: true, force: true });
}
