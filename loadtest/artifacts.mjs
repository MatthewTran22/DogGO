// Per-run artifact handling on the Mac. Remote nodes archive logs before teardown;
// this module names the run, parses the transferred archive and unpacks it.
import { createHash } from 'node:crypto';
import { execFileSync } from 'node:child_process';
import { mkdirSync, mkdtempSync, rmSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { resolve } from 'node:path';

// Also used as the Prometheus/Grafana testid, so dashboards and files share one name.
export const RUN_ID = /^remote-[0-9TZ.-]{10,40}$/;

export function newRunId(now = new Date()) {
  return `remote-${now.toISOString().replaceAll(':', '-')}`;
}

export function runDirectory(directory, runId) {
  if (!RUN_ID.test(runId || '')) throw Error('Invalid run id');
  const path = resolve(directory, 'results', runId);
  mkdirSync(path, { recursive: true, mode: 0o700 });
  return path;
}

// Extracts the archive between markers and verifies its digest. Transport noise
// (password prompts, CRLF from the expect pty) outside or inside the block is ignored.
export function parseArtifact(stdout) {
  const match = /DOGGO-ARTIFACT-BEGIN ([0-9a-f]{64})\r?\n([\s\S]*?)DOGGO-ARTIFACT-END/.exec(stdout);
  if (!match) throw Error('artifact markers missing from transfer');
  const data = Buffer.from(match[2].replace(/\s+/g, ''), 'base64');
  if (createHash('sha256').update(data).digest('hex') !== match[1]) throw Error('artifact digest mismatch');
  return data;
}

export function unpackArtifact(data, target) {
  mkdirSync(target, { recursive: true, mode: 0o700 });
  const scratch = mkdtempSync(resolve(tmpdir(), 'doggo-artifact-'));
  try {
    const archive = resolve(scratch, 'artifact.tar');
    writeFileSync(archive, data, { mode: 0o600 });
    execFileSync('tar', ['-xf', archive, '-C', target], { stdio: ['ignore', 'ignore', 'pipe'] });
  } finally { rmSync(scratch, { recursive: true, force: true }); }
}
