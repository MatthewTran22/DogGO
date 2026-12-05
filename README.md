# DogGO

Push-based monitoring written in Go

## Team

| Name | GitHub | Email |
|------|--------|-------|
| Matthew Tran | [@MatthewTran22](https://github.com/MatthewTran22) | matthew.tran01@sjsu.edu |
| Viet Nguyen | [@vietnguyen2358](https://github.com/vietnguyen2358) | viet.d.nguyen01@sjsu.edu |
| Martin Ceballos | [@mceballos123](https://github.com/mceballos123) | martin.ceballos@sjsu.edu |

**Advisor:** Dr. Ben Reed


## Project Description
DogGO is a web-based service that monitors services and background jobs using authenticated heartbeat pings. When a heartbeat is not received before its expiration time, DogGO marks the service as down and sends an alert through email, Discord, or Slack. Users can sign in with OAuth to manage monitors, view their status, and configure alert channels.

## Prototype Scope
### What Works End to End

- **Heartbeat monitoring:** Servers register with DogGo and send periodic pings via an authenticated API endpoint. If a ping is missed beyond the configured grace period, the monitor is marked "down."
- **OAuth login:** Users authenticate via Google, GitHub, or Discord using the `goth` library.
- **Dashboard:** A web-based UI for creating, editing, deleting, and viewing monitors, with status refreshed every 10 seconds, search, and sorting. The API supports pagination; dashboard page-navigation controls are not yet implemented.
- **Unified monitor pages:** Each monitor has a stable URL for viewing its status and event history. Owners can keep it private or enable read-only public access while retaining exclusive control of its settings. Public views exclude custom events and service-reported messages and status text.
- **Multi-channel alerts:** Notifications on monitor down and recovery events are dispatched via Email (SMTP), Discord (bot DMs and channel messages), and Slack (per-workspace bot tokens).
- **Custom alerts and event history:** Services can report custom alerts through the heartbeat endpoint, including service messages and status text. Owners can view these alongside monitor status transitions in the event log.
- **Platform-outage recovery:** DogGO records monitoring coverage gaps after platform outages, displays downtime notices, and gives affected monitors a fresh heartbeat window before resuming stale checks.
- **Public documentation:** The guide at `/docs`, available without signing in, explains heartbeat requests, HTTP errors, retries, rate limits, and behavior during DogGO outages.
- **DB-driven stale checking:** A dedicated `stalechecker` process polls Postgres for monitors whose grace period has expired, marking them "down" and enqueueing alerts atomically. Supports multiple concurrent instances via `FOR UPDATE SKIP LOCKED`.
- **API key security:** Keys are shown only once on creation or rotation and never returned on read operations.
- **CI/CD pipeline:** Automated lint, test, and Docker builds via GitHub Actions, with separate staging, production canary, and subsequent VM deployment jobs. Deployments include smoke tests.
- **k6 load testing:** Staging heartbeat tests measured latency, failures, and capacity limits. The [load-test report](https://github.com/SJSU-CMPE-195/DogGO/blob/load-testing-k6/docs/load-testing-k6-findings.md) records a 45-minute ramp peaking at 50 requests/second with no failed requests, and timeout onset around 65–70 requests/second in higher-load runs. Results apply to the tested staging VM and heartbeat traffic; dashboard and login traffic were not tested.

### Incomplete and Remaining for the Expo

- **Uptime visualization:** Monitor pages currently show a placeholder for the uptime chart.
- **Dashboard pagination:** Add page-navigation controls for the existing paginated monitor-list API.
- **Selected-account sharing:** View-only access for specific accounts is in progress on a separate feature branch and is not included in this prototype branch.

## System Architecture
<img width="1714" height="854" alt="image" src="https://github.com/user-attachments/assets/b5bcdc6d-b62d-49ff-93c6-b6098d06c34d" />

## Prerequisites

For a local demo without OAuth credentials, only Git and Docker Compose v2 are
needed. Follow the local setup below, set `POSTGRES_PASSWORD` and `SESSION_SECRET`
in `.env`, and add `MOCK_MODE=true`. Use the normal Docker Compose commands,
open <http://localhost>, and choose **Open local demo**. The real monitoring stack
runs locally and captures alerts in logs. See the [notes in impl.yaml](impl.yaml)
for the heartbeat walkthrough and shutdown commands.

For normal development with real provider connections:

- [Git](https://git-scm.com/downloads)
- [Docker](https://docs.docker.com/get-docker/) with Docker Compose v2
- [Go](https://go.dev/dl/) v1.25+
- [Node.js](https://nodejs.org/) v20+
- [pnpm](https://pnpm.io/installation) v10.33.0
- OAuth credentials for at least one provider (Google, GitHub, or Discord)

## Installation

```bash
# 1. Clone the repository
git clone https://github.com/vietnguyen2358/DogGO.git
cd DogGO

# 2. Create the root environment file
cp .env.example .env

# 3. Set POSTGRES_PASSWORD and SESSION_SECRET in .env.
# For the local demo, also set MOCK_MODE=true; OAuth credentials are not needed.

# 4. Verify the configuration
docker compose config --quiet
```

## Running the Prototype

```bash
# 1. Start the full stack via Docker Compose
docker compose build frontend && docker compose up --build

# 2. Open http://localhost/
```

## Testing

> [!WARNING]
> Backend database tests clear all data from the local PostgreSQL database.

```bash
# 1. Backend: auth, API handlers, heartbeats, alerts, workers, and database queries
cd backend_go
SESSION_SECRET=test go test -v -race ./...
cd ..

# 2. Frontend: routes, API hooks, modals, and status components
docker compose run --rm frontend pnpm test
```

## Demo
Website: [doggo.ink](https://doggo.ink)

[Demo Video](https://drive.google.com/file/d/1jbty2lORUAJ5WIUEOPyi8whReCeiH6Ii/view)

| Feature | Screenshot |
|---------|------------|
| Dashboard | ![Dashboard](https://github.com/user-attachments/assets/a2778e38-aa92-469c-996d-63b46d5feb8f) |
| Add Service | ![Add Service](https://github.com/user-attachments/assets/b2abf92b-caa5-48ff-bbf4-76e9eeda6580) |
| Edit Service & Alert Channels | ![Edit Service](https://github.com/user-attachments/assets/0a90196b-07c2-4013-8af5-a8da0e86741d) |
| Analytics | ![Analytics](https://github.com/user-attachments/assets/f26f1427-5659-41cf-8c6e-7a437b96d049) |
| API Documentation | ![API Docs](https://github.com/user-attachments/assets/71237e9e-5954-4b72-9808-4ac7c7b4c7dd) |

## Technical Stack
| Category | Technology |
|----------|------------|
| Backend | Go 1.25 (`net/http`, sqlc, golang-migrate) |
| Frontend | React 19.2, TypeScript 6.0 |
| Database | PostgreSQL 17 (pgxpool) |
| Auth | OAuth 2.0 via goth (Google, GitHub, Discord) |
| Notifications | SMTP, Discord Bot API, Slack API |
| Infrastructure | Docker, Nginx, GitHub Actions CI/CD |
| Observability | Prometheus, Grafana |

## API Reference

| Method | Endpoint | Description |
|--------|----------|-------------|
| `POST` | `/api/heartbeat` | Record a heartbeat or report a service issue |

### Request fields

| Location | Field | Type | Required | Description |
|----------|-------|------|----------|-------------|
| Header | `Authorization` | String | Yes | Monitor UUID API key as `Bearer <api_key>` |
| JSON body | `status` | String | No | Free-text service status, such as `degraded` |
| JSON body | `message` | String | No | Free-text description of a service issue |

The body is optional. Either nonempty field creates an event and alerts the monitor's channels. Values over 2,000 bytes are truncated. See the [full API docs](https://doggo.ink/docs) for examples, responses, and error handling.

## What's Next
- A centralized database
- Load balancing
- An optimized monitoring core that can utilize multiple VMs
- Get 20 real users (Rn we are at 5)

## License

DogGO's code is licensed under the [MIT License](LICENSE). Contributions are
accepted under the same license; see [CONTRIBUTING.md](CONTRIBUTING.md).

## Credits

- **Mascot artwork:** the DogGO gopher, its bell animation and the favicon are
  adapted from the [Go gopher](https://go.dev/blog/gopher) by **Renée French**,
  licensed [CC BY 4.0](https://creativecommons.org/licenses/by/4.0/). Modified:
  dog ears added (AI-generated) and animated. The artwork is licensed CC BY 4.0,
  not MIT. DogGO is not affiliated with or endorsed by the Go project.
- **Policy pages:** the Terms of Service, Privacy Policy and Refund Policy are
  adapted from [Basecamp's open-source policies](https://github.com/basecamp/policies)
  ([CC BY 4.0](https://creativecommons.org/licenses/by/4.0/)). The Accessibility
  statement follows the [W3C WAI template](https://www.w3.org/WAI/planning/statements/).

---

*CMPE 195A/B - Senior Design Project | San Jose State University | Fall 2026*
