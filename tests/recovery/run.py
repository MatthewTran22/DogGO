#!/usr/bin/env python3
"""Run isolated real-process recovery E2E tests. Never contacts production.

A 30-minute gap is modeled by aging persisted timestamps, avoiding a 30-minute
sleep. API, both workers and PostgreSQL are genuinely stopped/restarted.
Use --keep to retain the local stack for inspection; otherwise it is removed.
"""
import argparse
import json
import os
from pathlib import Path
import subprocess
import time
import urllib.error
import urllib.request

ROOT = Path(__file__).resolve().parents[2]
COMPOSE = ['docker', 'compose', '-f', str(Path(__file__).with_name('compose.yml'))]
API = 'http://127.0.0.1:18084'
SINK = 'http://127.0.0.1:18026'
checks = []
cookie = ''

def compose(*args):
    subprocess.run(COMPOSE + list(args), cwd=ROOT, check=True)

def sql(statement):
    result = subprocess.run(COMPOSE + ['exec', '-T', 'postgres', 'psql', '-X', '-qAt', '-v', 'ON_ERROR_STOP=1', '-U', 'doggo', '-d', 'doggo'], input=statement, text=True, capture_output=True, check=True)
    return result.stdout.strip()

def request(path, *, key=None):
    headers = {'Cookie': cookie} if cookie else {}
    if key:
        headers['Authorization'] = 'Bearer ' + key
    req = urllib.request.Request(API + path, headers=headers, method='POST' if key else 'GET')
    with urllib.request.urlopen(req, timeout=10) as response:
        return json.load(response)

def eventually(name, predicate, timeout=35):
    deadline = time.monotonic() + timeout
    last = None
    while time.monotonic() < deadline:
        try:
            if predicate():
                checks.append(name)
                print('PASS:', name, flush=True)
                return
        except (OSError, ValueError, subprocess.CalledProcessError) as error:
            last = error
        time.sleep(.3)
    raise AssertionError(f'{name}: timed out; last error={last}')

def messages():
    with urllib.request.urlopen(SINK, timeout=3) as response:
        return json.load(response)

def main():
    global cookie
    compose('up', '-d', 'postgres', 'sink', 'api')
    eventually('initial API ready', lambda: request('/health/ready')['status'] == 'ok')
    user = sql("INSERT INTO users(email,name) VALUES ('owner@recovery.test','Recovery Test') RETURNING id;")
    env = dict(os.environ, SESSION_SECRET='test', GOCACHE='/tmp/doggo-e2e-go-cache')
    cookie = subprocess.check_output(['go', 'run', '../tests/recovery/session.go', user], cwd=ROOT/'backend_go', env=env, text=True)
    # Workers are not running while pre-outage states are seeded.
    raw = sql(f"""
      INSERT INTO monitors(user_id,name,status,interval_sec,grace_period,last_ping_at,trigger_at,notify_email)
      VALUES
       ('{user}','missed','active',1800,0,now()-interval '40 minutes',now()-interval '10 minutes',true),
       ('{user}','six-hour','active',21600,0,now()-interval '3 hours',now()+interval '3 hours',true),
       ('{user}','already-down','down',3600,0,now()-interval '2 hours',now()-interval '1 hour',true),
       ('{user}','overdue-before-gap','active',3600,0,now()-interval '2 hours',now()-interval '1 hour',true),
       ('{user}','paused','paused',3600,0,now()-interval '2 hours',now()-interval '1 hour',true),
       ('{user}','pending','pending',60,0,NULL,NULL,true);
      SELECT json_agg(row_to_json(m)) FROM monitors m;
    """)
    monitors = {m['name']: m for m in json.loads(raw)}
    down_id = monitors['already-down']['id']
    sql(f"INSERT INTO alert_queue(monitor_id,alert_type,created_at) VALUES ('{down_id}','down',now()-interval '1 hour');")
    compose('up', '-d', 'stalechecker', 'alertworker')
    # Stop every platform process, including the database. Notification capture
    # remains outside the simulated VM as the test observer.
    compose('stop', 'api', 'stalechecker', 'alertworker', 'postgres')
    compose('up', '-d', 'postgres')
    eventually('PostgreSQL volume survived', lambda: sql('SELECT count(*) FROM monitors;') == '6')
    # Model elapsed wall time while every application process is offline.
    sql("UPDATE monitoring_runtime SET last_seen_at=now()-interval '30 minutes';")
    # A worker might have run during the initial stop; restore the modeled
    # pre-outage state and queue so assertions do not depend on Docker timing.
    sql(f"""UPDATE monitors SET status='active' WHERE name IN ('missed','overdue-before-gap');
       TRUNCATE alert_queue,alert_history,monitor_events;
       INSERT INTO alert_queue(monitor_id,alert_type,created_at) VALUES ('{down_id}','down',now()-interval '1 hour');""")
    before_messages = len(messages())
    compose('up', '-d', 'stalechecker', 'alertworker')
    time.sleep(3)
    assert sql('SELECT monitoring_is_ready();') == 'f'
    assert sql("SELECT status FROM monitors WHERE name='missed';") == 'active'
    assert sql("SELECT status FROM alert_queue;") == 'pending'
    assert len(messages()) == before_messages
    checks.append('workers before API: no stale transitions or notification delivery')
    print('PASS:', checks[-1], flush=True)
    compose('up', '-d', 'api')
    eventually('API recovery barrier released', lambda: request('/health/ready')['status'] == 'ok')
    missed = monitors['missed']
    six = monitors['six-hour']
    eventually('missed deadline becomes unknown', lambda: request('/api/servers/'+missed['id'])['status'] == 'unknown')
    owner_page=request('/api/monitors/'+missed['id'])
    assert owner_page['status']=='unknown' and owner_page['is_owner']
    assert owner_page['monitoring_gap_started_at'] is not None
    # Public sharing must expose the same coverage state without owner secrets.
    sql(f"UPDATE monitors SET is_public=true WHERE id='{missed['id']}';")
    saved_cookie=cookie
    cookie=''
    public_page=request('/api/monitors/'+missed['id'])
    assert public_page['status']=='unknown' and not public_page['is_owner']
    assert public_page['monitoring_gap_started_at'] is not None
    assert not {'api_key','user_id','notify_email','is_public'} & public_page.keys()
    sql(f"UPDATE monitors SET is_public=false WHERE id='{missed['id']}';")
    try:
        request('/api/monitors/'+missed['id'])
        raise AssertionError('private coverage must not be publicly visible')
    except urllib.error.HTTPError as error:
        assert error.code==404
    cookie=saved_cookie
    checks.append('owner/public coverage agrees and private monitors remain inaccessible')
    print('PASS:',checks[-1],flush=True)

    for name, expected in [('six-hour','active'), ('already-down','down'), ('paused','paused'), ('pending','pending')]:
        got = request('/api/servers/'+monitors[name]['id'])
        assert got['status'] == expected, (name,got)
    assert request('/api/servers/'+six['id'])['monitoring_gap_started_at'] is not None
    unchanged = json.loads(sql("SELECT json_agg(row_to_json(m)) FROM monitors m;"))
    for got in unchanged:
        prior = monitors[got['name']]
        assert got['last_ping_at'] == prior['last_ping_at'], got['name']
        assert got['trigger_at'] == prior['trigger_at'], got['name']
    checks.append('all timestamps and six-hour deadline unchanged; down/paused/pending preserved')
    print('PASS:', checks[-1], flush=True)
    eventually('pre-gap and coverage notices delivered', lambda: sql("SELECT count(*) FROM alert_history WHERE status='completed';") == '4')
    new_messages = messages()[before_messages:]
    assert sum('Subject: dogGO monitoring gap:' in m for m in new_messages) == 2
    assert not any('missed is DOWN' in m or 'six-hour is DOWN' in m for m in new_messages)
    assert any('already-down is DOWN' in m for m in new_messages)
    assert any('overdue-before-gap is DOWN' in m for m in new_messages)
    # No configured retry happened. Only this fresh HTTP request resolves it.
    assert request('/api/heartbeat',key=missed['api_key'])['status'] == 'active'
    got=request('/api/servers/'+missed['id'])
    assert got['monitoring_gap_started_at'] is None
    events=request('/api/monitors/'+missed['id']+'/events')['events']
    assert {e['event_type'] for e in events} == {'monitoring_gap','monitoring_resumed'}
    assert sql("SELECT count(*) FROM alert_history WHERE alert_type='recovery';") == '0'
    checks.append('fresh HTTP ping clears uncertainty, retains gap history, sends no fake recovery')
    print('PASS:', checks[-1], flush=True)
    # After fresh evidence, ordinary timeout/recovery behavior resumes.
    sql(f"UPDATE monitors SET trigger_at=now()-interval '1 second' WHERE id='{missed['id']}';")
    eventually('real later timeout alerts', lambda: request('/api/servers/'+missed['id'])['status'] == 'down')
    eventually('real down notice delivered',lambda: any('missed is DOWN' in m for m in messages()))
    assert request('/api/heartbeat',key=missed['api_key'])['status'] == 'active'
    eventually('real recovery notice delivered',lambda: any('Recovery: missed is back online' in m for m in messages()))
    # Concurrent accepted requests and a repeated API restart must preserve a
    # newer ping, keep the six-hour deadline, and retain earlier gap records.
    compose('stop','api')
    assert sql('SELECT monitoring_is_ready();') == 'f'
    compose('up','-d','--force-recreate','api')
    eventually('deployment container replacement ready',lambda: request('/health/ready')['status']=='ok')
    assert sql('SELECT count(*) FROM monitoring_gaps;') == '2'
    assert request('/api/servers/'+six['id'])['status']=='active'
    assert json.loads(sql(f"SELECT row_to_json(m) FROM monitors m WHERE id='{six['id']}';"))['trigger_at']==six['trigger_at']
    from concurrent.futures import ThreadPoolExecutor
    with ThreadPoolExecutor(max_workers=8) as executor:
        results=list(executor.map(lambda _: request('/api/heartbeat',key=missed['api_key']),range(8)))
    assert all(r['status']=='active' for r in results)
    assert request('/api/servers/'+missed['id'])['monitoring_gap_started_at'] is None
    checks.append('repeated restart and concurrent fresh pings preserve deadlines and resolve coverage')
    print('PASS:',checks[-1],flush=True)
    # Observe a real, bounded post-recovery window without changing its clock.
    sql(f"UPDATE monitors SET interval_sec=10,grace_period=1 WHERE id='{missed['id']}';")
    assert request('/api/heartbeat',key=missed['api_key'])['status']=='active'
    actual_ping=request('/api/servers/'+missed['id'])['last_ping_at']
    previous_downs=sum('missed is DOWN' in m for m in messages())
    previous_recoveries=sum('Recovery: missed is back online' in m for m in messages())
    compose('stop','api','stalechecker','alertworker')
    time.sleep(21)
    compose('up','-d','api','stalechecker','alertworker')
    eventually('bounded recovery API ready',lambda: request('/health/ready')['status']=='ok')
    got=request('/api/servers/'+missed['id'])
    assert got['status']=='unknown'
    assert got['last_ping_at']==actual_ping
    eventually('full recovery interval plus grace without a ping becomes down',lambda: request('/api/servers/'+missed['id'])['status']=='down')
    assert request('/api/servers/'+missed['id'])['last_ping_at']==actual_ping
    eventually('recovery timeout sends a real down notice',lambda:sum('missed is DOWN' in m for m in messages())==previous_downs+1)
    assert request('/api/heartbeat',key=missed['api_key'])['status']=='active'
    eventually('fresh ping after recovery timeout sends a real recovery notice',lambda:sum('Recovery: missed is back online' in m for m in messages())==previous_recoveries+1)
    assert request('/api/servers/'+missed['id'])['monitoring_gap_started_at'] is None
    print(json.dumps({'result':'PASS','checks':checks,'modeled_outage_minutes':30,'real_database_restart':True},indent=2),flush=True)

if __name__=='__main__':
    parser=argparse.ArgumentParser()
    parser.add_argument('--keep',action='store_true')
    args=parser.parse_args()
    try:
        main()
    finally:
        if not args.keep:
            compose('down','-v')
