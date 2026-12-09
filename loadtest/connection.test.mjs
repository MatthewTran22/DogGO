import test from 'node:test';
import assert from 'node:assert/strict';
import { mkdtempSync, rmSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { resolve } from 'node:path';
import { readEnv, setting, hostSsh, database, nodeDatabaseUrl } from './connection.mjs';

const config = { DB_PORT: '15432', POSTGRES_USER: 'watchemgo',
  POSTGRES_PASSWORD: 'a'.repeat(32), POSTGRES_DB: 'doggo_remote_test', DB_SSLMODE: 'disable' };

test('run settings come from the shell first, then .env', () => {
  const config = { RUNS: '10', REQUEST_TIMEOUT: '10s' };
  assert.equal(setting(config, 'RUNS', { RUNS: '100' }), '100');
  assert.equal(setting(config, 'REQUEST_TIMEOUT', {}), '10s');
  assert.equal(setting(config, 'RUNS', { RUNS: '' }), '', 'an explicitly empty shell value still wins');
  assert.equal(setting({}, 'RUNS', {}), undefined);
});

test('readEnv parses plain and quoted values and rejects malformed lines', () => {
  const directory = mkdtempSync(resolve(tmpdir(), 'doggo-env-'));
  try {
    const file = resolve(directory, '.env');
    writeFileSync(file, "# comment\nA=1\nB='two words'\n\nC=\"x=y\"\n");
    assert.deepEqual(readEnv(file), { A: '1', B: 'two words', C: 'x=y' });
    writeFileSync(file, "lower=1\n");
    assert.throws(() => readEnv(file), /Invalid env entry/);
    writeFileSync(file, "A='open\n");
    assert.throws(() => readEnv(file), /Unclosed/);
  } finally { rmSync(directory, { recursive: true, force: true }); }
});

test('hostSsh validates each host and defaults only the SSH port', () => {
  const settings = { APP_SSH_HOST: 'app-host.example', APP_SSH_USER: 'tester', APP_SSH_PASSWORD: 'pw' };
  assert.deepEqual(hostSsh(settings, 'app'), { host: 'app-host.example', user: 'tester', password: 'pw', port: '22' });
  assert.throws(() => hostSsh(settings, 'db'), /DB_SSH/);
  assert.throws(() => hostSsh({ ...settings, APP_SSH_HOST: 'bad host;rm' }, 'app'));
  assert.throws(() => hostSsh({ ...settings, APP_SSH_PORT: '70000' }, 'app'));
  assert.throws(() => hostSsh(settings, 'node1'), /app or db/);
});

test('database URL targets the discovered DB address; config never holds an address', () => {
  const result = database({ ...config, POSTGRES_PASSWORD: 'Ab-_' + 'x'.repeat(24) }, '192.0.2.20');
  assert.equal(result.host, '192.0.2.20');
  assert.equal(result.port, 15432);
  assert.equal(result.url, `postgres://watchemgo:Ab-_${'x'.repeat(24)}@192.0.2.20:15432/doggo_remote_test?sslmode=disable`);
  const beforeDiscovery = database(config);
  assert.deepEqual([beforeDiscovery.host, beforeDiscovery.url, beforeDiscovery.name], [undefined, undefined, 'doggo_remote_test']);
});

test('database settings reject wildcard/loopback addresses, weak passwords and non-test databases', () => {
  for (const host of ['', '0.0.0.0', '127.0.0.1', '169.254.1.1', '224.0.0.1', '10.0.0.999', 'db-host']) assert.throws(() => database(config, host), host);
  assert.equal(database(config, '203.0.113.20').host, '203.0.113.20', 'a server network outside RFC 1918 is accepted');
  // --split side N: its own PostgreSQL at DB_PORT + N * 1000, on loopback (side B) or its
  // server's network address (side A); never a wildcard.
  const sideB = database(config, '127.0.0.1', 2);
  assert.equal(sideB.port, Number(config.DB_PORT) + 2000);
  assert.match(sideB.url, new RegExp(`@127\\.0\\.0\\.1:${sideB.port}/`));
  assert.equal(database(config, '192.0.2.10', 1).port, Number(config.DB_PORT) + 1000);
  assert.equal(database(config, undefined, 1).url, undefined, 'before discovery');
  assert.throws(() => database(config, '0.0.0.0', 1), /specific/);
  assert.throws(() => database({ ...config, DB_PORT: '80' }));
  assert.throws(() => database({ ...config, POSTGRES_PASSWORD: 'short' }));
  assert.throws(() => database({ ...config, POSTGRES_DB: 'watchemgo' }), /_test/);
  assert.throws(() => database({ ...config, DB_SSLMODE: 'prefer' }));
});

test('node database URLs carry application_name without disturbing credentials or sslmode', () => {
  const url = 'postgres://watchemgo:test-only%3Ap%40ss@192.0.2.20:15432/doggo_remote_test?sslmode=disable';
  assert.equal(nodeDatabaseUrl(url, 'node1'), `${url}&application_name=node1`);
  assert.ok(nodeDatabaseUrl(url, 'node2').endsWith('&application_name=node2'));
  assert.throws(() => nodeDatabaseUrl(url, 'node3'));
});
