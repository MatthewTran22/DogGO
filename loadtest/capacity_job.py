"""Load-test job that runs detached on the DB host, independent of the Mac.

An open ramp finds the first failure, then fixed-rate holds narrow the highest
sustainable rate; RUNS > 1 repeats that search and averages it.
Every step is written to the job folder, so the Mac can sleep or disconnect and
read progress later (run-k6.mjs --status / --collect).

Usage: python3 capacity_job.py JOB_DIR   (JOB_DIR holds config.json and k6/)
"""
import datetime
import gzip
import json
import os
from pathlib import Path
import re
import signal
import subprocess
import sys
import time
import urllib.request

GROWTH_PERCENT = 25      # ramp: +25% offered RPS per one-minute stage
HOLD_DURATION = '2m'     # each fixed-rate verification
STEP_DOWN = 0.8          # one ramp stage below the failure
TOLERANCE = 0.05         # stop when stable and failing are within 5%
COOLDOWN_SECONDS = 20    # let in-flight work drain between phases
HEADROOM = 0.9           # stay below hard limits that are not the app's
MAX_VUS = 2000           # all VUs exist before load starts: no mid-spike init
P95_LIMIT_MS = 1000      # a phase whose p95 latency exceeds this fails: "max" means max at acceptable latency
PRE_VUS = MAX_VUS
TIME_WAIT_SECONDS = 60   # Linux holds a closed client port this long
SEARCH_GAP_SECONDS = 60  # between repeated searches (RUNS > 1): let the system settle
MAX_FAILED_IN_A_ROW = 3  # repeated searches: stop if the measurement keeps breaking
K6_CONTAINER = 'doggo-k6-load'
DB_CONTAINER = 'doggo-k6-db-postgres-1'
# Per-search database sizing: does the system drift as data accumulates?
DB_SIZE_SQL = ("COPY (SELECT relname AS table_name, n_live_tup, n_dead_tup, pg_total_relation_size(relid) AS bytes, "
               "(SELECT pg_database_size(current_database())) AS database_bytes "
               "FROM pg_stat_user_tables ORDER BY pg_total_relation_size(relid) DESC) TO STDOUT WITH CSV HEADER")


class NoConclusion(Exception):
    """The measurement itself broke (k6 crashed, summary missing): no capacity claim."""


def js_round(value):
    return int(value + 0.5)


# k6 exit codes: 99 = a threshold failed (dropped iterations abort this way),
# 108 = script abort (the first failed request aborts this way).
def phase_outcome(code, summary, p95_limit_ms=P95_LIMIT_MS):
    if code not in (0, 99, 108):
        raise NoConclusion('k6 exited %s; no capacity conclusion' % code)
    if not summary or 'metrics' not in summary:
        raise NoConclusion('k6 summary missing; no capacity conclusion')
    metric = lambda name: summary['metrics'].get(name) or {}
    failed = metric('heartbeat_failed').get('count', 0)
    dropped = metric('dropped_iterations').get('count', 0)
    succeeded = metric('heartbeat_succeeded').get('count', 0)
    p95 = metric('http_req_duration').get('p(95)')
    if code == 108 and failed == 0:
        raise NoConclusion('k6 aborted without a failed request; check setup rather than capacity')
    # The failure gauge records the offered rate when the first failed request was sent.
    offered = metric('heartbeat_failure_offered_rps').get('value', metric('heartbeat_offered_rps').get('value'))
    result = dict(code=code, offered=offered, failed=failed, dropped=dropped, succeeded=succeeded,
                  p95_ms=round(p95, 1) if p95 is not None else None)
    slow = p95 is not None and p95 > p95_limit_ms
    if failed > 0:
        return dict(result, outcome='fail', reason='failed request')
    if dropped > 0:
        if slow:
            # Every pre-created VU was waiting on a slow response: the system could not keep up.
            return dict(result, outcome='fail', reason='overloaded: responses too slow (p95 %d ms), k6 skipped requests' % p95)
        # Skipped requests while responses were fast means k6 itself fell behind,
        # which says nothing about the app. Never a capacity number.
        return dict(result, outcome='inconclusive', reason='load generator fell behind (dropped iterations while responses were fast)')
    if slow:
        return dict(result, outcome='fail', reason='p95 latency %d ms over the %d ms limit' % (p95, p95_limit_ms))
    if code == 0:
        return dict(result, outcome='pass', reason=None)
    return dict(result, outcome='inconclusive', reason='threshold crossed without failed requests')


# Each key always lands on the same node, so the per-node limit applies in full.
def key_ceiling(key_count, rate_per_minute):
    if not isinstance(key_count, int) or key_count < 2:
        raise ValueError('The ramp needs at least two distinct keys')
    if not isinstance(rate_per_minute, int) or rate_per_minute < 1:
        raise ValueError('Invalid rate limit')
    return int(key_count * rate_per_minute / 60 * HEADROOM)


# One new connection per request uses a client port per request per target;
# each stays in TIME_WAIT, so the generator itself has a ceiling.
def connection_ceiling(client_ports, targets, time_wait=TIME_WAIT_SECONDS):
    if client_ports < 1 or targets < 1:
        raise ValueError('Invalid connection budget')
    return int(client_ports / time_wait * targets * HEADROOM)


def find_capacity(ceiling, run_phase, cooldown, log=print):
    """run_phase(name, rps) runs one k6 phase (rps None = open ramp) and returns phase_outcome()."""
    state = dict(lo=None, hi=None, step=0)  # lo: highest held rate; hi: lowest failing rate

    def inconclusive(phase, rps, result):
        return dict(status='inconclusive', stable_rps=state['lo'], failing_rps=state['hi'], holds=state['step'],
                    inconclusive_phase=phase, inconclusive_rps=rps if rps is not None else result.get('offered'),
                    reason=result['reason'])

    ramp = run_phase('ramp', None)
    if ramp['outcome'] == 'inconclusive':
        return inconclusive('ramp', None, ramp)
    if ramp['outcome'] == 'pass':
        log('capacity: ramp reached the %d RPS ceiling without failure; verifying it with a hold' % ceiling)
        candidate = ceiling
    else:
        if not (ramp.get('offered') or 0) > 0:
            raise NoConclusion('ramp failed without a recorded offered rate; no capacity conclusion')
        state['hi'] = js_round(ramp['offered'])
        candidate = int(state['hi'] * STEP_DOWN)
        log('capacity: ramp failed at ~%d RPS (%s); holding lower rates' % (state['hi'], ramp['reason']))

    def hold(rps):
        cooldown()
        state['step'] += 1
        result = run_phase('hold-%d' % state['step'], rps)
        log('capacity: hold %d RPS for %s: %s%s' % (rps, HOLD_DURATION, result['outcome'],
                                                    ' (%s)' % result['reason'] if result.get('reason') else ''))
        return result

    # Step down until one hold passes.
    while state['lo'] is None:
        if candidate < 1:
            return dict(status='no_stable_rate', stable_rps=None, failing_rps=state['hi'], holds=state['step'])
        result = hold(candidate)
        if result['outcome'] == 'inconclusive':
            return inconclusive('hold-%d' % state['step'], candidate, result)
        if result['outcome'] == 'pass':
            state['lo'] = candidate
        else:
            state['hi'] = candidate
            candidate = int(candidate * STEP_DOWN)
    if state['hi'] is None:
        return dict(status='ceiling_reached', stable_rps=state['lo'], failing_rps=None, holds=state['step'])
    # Bisect between the passing and failing rates.
    while state['hi'] - state['lo'] > 1 and (state['hi'] - state['lo']) / state['hi'] > TOLERANCE:
        mid = (state['lo'] + state['hi']) // 2
        result = hold(mid)
        if result['outcome'] == 'inconclusive':
            return inconclusive('hold-%d' % state['step'], mid, result)
        if result['outcome'] == 'pass':
            state['lo'] = mid
        else:
            state['hi'] = mid
    return dict(status='found', stable_rps=state['lo'], failing_rps=state['hi'], holds=state['step'])


def summarize(searches, runs_requested):
    """Average of repeated searches. Only 'found' searches measured a limit; a
    ceiling_reached search is a lower bound and inconclusive/failed ones measured
    nothing, so they are counted but never averaged in."""
    def stats(values):
        if not values:
            return None
        ordered = sorted(values)
        middle = len(ordered) // 2
        median = ordered[middle] if len(ordered) % 2 else (ordered[middle - 1] + ordered[middle]) / 2
        mean = sum(values) / len(values)
        stddev = (sum((v - mean) ** 2 for v in values) / (len(values) - 1)) ** 0.5 if len(values) > 1 else 0.0
        return dict(mean=round(mean, 1), median=median, min=ordered[0], max=ordered[-1], stddev=round(stddev, 1), n=len(values))
    found = [s for s in searches if s['status'] == 'found']
    counts = {}
    for search in searches:
        counts[search['status']] = counts.get(search['status'], 0) + 1
    return dict(runs_requested=runs_requested, runs_completed=len(searches), counts=counts,
                stable_rps=stats([s['stable_rps'] for s in found]), failing_rps=stats([s['failing_rps'] for s in found]))


def now():
    return datetime.datetime.now(datetime.timezone.utc).isoformat(timespec='seconds')


class Job:
    def __init__(self, folder):
        self.folder = Path(folder)
        self.cfg = json.loads((self.folder / 'config.json').read_text())
        self.out = self.folder / 'out'
        self.out.mkdir(mode=0o700, exist_ok=True)
        self.stopping = False
        self.status = dict(run_id=self.cfg['run_id'], state='running', pid=os.getpid(),
                           started=now(), phase=None, rps=None, result=None, error=None)

    def log(self, message):
        line = '%s %s\n' % (now(), message)
        with open(self.folder / 'job.log', 'a') as stream:
            stream.write(line)
        print(line, end='', flush=True)

    def save_status(self, **changes):
        self.status.update(changes, updated=now())
        temporary = self.folder / 'status.json.tmp'
        temporary.write_text(json.dumps(self.status, indent=2))
        temporary.replace(self.folder / 'status.json')

    def stop(self, *_):
        # Ctrl-C equivalent from the Mac (--stop): end the current k6 phase and exit.
        self.stopping = True
        subprocess.run(['docker', 'kill', K6_CONTAINER], capture_output=True)

    def check_stopping(self):
        if self.stopping:
            raise NoConclusion('stopped on request')

    def wait_ready(self):
        # Readiness from the load generator's own network path.
        for target in self.cfg['targets']:
            for attempt in range(30):
                self.check_stopping()
                try:
                    with urllib.request.urlopen(target + '/health/ready', timeout=5) as response:
                        if response.status == 200:
                            break
                except Exception:
                    pass
                time.sleep(2)
            else:
                raise NoConclusion(target + ' not ready from the load generator')

    def run_k6(self, name, env):
        self.check_stopping()
        self.wait_ready()
        summary_path = self.out / ('%s-summary.json' % name)
        summary_path.unlink(missing_ok=True)
        subprocess.run(['docker', 'rm', '-f', K6_CONTAINER], capture_output=True)
        args = ['docker', 'run', '--rm', '--name', K6_CONTAINER, '--network', 'host', '--user', '%d:%d' % (os.getuid(), os.getgid()),
                '-v', '%s:/scripts:ro' % (self.folder / 'k6'), '-v', '%s:/out' % self.out]
        for key, value in sorted(self.cfg['k6_env'].items()):
            args += ['-e', '%s=%s' % (key, value)]
        # --quiet: no per-second progress lines, so multi-day runs keep small logs.
        args += [self.cfg['image'], 'run', '--quiet', '--out', 'experimental-prometheus-rw', '--tag', 'testid=' + self.cfg['run_id'],
                 '--tag', 'phase=' + name, '--summary-export', '/out/%s-summary.json' % name]
        for key, value in sorted(env.items()):
            args += ['-e', '%s=%s' % (key, value)]
        args.append('/scripts/' + self.cfg['script'])
        self.log('k6 %s starting' % name)
        with open(self.out / ('%s.log' % name), 'w') as stream:
            code = subprocess.run(args, stdout=stream, stderr=subprocess.STDOUT).returncode
        self.check_stopping()
        summary = json.loads(summary_path.read_text()) if summary_path.is_file() else None
        return code, summary

    def run_phase(self, name, rps):
        env = dict(self.cfg['env'], RAMP='open', CEILING_RPS=str(self.ceiling), GROWTH_PERCENT=str(GROWTH_PERCENT),
                   PRE_VUS=str(PRE_VUS), MAX_VUS=str(MAX_VUS), ABORT_ON_FAIL='true', KEY_MODE='distributed')
        if rps is not None:
            env.update(RPS=str(rps), DURATION=HOLD_DURATION)
        self.save_status(phase=name, rps=rps)
        started = now()
        code, summary = self.run_k6(name, env)
        result = phase_outcome(code, summary)
        with open(self.folder / 'phases.jsonl', 'a') as stream:
            stream.write(json.dumps(dict(phase=name, rps=rps, started=started, ended=now(), **result)) + '\n')
        return result

    def cooldown(self):
        for _ in range(COOLDOWN_SECONDS):
            self.check_stopping()
            time.sleep(1)

    def verdict(self, result):
        return {
            'found': 'max sustainable ~%s RPS (held %s); %s RPS failed' % (result.get('stable_rps'), HOLD_DURATION, result.get('failing_rps')),
            'ceiling_reached': 'held the %s RPS ceiling (%s) without failure; the app\'s real max is higher than this setup can test'
                               % (self.ceiling, self.ceiling_reason),
            'no_stable_rate': 'no stable rate found at or above 1 RPS',
            'inconclusive': 'INCONCLUSIVE: %s during %s at ~%s RPS. Not a capacity limit. Highest rate held so far: %s RPS.'
                            % (result.get('reason'), result.get('inconclusive_phase'), result.get('inconclusive_rps'),
                               result['stable_rps'] if result.get('stable_rps') is not None else 'none'),
            'failed': 'search failed without a conclusion: %s' % result.get('error'),
        }[result['status']]

    def ramp(self):
        low, high = (int(x) for x in Path('/proc/sys/net/ipv4/ip_local_port_range').read_text().split())
        ceilings = {'seeded keys under the per-key rate limit': key_ceiling(self.cfg['key_count'], self.cfg['rate_limit']),
                    'load generator client ports (one new connection per request)':
                        connection_ceiling(high - low + 1, len(self.cfg['targets']))}
        self.ceiling_reason, self.ceiling = min(ceilings.items(), key=lambda item: item[1])
        runs = int(self.cfg.get('runs', 1))
        self.log('capacity: %d search(es); ramp +%d%%/min from 10 RPS, ceiling %d RPS (%s), VUs %d, holds %s, p95 limit %d ms'
                 % (runs, GROWTH_PERCENT, self.ceiling, self.ceiling_reason, MAX_VUS, HOLD_DURATION, P95_LIMIT_MS))
        searches, failed_in_a_row = [], 0
        for index in range(1, runs + 1):
            # Phase names stay unique across searches: s001-ramp, s001-hold-1, ...
            prefix = 's%03d-' % index if runs > 1 else ''
            self.save_status(search=index, searches=runs)
            if index > 1:
                for _ in range(SEARCH_GAP_SECONDS):
                    self.check_stopping()
                    time.sleep(1)
            started = now()
            self.reset_statement_stats()
            try:
                result = find_capacity(self.ceiling, lambda name, rps: self.run_phase(prefix + name, rps), self.cooldown, self.log)
                failed_in_a_row = 0
            except NoConclusion as error:
                if self.stopping or runs == 1:
                    raise
                result = dict(status='failed', error=str(error))
                failed_in_a_row += 1
            result = dict(result, search=index, started=started, ended=now())
            self.snapshot('s%03d' % index, started)
            result['verdict'] = self.verdict(result)
            searches.append(result)
            self.log('CAPACITY RESULT%s: %s' % (' (search %d/%d)' % (index, runs) if runs > 1 else '', result['verdict']))
            self.write_report(searches, runs)
            if failed_in_a_row >= MAX_FAILED_IN_A_ROW:
                self.log('stopping: %d searches in a row ended without a conclusion' % failed_in_a_row)
                break
        report = self.write_report(searches, runs)
        if runs > 1:
            self.log('AVERAGE: ' + report['verdict'])
        return report

    def psql(self, sql):
        return subprocess.run(['docker', 'exec', '-i', DB_CONTAINER, 'psql', '-X', '-q', '-U', self.cfg['db_user'], '-d', self.cfg['db_name'],
                               '-At', '-v', 'ON_ERROR_STOP=1'], input=sql, capture_output=True, text=True, check=True).stdout

    def reset_statement_stats(self):
        # Each search's pg-statements.csv then covers exactly that search.
        try:
            self.psql('SELECT pg_stat_statements_reset();')
        except Exception as error:
            self.log('could not reset query statistics: %s' % type(error).__name__)

    def snapshot(self, name, since):
        """Database and API evidence for one search, in out/<name>/. Best-effort:
        a failed snapshot is logged and never stops the search series."""
        folder = self.out / name
        folder.mkdir(mode=0o700, exist_ok=True)
        steps = {
            'pg-statements.csv': lambda: self.psql(self.cfg['stats_sql']),
            'db-size.csv': lambda: self.psql(DB_SIZE_SQL),
            'postgres.log.gz': lambda: gzip.compress(subprocess.run(
                ['docker', 'logs', '--timestamps', '--since', since, '--until', now(), DB_CONTAINER],
                stdout=subprocess.PIPE, stderr=subprocess.STDOUT, check=True).stdout),
        }
        for node, url in sorted(self.cfg.get('metrics_targets', {}).items()):
            steps['metrics-%s.txt' % node] = lambda url=url: urllib.request.urlopen(url, timeout=5).read()
        for filename, step in steps.items():
            try:
                content = step()
                (folder / filename).write_bytes(content if isinstance(content, bytes) else content.encode())
            except Exception as error:
                (folder / (filename + '.error')).write_text('%s: %s\n' % (type(error).__name__, error))
        self.log('snapshot %s saved' % name)

    def write_report(self, searches, runs):
        # Rewritten after every search, so stopping early keeps everything so far.
        report = dict(testid=self.cfg['run_id'], ceiling_rps=self.ceiling, ceiling_reason=self.ceiling_reason,
                      hold_duration=HOLD_DURATION, max_vus=MAX_VUS, p95_limit_ms=P95_LIMIT_MS)
        if runs == 1:
            report.update({k: v for k, v in searches[0].items() if k not in ('search', 'started', 'ended')})
        else:
            summary = summarize(searches, runs)
            stable = summary['stable_rps']
            others = ', '.join('%d %s' % (n, status) for status, n in sorted(summary['counts'].items()) if status != 'found')
            report.update(summary, searches=searches, verdict=(
                'max sustainable averaged %s RPS over %d search(es) (median %s, range %s-%s, sd %s)' %
                (stable['mean'], stable['n'], stable['median'], stable['min'], stable['max'], stable['stddev'])
                if stable else 'no search found a limit') + ('; also %s (not averaged)' % others if others else ''))
        (self.folder / 'capacity.json').write_text(json.dumps(report, indent=2) + '\n')
        return report

    def main(self):
        signal.signal(signal.SIGTERM, self.stop)
        self.save_status()
        self.log('job %s started (pid=%d)' % (self.cfg['run_id'], os.getpid()))
        try:
            result = self.ramp()
            self.save_status(state='done', phase=None, result=result)
        except NoConclusion as error:
            self.log('job ended without a conclusion: %s' % error)
            self.save_status(state='stopped' if self.stopping else 'failed', error=str(error))
        except Exception as error:
            self.log('job failed: %s: %s' % (type(error).__name__, error))
            self.save_status(state='failed', error='%s: %s' % (type(error).__name__, error))


if __name__ == '__main__':
    if len(sys.argv) != 2 or not re.fullmatch(r'[\w./~-]+', sys.argv[1]):
        sys.exit('usage: capacity_job.py JOB_DIR')
    Job(sys.argv[1]).main()
