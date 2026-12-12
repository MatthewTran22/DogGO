<p align="center">
  <img src="frontend/public/doggo-mascot-400.webp" alt="DogGO mascot" width="140" />
</p>

<h1 align="center">DogGO</h1>

<p align="center">
  <strong>Know when your services stop running.</strong><br />
  Heartbeat monitoring for cron jobs, background workers and scheduled tasks.
</p>

<p align="center">
  <a href="https://doggo.ink">Hosted</a> ·
  <a href="https://doggo.ink/docs">Docs</a> ·
  <a href="#self-hosting">Self-host</a> ·
  <a href="LICENSE">MIT License</a>
</p>

---

Backups, syncs and scheduled jobs rarely fail loudly. They just stop. DogGO
is a dead man's switch for them: each job pings DogGO when it runs, and if a
ping doesn't arrive in time, DogGO alerts you by email, Discord or Slack.

## How it works

1. **Add a monitor:** give it a name, how often the job runs, and how many
   missed runs to tolerate.
2. **Ping it** from the end of your job. Any language, any scheduler:

   ```bash
   curl -X POST https://doggo.ink/api/heartbeat \
     -H "Authorization: Bearer $DOGGO_API_KEY"
   ```

3. **Get alerted** when a ping is late, and again when the job recovers.

## Features

- **Heartbeat monitoring.** Each monitor has an interval (10 seconds to 30
  days) and a grace period; the grace portion is capped at one hour, so even a
  daily job is flagged within an hour of its missed deadline.
- **Alerts where you already are.** Email, a Discord channel or DM, or a Slack
  channel, chosen per monitor. One alert when a job goes down, one when it
  comes back; no repeats every minute.
- **Service-reported status.** A heartbeat can carry an optional `status` and
  `message` (e.g. `degraded`, `2 files skipped`) to report a problem without
  failing. These are visible only to the monitor's owner.
- **Monitor pages you can share.** Every monitor has a page with its status
  and event history. Make it public to give your team a status link; settings,
  keys and reported messages stay private.
- **Honest about its own outages.** If DogGO itself is down long enough to
  matter, the missed window is recorded as a monitoring gap instead of being
  reported as your job failing.
- **Sign in with Google, GitHub or Discord.** No passwords to manage.
- **Open source.** Use the free hosted service at [doggo.ink](https://doggo.ink)
  (up to 5 monitors), or self-host with no monitor limit.

## Sending heartbeats

`POST /api/heartbeat` with the monitor's API key as a bearer token. The JSON
body is optional:

```bash
curl -X POST https://doggo.ink/api/heartbeat \
  -H "Authorization: Bearer $DOGGO_API_KEY" \
  -H "Content-Type: application/json" \
  -d '{"status": "degraded", "message": "backup finished, 2 files skipped"}'
```

| Field | Required | Description |
|---|---|---|
| `Authorization` header | Yes | `Bearer <api_key>`; the key is shown once when you create or rotate a monitor |
| `status` | No | Free-text status in your own words, e.g. `degraded` |
| `message` | No | Free-text details; each field is truncated at 2,000 bytes |

Heartbeats are rate-limited per API key (self-hosted instances set the limit
with `RATE_LIMIT`; `.env.example` uses 10 per minute), and exceeding it returns
`429`. The [documentation](https://doggo.ink/docs) covers responses, errors
and retries.

## Self-hosting

DogGO runs as a Docker Compose stack. You need Git and Docker with Compose v2.

```bash
git clone https://github.com/vietnguyen2358/DogGO.git
cd DogGO
cp .env.example .env      # then set POSTGRES_PASSWORD, DOGGO_APP_DB_PASSWORD and SESSION_SECRET
docker compose build frontend && docker compose up --build -d
```

Open <http://localhost>.

- **Try it without any accounts:** add `MOCK_MODE=true` to `.env` for a local
  demo account. Monitoring is real; alerts are written to the `alertworker`
  logs instead of being sent.
- **For real use:** fill in the OAuth credentials for at least one sign-in
  provider (Google, GitHub or Discord), and the SMTP, Discord bot or Slack app
  settings for the alert channels you want. `.env.example` lists every
  variable.

## Architecture

| Component | Role |
|---|---|
| `watchemgo` (Go) | API, heartbeat intake, sign-in, monitor management |
| `stalechecker` (Go) | Finds monitors whose deadline passed and marks them down |
| `alertworker` (Go) | Delivers alerts by email, Discord and Slack, with retries |
| PostgreSQL 17 | All state; the workers coordinate through it |
| nginx (OpenResty) + Redis | TLS, the React app, and per-key heartbeat rate limiting |
| React SPA | Landing page, dashboard, monitor pages and docs |

Design notes live in [`docs/`](docs/): the [API design](docs/api-design.md)
and [how DogGO recovers from its own outages](docs/design/vm-recovery.md).

## Tech stack

| Area | Technology |
|---|---|
| Backend | Go 1.27 (`net/http`, sqlc, golang-migrate, pgx) |
| Frontend | React 19, TypeScript, Vite, TanStack Query |
| Database | PostgreSQL 17 |
| Auth | OAuth 2.0 via goth (Google, GitHub, Discord) |
| Alerts | SMTP, Discord Bot API, Slack API |
| Infrastructure | Docker, OpenResty (nginx + Lua), Redis, GitHub Actions |
| Observability | Prometheus, Grafana |

## Contributing

Bug reports and pull requests are welcome. See
[CONTRIBUTING.md](CONTRIBUTING.md), and
[docs/development.md](docs/development.md) for running the tests and checks.

## License

DogGO's code is licensed under the [MIT License](LICENSE). Contributions are
accepted under the same license; see [CONTRIBUTING.md](CONTRIBUTING.md).

## Credits

- **Created by** Matthew Tran, Viet Nguyen and Martin Ceballos.
- **Mascot artwork:** the DogGO gopher, its bell animation and the favicon are
  adapted from the [Go gopher](https://go.dev/blog/gopher) by **Renée French**,
  licensed [CC BY 4.0](https://creativecommons.org/licenses/by/4.0/). Modified:
  dog ears added (AI-generated) and animated. The artwork is licensed CC BY 4.0,
  not MIT. DogGO is not affiliated with or endorsed by the Go project.
- **Policy pages:** the Terms of Service, Privacy Policy and Refund Policy are
  adapted from [Basecamp's open-source policies](https://github.com/basecamp/policies)
  ([CC BY 4.0](https://creativecommons.org/licenses/by/4.0/)). The Accessibility
  statement follows the [W3C WAI template](https://www.w3.org/WAI/planning/statements/).
