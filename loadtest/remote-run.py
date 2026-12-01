"""Executed over SSH with JSON on stdin; never run on the Mac.

node1/node2: API stacks on the APP host. db: PostgreSQL on the DB host.
Each project lives in ~/doggo-k6-<node> behind an ownership marker.
"""
import base64
import gzip
import hashlib
import json
import os
from pathlib import Path
import re
import shutil
import signal
import socket
import subprocess
import sys
import tarfile
import time
import urllib.request

# Baseline names (node1, node2, db), or a --split side's (s1-node1, s1-db, and s1-job:
# the side's load-test job, which runs on the DB host wherever its database is).
SLOT_NODE = re.compile(r'(?:s([12])-)?(node1|node2|db|job)')
NODE_ACTIONS = ('check', 'up', 'heartbeat', 'down', 'fetch-info', 'fetch', 'discard')
DB_ACTIONS = ('db-check', 'db-up', 'db-sql', 'db-collect', 'job-start', 'job-status', 'job-stop', 'fetch-info', 'fetch', 'discard')
JOB_ACTIONS = ('job-start', 'job-status', 'job-stop', 'job-collect', 'fetch-info', 'fetch', 'discard')
MONITORING_ACTIONS = ('mon-check', 'mon-up')
NET_ACTIONS = ('net-addrs', 'net-listen', 'net-probe', 'net-jobs')
K6_SCRIPTS = ('breakpoint.js',)
K6_CONTAINER = 'doggo-k6-load'  # baseline; a slot's job names its own in config.json
CONTAINER_NAME = re.compile(r'doggo-k6-[a-z0-9-]{1,40}')
STACK_SERVICES = {'api', 'nginx', 'redis', 'stalechecker', 'alertworker'}


def artifact_path(folder, run_id):
    if not isinstance(run_id, str) or not re.fullmatch(r'remote-[0-9TZ.-]{10,40}', run_id):
        raise RuntimeError('Invalid run id')
    return folder / 'artifacts' / (run_id + '.tar')


def emit_framed(data):
    # Base64 survives the local expect pty; the digest lets the Mac verify it.
    sys.stdout.write('DOGGO-ARTIFACT-BEGIN %s\n' % hashlib.sha256(data).hexdigest())
    sys.stdout.write(base64.encodebytes(data).decode('ascii'))
    sys.stdout.write('DOGGO-ARTIFACT-END\n')


def snapshot_metrics(staging, metrics):
    # Taken before stop: these endpoints disappear with their processes.
    for service, port in sorted(metrics.items()):
        target = staging / ('metrics-%s.txt' % service)
        try:
            with urllib.request.urlopen('http://127.0.0.1:%d/metrics' % int(port), timeout=5) as response:
                target.write_bytes(response.read())
        except Exception as error:
            target.write_text('unavailable: %s\n' % type(error).__name__)


def container_state(container):
    # Deliberately excludes Config.Env/Cmd/Mounts: Env holds DATABASE_URL and SESSION_SECRET.
    state = container.get('State') or {}
    health = state.get('Health') or {}
    labels = container['Config'].get('Labels') or {}
    return {
        'service': labels.get('com.docker.compose.service'),
        'name': container.get('Name', '').lstrip('/'),
        'image': container['Config'].get('Image'),
        'image_id': container.get('Image'),
        'restart_count': container.get('RestartCount'),
        'status': state.get('Status'),
        'exit_code': state.get('ExitCode'),
        'oom_killed': state.get('OOMKilled'),
        'error': state.get('Error'),
        'started_at': state.get('StartedAt'),
        'finished_at': state.get('FinishedAt'),
        'health': health.get('Status'),
        'health_log': [{'exit_code': h.get('ExitCode'), 'end': h.get('End')} for h in health.get('Log') or []],
    }


# nginx access lines for successful heartbeats: >99% of a load test's nginx log and never
# analysed (k6 summaries and database snapshots cover them). Format: '... "POST ..." 200 72 rt=...'.
SUCCESS_ACCESS_LINE = re.compile(rb'" 200 \d+ rt=')


def drop_success_lines(raw):
    """Keeps every nginx line except successful access lines, and records how many went."""
    kept = raw.with_suffix('.kept')
    dropped = 0
    with open(raw, 'rb') as source, open(kept, 'wb') as target:
        for line in source:
            if SUCCESS_ACCESS_LINE.search(line):
                dropped += 1
            else:
                target.write(line)
        target.write(b'# collector: %d successful (200) access lines omitted; errors and all other lines kept\n' % dropped)
    kept.replace(raw)
    return dropped


def gzip_file(raw):
    with open(raw, 'rb') as source, gzip.open(str(raw) + '.gz', 'wb') as target:
        shutil.copyfileobj(source, target)
    raw.unlink()


def write_archive(staging, archive):
    with tarfile.open(archive, 'w') as tar:
        for item in sorted(staging.iterdir()):
            tar.add(item, arcname=item.name)
    os.chmod(archive, 0o600)
    return archive


def collect_containers(staging, ids, run_id):
    containers = json.loads(subprocess.run(['docker', 'inspect', *ids], capture_output=True, text=True, check=True).stdout)
    states = []
    for container in containers:
        state = container_state(container)
        states.append(state)
        raw = staging / (state['service'] + '.log')
        # Interleave stdout/stderr with timestamps; stream to disk, not memory.
        with open(raw, 'wb') as stream:
            subprocess.run(['docker', 'logs', '--timestamps', container['Id']], stdout=stream, stderr=subprocess.STDOUT, check=True)
        if state['service'] == 'nginx':
            drop_success_lines(raw)
        gzip_file(raw)
    (staging / 'containers.json').write_text(json.dumps(sorted(states, key=lambda s: s['service'] or ''), indent=2))
    return write_archive(staging, artifact_path(staging.parent.parent, run_id))


def new_staging(folder, run_id):
    staging = artifact_path(folder, run_id).with_suffix('.partial')
    if staging.parent.is_symlink():
        raise RuntimeError('artifact directory is a symlink')
    staging.parent.mkdir(mode=0o700, exist_ok=True)
    os.chmod(staging.parent, 0o700)
    if staging.exists():
        shutil.rmtree(staging)
    staging.mkdir(mode=0o700)
    return staging


def write_private(folder, files):
    folder.mkdir(mode=0o700, exist_ok=True)
    os.chmod(folder, 0o700)
    for name, content in files.items():
        target = folder / name
        fd = os.open(target, os.O_WRONLY | os.O_CREAT | os.O_TRUNC | os.O_NOFOLLOW, 0o600)
        with os.fdopen(fd, 'w') as stream:
            os.fchmod(stream.fileno(), 0o600)
            stream.write(content)


def write_public(folder, files):
    # Relative paths only; parent folders are created. Never follows symlinks.
    folder.mkdir(mode=0o755, exist_ok=True)
    for name, content in files.items():
        if name.startswith('/') or '..' in Path(name).parts:
            raise RuntimeError('Invalid file path ' + name)
        target = folder / name
        target.parent.mkdir(mode=0o755, parents=True, exist_ok=True)
        fd = os.open(target, os.O_WRONLY | os.O_CREAT | os.O_TRUNC | os.O_NOFOLLOW, 0o644)
        with os.fdopen(fd, 'w') as stream:
            os.fchmod(stream.fileno(), 0o644)
            stream.write(content)


def job_folder(folder, run_id):
    artifact_path(folder, run_id)  # validates the run id
    return folder / 'jobs' / run_id


def job_status(folder):
    current = folder / 'jobs' / 'current'
    if not current.is_file():
        return None
    status = job_folder(folder, current.read_text().strip()) / 'status.json'
    return json.loads(status.read_text()) if status.is_file() else {'run_id': current.read_text().strip(), 'state': 'starting'}


def describe_job(folder, lines=15):
    """The folder's current job: state, liveness, layout (nodes/slot) and log tail."""
    status = job_status(folder) or {}
    if status:
        status['alive'] = pid_alive(status.get('pid'))
        config = job_folder(folder, status['run_id']) / 'config.json'
        job_config = json.loads(config.read_text()) if config.is_file() else {}
        # The job's own layout, so --status/--collect work without repeating the setup flags.
        for key in ('setup_started', 'nodes', 'slot', 'host', 'runs'):
            status[key] = job_config.get(key)
        log = job_folder(folder, status['run_id']) / 'job.log'
        status['log_tail'] = log.read_text().splitlines()[-int(lines):] if log.is_file() else []
        # Results so far (small: one entry per finished trial), for --split --status averages.
        report = job_folder(folder, status['run_id']) / 'capacity.json'
        status['report'] = json.loads(report.read_text()) if report.is_file() else None
    return status


def job_k6_container(folder):
    status = job_status(folder)
    config = job_folder(folder, status['run_id']) / 'config.json' if status else None
    name = json.loads(config.read_text()).get('k6_container', K6_CONTAINER) if config and config.is_file() else K6_CONTAINER
    if not CONTAINER_NAME.fullmatch(name):
        raise RuntimeError('Invalid k6 container name in job config')
    return name


def copy_job_outputs(job, target):
    # Job results (status, phases, summaries, k6 logs, per-search snapshots).
    # keys.json, scripts and the database password stay behind.
    target.mkdir()
    for item in [*job.glob('*.json'), *job.glob('*.jsonl'), *job.glob('*.log'), *(job / 'out').glob('*')]:
        if item.is_symlink():
            continue
        if item.is_file():
            shutil.copy2(item, target / item.name)
        elif item.is_dir():
            shutil.copytree(item, target / item.name, symlinks=False)


def owned(folder):
    marker = folder / '.runner-owned'
    return not folder.is_symlink() and marker.is_file() and not marker.is_symlink() and marker.read_text() == folder.name


def pid_alive(pid):
    try:
        os.kill(int(pid), 0)
        return True
    except (TypeError, ValueError, ProcessLookupError):
        return False
    except PermissionError:
        return True


# Interfaces that never carry server-to-server traffic.
VIRTUAL_INTERFACE = re.compile(r'^(lo|docker\d*|br-|veth|virbr|tailscale|utun|tun|wg)')


def host_addresses(ip_output):
    # `ip -4 -o addr show scope global` lines: "2: eno1    inet 192.0.2.10/24 brd ...".
    found = []
    for line in ip_output.splitlines():
        match = re.match(r'\d+:\s+(\S+)\s+inet\s+([0-9.]+)/(\d+)', line)
        if match and not VIRTUAL_INTERFACE.match(match.group(1)):
            found.append({'interface': match.group(1), 'address': match.group(2), 'prefix': int(match.group(3))})
    return found


def free_port(addresses):
    # One port that is free on every candidate address.
    for _ in range(20):
        with socket.socket() as probe_socket:
            probe_socket.bind(('0.0.0.0', 0))
            port = probe_socket.getsockname()[1]
        try:
            require_free_ports_on(addresses, port)
            return port
        except OSError:
            continue
    raise RuntimeError('No free port for address discovery')


def require_free_ports_on(addresses, port):
    for address in addresses:
        with socket.socket() as sock:
            sock.bind((address, port))


LISTENER = '''
import json, select, socket, sys, time
sockets = []
for address in json.loads(sys.argv[1]):
    s = socket.socket(); s.setsockopt(socket.SOL_SOCKET, socket.SO_REUSEADDR, 1)
    s.bind((address, int(sys.argv[2]))); s.listen(); sockets.append(s)
deadline = time.time() + int(sys.argv[3])
while time.time() < deadline:
    ready, _, _ = select.select(sockets, [], [], 1)
    for s in ready:
        connection, _ = s.accept(); connection.close()
'''


def probe(address, port, timeout=2):
    started = time.time()
    try:
        with socket.create_connection((address, port), timeout):
            return {'address': address, 'reachable': True, 'ms': round((time.time() - started) * 1000, 2)}
    except OSError as error:
        return {'address': address, 'reachable': False, 'error': type(error).__name__}


def require_free_ports(host, ports):
    for port in ports:
        with socket.socket() as sock:
            # Like the servers themselves: closed connections in TIME_WAIT (e.g. right
            # after a teardown) don't block, but any socket still listening does.
            sock.setsockopt(socket.SOL_SOCKET, socket.SO_REUSEADDR, 1)
            try:
                sock.bind((host, int(port)))
            except OSError:
                raise RuntimeError('Port %s:%d is occupied; no services were changed' % (host, int(port))) from None


def main(p):
    node = p['node']
    slot_node = SLOT_NODE.fullmatch(node) if isinstance(node, str) else None
    if node not in ('monitoring', 'net') and not slot_node:
        raise RuntimeError('Invalid node')
    role = slot_node.group(2) if slot_node else node   # node1 | node2 | db | job | monitoring | net
    if role == 'job' and not slot_node.group(1):
        raise RuntimeError('Invalid node')
    action = p['action']
    if action not in {'db': DB_ACTIONS, 'job': JOB_ACTIONS, 'monitoring': MONITORING_ACTIONS, 'net': NET_ACTIONS}.get(role, NODE_ACTIONS):
        raise RuntimeError('Invalid action for ' + node)
    project = 'doggo-k6-' + node
    folder = Path.home() / project
    marker = folder / '.runner-owned'
    # Never overwrite an unrelated directory, even if it happens to share a name.
    if folder.is_symlink() or (folder.exists() and (not marker.is_file() or marker.is_symlink() or marker.read_text() != project)):
        raise RuntimeError('Remote directory is not owned by this runner: ' + str(folder))

    def run(args, stdin=None):
        result = subprocess.run(args, capture_output=True, text=True, input=stdin)
        if result.returncode:
            # Do not leak env contents, DB URLs, or potentially sensitive Docker diagnostics.
            raise RuntimeError('Command failed: ' + ' '.join(args[:3]) + '; inspect the named test project on this host')
        return result.stdout

    env_file = {'db': ['--env-file', str(folder / 'db.env')], 'monitoring': []}.get(role, ['--env-file', str(folder / 'staging.env')])
    compose = ['docker', 'compose', '--project-name', project, *env_file, '-f', str(folder / 'compose.json')]

    def psql(sql):
        if not re.fullmatch(r'[a-z][a-z0-9_]*', p.get('db_user', '')) or not re.fullmatch(r'[a-z][a-z0-9_]*_test', p.get('db_name', '')):
            raise RuntimeError('Invalid database name or user')
        return run(compose + ['exec', '-T', 'postgres', 'psql', '-X', '-q', '-U', p['db_user'], '-d', p['db_name'],
                              '-At', '-v', 'ON_ERROR_STOP=1'], stdin=sql)

    def own_containers():
        return run(['docker', 'ps', '-aq', '--filter', 'label=com.docker.compose.project=' + project]).split()

    if node == 'net':
        # Host facts for the Mac. Nothing is written and nothing persists beyond a short listener.
        if action == 'net-jobs':
            # The current job of every runner-owned --split side on this host.
            jobs = [dict(describe_job(folder, p.get('lines', 3)), node=folder.name[len('doggo-k6-'):])
                    for folder in sorted(Path.home().glob('doggo-k6-s[12]-job')) if owned(folder) and job_status(folder)]
            emit_framed(json.dumps(jobs).encode())
        elif action == 'net-addrs':
            emit_framed(json.dumps(host_addresses(run(['ip', '-4', '-o', 'addr', 'show', 'scope', 'global']))).encode())
        elif action == 'net-listen':
            addresses = [a for a in p['addresses'] if re.fullmatch(r'[0-9.]+', a)]
            port = free_port(addresses)
            # Detached so it outlives this SSH call; accepts and closes, then exits on its own.
            subprocess.Popen([sys.executable, '-c', LISTENER, json.dumps(addresses), str(port), str(int(p.get('seconds', 30)))],
                             stdin=subprocess.DEVNULL, stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL, start_new_session=True)
            emit_framed(json.dumps({'port': port}).encode())
        else:
            emit_framed(json.dumps([probe(t['address'], int(t['port'])) for t in p['targets']
                                    if re.fullmatch(r'[0-9.]+', t['address'])]).encode())
        return

    if action in ('fetch-info', 'fetch', 'discard'):
        archive = artifact_path(folder, p.get('run_id'))
        if not archive.is_file() or archive.is_symlink():
            raise RuntimeError('No artifact archive for this run on ' + node)
        if action == 'discard':
            archive.unlink()
            print(node + ': remote artifact copy removed')
        elif action == 'fetch-info':
            digest = hashlib.sha256()
            with open(archive, 'rb') as stream:
                for block in iter(lambda: stream.read(1 << 20), b''):
                    digest.update(block)
            emit_framed(json.dumps({'size': archive.stat().st_size, 'sha256': digest.hexdigest()}).encode())
        else:
            # One chunk per call, so any archive size fits the transfer buffer.
            offset, length = int(p.get('offset', 0)), int(p.get('length', 0))
            if offset < 0 or not 0 < length <= 128 * 1024 * 1024:
                raise RuntimeError('Invalid chunk')
            with open(archive, 'rb') as stream:
                stream.seek(offset)
                emit_framed(stream.read(length))
        return

    if action == 'job-start':
        # The load test runs detached on this host so the Mac can sleep or disconnect.
        if role == 'job' and not folder.exists():
            write_private(folder, {'.runner-owned': project})   # a --split side's own job folder
        if not marker.is_file():
            raise RuntimeError('Run db-up first; the DB project folder is not prepared')
        current = job_status(folder)
        if current and current.get('state') == 'running' and pid_alive(current.get('pid')):
            raise RuntimeError('A load-test job is already running: ' + current['run_id'])
        run_id = p['config']['run_id']
        job = job_folder(folder, run_id)
        if job.exists():
            raise RuntimeError('Job folder already exists for ' + run_id)
        if p['config'].get('script') not in K6_SCRIPTS or not set(p['scripts']) <= set(K6_SCRIPTS):
            raise RuntimeError('Unexpected k6 script')
        for key, value in list(p['config']['env'].items()) + list(p['config']['k6_env'].items()):
            if not re.fullmatch(r'[A-Z][A-Z0-9_]*', key) or not isinstance(value, str) or '\x00' in value:
                raise RuntimeError('Invalid k6 environment entry')
        if any(not re.fullmatch(r'http://[0-9.]+:\d+', target) for target in p['config']['targets']):
            raise RuntimeError('Invalid target')
        for key in ('k6_container', 'db_container'):
            if key in p['config'] and not CONTAINER_NAME.fullmatch(p['config'][key]):
                raise RuntimeError('Invalid ' + key)
        if 'db_host' in p['config'] and not re.fullmatch(r'[0-9.]+', p['config']['db_host']):
            raise RuntimeError('Invalid db_host')
        write_private(folder / 'jobs', {})
        write_private(job, {'config.json': json.dumps(p['config']), 'capacity_job.py': p['job_script']})
        if p.get('db_password'):
            # A database on another host is queried over the network. Kept out of
            # config.json, which --collect brings back to the Mac.
            write_private(job, {'db.password': p['db_password']})
        write_private(job / 'k6', dict(p['scripts'], **{'keys.json': p['keys']}))
        with open(job / 'stdout.log', 'w') as log:
            process = subprocess.Popen([sys.executable, str(job / 'capacity_job.py'), str(job)], stdin=subprocess.DEVNULL,
                                       stdout=log, stderr=subprocess.STDOUT, start_new_session=True, cwd=str(job))
        (folder / 'jobs' / 'current').write_text(run_id)
        print(node + ': load-test job %s started on this host (pid %d)' % (run_id, process.pid))
        return

    if action == 'job-status':
        emit_framed(json.dumps(describe_job(folder, p.get('lines', 15))).encode())
        return

    if action == 'job-stop':
        status = job_status(folder)
        if status and pid_alive(status.get('pid')):
            os.kill(int(status['pid']), signal.SIGTERM)
            print(node + ': stop requested for job ' + status['run_id'])
        # The job kills its k6 container on SIGTERM; this covers a job that already died.
        subprocess.run(['docker', 'kill', job_k6_container(folder)], capture_output=True)
        return

    if action == 'mon-up':
        # Prometheus + Grafana keep recording here while the Mac sleeps. Their
        # files are not secret and must be readable by the containers' own users.
        write_public(folder, p['files'])
        marker.write_text(project)
        run(compose + ['config', '--quiet'])
        run(compose + ['up', '-d', '--pull', 'never', '--no-build', '--wait', '--wait-timeout', '90'])
        # Pick up a changed scrape config without losing stored data.
        run(['docker', 'kill', '--signal', 'HUP', project + '-prometheus-1'])
        print(node + ': Prometheus and Grafana running (loopback ports 19090, 13000 on this host)')
        return

    if action == 'db-sql':
        emit_framed(psql(p['sql']).encode())
        return

    if action == 'db-collect':
        # Best-effort evidence for one run; the database itself keeps running.
        staging = new_staging(folder, p.get('run_id'))
        try:
            if p.get('stats_sql'):
                try:
                    (staging / 'pg-statements.csv').write_text(psql(p['stats_sql']))
                except RuntimeError as error:
                    (staging / 'pg-statements.csv.error').write_text(str(error) + '\n')
            if not re.fullmatch(r'[0-9T:.Z-]{10,40}', p.get('since', '')):
                raise RuntimeError('Invalid since timestamp')
            raw = staging / 'postgres.log'
            with open(raw, 'wb') as stream:
                subprocess.run(compose + ['logs', '--no-color', '--timestamps', '--since', p['since'], 'postgres'],
                               stdout=stream, stderr=subprocess.STDOUT, check=True)
            gzip_file(raw)
            job = job_folder(folder, p['run_id'])
            if job.is_dir():
                copy_job_outputs(job, staging / 'job')   # baseline: the job runs beside its database
            print(node + ': database artifacts saved remotely at ' + str(write_archive(staging, artifact_path(folder, p['run_id']))))
        finally:
            shutil.rmtree(staging, ignore_errors=True)
        return

    if action == 'job-collect':
        # A --split side's job results; its database is collected separately (db-collect).
        job = job_folder(folder, p.get('run_id'))
        if not job.is_dir():
            raise RuntimeError('No job folder for this run on ' + node)
        staging = new_staging(folder, p['run_id'])
        try:
            copy_job_outputs(job, staging / 'job')
            print(node + ': job artifacts saved remotely at ' + str(write_archive(staging, artifact_path(folder, p['run_id']))))
        finally:
            shutil.rmtree(staging, ignore_errors=True)
        return

    if action == 'down':
        if not marker.is_file():
            raise RuntimeError('Cannot clean up a project without its ownership marker')
        ids = own_containers()
        if ids:
            containers = json.loads(run(['docker', 'inspect', *ids]))
            for container in containers:
                labels = container['Config'].get('Labels') or {}
                if labels.get('com.docker.compose.project') != project or labels.get('com.docker.compose.service') not in STACK_SERVICES:
                    raise RuntimeError('Unexpected container in test project; refusing teardown')
            collect = p.get('collect')
            staging = None
            if collect:
                # Artifact collection is best-effort and must never block teardown.
                try:
                    staging = new_staging(folder, collect)
                    snapshot_metrics(staging, p.get('metrics') or {})
                except Exception as error:
                    staging = None
                    print(node + ': artifact collection skipped (%s)' % type(error).__name__, file=sys.stderr)
            # Exact inspected IDs only: no pruning, image/volume deletion, or orphan removal.
            run(['docker', 'stop', '--time', '20', *ids])
            if staging:
                # Collect after stop so shutdown logs and final exit codes are included.
                try:
                    archive = collect_containers(staging, ids, collect)
                    print(node + ': artifacts saved remotely at ' + str(archive))
                except Exception as error:
                    print(node + ': artifact collection failed (%s)' % type(error).__name__, file=sys.stderr)
                finally:
                    shutil.rmtree(staging, ignore_errors=True)
            run(['docker', 'rm', *ids])
        if own_containers():
            raise RuntimeError('Test project still has containers after teardown')
        print(node + ': test containers removed; images and database preserved')
        return

    if action == 'heartbeat':
        request = urllib.request.Request('http://127.0.0.1:%d/api/heartbeat' % int(p['proxy_port']), data=b'',
                                         headers={'Authorization': 'Bearer ' + p['key']}, method='POST')
        with urllib.request.urlopen(request, timeout=20) as response:
            body = json.load(response)
            if response.status != 200 or body.get('monitor_id') != p['monitor'] or body.get('status') != 'active':
                raise RuntimeError('Unexpected heartbeat response')
        for port in sorted(p['metrics'].values()):
            with urllib.request.urlopen('http://127.0.0.1:%d/metrics' % int(port), timeout=5) as response:
                if response.status != 200:
                    raise RuntimeError('Metrics not ready')
        print(node + ': proxy heartbeat HTTP 200; metrics endpoints HTTP 200')
        return

    # check / up (APP stacks) and db-check / db-up (DB host) share preflight.
    run(['docker', 'compose', 'version'])
    for image in p['images']:
        try:
            run(['docker', 'image', 'inspect', image])
        except RuntimeError:
            raise RuntimeError('Required image is not cached on this host: ' + image + '. Nothing was pulled.') from None
    ids = own_containers()
    if ids and not marker.is_file():
        raise RuntimeError('Existing project is not owned by this runner')
    own_running = bool(ids) and any(c['State']['Running'] for c in json.loads(run(['docker', 'inspect', *ids])))
    if not own_running:
        require_free_ports(p.get('bind_host', '0.0.0.0'), p['ports'])
    if action in ('check', 'db-check', 'mon-check'):
        print(node + ': cached images, Docker Compose, ownership and ports checks passed')
        return

    if action == 'db-up':
        write_private(folder, {'.runner-owned': project, 'compose.json': json.dumps(p['compose']), 'db.env': p['environment']})
        run(compose + ['config', '--quiet'])
        run(compose + ['up', '-d', '--pull', 'never', '--no-build', '--wait', '--wait-timeout', '90'])
        print(node + ': PostgreSQL healthy on %s:%d' % (p['bind_host'], int(p['ports'][0])))
        return

    # up: the API must reach the DB host directly before anything starts.
    with socket.create_connection((p['db_host'], p['db_port']), 3):
        pass
    write_private(folder, {'.runner-owned': project, 'compose.json': json.dumps(p['compose']),
                           'nginx-main.conf': p['nginx_main'], 'nginx.conf': p['nginx'], 'staging.env': p['environment']})
    run(compose + ['config', '--quiet'])
    run(compose + ['up', '-d', '--pull', 'never', '--no-build', '--wait', '--wait-timeout', '180'])
    print(node + ': API (1 CPU), nginx and Redis healthy; proxy port %d' % int(p['proxy_port']))


if __name__ == '__main__':
    try:
        main(json.load(sys.stdin))
    except Exception as error:
        if isinstance(error, RuntimeError):
            print(str(error), file=sys.stderr)
        else:
            print(type(error).__name__ + ': remote step failed; check database or service reachability', file=sys.stderr)
        sys.exit(1)
