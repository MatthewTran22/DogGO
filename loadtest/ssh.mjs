// Password-authenticated SSH with strict host-key checking, driven by expect. The
// password travels only through the environment, never in arguments, and is
// redacted from all output.
// CLI (debugging): node ssh.mjs app|db 'REMOTE_COMMAND' [INPUT_FILE] [TIMEOUT_SECONDS]
import { spawn, spawnSync } from 'node:child_process';
import { dirname, resolve } from 'node:path';
import { fileURLToPath } from 'node:url';
import { loadConfig, hostSsh } from './connection.mjs';

// Extra ssh options callers may add: flags (-N) and loopback port forwards.
const OPTION = /^(-[A-Za-z]|127\.0\.0\.1:\d{1,5}:127\.0\.0\.1:\d{1,5})$/;

// expect's timer does not reset on output, so long steps pass a long timeout;
// Infinity (tunnels) disables it.
function invocation(host, { command = '', inputFile = '/dev/null', timeoutSeconds = 150, options = [] }) {
  if (timeoutSeconds !== Infinity && (!Number.isInteger(timeoutSeconds) || timeoutSeconds < 1 || timeoutSeconds > 7200)) throw Error('Invalid SSH timeout');
  if (options.some(option => !OPTION.test(option))) throw Error('Invalid SSH option');
  const directory = dirname(fileURLToPath(import.meta.url));
  const { host: address, user, password, port } = hostSsh(loadConfig(directory).credentials, host);
  const script = `
set timeout ${timeoutSeconds === Infinity ? -1 : timeoutSeconds}
log_user 1
set password $env(DOGGO_SSH_PASSWORD)
unset env(DOGGO_SSH_PASSWORD)
spawn -noecho /bin/sh -c {exec /usr/bin/ssh -T -o StrictHostKeyChecking=yes -o ExitOnForwardFailure=yes -o ConnectTimeout=15 -o ServerAliveInterval=15 -o ServerAliveCountMax=3 -o NumberOfPasswordPrompts=1 -o PreferredAuthentications=password,keyboard-interactive -o PubkeyAuthentication=no $DOGGO_SSH_OPTIONS -p "$DOGGO_SSH_PORT" -l "$DOGGO_SSH_USER" "$DOGGO_SSH_HOST" \${DOGGO_SSH_COMMAND:+"$DOGGO_SSH_COMMAND"} < "$DOGGO_INPUT_FILE"}
expect {
  -re {(?i)password[^:\\r\\n]*:} { send -- "$password\\r"; exp_continue }
  timeout { puts "SSH timed out"; exit 124 }
  eof { set result [wait]; exit [lindex $result 3] }
}
`;
  const env = { ...process.env, DOGGO_SSH_HOST: address, DOGGO_SSH_USER: user, DOGGO_SSH_PORT: port, DOGGO_SSH_PASSWORD: password,
    DOGGO_SSH_COMMAND: command, DOGGO_SSH_OPTIONS: options.join(' '), DOGGO_INPUT_FILE: resolve(inputFile) };
  return { script, env, redact: value => String(value || '').split(password).join('[REDACTED]') };
}

// Captured: returns stdout/stderr once the remote command ends.
export function sshCapture(host, command, inputFile, { timeoutSeconds = 150, maxBuffer = 4 * 1024 * 1024 } = {}) {
  const { script, env, redact } = invocation(host, { command, inputFile, timeoutSeconds });
  const result = spawnSync('/usr/bin/expect', ['-c', script], { encoding: 'utf8', timeout: (timeoutSeconds + 30) * 1000, maxBuffer, env });
  return { status: result.status ?? 1, stdout: redact(result.stdout), stderr: redact(result.stderr) };
}

// Long-lived: returns the expect process; the caller reads its output.
export function sshSpawn(host, { command, inputFile, timeoutSeconds, options, detached = false } = {}) {
  const { script, env, redact } = invocation(host, { command, inputFile, timeoutSeconds, options });
  return { child: spawn('/usr/bin/expect', ['-c', script], { stdio: ['ignore', 'pipe', 'pipe'], env, detached }), redact };
}

// Streaming: output appears live; resolves with the remote exit code.
export function sshStream(host, command, inputFile, { timeoutSeconds = 150 } = {}) {
  const { child, redact } = sshSpawn(host, { command, inputFile, timeoutSeconds });
  child.stdout.on('data', chunk => process.stdout.write(redact(chunk)));
  child.stderr.on('data', chunk => process.stderr.write(redact(chunk)));
  return new Promise(resolveRun => {
    child.once('error', () => resolveRun(1));
    child.once('close', code => resolveRun(code ?? 1));
  });
}

if (process.argv[1] && resolve(process.argv[1]) === fileURLToPath(import.meta.url)) {
  if (!process.argv[3]) {
    console.error('Usage: node ssh.mjs app|db REMOTE_COMMAND [INPUT_FILE] [TIMEOUT_SECONDS]');
    process.exit(2);
  }
  const options = process.argv[5] ? { timeoutSeconds: Number(process.argv[5]) } : {};
  process.exitCode = await sshStream(process.argv[2], process.argv[3], process.argv[4], options);
}
