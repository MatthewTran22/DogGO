// Generates remote-only Compose stacks. Never run these Compose files on the Mac.
// Baseline (slot 0): API stacks node1/node2 on the APP host, PostgreSQL on the DB host.
// --split sides are slots 1 and 2: each its own PostgreSQL and API stack on one host,
// names prefixed sN- and ports offset by N * SLOT_PORT_STEP.
export const images = {
  backend: 'ghcr.io/vietnguyen2358/doggo:staging-sha-d1f82f7106cfc827d9bc65565bbd2f0a53104c56',
  nginx: 'ghcr.io/vietnguyen2358/doggo-nginx:sha-71f6189ede1ff899aeea5bdae162316f93f1edf2',
  redis: 'redis:7-alpine',
  postgres: 'postgres:17-alpine',
  k6: 'grafana/k6:2.4.0',
  prometheus: 'prom/prometheus:v3.5.0',
  grafana: 'grafana/grafana:12.1.1',
};
export const stackImages = [images.backend, images.nginx, images.redis];

export const MAX_SLOTS = 2;
export const SLOT_PORT_STEP = 1000;
const checkSlot = slot => {
  if (!Number.isInteger(slot) || slot < 0 || slot > MAX_SLOTS) throw Error('Invalid slot');
  return slot;
};
// Remote project and folder name: doggo-k6-node1 (baseline) or doggo-k6-s3-node1 (slot 3).
export const slotNode = (node, slot = 0) => (checkSlot(slot) ? `s${slot}-${node}` : node);
export const projectName = (node, slot = 0) => `doggo-k6-${slotNode(node, slot)}`;

// Every stack shares its host's network namespace: node2 is offset by 100, each slot by 1000.
// --split sides (slot > 0) also listen on SPLIT_EXTRA_PROXIES more proxy ports: the load
// generator opens a new connection per request and each closed client port stays in
// TIME_WAIT per destination, so spreading load over 4 ports raises that ceiling 4x.
export const SPLIT_EXTRA_PROXIES = 3;
export function nodePorts(node, slot = 0) {
  const offset = { node1: 0, node2: 100 }[node];
  if (offset === undefined) throw Error('Invalid remote node');
  const ports = { proxy: 18080, api: 18082, apiMetrics: 19092, nginxMetrics: 19300, redis: 16379 };
  if (checkSlot(slot)) for (let i = 1; i <= SPLIT_EXTRA_PROXIES; i++) ports[`proxy${i + 1}`] = 18090 + 10 * i;
  return Object.fromEntries(Object.entries(ports).map(([name, port]) => [name, port + offset + slot * SLOT_PORT_STEP]));
}
// Every port nginx serves heartbeats on (one for the baseline, four for a --split side).
export const proxyPorts = (node, slot = 0) => Object.entries(nodePorts(node, slot)).filter(([name]) => name.startsWith('proxy')).map(([, port]) => port);
export const dbPort = (basePort, slot = 0) => Number(basePort) + checkSlot(slot) * SLOT_PORT_STEP;

// Production sizing: each API node and PostgreSQL get 1 CPU and 2 GB RAM.
// Only the API container is capped on the APP host; nginx/redis are not.
export const API_CPUS = 1;
export const API_MEMORY = '2g';
export const DB_CPUS = 1;
export const DB_MEMORY = '2g';
// Above Linux's default 1024, so open files never cap a ramp before the app does.
export const NGINX_NOFILE = 65536;

export function stack(node, { slot = 0 } = {}) {
  const p = nodePorts(node, slot);
  const healthy = { condition: 'service_healthy' };
  // Docker keeps at most ~1 GB of logs per container, so multi-day runs (RUNS > 1)
  // cannot fill the disk; --collect gets the most recent part.
  const base = { pull_policy: 'never', network_mode: 'host', restart: 'no',
    logging: { driver: 'json-file', options: { 'max-size': '200m', 'max-file': '5' } } };
  const probe = url => ({ test: ['CMD', 'wget', '-q', '-O', '/dev/null', url], interval: '5s', timeout: '3s' });
  return { name: projectName(node, slot), services: {
    api: { ...base, image: images.backend, env_file: ['staging.env'], cpus: API_CPUS, mem_limit: API_MEMORY, memswap_limit: API_MEMORY,
      environment: { PORT: String(p.api), METRICS_PORT: String(p.apiMetrics) },
      // The first API to start also applies migrations to a fresh database.
      healthcheck: { ...probe(`http://127.0.0.1:${p.api}/health/ready`), retries: 24 } },
    redis: { ...base, image: images.redis,
      command: ['redis-server', '--bind', '127.0.0.1', '--port', String(p.redis), '--save', '', '--appendonly', 'no'],
      healthcheck: { test: ['CMD', 'redis-cli', '-p', String(p.redis), 'ping'], interval: '5s', timeout: '3s', retries: 6 } },
    nginx: { ...base, image: images.nginx,
      environment: { REDIS_URL: `redis://127.0.0.1:${p.redis}/0`, RATE_LIMIT: '${RATE_LIMIT:?RATE_LIMIT is required}' },
      ulimits: { nofile: { soft: NGINX_NOFILE, hard: NGINX_NOFILE } },
      volumes: ['./nginx-main.conf:/usr/local/openresty/nginx/conf/nginx.conf:ro', './nginx.conf:/etc/nginx/conf.d/nginx.conf:ro'],
      depends_on: { api: healthy, redis: healthy },
      healthcheck: { ...probe(`http://127.0.0.1:${p.proxy}/health/ready`), retries: 6 } },
  } };
}

// k6 reaches nginx over the private server network (listenIp): the baseline's k6 on the DB
// host, and each --split side's k6 on the other server. null listens on loopback only.
// The runner's smoke checks use loopback. Metrics stay loopback-only.
export function nginxConfig(localConfig, node, listenIp, slot = 0) {
  if (listenIp !== null && !/^\d{1,3}(\.\d{1,3}){3}$/.test(listenIp || '')) throw Error('APP_HOST_IP must be an IPv4 address');
  const p = nodePorts(node, slot);
  for (const needle of ['watchemgo:8080', 'listen 80;', 'listen 9300;']) {
    if (!localConfig.includes(needle)) throw Error(`nginx.local.conf no longer contains "${needle}"`);
  }
  return localConfig.replaceAll('watchemgo:8080', `127.0.0.1:${p.api}`)
    .replace('listen 80;', proxyPorts(node, slot).map(port => `listen 127.0.0.1:${port};${listenIp ? ` listen ${listenIp}:${port};` : ''}`).join(' ')).replace('listen 9300;', `listen 127.0.0.1:${p.nginxMetrics};`);
}
export const nginxMain = `worker_processes 1;
worker_rlimit_nofile ${NGINX_NOFILE};
error_log /dev/stderr warn;
env REDIS_URL;
env RATE_LIMIT;
events { worker_connections 4096; }
http {
  include mime.types;
  # rt = total request time; urt/uct = API response/connect time (test-only format).
  log_format timed '$remote_addr [$time_iso8601] "$request" $status $body_bytes_sent '
                   'rt=$request_time urt=$upstream_response_time uct=$upstream_connect_time "$http_user_agent"';
  access_log /dev/stdout timed;
  include /etc/nginx/conf.d/nginx.conf;
}
`;

// Test-only timing evidence. pg_stat_statements aggregates every query cheaply;
// statements and lock waits of 100ms or more are logged with the node name
// (application_name). Parameters are omitted so API keys never reach the log.
export const POSTGRES_SETTINGS = [
  'shared_preload_libraries=pg_stat_statements',
  'pg_stat_statements.track=all',
  'log_min_duration_statement=100',
  'log_lock_waits=on',
  'deadlock_timeout=100ms',
  'log_parameter_max_length=0',
  'log_line_prefix=%m [%p] %a ',
];

// Published only on db.host: a server-network address, or loopback when only its own
// host connects. The volume persists across runs. logFiles: how many 100 MB log files
// Docker keeps; a database whose job runs on another host is sliced from its full log
// at --collect, so that log must hold the whole run.
export function dbStack(db, { slot = 0, logFiles = 5 } = {}) {
  return { name: projectName('db', slot), services: {
    postgres: { image: images.postgres, pull_policy: 'never', restart: 'unless-stopped', env_file: ['db.env'],
      // PostgreSQL runs across many test runs; each search saves its own log slice, so cap the total.
      logging: { driver: 'json-file', options: { 'max-size': '100m', 'max-file': String(logFiles) } },
      cpus: DB_CPUS, mem_limit: DB_MEMORY, memswap_limit: DB_MEMORY,
      command: ['postgres', ...POSTGRES_SETTINGS.flatMap(setting => ['-c', setting])],
      ports: [{ target: 5432, published: String(db.port), host_ip: db.host, protocol: 'tcp' }],
      volumes: ['pgdata:/var/lib/postgresql/data'],
      healthcheck: { test: ['CMD-SHELL', 'pg_isready -U "$${POSTGRES_USER}" -d "$${POSTGRES_DB}"'], interval: '2s', timeout: '3s', retries: 30, start_period: '5s' } },
  }, volumes: { pgdata: {} } };
}

export function dbEnvironment(config) {
  return `POSTGRES_DB=${config.POSTGRES_DB}\nPOSTGRES_USER=${config.POSTGRES_USER}\nPOSTGRES_PASSWORD=${config.POSTGRES_PASSWORD}\nPOSTGRES_INITDB_ARGS=--auth-host=scram-sha-256\n`;
}
