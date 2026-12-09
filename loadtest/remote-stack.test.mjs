import test from 'node:test';
import assert from 'node:assert/strict';
import { readFileSync, mkdtempSync, writeFileSync, rmSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { resolve } from 'node:path';
import { spawnSync } from 'node:child_process';
import { stack, nodePorts, proxyPorts, SPLIT_EXTRA_PROXIES, dbPort, slotNode, projectName, nginxConfig, nginxMain, dbStack, dbEnvironment, images, API_CPUS, API_MEMORY, DB_CPUS, DB_MEMORY, NGINX_NOFILE } from './remote-stack.mjs';
import { monitoringStack, monitoringFiles, prometheusConfig, grafanaUrl } from './monitoring.mjs';

const localNginx = readFileSync(new URL('../nginx/nginx.local.conf', import.meta.url), 'utf8');

test('two stacks share one host without port collisions', () => {
  const [a, b] = ['node1', 'node2'].map(node => nodePorts(node));
  const all = [...Object.values(a), ...Object.values(b)];
  assert.equal(new Set(all).size, all.length);
  assert.equal(a.proxy, 18080);
  assert.equal(b.proxy, 18180);
  assert.throws(() => nodePorts('node3'));
});

test('stacks run api, nginx and redis only, from cached images, API sized like a production node', () => {
  for (const node of ['node1', 'node2']) {
    const compose = stack(node);
    const p = nodePorts(node);
    assert.equal(compose.name, `doggo-k6-${node}`);
    assert.deepEqual(Object.keys(compose.services).sort(), ['api', 'nginx', 'redis']);
    for (const service of Object.values(compose.services)) {
      assert.equal(service.pull_policy, 'never');
      assert.equal(service.build, undefined);
      assert.equal(service.network_mode, 'host');
    }
    assert.equal(compose.services.api.cpus, API_CPUS);
    assert.deepEqual([API_CPUS, API_MEMORY], [1, '2g']);
    assert.equal(compose.services.api.mem_limit, '2g');
    assert.equal(compose.services.api.memswap_limit, '2g', 'no swap beyond 2 GB');
    assert.equal(compose.services.nginx.cpus, undefined);
    assert.deepEqual(compose.services.api.environment, { PORT: String(p.api), METRICS_PORT: String(p.apiMetrics) });
    assert.equal(compose.services.nginx.ulimits.nofile.soft, NGINX_NOFILE);
    assert.ok(compose.services.redis.command.includes('127.0.0.1') && compose.services.redis.command.includes(String(p.redis)));
    assert.equal(compose.services.nginx.environment.REDIS_URL, `redis://127.0.0.1:${p.redis}/0`);
  }
  assert.throws(() => stack('unexpected'));
});

test('nginx keeps rate limiting, listens on loopback and the private network, proxies to its own API', () => {
  const node2 = nginxConfig(localNginx, 'node2', '192.0.2.10');
  assert.ok(node2.includes('ratelimit.check()'));
  assert.ok(node2.includes('listen 127.0.0.1:18180;'));
  assert.ok(node2.includes('listen 192.0.2.10:18180;'), 'k6 on the DB host reaches nginx here');
  assert.ok(!node2.includes('192.0.2.10:19400'), 'metrics stay loopback-only');
  assert.ok(node2.includes('listen 127.0.0.1:19400;'));
  assert.ok(node2.includes('proxy_pass http://127.0.0.1:18182'));
  assert.ok(!node2.includes('watchemgo:8080') && !node2.includes('18082'));
  assert.throws(() => nginxConfig('server {}', 'node1', '192.0.2.10'), /no longer contains/);
  assert.throws(() => nginxConfig(localNginx, 'node1', ''), /APP_HOST_IP/);
  assert.match(nginxMain, /worker_rlimit_nofile 65536;/);
  assert.match(nginxMain, /access_log \/dev\/stdout timed;/);
  for (const field of ['rt=$request_time', 'urt=$upstream_response_time', 'uct=$upstream_connect_time']) assert.ok(nginxMain.includes(field), field);
});

test('database stack publishes only on the private address with timing settings', () => {
  const compose = dbStack({ host: '192.0.2.20', port: 15432 });
  const postgres = compose.services.postgres;
  assert.equal(postgres.image, images.postgres);
  assert.equal(postgres.pull_policy, 'never');
  assert.deepEqual([postgres.cpus, postgres.mem_limit, postgres.memswap_limit], [DB_CPUS, DB_MEMORY, DB_MEMORY]);
  assert.deepEqual([DB_CPUS, DB_MEMORY], [1, '2g']);
  assert.deepEqual(postgres.ports, [{ target: 5432, published: '15432', host_ip: '192.0.2.20', protocol: 'tcp' }]);
  for (const setting of ['shared_preload_libraries=pg_stat_statements', 'log_min_duration_statement=100', 'log_lock_waits=on', 'log_parameter_max_length=0']) {
    assert.ok(postgres.command.includes(setting), setting);
  }
  assert.ok(compose.volumes.pgdata);
  assert.deepEqual(postgres.logging, { driver: 'json-file', options: { 'max-size': '100m', 'max-file': '5' } }, 'log capped');
});

test('Docker Compose validates every generated stack without starting containers', () => {
  const directory = mkdtempSync(resolve(tmpdir(), 'doggo-compose-validation-'));
  try {
    writeFileSync(resolve(directory, 'staging.env'), 'DATABASE_URL=postgres://test:test@192.0.2.20:15432/doggo_test\nSESSION_SECRET=test-only\nRATE_LIMIT=60\n');
    writeFileSync(resolve(directory, 'db.env'), dbEnvironment({ POSTGRES_DB: 'doggo_test', POSTGRES_USER: 'watchemgo', POSTGRES_PASSWORD: 'x'.repeat(32) }));
    const validate = (compose, envFile) => {
      const file = resolve(directory, 'compose.json');
      writeFileSync(file, JSON.stringify(compose));
      const result = spawnSync('docker', ['compose', '--env-file', resolve(directory, envFile), '-f', file, 'config', '--quiet'], { encoding: 'utf8' });
      assert.equal(result.status, 0, result.stderr || result.error?.message);
    };
    for (const node of ['node1', 'node2']) validate(stack(node), 'staging.env');
    validate(dbStack({ host: '192.0.2.20', port: 15432 }), 'db.env');
    validate(monitoringStack(), 'db.env');
    // --split side stacks.
    validate(stack('node1', { slot: 1 }), 'staging.env');
    validate(dbStack({ host: '192.0.2.10', port: dbPort(15432, 1) }, { slot: 1, logFiles: 100 }), 'db.env');
    validate(dbStack({ host: '127.0.0.1', port: dbPort(15432, 2) }, { slot: 2 }), 'db.env');
  } finally { rmSync(directory, { recursive: true, force: true }); }
});

test('nginx RATE_LIMIT has no silent default', () => {
  assert.match(stack('node1').services.nginx.environment.RATE_LIMIT, /:\?/);
});

test('monitoring runs beside k6 on loopback, scrapes both APIs and ships the dashboards', () => {
  const compose = monitoringStack();
  for (const service of Object.values(compose.services)) {
    assert.equal(service.pull_policy, 'never');
    assert.ok(service.ports.every(port => port.host_ip === '127.0.0.1'), 'reachable only via SSH forward');
  }
  assert.ok(compose.services.prometheus.command.includes('--web.enable-remote-write-receiver'));
  const both = [{ address: '192.0.2.10', node: 'node1' }, { address: '192.0.2.10', node: 'node2' }];
  const targets = prometheusConfig(both).scrape_configs[0].static_configs;
  assert.deepEqual(targets.map(t => [t.targets[0], t.labels.node, t.labels.slot]), [['192.0.2.10:19092', 'node1', '0'], ['192.0.2.10:19192', 'node2', '0']]);
  // --single-node: Prometheus scrapes only node1, so no target is permanently down.
  assert.deepEqual(JSON.parse(monitoringFiles(new URL('.', import.meta.url).pathname, [both[0]])['prometheus.json'])
    .scrape_configs[0].static_configs.map(t => t.labels.node), ['node1']);
  const files = monitoringFiles(new URL('.', import.meta.url).pathname, both);
  for (const name of ['compose.json', 'prometheus.json', 'dashboards/k6-ramp.json',
    'provisioning/datasources/prometheus.yml', 'provisioning/dashboards/dashboards.yml']) assert.ok(files[name], name);
  assert.ok(Object.keys(files).every(name => !name.startsWith('/') && !name.includes('..')));
  assert.ok(!files['dashboards/remote-k6.json'], 'a single dashboard');
  const panels = JSON.parse(files['dashboards/k6-ramp.json']).panels;
  assert.ok(panels.some(panel => panel.targets.some(t => t.expr.includes('process_cpu_seconds_total') && t.legendFormat.includes('{{node}}'))),
    'API CPU per node');
  assert.equal(grafanaUrl(13100, 'remote-x'), 'http://127.0.0.1:13100/d/doggo-k6-heartbeat?var-testid=remote-x');
});

test('--split: each side\'s API is scraped on its own server with its side label', () => {
  const scrapes = [{ address: '192.0.2.10', node: 'node1', slot: 1 }, { address: '192.0.2.20', node: 'node1', slot: 2 }];
  const targets = prometheusConfig(scrapes).scrape_configs[0].static_configs;
  assert.deepEqual(targets.map(t => [t.targets[0], t.labels.slot]), [['192.0.2.10:20092', '1'], ['192.0.2.20:21092', '2']]);
});

test('--split side stacks are named per side, keep production sizing, and side A keeps its whole log', () => {
  assert.equal(slotNode('node1'), 'node1');
  assert.equal(slotNode('db', 2), 's2-db');
  assert.equal(projectName('node1', 1), 'doggo-k6-s1-node1');
  assert.throws(() => slotNode('node1', 3), /slot/);
  assert.throws(() => nodePorts('node1', -1), /slot/);
  assert.equal(nodePorts('node1', 2).proxy, 20080);
  assert.equal(dbPort('15432', 1), 16432);
  const compose = stack('node1', { slot: 1 });
  assert.equal(compose.name, 'doggo-k6-s1-node1');
  assert.equal(compose.services.api.cpus, API_CPUS);
  assert.ok(Object.values(compose.services).every(service => !('cpuset' in service)), 'no core pinning');
  // Side A: published on its server's network address (its job queries it from the DB server).
  const sideA = dbStack({ host: '192.0.2.10', port: 16432 }, { slot: 1, logFiles: 100 });
  assert.equal(sideA.name, 'doggo-k6-s1-db');
  assert.deepEqual(sideA.services.postgres.ports.map(p => [p.host_ip, p.published]), [['192.0.2.10', '16432']]);
  assert.equal(sideA.services.postgres.logging.options['max-file'], '100', 'holds the whole run for slicing at --collect');
  assert.equal(sideA.services.postgres.cpus, DB_CPUS);
  assert.equal(dbStack({ host: '127.0.0.1', port: 17432 }, { slot: 2 }).services.postgres.logging.options['max-file'], '5');
  // Each side's k6 runs on the other server and spreads load over 4 proxy ports, so the
  // generator's per-destination client-port limit is 4x higher. The baseline keeps one.
  assert.deepEqual(proxyPorts('node1'), [18080]);
  assert.deepEqual(proxyPorts('node1', 2), [20080, 20100, 20110, 20120]);
  assert.equal(proxyPorts('node1', 1).length, 1 + SPLIT_EXTRA_PROXIES);
  const localNginx = readFileSync(new URL('../nginx/nginx.local.conf', import.meta.url), 'utf8');
  const sideB = nginxConfig(localNginx, 'node1', '192.0.2.20', 2);
  for (const port of proxyPorts('node1', 2)) {
    assert.match(sideB, new RegExp(`listen 127\\.0\\.0\\.1:${port};`), 'loopback for the smoke check');
    assert.match(sideB, new RegExp(`listen 192\\.0\\.2\\.20:${port};`), 'server network for k6 on the other server');
  }
  assert.equal((nginxConfig(localNginx, 'node1', null, 2).match(/listen 192/g) || []).length, 0, 'null listens on loopback only');
});

test('--split: Prometheus also listens on the DB server address when k6 on the APP server writes to it', () => {
  assert.deepEqual(monitoringStack('192.0.2.20').services.prometheus.ports.map(p => p.host_ip), ['127.0.0.1', '192.0.2.20']);
  assert.deepEqual(monitoringStack().services.prometheus.ports.map(p => p.host_ip), ['127.0.0.1'], 'baseline: loopback only');
  assert.ok(monitoringStack('192.0.2.20').services.grafana.ports.every(p => p.host_ip === '127.0.0.1'), 'Grafana stays loopback-only');
});

test('container logs are capped so multi-day runs cannot fill the disk', () => {
  for (const service of Object.values(stack('node1').services)) {
    assert.deepEqual(service.logging, { driver: 'json-file', options: { 'max-size': '200m', 'max-file': '5' } });
  }
});
