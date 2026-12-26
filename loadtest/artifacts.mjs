// Per-run artifact handling on the Mac. Remote nodes archive logs before teardown;
// this module names the run, parses the transferred archive and unpacks it.
import { createHash } from 'node:crypto';
import { execFileSync } from 'node:child_process';
import { createReadStream, createWriteStream, mkdirSync, mkdtempSync, rmSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { resolve } from 'node:path';
import { createInterface } from 'node:readline';
import { createGunzip, createGzip } from 'node:zlib';
import { once } from 'node:events';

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

// --split side A: its database runs on the other server from its job, so the job cannot
// slice the PostgreSQL log per search. --collect brings the whole (timestamped) log back
// and this writes the same <folder>/sNNN/postgres.log.gz the job writes for side B.
// trials: [{ search, started, ended }] from capacity.json. Lines outside every trial
// (setup, gaps between trials) are skipped. Returns the line count written per trial.
const TIMESTAMP = /\d{4}-\d\d-\d\dT\d\d:\d\d:\d\d(?:\.\d+)?(?:Z|[+-]\d\d:\d\d)/;
export async function sliceLogByTrial(logGz, trials, folder) {
  const windows = trials.map(t => ({ name: `s${String(t.search).padStart(3, '0')}`, from: Date.parse(t.started), to: Date.parse(t.ended) }))
    .filter(w => w.from <= w.to).sort((a, b) => a.from - b.from);
  const outputs = new Map();
  const counts = {};
  const lines = createInterface({ input: createReadStream(logGz).pipe(createGunzip()), crlfDelay: Infinity });
  for await (const line of lines) {
    const match = TIMESTAMP.exec(line);
    if (!match) continue;
    const time = Date.parse(match[0]);
    const window = windows.find(w => time >= w.from && time <= w.to);
    if (!window) continue;
    if (!outputs.has(window.name)) {
      mkdirSync(resolve(folder, window.name), { recursive: true, mode: 0o700 });
      const gzip = createGzip();
      const file = gzip.pipe(createWriteStream(resolve(folder, window.name, 'postgres.log.gz'), { mode: 0o600 }));
      outputs.set(window.name, { gzip, file });
    }
    const { gzip } = outputs.get(window.name);
    if (!gzip.write(line + '\n')) await once(gzip, 'drain');
    counts[window.name] = (counts[window.name] || 0) + 1;
  }
  await Promise.all([...outputs.values()].map(({ gzip, file }) => { gzip.end(); return once(file, 'finish'); }));
  return counts;
}
