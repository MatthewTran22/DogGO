// Finds, on every run, which addresses the APP and DB servers can actually reach
// each other on. Nothing is configured or stored: if the network changes, the
// next run adapts, and if no path works the run stops before deploying anything.

const sameSubnet = (a, b) => {
  const toInt = ip => ip.split('.').reduce((n, part) => (n << 8) + Number(part), 0) >>> 0;
  const prefix = Math.min(a.prefix, b.prefix);
  const mask = prefix === 0 ? 0 : (~0 << (32 - prefix)) >>> 0;
  return (toInt(a.address) & mask) === (toInt(b.address) & mask);
};

// appAddrs/dbAddrs: [{ interface, address, prefix }]. appToDb: probes from the APP
// host to DB addresses; dbToApp: probes from the DB host to APP addresses.
export function choosePair({ appAddrs, dbAddrs, appToDb, dbToApp }) {
  const reachable = (probes, addrs) => probes.filter(p => p.reachable)
    .map(p => ({ ...addrs.find(a => a.address === p.address), ms: p.ms }))
    .filter(a => a.address)
    .sort((x, y) => x.ms - y.ms);
  const dbOptions = reachable(appToDb, dbAddrs);
  const appOptions = reachable(dbToApp, appAddrs);
  if (!dbOptions.length) throw Error(`The APP server cannot reach the DB server on any address (${describe(appToDb)})`);
  if (!appOptions.length) throw Error(`The DB server cannot reach the APP server on any address (${describe(dbToApp)})`);
  // Prefer a pair on one subnet (a direct link), then the lowest latency.
  for (const db of dbOptions) {
    const app = appOptions.find(a => sameSubnet(a, db));
    if (app) return { dbHost: db.address, appHost: app.address, dbInterface: db.interface, appInterface: app.interface, ms: db.ms };
  }
  const [db] = dbOptions;
  const [app] = appOptions;
  return { dbHost: db.address, appHost: app.address, dbInterface: db.interface, appInterface: app.interface, ms: db.ms };
}

const describe = probes => probes.map(p => `${p.address}: ${p.reachable ? 'ok' : p.error}`).join(', ') || 'no candidate addresses';

// captured(host, payload) runs a remote-run.py step and returns its framed output.
export function discover(captured) {
  const addrs = host => JSON.parse(captured(host, { node: 'net', action: 'net-addrs' }).toString('utf8'));
  const appAddrs = addrs('app');
  const dbAddrs = addrs('db');
  const probeFrom = (listener, listenerAddrs, prober) => {
    const { port } = JSON.parse(captured(listener, { node: 'net', action: 'net-listen', addresses: listenerAddrs.map(a => a.address), seconds: 30 }).toString('utf8'));
    return JSON.parse(captured(prober, { node: 'net', action: 'net-probe', targets: listenerAddrs.map(a => ({ address: a.address, port })) }).toString('utf8'));
  };
  const appToDb = probeFrom('db', dbAddrs, 'app');
  const dbToApp = probeFrom('app', appAddrs, 'db');
  return choosePair({ appAddrs, dbAddrs, appToDb, dbToApp });
}
