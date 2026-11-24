// Generates remote-only Compose stacks. Never run these Compose files on the Mac.
// APP host: two API stacks (node1, node2) side by side. DB host: PostgreSQL.
export const images = {
  backend: 'ghcr.io/vietnguyen2358/doggo:staging-sha-f724d9b5cbaeac71f6cf10a66c33c4299e982118',
  nginx: 'ghcr.io/vietnguyen2358/doggo-nginx:sha-71f6189ede1ff899aeea5bdae162316f93f1edf2',
  redis: 'redis:7-alpine',
  postgres: 'postgres:17-alpine',
  k6: 'grafana/k6:2.4.0',
  prometheus: 'prom/prometheus:v3.5.0',
  grafana: 'grafana/grafana:12.1.1',
};
export const stackImages = [images.backend, images.nginx, images.redis];

// Both stacks share the APP host's network namespace, so node2 is offset by 100.
export function nodePorts(node) {
  const offset = { node1: 0, node2: 100 }[node];
  if (offset === undefined) throw Error('Invalid remote node');
  const ports = { proxy: 18080, api: 18082, apiMetrics: 19092, nginxMetrics: 19300, redis: 16379 };
  return Object.fromEntries(Object.entries(ports).map(([name, port]) => [name, port + offset]));
}

// Production sizing: each API node and PostgreSQL get 1 CPU and 2 GB RAM.
// Only the API container is capped on the APP host; nginx/redis are not.
export const API_CPUS = 1;
export const API_MEMORY = '2g';
export const DB_CPUS = 1;
export const DB_MEMORY = '2g';
// Above Linux's default 1024, so open files never cap a ramp before the app does.
export const NGINX_NOFILE = 65536;

export function stack(node) {
  const p = nodePorts(node);
  const healthy = { condition: 'service_healthy' };
  // Docker keeps at most ~1 GB of logs per container, so multi-day runs (RUNS > 1)
  // cannot fill the disk; --collect gets the most recent part.
  const base = { pull_policy: 'never', network_mode: 'host', restart: 'no',
    logging: { driver: 'json-file', options: { 'max-size': '200m', 'max-file': '5' } } };
  const probe = url => ({ test: ['CMD', 'wget', '-q', '-O', '/dev/null', url], interval: '5s', timeout: '3s' });
  return { name: `doggo-k6-${node}`, services: {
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

// k6 on the DB host reaches nginx over the private server network (appIp); the
// runner's smoke checks use loopback. Metrics stay loopback-only.
export function nginxConfig(localConfig, node, appIp) {
  if (!/^\d{1,3}(\.\d{1,3}){3}$/.test(appIp || '')) throw Error('APP_HOST_IP must be an IPv4 address');
  const p = nodePorts(node);
  for (const needle of ['watchemgo:8080', 'listen 80;', 'listen 9300;']) {
    if (!localConfig.includes(needle)) throw Error(`nginx.local.conf no longer contains "${needle}"`);
  }
  return localConfig.replaceAll('watchemgo:8080', `127.0.0.1:${p.api}`)
    .replace('listen 80;', `listen 127.0.0.1:${p.proxy}; listen ${appIp}:${p.proxy};`).replace('listen 9300;', `listen 127.0.0.1:${p.nginxMetrics};`);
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

// Published only on the DB host's private address. The volume persists across runs.
export function dbStack(db) {
  return { name: 'doggo-k6-db', services: {
    postgres: { image: images.postgres, pull_policy: 'never', restart: 'unless-stopped', env_file: ['db.env'],
      // PostgreSQL runs across many test runs; each search saves its own log slice, so cap the total.
      logging: { driver: 'json-file', options: { 'max-size': '100m', 'max-file': '5' } },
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
