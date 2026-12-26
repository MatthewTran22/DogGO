"""Capacity search and detached job runner, with fake k6/Docker; no real load."""
import importlib.util
import json
from pathlib import Path
import tempfile
from types import SimpleNamespace
import unittest
from unittest.mock import patch

spec = importlib.util.spec_from_file_location('capacity_job', Path(__file__).with_name('capacity_job.py'))
job = importlib.util.module_from_spec(spec)
spec.loader.exec_module(job)


def simulate(limit, ramp_fails_at, ceiling=8100):
    """Everything at or below `limit` RPS holds; the ramp fails at `ramp_fails_at`."""
    sim = SimpleNamespace(phases=[], cooldowns=0)

    def run_phase(name, rps):
        sim.phases.append((name, rps))
        if rps is None:
            return (dict(outcome='pass', offered=ceiling) if ramp_fails_at is None
                    else dict(outcome='fail', offered=ramp_fails_at, reason='failed request'))
        return dict(outcome='pass') if rps <= limit else dict(outcome='fail', reason='failed request')

    def cooldown():
        sim.cooldowns += 1

    sim.run = lambda: job.find_capacity(ceiling, run_phase, cooldown, log=lambda *_: None)
    return sim


class SearchTests(unittest.TestCase):
    def test_narrows_within_tolerance_and_brackets_the_true_limit(self):
        for limit, ramp_fails_at in ((173, 210), (500, 520), (990, 1300), (37, 40), (1000, 1001)):
            sim = simulate(limit, ramp_fails_at)
            result = sim.run()
            self.assertEqual(result['status'], 'found', limit)
            self.assertTrue(result['stable_rps'] <= limit < result['failing_rps'], (limit, result))
            gap = result['failing_rps'] - result['stable_rps']
            self.assertTrue(gap <= 1 or gap / result['failing_rps'] <= job.TOLERANCE)
            self.assertEqual(sim.phases[0][0], 'ramp')
            self.assertLessEqual(len(sim.phases), 8, 'bounded holds')
            self.assertEqual(sim.cooldowns, len(sim.phases) - 1, 'cooldown before every hold')

    def test_first_hold_is_one_ramp_stage_below_the_failure(self):
        sim = simulate(999, 1000)
        sim.run()
        self.assertEqual(sim.phases[1], ('hold-1', 800))

    def test_keeps_stepping_down_when_the_ramp_overstated_capacity(self):
        sim = simulate(300, 1000)
        result = sim.run()
        self.assertEqual([rps for _, rps in sim.phases[1:6]], [800, 640, 512, 409, 327])
        self.assertTrue(result['stable_rps'] <= 300 < result['failing_rps'])

    def test_clean_ramp_is_verified_at_the_ceiling_never_reported_as_a_max(self):
        self.assertEqual(simulate(100000, None).run(), dict(status='ceiling_reached', stable_rps=8100, failing_rps=None, holds=1))

    def test_clean_ramp_whose_ceiling_hold_fails_still_narrows(self):
        result = simulate(7000, None).run()
        self.assertEqual(result['status'], 'found')
        self.assertTrue(result['stable_rps'] <= 7000 < result['failing_rps'])

    def test_no_stable_rate_when_even_1_rps_fails(self):
        sim = simulate(0, 12)
        self.assertEqual(sim.run()['status'], 'no_stable_rate')
        self.assertEqual(sim.phases[-1][1], 1)

    def test_runner_errors_propagate_instead_of_becoming_results(self):
        def broken(name, rps):
            raise job.NoConclusion('k6 exited 1; no capacity conclusion')
        with self.assertRaisesRegex(job.NoConclusion, 'no capacity conclusion'):
            job.find_capacity(100, broken, lambda: None, log=lambda *_: None)

    def test_generator_lag_in_the_ramp_ends_the_search_without_a_number(self):
        phases = []
        def lagging(name, rps):
            phases.append(name)
            return dict(outcome='inconclusive', offered=125, reason='load generator fell behind (dropped iterations, no failed requests)')
        result = job.find_capacity(8100, lagging, lambda: None, log=lambda *_: None)
        self.assertEqual(result['status'], 'inconclusive')
        self.assertEqual((result['stable_rps'], result['failing_rps'], result['inconclusive_phase'], result['inconclusive_rps']),
                         (None, None, 'ramp', 125))
        self.assertEqual(phases, ['ramp'])

    def test_generator_lag_in_a_hold_keeps_what_was_proven(self):
        def run_phase(name, rps):
            if rps is None:
                return dict(outcome='fail', offered=1000, reason='failed request')
            if rps == 800:
                return dict(outcome='pass')
            return dict(outcome='inconclusive', reason='load generator fell behind (dropped iterations, no failed requests)')
        result = job.find_capacity(8100, run_phase, lambda: None, log=lambda *_: None)
        self.assertEqual((result['status'], result['stable_rps'], result['failing_rps'], result['inconclusive_phase'],
                          result['inconclusive_rps']), ('inconclusive', 800, 1000, 'hold-2', 900))


class OutcomeTests(unittest.TestCase):
    def summary(self, **metrics):
        return dict(metrics=metrics)

    def test_classifies_k6_exits_and_never_guesses(self):
        fast = dict(http_req_duration={'p(95)': 40.0})
        self.assertEqual(job.phase_outcome(0, self.summary(heartbeat_succeeded=dict(count=9), **fast))['outcome'], 'pass')
        failed = job.phase_outcome(108, self.summary(heartbeat_failed=dict(count=1), heartbeat_failure_offered_rps=dict(value=412),
                                                     heartbeat_offered_rps=dict(value=430), **fast))
        self.assertEqual((failed['outcome'], failed['offered'], failed['reason']), ('fail', 412, 'failed request'))
        both = job.phase_outcome(108, self.summary(heartbeat_failed=dict(count=1), dropped_iterations=dict(count=5), **fast))
        self.assertEqual(both['outcome'], 'fail', 'real failed requests still fail')
        with self.assertRaisesRegex(job.NoConclusion, 'check setup'):
            job.phase_outcome(108, self.summary(heartbeat_failed=dict(count=0)))
        for code in (1, 130):
            with self.assertRaisesRegex(job.NoConclusion, 'no capacity conclusion'):
                job.phase_outcome(code, self.summary())
        with self.assertRaisesRegex(job.NoConclusion, 'summary missing'):
            job.phase_outcome(0, None)

    def test_skipped_requests_with_slow_responses_are_overload(self):
        # The observed run: 0 failed, 49 skipped, p95 3.2 s with all 2,000 VUs waiting.
        overloaded = job.phase_outcome(99, self.summary(dropped_iterations=dict(count=49), heartbeat_offered_rps=dict(value=351),
                                                        http_req_duration={'p(95)': 3246.1}))
        self.assertEqual((overloaded['outcome'], overloaded['offered'], overloaded['p95_ms']), ('fail', 351, 3246.1))
        self.assertIn('overloaded', overloaded['reason'])

    def test_skipped_requests_with_fast_responses_stay_inconclusive(self):
        lagging = job.phase_outcome(99, self.summary(dropped_iterations=dict(count=49), heartbeat_offered_rps=dict(value=125),
                                                     http_req_duration={'p(95)': 30.0}))
        self.assertEqual((lagging['outcome'], lagging['offered']), ('inconclusive', 125))
        self.assertIn('load generator fell behind', lagging['reason'])

    def test_p95_over_the_limit_fails_an_otherwise_clean_phase(self):
        slow = job.phase_outcome(0, self.summary(heartbeat_succeeded=dict(count=9), heartbeat_offered_rps=dict(value=300),
                                                 http_req_duration={'p(95)': 1500.0}))
        self.assertEqual((slow['outcome'], slow['offered']), ('fail', 300))
        self.assertIn('over the 1000 ms limit', slow['reason'])
        at_limit = job.phase_outcome(0, self.summary(http_req_duration={'p(95)': 1000.0}))
        self.assertEqual(at_limit['outcome'], 'pass', 'exactly at the limit passes')
        custom = job.phase_outcome(0, self.summary(http_req_duration={'p(95)': 600.0}), p95_limit_ms=500)
        self.assertEqual(custom['outcome'], 'fail')

    def test_ceilings_keep_non_app_limits_from_masquerading_as_capacity(self):
        self.assertEqual(job.key_ceiling(9000, 60), 8100)
        self.assertEqual(job.key_ceiling(9000, 10), 1350)
        with self.assertRaisesRegex(ValueError, 'two distinct keys'):
            job.key_ceiling(1, 60)
        with self.assertRaisesRegex(ValueError, 'rate limit'):
            job.key_ceiling(9000, 0)
        # Linux default 32768-60999 = 28232 ports, two targets, 60 s TIME_WAIT.
        self.assertEqual(job.connection_ceiling(28232, 2), 846)

    def test_all_vus_exist_before_load_starts(self):
        self.assertEqual(job.PRE_VUS, job.MAX_VUS)


class Ready:
    """urlopen() stand-in: every /health/ready answers 200."""
    status = 200
    def __enter__(self): return self
    def __exit__(self, *exc): return False


class JobRunnerTests(unittest.TestCase):
    """Drives Job.main() with a fake `docker run` that writes k6-style summaries."""

    def setUp(self):
        self.temp = tempfile.TemporaryDirectory()
        self.addCleanup(self.temp.cleanup)
        self.folder = Path(self.temp.name)
        (self.folder / 'k6').mkdir()
        self.config = dict(run_id='remote-2026-11-23T22-00-00.000Z', image='grafana/k6:2.4.0', script='breakpoint.js',
                           targets=['http://192.0.2.10:18080', 'http://192.0.2.10:18180'], key_count=9000, rate_limit=60,
                           env=dict(REQUEST_TIMEOUT='10s'), k6_env=dict(K6_NO_CONNECTION_REUSE='true'))
        self.docker_runs = []
        self.patches = [patch.object(job.time, 'sleep'), patch.object(job, 'COOLDOWN_SECONDS', 0)]
        for p in self.patches:
            p.start()
            self.addCleanup(p.stop)

    def fake_docker(self, limit):
        """System holds up to `limit` RPS; the open ramp fails at limit + 20."""
        def run(args, **kwargs):
            if args[:2] != ['docker', 'run']:
                return SimpleNamespace(returncode=0, stdout='')
            env = dict(a.split('=', 1) for a in args[args.index(self.config['image']):][1:] if '=' in a and not a.startswith(('testid', 'phase')))
            self.docker_runs.append(args)
            name = args[args.index('--summary-export') + 1].split('/')[-1].replace('-summary.json', '')
            rps = int(env['RPS']) if 'RPS' in env else None
            ok = rps is not None and rps <= limit
            metrics = dict(heartbeat_succeeded=dict(count=100), heartbeat_failed=dict(count=0 if ok else 1),
                           heartbeat_offered_rps=dict(value=rps or limit + 20), http_req_duration={'p(95)': 50.0})
            (self.folder / 'out' / ('%s-summary.json' % name)).write_text(json.dumps(dict(metrics=metrics)))
            kwargs['stdout'].write('k6 output for %s\n' % name)
            return SimpleNamespace(returncode=0 if ok else 108)
        return run

    def run_job(self, limit=500):
        (self.folder / 'config.json').write_text(json.dumps(self.config))
        with patch.object(job.subprocess, 'run', side_effect=self.fake_docker(limit)), \
                patch.object(job.urllib.request, 'urlopen', return_value=Ready()), \
                patch.object(job.Path, 'read_text', autospec=True, side_effect=self.proc_or_file):
            job.Job(self.folder).main()
        return json.loads((self.folder / 'status.json').read_text())

    real_read_text = job.Path.read_text

    def proc_or_file(self, path, *args, **kwargs):
        if str(path) == '/proc/sys/net/ipv4/ip_local_port_range':
            return '32768\t60999\n'
        return JobRunnerTests.real_read_text(path, *args, **kwargs)

    def test_ramp_job_records_every_phase_and_a_bracketed_result(self):
        status = self.run_job(limit=500)
        self.assertEqual(status['state'], 'done')
        self.assertEqual(status['result']['status'], 'found')
        self.assertTrue(status['result']['stable_rps'] <= 500 < status['result']['failing_rps'])
        # Ceiling is the lower of keys (8100) and client ports (846).
        self.assertEqual(status['result']['ceiling_rps'], 846)
        self.assertIn('client ports', status['result']['ceiling_reason'])
        phases = [json.loads(line) for line in (self.folder / 'phases.jsonl').read_text().splitlines()]
        self.assertEqual(phases[0]['phase'], 'ramp')
        self.assertEqual(len(phases), len(self.docker_runs))
        report = json.loads((self.folder / 'capacity.json').read_text())
        self.assertEqual(report['stable_rps'], status['result']['stable_rps'])
        self.assertIn('CAPACITY RESULT: max sustainable', (self.folder / 'job.log').read_text())
        for name in ('ramp', 'hold-1'):
            self.assertTrue((self.folder / 'out' / ('%s.log' % name)).read_text().startswith('k6 output'))

    def run_side_job(self, **config):
        self.config.update(config, db_user='watchemgo', db_name='doggo_remote_test', stats_sql='SELECT 1')
        calls = []
        fake = self.fake_docker(500)
        def run(args, **kwargs):
            calls.append((args, kwargs))
            return fake(args, **kwargs)
        (self.folder / 'config.json').write_text(json.dumps(self.config))
        with patch.object(job.subprocess, 'run', side_effect=run), \
                patch.object(job.urllib.request, 'urlopen', return_value=Ready()), \
                patch.object(job.Path, 'read_text', autospec=True, side_effect=self.proc_or_file):
            job.Job(self.folder).main()
        return calls

    def test_side_b_job_uses_its_own_containers_label_and_local_log_slices(self):
        calls = [args for args, _ in self.run_side_job(slot=2, host='db', k6_container='doggo-k6-s2-k6-load',
                                                        db_container='doggo-k6-s2-db-postgres-1')]
        ramp = self.docker_runs[0]
        self.assertEqual(ramp[ramp.index('--name') + 1], 'doggo-k6-s2-k6-load')
        self.assertIn('slot=2', ramp)
        self.assertNotIn('--cpuset-cpus', ramp)
        local = [c for c in calls if c[:2] in (['docker', 'exec'], ['docker', 'logs'])]
        self.assertTrue(local and all('doggo-k6-s2-db-postgres-1' in c for c in local), 'never the baseline database')
        self.assertTrue(any(c[:2] == ['docker', 'logs'] for c in calls), 'per-search PostgreSQL log slice')
        report = json.loads((self.folder / 'capacity.json').read_text())
        self.assertEqual((report['slot'], report['host']), (2, 'db'))
        self.assertEqual(len(report['searches']), 1, 'single-trial reports keep their trial list for merging')

    def test_side_a_job_queries_its_remote_database_without_exposing_the_password(self):
        (self.folder / 'db.password').write_text('secret-password-value\n')
        calls = self.run_side_job(slot=1, host='app', k6_container='doggo-k6-s1-k6-load', db_host='192.0.2.10',
                                  db_port=16432, psql_image='postgres:17-alpine')
        psql = [(args, kwargs) for args, kwargs in calls if args[:2] == ['docker', 'run'] and 'psql' in args]
        self.assertTrue(psql, 'statistics are reset and snapshotted over the network')
        for args, kwargs in psql:
            self.assertEqual(args[args.index('-h') + 1], '192.0.2.10')
            self.assertEqual(args[args.index('-p') + 1], '16432')
            self.assertEqual(kwargs['env']['PGPASSWORD'], 'secret-password-value')
            self.assertFalse(any('secret-password-value' in a for a in args), 'never on the command line')
        self.assertFalse(any(args[:2] in (['docker', 'exec'], ['docker', 'logs']) for args, _ in calls),
                         'no local container: the log is sliced at --collect instead')
        self.assertFalse((self.folder / 'out' / 's001' / 'postgres.log.gz').exists())

    def test_faster_search_settings_reach_k6_and_the_bisection(self):
        self.config['search'] = dict(start_rps=150, growth_percent=50, hold_seconds=60, tolerance=0.10,
                                     stage_seconds=30, cooldown_seconds=5, gap_seconds=10)
        status = self.run_job(limit=500)
        ramp, hold = self.docker_runs[0], self.docker_runs[1]
        for expected in ('START_RPS=150', 'GROWTH_PERCENT=50', 'STAGE_SECONDS=30'):
            self.assertIn(expected, ramp)
        self.assertIn('DURATION=60s', hold)
        result = status['result']
        self.assertTrue(result['stable_rps'] <= 500 < result['failing_rps'])
        self.assertLessEqual((result['failing_rps'] - result['stable_rps']) / result['failing_rps'], 0.10)
        report = json.loads((self.folder / 'capacity.json').read_text())
        self.assertEqual((report['hold_duration'], report['search']['tolerance']), ('60s', 0.10))
        self.assertEqual((report['search']['cooldown_seconds'], report['search']['gap_seconds']), (5, 10))
        self.assertIn('+50% every 30s from 150 RPS', (self.folder / 'job.log').read_text())

    def test_default_search_is_the_standard_method(self):
        self.run_job(limit=500)
        self.assertIn('START_RPS=10', self.docker_runs[0])
        self.assertIn('DURATION=2m', self.docker_runs[1])

    def test_k6_invocation_matches_the_agreed_test_conditions(self):
        self.run_job(limit=500)
        ramp = self.docker_runs[0]
        self.assertIn('K6_NO_CONNECTION_REUSE=true', ramp)
        for expected in ('RAMP=open', 'CEILING_RPS=846', 'PRE_VUS=2000', 'MAX_VUS=2000', 'ABORT_ON_FAIL=true', 'REQUEST_TIMEOUT=10s'):
            self.assertIn(expected, ramp)
        self.assertEqual(ramp[ramp.index('--network') + 1], 'host')
        self.assertIn('testid=' + self.config['run_id'], ramp)
        self.assertIn('slot=0', ramp)
        self.assertNotIn('--cpuset-cpus', ramp, 'the baseline job is not pinned')
        hold = self.docker_runs[1]
        self.assertIn('DURATION=2m', hold)
        self.assertTrue(any(a.startswith('RPS=') for a in hold))

    def test_stop_request_ends_with_stopped_state_and_no_result(self):
        (self.folder / 'config.json').write_text(json.dumps(self.config))
        runner = job.Job(self.folder)
        def docker(args, **kwargs):
            if args[:2] == ['docker', 'run']:
                runner.stop()  # as if --stop arrived during the first phase
                return SimpleNamespace(returncode=137)
            return SimpleNamespace(returncode=0, stdout='')
        with patch.object(job.subprocess, 'run', side_effect=docker) as run, \
                patch.object(job.urllib.request, 'urlopen', return_value=Ready()), \
                patch.object(job.Path, 'read_text', autospec=True, side_effect=self.proc_or_file):
            runner.main()
        status = json.loads((self.folder / 'status.json').read_text())
        self.assertEqual((status['state'], status['result']), ('stopped', None))
        self.assertIn(['docker', 'kill', job.K6_CONTAINER], [c.args[0] for c in run.call_args_list])

    def test_unreachable_target_fails_the_job_without_a_capacity_claim(self):
        (self.folder / 'config.json').write_text(json.dumps(self.config))
        with patch.object(job.subprocess, 'run', return_value=SimpleNamespace(returncode=0, stdout='')), \
                patch.object(job.urllib.request, 'urlopen', side_effect=OSError('refused')), \
                patch.object(job.Path, 'read_text', autospec=True, side_effect=self.proc_or_file):
            job.Job(self.folder).main()
        status = json.loads((self.folder / 'status.json').read_text())
        self.assertEqual(status['state'], 'failed')
        self.assertIn('not ready from the load generator', status['error'])
        self.assertFalse((self.folder / 'capacity.json').exists())



    def test_repeated_searches_are_averaged_with_unique_phase_names(self):
        self.config['runs'] = 3
        status = self.run_job(limit=500)
        report = json.loads((self.folder / 'capacity.json').read_text())
        self.assertEqual((status['state'], report['runs_completed'], report['counts']), ('done', 3, {'found': 3}))
        self.assertEqual(report['stable_rps']['n'], 3)
        self.assertTrue(report['stable_rps']['max'] <= 500 < report['failing_rps']['min'])
        self.assertIn('averaged', report['verdict'])
        phases = [json.loads(line)['phase'] for line in (self.folder / 'phases.jsonl').read_text().splitlines()]
        self.assertEqual(len(phases), len(set(phases)), 'phase names never collide across searches')
        self.assertEqual([p for p in phases if p.endswith('ramp')], ['s001-ramp', 's002-ramp', 's003-ramp'])
        self.assertTrue((self.folder / 'out' / 's002-hold-1-summary.json').is_file())
        self.assertIn('AVERAGE: max sustainable averaged', (self.folder / 'job.log').read_text())

    def test_a_broken_search_is_recorded_and_the_next_one_runs(self):
        self.config['runs'] = 2
        broken = {'count': 0}
        real = self.fake_docker(500)
        def flaky(args, **kwargs):
            if args[:2] == ['docker', 'run'] and broken['count'] == 0:
                broken['count'] += 1
                return SimpleNamespace(returncode=1)  # k6 crash: no conclusion
            return real(args, **kwargs)
        (self.folder / 'config.json').write_text(json.dumps(self.config))
        with patch.object(job.subprocess, 'run', side_effect=flaky), patch.object(job.urllib.request, 'urlopen', return_value=Ready()), \
                patch.object(job.Path, 'read_text', autospec=True, side_effect=self.proc_or_file), patch.object(job, 'SEARCH_GAP_SECONDS', 0):
            job.Job(self.folder).main()
        report = json.loads((self.folder / 'capacity.json').read_text())
        self.assertEqual(report['counts'], {'failed': 1, 'found': 1})
        self.assertEqual(report['stable_rps']['n'], 1, 'the failed search is not averaged')
        self.assertIn('no capacity conclusion', report['searches'][0]['error'])

    def test_three_broken_searches_in_a_row_end_the_job(self):
        self.config['runs'] = 100
        (self.folder / 'config.json').write_text(json.dumps(self.config))
        def crashing(args, **kwargs):
            return SimpleNamespace(returncode=1 if args[:2] == ['docker', 'run'] else 0, stdout='')
        with patch.object(job.subprocess, 'run', side_effect=crashing), patch.object(job.urllib.request, 'urlopen', return_value=Ready()), \
                patch.object(job.Path, 'read_text', autospec=True, side_effect=self.proc_or_file), patch.object(job, 'SEARCH_GAP_SECONDS', 0):
            job.Job(self.folder).main()
        report = json.loads((self.folder / 'capacity.json').read_text())
        self.assertEqual((report['runs_completed'], report['counts']), (3, {'failed': 3}))
        self.assertIn('no search found a limit', report['verdict'])
        self.assertIn('3 searches in a row', (self.folder / 'job.log').read_text())

    def test_k6_runs_quietly_so_multi_day_logs_stay_small(self):
        self.run_job(limit=500)
        self.assertEqual(self.docker_runs[0][self.docker_runs[0].index(self.config['image']) + 1:][:2], ['run', '--quiet'])

    def test_every_search_snapshots_db_and_api_evidence_and_resets_stats(self):
        self.config.update(runs=2, db_user='watchemgo', db_name='doggo_remote_test', stats_sql='COPY (SELECT 1) TO STDOUT',
                           metrics_targets={'node1': 'http://192.0.2.10:19092/metrics', 'node2': 'http://192.0.2.10:19192/metrics'})
        real = self.fake_docker(500)
        calls = []
        def docker(args, **kwargs):
            calls.append(args)
            if args[:2] == ['docker', 'exec']:
                return SimpleNamespace(returncode=0, stdout='stats for ' + kwargs['input'][:20])
            if args[:2] == ['docker', 'logs']:
                return SimpleNamespace(returncode=0, stdout=b'node1 LOG: duration: 150 ms\n')
            return real(args, **kwargs)
        class Metrics(Ready):
            def read(self): return b'process_cpu_seconds_total 1\n'
        (self.folder / 'config.json').write_text(json.dumps(self.config))
        with patch.object(job.subprocess, 'run', side_effect=docker), patch.object(job.urllib.request, 'urlopen', return_value=Metrics()), \
                patch.object(job.Path, 'read_text', autospec=True, side_effect=self.proc_or_file), patch.object(job, 'SEARCH_GAP_SECONDS', 0):
            job.Job(self.folder).main()
        for search in ('s001', 's002'):
            folder = self.folder / 'out' / search
            self.assertEqual(sorted(f.name for f in folder.iterdir()),
                             ['db-size.csv', 'metrics-node1.txt', 'metrics-node2.txt', 'pg-statements.csv', 'postgres.log.gz'])
            self.assertIn(b'duration: 150 ms', job.gzip.decompress((folder / 'postgres.log.gz').read_bytes()))
        resets = [c for c in calls if c[:2] == ['docker', 'exec']]
        self.assertTrue(any('watchemgo' in c and 'doggo_remote_test' in c for c in resets))
        logs = [c for c in calls if c[:2] == ['docker', 'logs']]
        self.assertEqual(len(logs), 2, 'one log slice per search')
        self.assertTrue(all('--since' in c and '--until' in c for c in logs))

    def test_a_failed_snapshot_is_recorded_and_the_series_continues(self):
        self.config.update(runs=2, db_user='watchemgo', db_name='doggo_remote_test', stats_sql='x')
        real = self.fake_docker(500)
        def docker(args, **kwargs):
            if args[:2] in (['docker', 'exec'], ['docker', 'logs']):
                raise job.subprocess.CalledProcessError(1, args)
            return real(args, **kwargs)
        (self.folder / 'config.json').write_text(json.dumps(self.config))
        with patch.object(job.subprocess, 'run', side_effect=docker), patch.object(job.urllib.request, 'urlopen', return_value=Ready()), \
                patch.object(job.Path, 'read_text', autospec=True, side_effect=self.proc_or_file), patch.object(job, 'SEARCH_GAP_SECONDS', 0):
            job.Job(self.folder).main()
        report = json.loads((self.folder / 'capacity.json').read_text())
        self.assertEqual(report['counts'], {'found': 2})
        self.assertTrue((self.folder / 'out' / 's002' / 'pg-statements.csv.error').is_file())

class SummaryTests(unittest.TestCase):
    def test_averages_only_searches_that_found_a_limit(self):
        searches = [dict(status='found', stable_rps=500, failing_rps=520), dict(status='found', stable_rps=540, failing_rps=560),
                    dict(status='found', stable_rps=520, failing_rps=545), dict(status='ceiling_reached', stable_rps=846, failing_rps=None),
                    dict(status='inconclusive', stable_rps=None, failing_rps=None), dict(status='failed')]
        summary = job.summarize(searches, 100)
        self.assertEqual(summary['stable_rps'], dict(mean=520.0, median=520, min=500, max=540, stddev=20.0, n=3))
        self.assertEqual(summary['failing_rps']['mean'], 541.7)
        self.assertEqual(summary['counts'], {'found': 3, 'ceiling_reached': 1, 'inconclusive': 1, 'failed': 1})
        self.assertEqual((summary['runs_requested'], summary['runs_completed']), (100, 6))

    def test_even_count_median_and_no_found_searches(self):
        summary = job.summarize([dict(status='found', stable_rps=10, failing_rps=11), dict(status='found', stable_rps=20, failing_rps=21)], 2)
        self.assertEqual(summary['stable_rps']['median'], 15.0)
        self.assertIsNone(job.summarize([dict(status='inconclusive')], 1)['stable_rps'])


if __name__ == '__main__':
    unittest.main()


class MergeTests(unittest.TestCase):
    def test_parallel_slots_merge_into_one_average_with_each_trial_labelled(self):
        def report(slot, host, stable):
            return dict(testid='remote-x', nodes=['node1', 'node2'], hold_duration='2m', max_vus=2000, p95_limit_ms=1000,
                        slot=slot, host=host, cpuset='1,9', ceiling_rps=846, runs_requested=len(stable),
                        searches=[dict(status='found', stable_rps=v, failing_rps=v + 8, search=i + 1) for i, v in enumerate(stable)])
        merged = job.merge_slots([report(1, 'app', [200, 220]), report(4, 'db', [240]),
                                  dict(report(5, 'db', []), searches=[dict(status='failed', error='k6 exited 1', search=1)], runs_requested=2)])
        self.assertEqual(merged['stable_rps'], job.summarize(merged['searches'], 5)['stable_rps'])
        self.assertEqual(merged['stable_rps']['mean'], 220.0)
        self.assertEqual((merged['runs_requested'], merged['runs_completed']), (5, 4))
        self.assertEqual(merged['counts'], {'found': 3, 'failed': 1})
        self.assertEqual([(t['slot'], t['host']) for t in merged['searches']], [(1, 'app'), (1, 'app'), (4, 'db'), (5, 'db')])
        self.assertIn('on 3 sides', merged['verdict'])
        self.assertEqual([s['slot'] for s in merged['slots']], [1, 4, 5])
        self.assertEqual(job.merge_slots([])['verdict'], 'no trial found a limit')
