// Prometheus + Grafana run on the DB host next to k6, so dashboards keep recording
// while the Mac sleeps. View them from the Mac with `node tunnel.mjs grafana`.
import { readFileSync, readdirSync } from 'node:fs';
import { resolve, relative } from 'node:path';
import { images, nodePorts } from './remote-stack.mjs';

export const PROMETHEUS_PORT = 19090; // loopback on the DB host; k6 remote-writes here
export const GRAFANA_PORT = 13000;    // loopback on the DB host; reached via SSH forward
// Mac side of `node tunnel.mjs grafana`; distinct from the retired local stack's ports.
export const LOCAL_GRAFANA_PORT = 13100;
export const LOCAL_PROMETHEUS_PORT = 19190;

// scrapes: [{ address, node, slot }], one per API. Baseline APIs are slot 0.
export function prometheusConfig(scrapes) {
  return { global: { scrape_interval: '5s' }, scrape_configs: [{ job_name: 'watchemgo',
    static_configs: scrapes.map(({ address, node, slot = 0 }) => ({ targets: [`${address}:${nodePorts(node, slot).apiMetrics}`],
      labels: { node, slot: String(slot) } })) }] };
}

// Prometheus listens on the DB host's loopback; when a job on the APP host remote-writes
// to it (--split), also on the DB host's server-network address. Never every interface.
// Grafana stays loopback-only.
export function monitoringStack(remoteWriteHost) {
  const prometheusPorts = ['127.0.0.1', ...(remoteWriteHost ? [remoteWriteHost] : [])]
    .map(host_ip => ({ target: 9090, published: String(PROMETHEUS_PORT), host_ip, protocol: 'tcp' }));
  return { name: 'doggo-k6-monitoring', services: {
    prometheus: { image: images.prometheus, pull_policy: 'never', restart: 'unless-stopped',
      command: ['--config.file=/etc/prometheus/prometheus.json', '--storage.tsdb.path=/prometheus',
        '--storage.tsdb.retention.time=30d', '--web.enable-remote-write-receiver'],
      ports: prometheusPorts,
      volumes: ['./prometheus.json:/etc/prometheus/prometheus.json:ro', 'prometheus-data:/prometheus'],
      healthcheck: { test: ['CMD', 'wget', '-q', '-O', '/dev/null', 'http://127.0.0.1:9090/-/ready'], interval: '5s', timeout: '3s', retries: 12 } },
    grafana: { image: images.grafana, pull_policy: 'never', restart: 'unless-stopped',
      environment: { GF_AUTH_ANONYMOUS_ENABLED: 'true', GF_AUTH_ANONYMOUS_ORG_ROLE: 'Viewer',
        GF_AUTH_DISABLE_LOGIN_FORM: 'true', GF_USERS_ALLOW_SIGN_UP: 'false' },
      ports: [{ target: 3000, published: String(GRAFANA_PORT), host_ip: '127.0.0.1', protocol: 'tcp' }],
      volumes: ['grafana-data:/var/lib/grafana', './provisioning:/etc/grafana/provisioning:ro', './dashboards:/var/lib/grafana/dashboards:ro'],
      depends_on: { prometheus: { condition: 'service_healthy' } },
      healthcheck: { test: ['CMD', 'wget', '-q', '-O', '/dev/null', 'http://127.0.0.1:3000/api/health'], interval: '5s', timeout: '3s', retries: 24 } },
  }, volumes: { 'prometheus-data': {}, 'grafana-data': {} } };
}

// Everything the monitoring project needs on the DB host, as relative path -> content.
export function monitoringFiles(directory, scrapes, remoteWriteHost) {
  const provisioning = resolve(directory, '../monitoring/grafana/provisioning');
  const walk = folder => readdirSync(folder, { withFileTypes: true }).flatMap(entry =>
    entry.isDirectory() ? walk(resolve(folder, entry.name)) : [resolve(folder, entry.name)]);
  const files = Object.fromEntries(walk(provisioning).map(file => [`provisioning/${relative(provisioning, file)}`, readFileSync(file, 'utf8')]));
  return { ...files,
    'compose.json': JSON.stringify(monitoringStack(remoteWriteHost)),
    'prometheus.json': JSON.stringify(prometheusConfig(scrapes)),
    // One dashboard: k6 traffic/failures plus each API node's CPU and memory.
    'dashboards/k6-ramp.json': readFileSync(resolve(directory, 'grafana.json'), 'utf8') };
}

export function grafanaUrl(localPort, testid) {
  return `http://127.0.0.1:${localPort}/d/doggo-k6-heartbeat?var-testid=${encodeURIComponent(testid)}`;
}
