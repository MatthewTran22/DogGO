"""Safety tests use fake Docker calls and temporary homes; no real deployment."""
import importlib.util
import io
import os
import json
from pathlib import Path
import tempfile
from types import SimpleNamespace
import unittest
from unittest.mock import patch

spec = importlib.util.spec_from_file_location('remote_run', Path(__file__).with_name('remote-run.py'))
remote = importlib.util.module_from_spec(spec)
spec.loader.exec_module(remote)


class RemoteSafetyTests(unittest.TestCase):
    def setUp(self):
        self.temp = tempfile.TemporaryDirectory()
        self.addCleanup(self.temp.cleanup)
        self.home = Path(self.temp.name)
        self.calls = []
        self.home_patch = patch.object(remote.Path, 'home', return_value=self.home)
        self.home_patch.start()
        self.addCleanup(self.home_patch.stop)
        self.p = dict(node='node1', action='check', images=['test-image'], ports=[])

    def docker(self, args, **kwargs):
        self.calls.append(args)
        return SimpleNamespace(returncode=0, stdout='')

    def test_unowned_directory_refused_without_docker_actions(self):
        (self.home / 'doggo-k6-node1').mkdir()
        with patch.object(remote.subprocess, 'run', side_effect=self.docker):
            with self.assertRaisesRegex(RuntimeError, 'not owned'):
                remote.main(self.p)
        self.assertEqual(self.calls, [])

    def test_missing_image_never_pulls_or_creates_files(self):
        def missing(args, **kwargs):
            self.calls.append(args)
            return SimpleNamespace(returncode=int('inspect' in args), stdout='')
        with patch.object(remote.subprocess, 'run', side_effect=missing):
            with self.assertRaisesRegex(RuntimeError, 'not cached'):
                remote.main(self.p)
        self.assertEqual(list(self.home.iterdir()), [])
        self.assertFalse(any('pull' in call for call in self.calls))

    def test_preflight_is_read_only(self):
        with patch.object(remote.subprocess, 'run', side_effect=self.docker):
            remote.main(self.p)
        self.assertEqual(list(self.home.iterdir()), [])
        self.assertTrue(all(call[1] in ('compose', 'image', 'ps') for call in self.calls))

    def test_teardown_targets_only_verified_project_ids(self):
        folder = self.home / 'doggo-k6-node1'
        folder.mkdir()
        (folder / '.runner-owned').write_text('doggo-k6-node1')
        self.p['action'] = 'down'
        listings = iter(['owned-id\n', ''])
        def docker(args, **kwargs):
            self.calls.append(args)
            output = ''
            if args[1] == 'ps': output = next(listings)
            if args[1] == 'inspect':
                output = json.dumps([{'Config': {'Labels': {'com.docker.compose.project': 'doggo-k6-node1', 'com.docker.compose.service': 'api'}}}])
            return SimpleNamespace(returncode=0, stdout=output)
        with patch.object(remote.subprocess, 'run', side_effect=docker):
            remote.main(self.p)
        self.assertIn(['docker', 'stop', '--time', '20', 'owned-id'], self.calls)
        self.assertIn(['docker', 'rm', 'owned-id'], self.calls)
        self.assertFalse(any(set(call) & {'prune', 'rmi', '--volumes', '--force'} for call in self.calls))

    RUN = 'remote-2026-11-23T20-00-00.123Z'

    def owned_teardown(self, logs_fail=False):
        folder = self.home / 'doggo-k6-node1'
        folder.mkdir()
        (folder / '.runner-owned').write_text('doggo-k6-node1')
        self.p.update(action='down', collect=self.RUN, metrics={'api': 19092, 'nginx': 19300})
        listings = iter(['api-id nginx-id\n', ''])
        def container(cid, service):
            return {'Id': cid, 'Name': '/doggo-k6-node1-%s-1' % service, 'Image': 'sha256:abc', 'RestartCount': 0,
                    'State': {'Status': 'exited', 'ExitCode': 2, 'OOMKilled': False, 'StartedAt': 's', 'FinishedAt': 'f',
                              'Health': {'Status': 'unhealthy', 'Log': [{'ExitCode': 1, 'End': 'e', 'Output': 'x'}]}},
                    'Config': {'Image': 'img:%s' % service, 'Env': ['SESSION_SECRET=top-secret', 'DATABASE_URL=postgres://u:pw@h/db'],
                               'Labels': {'com.docker.compose.project': 'doggo-k6-node1', 'com.docker.compose.service': service}}}
        inspected = json.dumps([container('api-id', 'api'), container('nginx-id', 'nginx')])
        def docker(args, **kwargs):
            self.calls.append(args)
            if args[1] == 'logs':
                if logs_fail:
                    raise remote.subprocess.CalledProcessError(1, args)
                kwargs['stdout'].write(('log line from %s\n' % args[-1]).encode())
            output = {'ps': lambda: next(listings), 'inspect': lambda: inspected}.get(args[1], lambda: '')()
            return SimpleNamespace(returncode=0, stdout=output)
        def urlopen(url, **kwargs):
            self.calls.append(['urlopen', url])
            raise OSError('down')
        with patch.object(remote.subprocess, 'run', side_effect=docker), patch.object(remote.urllib.request, 'urlopen', side_effect=urlopen):
            remote.main(self.p)
        return folder / 'artifacts' / (self.RUN + '.tar')

    def test_teardown_collects_artifacts_between_stop_and_rm(self):
        archive = self.owned_teardown()
        names = [call[0] if call[0] == 'urlopen' else call[1] for call in self.calls]
        self.assertLess(max(i for i, n in enumerate(names) if n == 'urlopen'), names.index('stop'))
        self.assertLess(names.index('stop'), names.index('logs'))
        self.assertLess(max(i for i, n in enumerate(names) if n == 'logs'), names.index('rm'))
        self.assertEqual(archive.stat().st_mode & 0o777, 0o600)
        with remote.tarfile.open(archive) as tar:
            members = sorted(tar.getnames())
            self.assertEqual(members, ['api.log.gz', 'containers.json', 'metrics-api.txt', 'metrics-nginx.txt', 'nginx.log.gz'])
            self.assertEqual(remote.gzip.decompress(tar.extractfile('api.log.gz').read()), b'log line from api-id\n')
            state = tar.extractfile('containers.json').read().decode()
        self.assertNotIn('top-secret', state)
        self.assertNotIn('postgres://', state)
        self.assertNotIn('"x"', state, 'health-check output is not copied')
        parsed = {s['service']: s for s in json.loads(state)}
        self.assertEqual((parsed['api']['exit_code'], parsed['api']['oom_killed'], parsed['api']['image']), (2, False, 'img:api'))
        self.assertFalse(archive.with_suffix('.partial').exists())

    def test_collection_failure_never_blocks_teardown(self):
        archive = self.owned_teardown(logs_fail=True)
        self.assertIn(['docker', 'rm', 'api-id', 'nginx-id'], self.calls)
        self.assertFalse(archive.exists())
        self.assertFalse(archive.with_suffix('.partial').exists())

    def framed(self, payload):
        with patch('sys.stdout', new_callable=io.StringIO) as out:
            remote.main(payload)
        text = out.getvalue()
        body = text.split('\n', 1)[1].rsplit('DOGGO-ARTIFACT-END', 1)[0]
        data = remote.base64.b64decode(body)
        self.assertEqual(remote.hashlib.sha256(data).hexdigest(), text.split('\n', 1)[0].split()[1])
        return data

    def test_fetch_in_chunks_reassembles_the_archive_then_discard_removes_it(self):
        archive = self.owned_teardown()
        info = json.loads(self.framed(dict(node='node1', action='fetch-info', run_id=self.RUN)))
        self.assertEqual(info['size'], archive.stat().st_size)
        chunk = 1000  # several chunks for a small archive
        data = b''.join(self.framed(dict(node='node1', action='fetch', run_id=self.RUN, offset=offset, length=chunk))
                        for offset in range(0, info['size'], chunk))
        self.assertEqual(data, archive.read_bytes())
        self.assertEqual(remote.hashlib.sha256(data).hexdigest(), info['sha256'])
        remote.main(dict(node='node1', action='discard', run_id=self.RUN))
        self.assertFalse(archive.exists())

    def test_fetch_rejects_invalid_chunks(self):
        self.owned_teardown()
        for offset, length in ((-1, 10), (0, 0), (0, 129 * 1024 * 1024)):
            with self.assertRaisesRegex(RuntimeError, 'Invalid chunk'):
                remote.main(dict(node='node1', action='fetch', run_id=self.RUN, offset=offset, length=length))

    def test_fetch_rejects_path_like_run_ids(self):
        (self.home / 'doggo-k6-node1').mkdir()
        (self.home / 'doggo-k6-node1' / '.runner-owned').write_text('doggo-k6-node1')
        for bad in ['../../etc/passwd', 'remote-../../x', None, 'other-2026']:
            with self.assertRaisesRegex(RuntimeError, 'Invalid run id'):
                remote.main(dict(node='node1', action='fetch', run_id=bad))

    def test_teardown_refuses_unowned_directory(self):
        (self.home / 'doggo-k6-node1').mkdir()
        self.p['action'] = 'down'
        with patch.object(remote.subprocess, 'run', side_effect=self.docker):
            with self.assertRaisesRegex(RuntimeError, 'not owned'):
                remote.main(self.p)
        self.assertEqual(self.calls, [])

    def test_deploy_scoped_and_preserves_unrelated_files(self):
        other = self.home / 'unrelated.env'
        other.write_text('keep-me')
        self.p.update(action='up', db_host='192.0.2.20', db_port=15432, proxy_port=18180,
                      compose={}, nginx_main='test', nginx='test', environment='test')
        with patch.object(remote.subprocess, 'run', side_effect=self.docker), patch.object(remote.socket, 'create_connection'):
            remote.main(self.p)
        self.assertEqual(other.read_text(), 'keep-me')
        up = self.calls[-1]
        self.assertEqual(up[up.index('--project-name') + 1], 'doggo-k6-node1')
        self.assertEqual(up[up.index('--pull') + 1], 'never')
        self.assertIn('--no-build', up)
        for call in self.calls:
            self.assertFalse(set(call) & {'down', 'prune', 'rm', 'rmi', 'stop', 'kill'})
        env = self.home / 'doggo-k6-node1' / 'staging.env'
        self.assertEqual(env.stat().st_mode & 0o777, 0o600)


    # --- DB host -------------------------------------------------------------

    def db_payload(self, action, **extra):
        return dict(node='db', action=action, images=['postgres:17-alpine'], ports=[15432], bind_host='127.0.0.1',
                    db_name='doggo_remote_test', db_user='watchemgo', **extra)

    def own_db(self):
        folder = self.home / 'doggo-k6-db'
        folder.mkdir()
        (folder / '.runner-owned').write_text('doggo-k6-db')
        (folder / 'compose.json').write_text('{}')
        return folder

    def test_actions_are_scoped_to_their_host(self):
        with patch.object(remote.subprocess, 'run', side_effect=self.docker):
            with self.assertRaisesRegex(RuntimeError, 'Invalid action for db'):
                remote.main(self.db_payload('down'))
            with self.assertRaisesRegex(RuntimeError, 'Invalid action for node1'):
                remote.main(dict(self.p, action='db-sql', sql='SELECT 1'))
            with self.assertRaisesRegex(RuntimeError, 'Invalid node'):
                remote.main(dict(self.p, node='node3'))
        self.assertEqual(self.calls, [])

    def test_db_check_never_pulls_a_missing_postgres_image(self):
        def missing(args, **kwargs):
            self.calls.append(args)
            return SimpleNamespace(returncode=int('inspect' in args), stdout='')
        with patch.object(remote.subprocess, 'run', side_effect=missing):
            with self.assertRaisesRegex(RuntimeError, 'not cached on this host: postgres:17-alpine'):
                remote.main(self.db_payload('db-check'))
        self.assertFalse(any('pull' in call for call in self.calls))
        self.assertEqual(list(self.home.iterdir()), [])

    def test_db_up_writes_private_files_and_never_pulls(self):
        with patch.object(remote.subprocess, 'run', side_effect=self.docker):
            remote.main(self.db_payload('db-up', compose={'name': 'doggo-k6-db'}, environment='POSTGRES_PASSWORD=secret\n'))
        folder = self.home / 'doggo-k6-db'
        self.assertEqual((folder / 'db.env').stat().st_mode & 0o777, 0o600)
        self.assertEqual(folder.stat().st_mode & 0o777, 0o700)
        up = self.calls[-1]
        self.assertEqual(up[up.index('--project-name') + 1], 'doggo-k6-db')
        self.assertEqual(up[up.index('--env-file') + 1], str(folder / 'db.env'))
        self.assertEqual(up[up.index('--pull') + 1], 'never')
        for call in self.calls:
            self.assertFalse(set(call) & {'down', 'prune', 'rm', 'rmi', '--volumes', 'stop'})

    def test_db_sql_pipes_sql_to_psql_and_frames_the_output(self):
        self.own_db()
        def docker(args, **kwargs):
            self.calls.append((args, kwargs.get('input')))
            return SimpleNamespace(returncode=0, stdout='ab12\n')
        with patch.object(remote.subprocess, 'run', side_effect=docker), patch('sys.stdout', new_callable=io.StringIO) as out:
            remote.main(self.db_payload('db-sql', sql="SELECT api_key FROM monitors WHERE id='x'"))
        args, stdin = self.calls[-1]
        self.assertEqual(stdin, "SELECT api_key FROM monitors WHERE id='x'")
        self.assertEqual(args[args.index('-U') + 1], 'watchemgo')
        self.assertEqual(args[args.index('-d') + 1], 'doggo_remote_test')
        self.assertIn('ON_ERROR_STOP=1', args)
        text = out.getvalue()
        body = text.split('\n', 1)[1].rsplit('DOGGO-ARTIFACT-END', 1)[0]
        self.assertEqual(remote.base64.b64decode(body), b'ab12\n')

    def test_db_sql_rejects_injected_names(self):
        self.own_db()
        with patch.object(remote.subprocess, 'run', side_effect=self.docker):
            for bad in (dict(db_name='prod'), dict(db_user='x; rm -rf ~'), dict(db_name='a_test -c')):
                with self.assertRaisesRegex(RuntimeError, 'Invalid database'):
                    remote.main(dict(self.db_payload('db-sql', sql='SELECT 1'), **bad))

    def test_db_collect_archives_stats_and_log_while_db_keeps_running(self):
        folder = self.own_db()
        def docker(args, **kwargs):
            self.calls.append(args)
            if 'logs' in args:
                kwargs['stdout'].write(b'node1 LOG: duration: 150 ms\n')
            return SimpleNamespace(returncode=0, stdout='calls,total_ms\n1,2\n')
        with patch.object(remote.subprocess, 'run', side_effect=docker):
            remote.main(self.db_payload('db-collect', run_id=self.RUN, since='2026-11-23T20:58:07.929Z', stats_sql='COPY (SELECT 1) TO STDOUT'))
        archive = folder / 'artifacts' / (self.RUN + '.tar')
        with remote.tarfile.open(archive) as tar:
            self.assertEqual(sorted(tar.getnames()), ['pg-statements.csv', 'postgres.log.gz'])
            self.assertIn(b'duration: 150 ms', remote.gzip.decompress(tar.extractfile('postgres.log.gz').read()))
        logs = next(call for call in self.calls if 'logs' in call)
        self.assertEqual(logs[logs.index('--since') + 1], '2026-11-23T20:58:07.929Z')
        for call in self.calls:
            self.assertFalse(set(call) & {'stop', 'rm', 'down', 'kill'}, 'collection never stops the database')
        self.assertFalse(archive.with_suffix('.partial').exists())

    def test_db_collect_rejects_malformed_since(self):
        self.own_db()
        with patch.object(remote.subprocess, 'run', side_effect=self.docker):
            with self.assertRaisesRegex(RuntimeError, 'since'):
                remote.main(self.db_payload('db-collect', run_id=self.RUN, since='1h; rm -rf ~'))

    # --- detached load-test job and monitoring (DB host) -----------------------

    def job_config(self, **extra):
        return dict(dict(run_id=self.RUN, script='breakpoint.js', targets=['http://192.0.2.10:18080'],
                         env={'REQUEST_TIMEOUT': '10s'}, k6_env={'K6_NO_CONNECTION_REUSE': 'true'}, setup_started='2026-11-23T20:00:00Z'), **extra)

    def start_job(self, **config):
        folder = self.own_db()
        popen = patch.object(remote.subprocess, 'Popen', return_value=SimpleNamespace(pid=4242))
        with popen as started, patch.object(remote.subprocess, 'run', side_effect=self.docker):
            remote.main(self.db_payload('job-start', config=self.job_config(**config), keys='["k"]',
                                        job_script='print(1)', scripts={'breakpoint.js': 'x'}))
        return folder, started

    def test_job_start_launches_detached_with_private_files(self):
        folder, started = self.start_job()
        job = folder / 'jobs' / self.RUN
        args, kwargs = started.call_args
        self.assertEqual(args[0][1:], [str(job / 'capacity_job.py'), str(job)])
        self.assertTrue(kwargs['start_new_session'], 'survives the SSH session ending')
        self.assertIs(kwargs['stdin'], remote.subprocess.DEVNULL)
        self.assertEqual((job / 'k6' / 'keys.json').stat().st_mode & 0o777, 0o600)
        self.assertEqual(job.stat().st_mode & 0o777, 0o700)
        self.assertEqual((folder / 'jobs' / 'current').read_text(), self.RUN)

    def test_job_start_refuses_while_another_job_runs(self):
        folder, _ = self.start_job()
        (folder / 'jobs' / self.RUN / 'status.json').write_text(json.dumps({'run_id': self.RUN, 'state': 'running', 'pid': os.getpid()}))
        other = 'remote-2026-11-23T21-00-00.000Z'
        with patch.object(remote.subprocess, 'Popen') as started, patch.object(remote.subprocess, 'run', side_effect=self.docker):
            with self.assertRaisesRegex(RuntimeError, 'already running'):
                remote.main(self.db_payload('job-start', config=self.job_config(run_id=other), keys='[]', job_script='', scripts={}))
        started.assert_not_called()

    def test_job_start_validates_script_env_and_targets(self):
        self.own_db()
        bad = [dict(script='evil.js'), dict(env={'lower': 'x'}), dict(k6_env={'K6_X': 1}), dict(targets=['http://host;rm:1'])]
        for change in bad:
            with patch.object(remote.subprocess, 'Popen') as started, patch.object(remote.subprocess, 'run', side_effect=self.docker):
                with self.assertRaises(RuntimeError, msg=change):
                    remote.main(self.db_payload('job-start', config=self.job_config(**change), keys='[]', job_script='', scripts={}))
            started.assert_not_called()

    def test_job_status_reports_progress_and_setup_time(self):
        folder, _ = self.start_job()
        job = folder / 'jobs' / self.RUN
        (job / 'status.json').write_text(json.dumps({'run_id': self.RUN, 'state': 'running', 'pid': os.getpid(), 'phase': 'hold-2'}))
        (job / 'job.log').write_text('\n'.join('line %d' % i for i in range(40)))
        with patch('sys.stdout', new_callable=io.StringIO) as out:
            remote.main(self.db_payload('job-status'))
        body = out.getvalue().split('\n', 1)[1].rsplit('DOGGO-ARTIFACT-END', 1)[0]
        status = json.loads(remote.base64.b64decode(body))
        self.assertEqual((status['phase'], status['alive'], status['setup_started']), ('hold-2', True, '2026-11-23T20:00:00Z'))
        self.assertEqual(status['log_tail'][-1], 'line 39')
        self.assertEqual(len(status['log_tail']), 15)

    def test_job_stop_signals_the_job_and_kills_k6(self):
        folder, _ = self.start_job()
        (folder / 'jobs' / self.RUN / 'status.json').write_text(json.dumps({'run_id': self.RUN, 'state': 'running', 'pid': 4242}))
        with patch.object(remote, 'pid_alive', return_value=True), patch.object(remote.os, 'kill') as kill, \
                patch.object(remote.subprocess, 'run', side_effect=self.docker):
            remote.main(self.db_payload('job-stop'))
        kill.assert_called_once_with(4242, remote.signal.SIGTERM)
        self.assertIn(['docker', 'kill', remote.K6_CONTAINER], self.calls)

    def test_db_collect_includes_job_results_but_never_keys(self):
        folder, _ = self.start_job()
        job = folder / 'jobs' / self.RUN
        (job / 'out').mkdir()
        (job / 'capacity.json').write_text('{"status": "found"}')
        (job / 'phases.jsonl').write_text('{}\n')
        (job / 'out' / 'ramp-summary.json').write_text('{}')
        (job / 'out' / 's001').mkdir()
        (job / 'out' / 's001' / 'pg-statements.csv').write_text('calls\n1\n')
        def docker(args, **kwargs):
            if 'logs' in args:
                kwargs['stdout'].write(b'log\n')
            return SimpleNamespace(returncode=0, stdout='calls\n')
        with patch.object(remote.subprocess, 'run', side_effect=docker):
            remote.main(self.db_payload('db-collect', run_id=self.RUN, since='2026-11-23T20:00:00Z', stats_sql='COPY (SELECT 1) TO STDOUT'))
        with remote.tarfile.open(folder / 'artifacts' / (self.RUN + '.tar')) as tar:
            names = tar.getnames()
        for expected in ('job/capacity.json', 'job/phases.jsonl', 'job/ramp-summary.json', 'job/config.json', 'job/s001/pg-statements.csv'):
            self.assertIn(expected, names)
        self.assertFalse(any('keys' in name or name.endswith('.py') for name in names), names)

    def test_monitoring_files_are_readable_by_containers_and_confined(self):
        payload = dict(node='monitoring', action='mon-up', images=[], ports=[], bind_host='127.0.0.1',
                       files={'compose.json': '{}', 'provisioning/datasources/prometheus.yml': 'x'})
        with patch.object(remote.subprocess, 'run', side_effect=self.docker):
            remote.main(payload)
        folder = self.home / 'doggo-k6-monitoring'
        self.assertEqual((folder / 'provisioning' / 'datasources' / 'prometheus.yml').stat().st_mode & 0o777, 0o644)
        self.assertEqual((folder / '.runner-owned').read_text(), 'doggo-k6-monitoring')
        self.assertTrue(any('up' in call and '--pull' in call for call in self.calls))
        for name in ('../escape', '/etc/passwd'):
            with patch.object(remote.subprocess, 'run', side_effect=self.docker):
                with self.assertRaisesRegex(RuntimeError, 'Invalid file path'):
                    remote.main(dict(payload, files={name: 'x'}))

    # --- address discovery ------------------------------------------------------

    def test_host_addresses_skip_loopback_and_virtual_interfaces(self):
        output = ('1: lo    inet 127.0.0.1/8 scope host lo\n'
                  '2: eno1    inet 192.0.2.10/24 brd 192.0.2.255 scope global eno1\n'
                  '3: eno2    inet 198.51.100.10/22 brd 198.51.100.255 scope global dynamic eno2\n'
                  '4: docker0    inet 172.17.0.1/16 brd 172.17.255.255 scope global docker0\n'
                  '5: br-1a2b3c    inet 172.18.0.1/16 scope global br-1a2b3c\n'
                  '6: tailscale0    inet 100.64.0.5/32 scope global tailscale0\n')
        self.assertEqual(remote.host_addresses(output), [
            {'interface': 'eno1', 'address': '192.0.2.10', 'prefix': 24},
            {'interface': 'eno2', 'address': '198.51.100.10', 'prefix': 22}])

    def test_probe_reports_reachable_and_unreachable_addresses(self):
        listener = remote.socket.socket()
        listener.bind(('127.0.0.1', 0))
        listener.listen()
        self.addCleanup(listener.close)
        port = listener.getsockname()[1]
        self.assertTrue(remote.probe('127.0.0.1', port)['reachable'])
        closed = remote.socket.socket()
        closed.bind(('127.0.0.1', 0))
        free_port = closed.getsockname()[1]
        closed.close()
        result = remote.probe('127.0.0.1', free_port, timeout=1)
        self.assertEqual((result['reachable'], result['error']), (False, 'ConnectionRefusedError'))

    def test_listener_accepts_on_every_address_then_exits(self):
        port = remote.free_port(['127.0.0.1'])
        child = remote.subprocess.Popen([remote.sys.executable, '-c', remote.LISTENER, json.dumps(['127.0.0.1']), str(port), '3'])
        self.addCleanup(child.kill)
        for _ in range(50):
            if remote.probe('127.0.0.1', port, timeout=0.2)['reachable']:
                break
            remote.time.sleep(0.05)
        else:
            self.fail('listener never accepted')
        self.assertEqual(child.wait(timeout=10), 0, 'exits on its own after its window')

    def test_net_actions_reject_non_address_input(self):
        with patch('sys.stdout', new_callable=io.StringIO) as out:
            remote.main(dict(node='net', action='net-probe', targets=[{'address': '127.0.0.1; rm -rf ~', 'port': 1}]))
        body = out.getvalue().split('\n', 1)[1].rsplit('DOGGO-ARTIFACT-END', 1)[0]
        self.assertEqual(json.loads(remote.base64.b64decode(body)), [])
        with self.assertRaisesRegex(RuntimeError, 'Invalid action for net'):
            remote.main(dict(node='net', action='down'))

    # --- port preflight ---------------------------------------------------------

    def test_port_check_ignores_time_wait_but_refuses_a_listener(self):
        listener = remote.socket.socket()
        listener.setsockopt(remote.socket.SOL_SOCKET, remote.socket.SO_REUSEADDR, 1)
        listener.bind(('127.0.0.1', 0))
        listener.listen()
        port = listener.getsockname()[1]
        client = remote.socket.create_connection(('127.0.0.1', port))
        accepted, _ = listener.accept()
        with self.assertRaisesRegex(RuntimeError, 'occupied'):
            remote.require_free_ports('127.0.0.1', [port])
        accepted.close()  # server side closes first -> its end sits in TIME_WAIT
        client.close()
        listener.close()
        remote.require_free_ports('127.0.0.1', [port])  # free again despite TIME_WAIT

if __name__ == '__main__':
    unittest.main()
