import test from 'node:test';
import assert from 'node:assert/strict';
import { choosePair, discover } from './network.mjs';

// Two servers on two shared networks: one where the DB host drops everything but SSH,
// and a direct link that is open both ways. All addresses are documentation ranges.
const appAddrs = [{ interface: 'eth0', address: '198.51.100.10', prefix: 22 }, { interface: 'eth1', address: '192.0.2.10', prefix: 24 }];
const dbAddrs = [{ interface: 'eth0', address: '198.51.100.20', prefix: 22 }, { interface: 'eth1', address: '192.0.2.20', prefix: 24 }];
const ok = (address, ms) => ({ address, reachable: true, ms });
const dropped = address => ({ address, reachable: false, error: 'TimeoutError' });

test('picks the pair that is reachable in both directions, preferring a shared subnet', () => {
  const pair = choosePair({ appAddrs, dbAddrs, appToDb: [dropped('198.51.100.20'), ok('192.0.2.20', 0.4)],
    dbToApp: [ok('198.51.100.10', 0.3), ok('192.0.2.10', 0.4)] });
  assert.deepEqual(pair, { dbHost: '192.0.2.20', appHost: '192.0.2.10', dbInterface: 'eth1', appInterface: 'eth1', ms: 0.4 });
});

test('falls back to the fastest reachable addresses when no subnet is shared', () => {
  const pair = choosePair({ appAddrs: [appAddrs[0]], dbAddrs: [dbAddrs[1]], appToDb: [ok('192.0.2.20', 1.2)], dbToApp: [ok('198.51.100.10', 0.9)] });
  assert.deepEqual([pair.dbHost, pair.appHost], ['192.0.2.20', '198.51.100.10']);
});

test('stops with the probe results when either direction is blocked', () => {
  assert.throws(() => choosePair({ appAddrs, dbAddrs, appToDb: [dropped('198.51.100.20'), dropped('192.0.2.20')], dbToApp: [ok('192.0.2.10', 1)] }),
    /APP server cannot reach the DB server.*198\.51\.100\.20: TimeoutError/);
  assert.throws(() => choosePair({ appAddrs, dbAddrs, appToDb: [ok('192.0.2.20', 1)], dbToApp: [] }), /DB server cannot reach the APP server.*no candidate/);
});

test('ignores probe results for addresses the host did not report', () => {
  const pair = choosePair({ appAddrs, dbAddrs, appToDb: [ok('203.0.113.99', 0.1), ok('192.0.2.20', 0.5)], dbToApp: [ok('192.0.2.10', 0.5)] });
  assert.equal(pair.dbHost, '192.0.2.20');
});

test('discover listens on one host and probes from the other, in both directions', () => {
  const calls = [];
  const captured = (host, payload) => {
    calls.push([host, payload.action, payload.addresses ?? payload.targets?.map(t => t.port)]);
    const reply = {
      'net-addrs': host === 'app' ? appAddrs : dbAddrs,
      'net-listen': { port: host === 'db' ? 40001 : 40002 },
      'net-probe': (payload.targets || []).map(t => (t.address.startsWith('192.0.2') ? ok(t.address, 0.4) : dropped(t.address))),
    }[payload.action];
    return Buffer.from(JSON.stringify(reply));
  };
  const pair = discover(captured);
  assert.deepEqual([pair.appHost, pair.dbHost], ['192.0.2.10', '192.0.2.20']);
  assert.deepEqual(calls, [
    ['app', 'net-addrs', undefined], ['db', 'net-addrs', undefined],
    ['db', 'net-listen', ['198.51.100.20', '192.0.2.20']], ['app', 'net-probe', [40001, 40001]],
    ['app', 'net-listen', ['198.51.100.10', '192.0.2.10']], ['db', 'net-probe', [40002, 40002]],
  ]);
});
