// Configuration: .env (database, rate limit, run settings) and .env.ssh (logins for
// the APP and DB servers). Reading config never touches the network.
import { readFileSync } from 'node:fs';
import { resolve } from 'node:path';
import { dbPort } from './remote-stack.mjs';

export function readEnv(path) {
  const values = {};
  for (const line of readFileSync(path, 'utf8').split(/\r?\n/)) {
    if (!line.trim() || line.trimStart().startsWith('#')) continue;
    const match = /^([A-Z0-9_]+)=(.*)$/.exec(line.trim());
    if (!match) throw Error('Invalid env entry');
    let value = match[2].trim();
    if (value.startsWith("'") || value.startsWith('"')) {
      if (value.length < 2 || !value.endsWith(value[0])) throw Error('Unclosed env quote');
      value = value.slice(1, -1);
    }
    values[match[1]] = value;
  }
  return values;
}

export function loadConfig(directory) {
  return { config: readEnv(resolve(directory, '.env')), credentials: readEnv(resolve(directory, '.env.ssh')) };
}

// A run setting: the shell wins over .env, so `RUNS=5 node run-k6.mjs ...` works.
export const setting = (config, name, shell = process.env) => shell[name] ?? config[name];

export function hostSsh(credentials, host) {
  if (!['app', 'db'].includes(host)) throw Error('Choose app or db');
  const prefix = host.toUpperCase();
  const value = { host: credentials[`${prefix}_SSH_HOST`], user: credentials[`${prefix}_SSH_USER`],
    password: credentials[`${prefix}_SSH_PASSWORD`], port: credentials[`${prefix}_SSH_PORT`] || '22' };
  if (!/^[a-zA-Z0-9][a-zA-Z0-9.:-]*$/.test(value.host || '') || !/^[a-zA-Z0-9_][a-zA-Z0-9_.-]*$/.test(value.user || '')
    || !/^\d+$/.test(value.port) || Number(value.port) < 1 || Number(value.port) > 65535 || !value.password) {
    throw Error(`${host}: missing or invalid ${prefix}_SSH_* settings in .env.ssh`);
  }
  return value;
}

// A specific unicast address of the DB server. Not limited to RFC 1918, since a
// server-to-server network may use other ranges. Wildcard, loopback, link-local and
// multicast are refused so PostgreSQL is never published on every interface.
function specificIPv4(ip) {
  if (!/^\d{1,3}(\.\d{1,3}){3}$/.test(ip || '')) return false;
  const [a, b, c, d] = ip.split('.').map(Number);
  if ([a, b, c, d].some(n => n > 255)) return false;
  return !(a === 0 || a === 127 || (a === 169 && b === 254) || a >= 224);
}

// Baseline: the APIs on the APP host connect straight to the DB host; `host` is
// discovered on each run (network.mjs). --split side N: its PostgreSQL is on its own
// server at DB_PORT + N * 1000, on that server's network address (side A, whose job
// runs on the other server) or loopback (side B). The rest is from .env.
export function database(config, host, slot = 0) {
  if (host !== undefined && !specificIPv4(host) && !(slot && host === '127.0.0.1')) {
    throw Error('The DB server address must be a specific IPv4 address (not wildcard or loopback)');
  }
  if (!/^\d+$/.test(config.DB_PORT || '') || Number(config.DB_PORT) < 1024 || Number(config.DB_PORT) > 65535) throw Error('DB_PORT must be 1024..65535');
  if (!/^[a-z][a-z0-9_]*_test$/.test(config.POSTGRES_DB || '')) throw Error('POSTGRES_DB must be a dedicated database name ending in _test');
  if (!/^[a-z][a-z0-9_]*$/.test(config.POSTGRES_USER || '')) throw Error('POSTGRES_USER must be a simple lowercase identifier');
  if (!/^[A-Za-z0-9_-]{24,}$/.test(config.POSTGRES_PASSWORD || '')) throw Error('POSTGRES_PASSWORD must be a random URL-safe value of at least 24 characters');
  const sslmode = config.DB_SSLMODE || 'disable';
  if (!['disable', 'require', 'verify-full'].includes(sslmode)) throw Error('Invalid DB_SSLMODE');
  const port = dbPort(config.DB_PORT, slot);
  const url = host === undefined ? undefined
    : `postgres://${encodeURIComponent(config.POSTGRES_USER)}:${encodeURIComponent(config.POSTGRES_PASSWORD)}@${host}:${port}/${encodeURIComponent(config.POSTGRES_DB)}?sslmode=${sslmode}`;
  return { host, port, name: config.POSTGRES_DB, user: config.POSTGRES_USER, url };
}

// pgx reads application_name from the URL, so Postgres logs name the node.
export function nodeDatabaseUrl(url, node) {
  if (!['node1', 'node2'].includes(node)) throw Error('Invalid remote node');
  const parsed = new URL(url);
  parsed.searchParams.set('application_name', node);
  return parsed.toString();
}
