import test from 'node:test';
import assert from 'node:assert/strict';
import { createHash } from 'node:crypto';
import { execFileSync, spawnSync } from 'node:child_process';
import { existsSync, mkdirSync, mkdtempSync, readFileSync, rmSync, writeFileSync, statSync } from 'node:fs';
import { gzipSync, gunzipSync } from 'node:zlib';
import { tmpdir } from 'node:os';
import { dirname, resolve } from 'node:path';
import { fileURLToPath } from 'node:url';
import { RUN_ID, newRunId, runDirectory, parseArtifact, unpackArtifact, sliceLogByTrial } from './artifacts.mjs';

const directory = dirname(fileURLToPath(import.meta.url));
const frame = data => `DOGGO-ARTIFACT-BEGIN ${createHash('sha256').update(data).digest('hex')}\n${data.toString('base64').replace(/.{76}/g, '$&\n')}\nDOGGO-ARTIFACT-END\n`;

test('run ids keep the existing Grafana testid format and reject paths', () => {
  const id = newRunId(new Date('2026-11-23T20:00:00.123Z'));
  assert.equal(id, 'remote-2026-11-23T20-00-00.123Z');
  assert.ok(RUN_ID.test(id));
  for (const bad of ['remote-../../x', '../remote-2026-11-23', 'remote-2026/../x', '']) assert.throws(() => runDirectory(tmpdir(), bad));
});

test('runDirectory creates a private per-run folder under results/', () => {
  const root = mkdtempSync(resolve(tmpdir(), 'doggo-artifacts-'));
  try {
    const path = runDirectory(root, 'remote-2026-11-23T20-00-00.123Z');
    assert.equal(path, resolve(root, 'results', 'remote-2026-11-23T20-00-00.123Z'));
    assert.equal(statSync(path).mode & 0o777, 0o700);
  } finally { rmSync(root, { recursive: true, force: true }); }
});

test('parseArtifact tolerates pty CRLF and surrounding transport noise', () => {
  const data = Buffer.from('x'.repeat(1000) + 'ÿ binary \u0000');
  const noisy = `user@host's password: \r\n${frame(data).replaceAll('\n', '\r\n')}Connection closed.\r\n`;
  assert.deepEqual(parseArtifact(noisy), data);
});

test('parseArtifact rejects missing markers and corrupted transfers', () => {
  assert.throws(() => parseArtifact('nothing here'), /markers missing/);
  const framed = frame(Buffer.from('hello world, long enough to corrupt'));
  // 'aGVs' is base64 for 'hel'; flipping one character simulates a corrupted transfer.
  assert.throws(() => parseArtifact(framed.replace('aGVs', 'aGVt')), /digest mismatch/);
});

test('remote-run fetch output round-trips through parse and unpack', () => {
  const home = mkdtempSync(resolve(tmpdir(), 'doggo-home-'));
  try {
    const runId = 'remote-2026-11-23T20-00-00.123Z';
    const folder = resolve(home, 'doggo-k6-node1');
    const staging = resolve(home, 'staging');
    mkdirSync(resolve(folder, 'artifacts'), { recursive: true });
    mkdirSync(staging);
    writeFileSync(resolve(folder, '.runner-owned'), 'doggo-k6-node1');
    writeFileSync(resolve(staging, 'containers.json'), '[{"service":"api"}]');
    writeFileSync(resolve(staging, 'metrics-api.txt'), 'watchemgo_up 1\n'.repeat(5000));
    execFileSync('tar', ['-cf', resolve(folder, 'artifacts', `${runId}.tar`), '-C', staging, 'containers.json', 'metrics-api.txt']);
    const fetched = spawnSync('python3', [resolve(directory, 'remote-run.py')], {
      input: JSON.stringify({ node: 'node1', action: 'fetch', run_id: runId, offset: 0, length: 1024 * 1024 }), encoding: 'utf8', env: { ...process.env, HOME: home },
    });
    assert.equal(fetched.status, 0, fetched.stderr);
    const target = resolve(home, 'mac', 'node1');
    unpackArtifact(parseArtifact(fetched.stdout.replaceAll('\n', '\r\n')), target);
    assert.equal(readFileSync(resolve(target, 'containers.json'), 'utf8'), '[{"service":"api"}]');
    assert.equal(readFileSync(resolve(target, 'metrics-api.txt'), 'utf8'), 'watchemgo_up 1\n'.repeat(5000));
  } finally { rmSync(home, { recursive: true, force: true }); }
});

test('--split side A: the full PostgreSQL log is cut into the same per-search files the job writes', async () => {
  const folder = mkdtempSync(resolve(tmpdir(), 'doggo-slice-'));
  try {
    // `docker compose logs --timestamps` lines: service prefix, Docker timestamp, PostgreSQL's own line.
    const line = (time, text) => `postgres-1  | ${time} ${text}`;
    const log = [
      line('2026-11-28T10:00:00.000000000Z', 'setup, before any search'),
      line('2026-11-28T10:05:00.000000000Z', 'duration: 120 ms  statement: s1'),
      'a continuation line without a timestamp',
      line('2026-11-28T10:20:00.000000000Z', 'duration: 300 ms  statement: s1 again'),
      line('2026-11-28T10:30:30.000000000Z', 'gap between searches'),
      line('2026-11-28T10:40:00.000000000Z', 'still waiting for ShareLock: s2'),
    ].join('\n') + '\n';
    const logGz = resolve(folder, 'postgres.log.gz');
    writeFileSync(logGz, gzipSync(log));
    const counts = await sliceLogByTrial(logGz, [
      { search: 1, started: '2026-11-28T10:01:00+00:00', ended: '2026-11-28T10:30:00+00:00' },
      { search: 2, started: '2026-11-28T10:31:00+00:00', ended: '2026-11-28T11:00:00+00:00' },
      { search: 3, started: '2026-11-28T11:01:00+00:00', ended: '2026-11-28T11:30:00+00:00' },
    ], folder);
    assert.deepEqual(counts, { s001: 2, s002: 1 });
    const s001 = gunzipSync(readFileSync(resolve(folder, 's001', 'postgres.log.gz'))).toString();
    assert.match(s001, /statement: s1\n.*s1 again\n$/);
    assert.ok(!s001.includes('setup') && !s001.includes('gap'), 'lines outside every search are dropped');
    assert.match(gunzipSync(readFileSync(resolve(folder, 's002', 'postgres.log.gz'))).toString(), /ShareLock: s2/);
    assert.ok(!existsSync(resolve(folder, 's003')), 'a search with no log lines gets no file');
  } finally { rmSync(folder, { recursive: true, force: true }); }
});
