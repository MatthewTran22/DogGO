"""Load-test job that runs detached on the DB host, independent of the Mac.

An open ramp finds the first failure, then fixed-rate holds narrow the highest
sustainable rate; RUNS > 1 repeats that search and averages it.
Every step is written to the job folder, so the Mac can sleep or disconnect and
read progress later (run-k6.mjs --status / --collect).

Usage: python3 capacity_job.py JOB_DIR   (JOB_DIR holds config.json and k6/)
       python3 capacity_job.py --merge OUT.json SIDE_CAPACITY.json...   (on the Mac, --split)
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
K6_CONTAINER = 'doggo-k6-load'               # baseline; a --split side's config names its own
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


def find_capacity(ceiling, run_phase, cooldown, log=print, tolerance=TOLERANCE, hold_label=HOLD_DURATION):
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
        log('capacity: hold %d RPS for %s: %s%s' % (rps, hold_label, result['outcome'],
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
    while state['hi'] - state['lo'] > 1 and (state['hi'] - state['lo']) / state['hi'] > tolerance:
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


def merge_slots(reports):
    """--split: one combined report from both sides' capacity.json. Each trial keeps
    its side; the average uses summarize(), exactly like a single job."""
    searches = [dict(search, slot=report.get('slot'), host=report.get('host'))
                for report in reports for search in report.get('searches', [])]
    summary = summarize(searches, sum(report.get('runs_requested', len(report.get('searches', []))) for report in reports))
    stable = summary['stable_rps']
    first = reports[0] if reports else {}
    return dict({k: first.get(k) for k in ('testid', 'nodes', 'hold_duration', 'max_vus', 'p95_limit_ms')},
                slots=[{k: r.get(k) for k in ('slot', 'host', 'ceiling_rps', 'ceiling_reason', 'runs_requested', 'runs_completed')}
                       for r in reports],
                **summary, searches=searches,
                verdict='max sustainable averaged %s RPS over %d trial(s) on %d sides (median %s, range %s-%s, sd %s)' %
                        (stable['mean'], stable['n'], len(reports), stable['median'], stable['min'], stable['max'], stable['stddev'])
                        if stable else 'no trial found a limit')


def now():
    return datetime.datetime.now(datetime.timezone.utc).isoformat(timespec='seconds')


class Job:
    def __init__(self, folder):
        self.folder = Path(folder)
        self.cfg = json.loads((self.folder / 'config.json').read_text())
        self.out = self.folder / 'out'
        self.out.mkdir(mode=0o700, exist_ok=True)
        self.stopping = False
        self.k6_container = self.cfg.get('k6_container', K6_CONTAINER)
        # Optional faster search (config 'search'); defaults are the standard method.
        search = self.cfg.get('search') or {}
        self.start_rps = int(search.get('start_rps', 10))
        self.growth_percent = int(search.get('growth_percent', GROWTH_PERCENT))
        self.hold = '%ds' % int(search['hold_seconds']) if 'hold_seconds' in search else HOLD_DURATION
        self.tolerance = float(search.get('tolerance', TOLERANCE))
        self.stage_seconds = int(search.get('stage_seconds', 60))
        self.cooldown_seconds = int(search.get('cooldown_seconds', COOLDOWN_SECONDS))
        self.gap_seconds = int(search.get('gap_seconds', SEARCH_GAP_SECONDS))
        self.db_container = self.cfg.get('db_container', DB_CONTAINER)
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
        subprocess.run(['docker', 'kill', self.k6_container], capture_output=True)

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
        subprocess.run(['docker', 'rm', '-f', self.k6_container], capture_output=True)
        args = ['docker', 'run', '--rm', '--name', self.k6_container, '--network', 'host', '--user', '%d:%d' % (os.getuid(), os.getgid()),
                '-v', '%s:/scripts:ro' % (self.folder / 'k6'), '-v', '%s:/out' % self.out]
        for key, value in sorted(self.cfg['k6_env'].items()):
            args += ['-e', '%s=%s' % (key, value)]
        # --quiet: no per-second progress lines, so multi-day runs keep small logs.
        args += [self.cfg['image'], 'run', '--quiet', '--out', 'experimental-prometheus-rw', '--tag', 'testid=' + self.cfg['run_id'],
                 '--tag', 'phase=' + name, '--tag', 'slot=%d' % self.cfg.get('slot', 0), '--summary-export', '/out/%s-summary.json' % name]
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
        env = dict(self.cfg['env'], RAMP='open', CEILING_RPS=str(self.ceiling), GROWTH_PERCENT=str(self.growth_percent),
                   START_RPS=str(self.start_rps), STAGE_SECONDS=str(self.stage_seconds),
                   PRE_VUS=str(PRE_VUS), MAX_VUS=str(MAX_VUS), ABORT_ON_FAIL='true', KEY_MODE='distributed')
        if rps is not None:
            env.update(RPS=str(rps), DURATION=self.hold)
        self.save_status(phase=name, rps=rps)
        started = now()
        code, summary = self.run_k6(name, env)
        result = phase_outcome(code, summary)
        with open(self.folder / 'phases.jsonl', 'a') as stream:
            stream.write(json.dumps(dict(phase=name, rps=rps, started=started, ended=now(), **result)) + '\n')
        return result

    def cooldown(self):
        for _ in range(self.cooldown_seconds):
            self.check_stopping()
            time.sleep(1)

    def verdict(self, result):
        return {
            'found': 'max sustainable ~%s RPS (held %s); %s RPS failed' % (result.get('stable_rps'), self.hold, result.get('failing_rps')),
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
        self.log('capacity: %d search(es); ramp +%d%% every %ds from %d RPS, ceiling %d RPS (%s), VUs %d, holds %s, within %d%%, p95 limit %d ms'
                 % (runs, self.growth_percent, self.stage_seconds, self.start_rps, self.ceiling, self.ceiling_reason, MAX_VUS,
                    self.hold, round(self.tolerance * 100), P95_LIMIT_MS))
        searches, failed_in_a_row = [], 0
        for index in range(1, runs + 1):
            # Phase names stay unique across searches: s001-ramp, s001-hold-1, ...
            prefix = 's%03d-' % index if runs > 1 else ''
            self.save_status(search=index, searches=runs)
            if index > 1:
                for _ in range(self.gap_seconds):
                    self.check_stopping()
                    time.sleep(1)
            started = now()
            self.reset_statement_stats()
            try:
                result = find_capacity(self.ceiling, lambda name, rps: self.run_phase(prefix + name, rps), self.cooldown, self.log,
                                       tolerance=self.tolerance, hold_label=self.hold)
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
        args = ['psql', '-X', '-q', '-U', self.cfg['db_user'], '-d', self.cfg['db_name'], '-At', '-v', 'ON_ERROR_STOP=1']
        env = None
        if self.cfg.get('db_host'):
            # --split side A: the database is on the other server, so psql runs from a
            # throwaway client container here. The password stays in a file, out of argv.
            env = dict(os.environ, PGPASSWORD=(self.folder / 'db.password').read_text().strip())
            command = ['docker', 'run', '--rm', '-i', '--network', 'host', '-e', 'PGPASSWORD', self.cfg['psql_image'],
                       *args[:1], '-h', self.cfg['db_host'], '-p', str(self.cfg['db_port']), *args[1:]]
        else:
            command = ['docker', 'exec', '-i', self.db_container, *args]
        return subprocess.run(command, input=sql, capture_output=True, text=True, check=True, env=env).stdout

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
        }
        if not self.cfg.get('db_host'):
            # A database on another host (--split side A) is sliced per search at --collect instead.
            steps['postgres.log.gz'] = lambda: gzip.compress(subprocess.run(
                ['docker', 'logs', '--timestamps', '--since', since, '--until', now(), self.db_container],
                stdout=subprocess.PIPE, stderr=subprocess.STDOUT, check=True).stdout)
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
        report = dict(testid=self.cfg['run_id'], nodes=self.cfg.get('nodes'), ceiling_rps=self.ceiling, ceiling_reason=self.ceiling_reason,
                      hold_duration=self.hold, max_vus=MAX_VUS, p95_limit_ms=P95_LIMIT_MS,
                      search=dict(start_rps=self.start_rps, growth_percent=self.growth_percent, tolerance=self.tolerance,
                                  stage_seconds=self.stage_seconds, cooldown_seconds=self.cooldown_seconds, gap_seconds=self.gap_seconds))
        if self.cfg.get('slot'):
            report.update({k: self.cfg.get(k) for k in ('slot', 'host')})
        if runs == 1:
            # `searches` is kept here too, so --split merging reads every report the same way.
            report.update({k: v for k, v in searches[0].items() if k not in ('search', 'started', 'ended')},
                          runs_requested=1, runs_completed=len(searches), searches=searches)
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
    if len(sys.argv) >= 4 and sys.argv[1] == '--merge':
        merged = merge_slots([json.loads(Path(path).read_text()) for path in sys.argv[3:]])
        Path(sys.argv[2]).write_text(json.dumps(merged, indent=2) + '\n')
        print(merged['verdict'])
        sys.exit(0)
    if len(sys.argv) != 2 or not re.fullmatch(r'[\w./~-]+', sys.argv[1]):
        sys.exit('usage: capacity_job.py JOB_DIR | --merge OUT.json SLOT_CAPACITY.json...')
    Job(sys.argv[1]).main()
