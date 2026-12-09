// View the DB host's Grafana/Prometheus from the Mac. Open it whenever you want;
// the test and its metrics keep running without it. Ctrl-C closes the tunnel.
// Usage: node tunnel.mjs grafana [RUN_ID]
import { execFile } from 'node:child_process';
import { connect, createServer } from 'node:net';
import { sshSpawn } from './ssh.mjs';
import { GRAFANA_PORT, PROMETHEUS_PORT, LOCAL_GRAFANA_PORT, LOCAL_PROMETHEUS_PORT, grafanaUrl } from './monitoring.mjs';

if (process.argv[2] !== 'grafana') {
  console.error('Usage: node tunnel.mjs grafana [RUN_ID]');
  process.exit(2);
}
const url = process.argv[3] ? grafanaUrl(LOCAL_GRAFANA_PORT, process.argv[3]) : `http://127.0.0.1:${LOCAL_GRAFANA_PORT}`;
const portOpen = port => new Promise(done => {
  const socket = connect(port, '127.0.0.1', () => { socket.end(); done(true); });
  socket.on('error', () => done(false));
});
// Refuse to start if a port is taken, so "Tunnel open" can only mean this tunnel.
for (const port of [LOCAL_GRAFANA_PORT, LOCAL_PROMETHEUS_PORT]) {
  const free = await new Promise(done => {
    const server = createServer().once('error', () => done(false));
    server.listen({ host: '127.0.0.1', port, exclusive: true }, () => server.close(() => done(true)));
  });
  if (!free) {
    console.error(`Port ${port} is already in use, probably by another open tunnel. Close it first (check: lsof -nP -iTCP:${port} -sTCP:LISTEN).`);
    process.exit(1);
  }
}

console.log('Connecting to the DB server (the password is sent automatically)...');
// Own process group, so closing the tunnel stops ssh too, not just expect.
const { child, redact } = sshSpawn('db', { timeoutSeconds: Infinity, detached: true,
  options: ['-N', '-L', `127.0.0.1:${LOCAL_GRAFANA_PORT}:127.0.0.1:${GRAFANA_PORT}`, '-L', `127.0.0.1:${LOCAL_PROMETHEUS_PORT}:127.0.0.1:${PROMETHEUS_PORT}`] });
// Hide the login banner and password prompt; keep anything else (errors) visible.
const noise = /^\s*(\*|.*password[^:\r\n]*:\s*$|Last login)/i;
for (const stream of [child.stdout, child.stderr]) stream.on('data', chunk => {
  for (const line of redact(chunk).split(/\r?\n/)) if (line.trim() && !noise.test(line)) console.log(line);
});
const closeAll = () => { try { process.kill(-child.pid, 'SIGTERM'); } catch { /* already closed */ } };
for (const signal of ['SIGINT', 'SIGTERM', 'SIGHUP']) process.on(signal, () => { closeAll(); process.exit(0); });
process.on('exit', closeAll);
child.on('exit', code => {
  if (code) console.error(`Tunnel closed (ssh exit ${code}).`);
  process.exitCode = code ?? 1;
});
// The forward is silent once up, so say so explicitly.
for (let attempt = 0; attempt < 60 && child.exitCode === null; attempt++) {
  if (await portOpen(LOCAL_GRAFANA_PORT)) {
    console.log(`Tunnel open. Grafana: ${url}`);
    console.log(`Prometheus: http://127.0.0.1:${LOCAL_PROMETHEUS_PORT}`);
    console.log('Keep this running while you watch; Ctrl-C closes it (the test keeps running).');
    if (process.platform === 'darwin') execFile('open', [url], () => {});
    break;
  }
  await new Promise(done => setTimeout(done, 500));
}
