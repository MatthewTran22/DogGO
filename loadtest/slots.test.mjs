import test from 'node:test';
import assert from 'node:assert/strict';
import { SIDES, splitRuns, hostPorts } from './slots.mjs';
import { nodePorts } from './remote-stack.mjs';

test('--split has one side per server, each driven by k6 on the other server', () => {
  assert.deepEqual(SIDES.map(side => [side.slot, side.name, side.host, side.jobHost]),
    [[1, 'side-a', 'app', 'db'], [2, 'side-b', 'db', 'app']]);
  assert.ok(SIDES.every(side => side.host !== side.jobHost), 'no side shares a server with its own load generator');
});

test('trials are split as evenly as possible, the remainder to side A', () => {
  assert.deepEqual(splitRuns(100), [50, 50]);
  assert.deepEqual(splitRuns(7), [4, 3]);
  assert.throws(() => splitRuns(1), /at least 2/);
});

test('no two stacks on one host share a port, including PostgreSQL and monitoring', () => {
  // The DB server: side B beside Prometheus, Grafana and the baseline PostgreSQL.
  const ports = hostPorts([{ slot: 2, nodes: ['node1'], db: true }],
    { dbBasePort: '15432', extra: { prometheus: 19090, grafana: 13000, 'baseline PostgreSQL': 15432 } });
  assert.equal(ports.length, 3 + 5 + 3 + 1, 'monitoring + one node (with 3 extra proxy ports) + PostgreSQL');
  assert.ok(ports.every(port => port > 1024 && port < 65536));
  // A DB_PORT that lands on a side's API port is caught.
  assert.throws(() => hostPorts([{ slot: 1, nodes: ['node1'], db: true }], { dbBasePort: String(nodePorts('node1', 1).api - 1000) }), /used by both/);
  assert.throws(() => hostPorts([{ slot: 1, nodes: ['node1'], db: false }], { dbBasePort: '15432', extra: { x: 70000 } }), /out of range/);
});
