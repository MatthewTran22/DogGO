// --split layout: two independent sides, one per server, each with its own PostgreSQL
// and a single API node, each driven by k6 on the OTHER server, so both sides' traffic
// crosses the server network and each server runs exactly one load generator. Pure functions.
import { nodePorts, dbPort } from './remote-stack.mjs';

// host: where the side's API and PostgreSQL run. jobHost: where its job and k6 run.
export const SIDES = [
  { slot: 1, name: 'side-a', host: 'app', jobHost: 'db' },
  { slot: 2, name: 'side-b', host: 'db', jobHost: 'app' },
];

// RUNS split as evenly as possible; the remainder goes to side A.
export function splitRuns(runs, sides = SIDES.length) {
  if (runs < sides) throw Error(`RUNS (${runs}) must be at least ${sides} so every side runs a trial`);
  return Array.from({ length: sides }, (_, index) => Math.floor(runs / sides) + (index < runs % sides ? 1 : 0));
}

// Ports one host binds for the given stacks; throws if any two coincide.
// stacks: [{ slot, nodes, db }] (db true when the host runs that slot's PostgreSQL).
export function hostPorts(stacks, { dbBasePort, extra = {} }) {
  const owners = new Map();
  const claim = (port, owner) => {
    if (!Number.isInteger(port) || port < 1024 || port > 65535) throw Error(`${owner}: port ${port} is out of range`);
    if (owners.has(port)) throw Error(`Port ${port} is used by both ${owners.get(port)} and ${owner}`);
    owners.set(port, owner);
  };
  for (const [name, port] of Object.entries(extra)) claim(port, name);
  for (const { slot, nodes, db } of stacks) {
    for (const node of nodes) for (const [name, port] of Object.entries(nodePorts(node, slot))) claim(port, `slot ${slot} ${node} ${name}`);
    if (db) claim(dbPort(dbBasePort, slot), `slot ${slot} PostgreSQL`);
  }
  return [...owners.keys()].sort((a, b) => a - b);
}
