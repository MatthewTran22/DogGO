# VM recovery E2E

Requirements: Docker Desktop/Engine with Compose, Go 1.25+, Python 3. No production credentials. This test uses loopback ports 18084 (API) and 18026 (SMTP capture HTTP) and the fixed project name `doggo-vm-recovery-e2e`.

From the repository root:

```sh
docker compose -f tests/recovery/compose.yml build api
python3 tests/recovery/run.py
```

Build only `api`: all three application services use the same image. Concurrent exports of that image from three Compose build targets can conflict.

The harness really restarts PostgreSQL and all application processes. It models 30 minutes elapsed using aged database fixtures; it does not wait 30 minutes. It verifies HTTP responses, durable state, deployment container replacement, event history and actual SMTP messages captured locally. A final scenario waits through a real 20-second recovery observation window and checks Unknown → Down → Active plus down/recovery emails. It never sends mail externally.

The default removes the test stack and its volume on exit. `--keep` retains them for debugging. Before rerunning against a retained stack, remove only these disposable resources:

```sh
docker compose -f tests/recovery/compose.yml down -v
```

A separate disposable PostgreSQL database can run the full Go system suite with `SESSION_SECRET=test DATABASE_URL=... go test -count=1 -race ./...` from `backend_go`. Never point this command at an application database: tests truncate fixture tables.

Keep the host awake while testing. Suspending the host/VM can legitimately expire the coverage lease and introduce an additional gap during a time-sensitive assertion. Inspect `monitoring_gaps` and service logs if this occurs; do not hide it by extending production timers.

To view the real frontend against a retained test stack, run from `frontend`:

```sh
pnpm exec vite --config ../tests/recovery/vite.config.ts
```

Open `http://127.0.0.1:18085`. This loopback-only preview proxies API/auth requests to the isolated recovery stack on port 18084.
