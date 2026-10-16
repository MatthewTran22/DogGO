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
DogGO is a web-based service designed to monitor public and private services and background jobs through a heartbeat pattern. Monitored services send periodic HTTPS pings to DogGO’s endpoint. These pings are accompanied by an API key unique to each monitor. The system marks the services as “down” and notifies users via Email, Discord, and/or Slack if a ping misses its set grace period. DogGO uses OAuth login from providers such as Google, GitHub, and Discord. Through the dashboard, users are able to manage their monitors, view status, and configure multi-channel alerts.

## Prototype Scope
### What Works End to End

- **Heartbeat monitoring:** Servers register with DogGo and send periodic pings via an authenticated API endpoint. If a ping is missed beyond the configured grace period, the monitor is marked "down."
- **OAuth login:** Users authenticate via Google, GitHub, or Discord using the `goth` library.
- **Dashboard:** A web-based UI for creating, editing, deleting, and viewing monitors with real-time status, search, sort, and pagination.
- **Unified monitor pages:** Each monitor has a stable analytics URL based on its primary UUID. Owners can keep it private or grant read-only public access while retaining exclusive control of its settings.
- **Multi-channel alerts:** Notifications on monitor down and recovery events are dispatched via Email (SMTP), Discord (bot DMs and channel messages), and Slack (per-workspace bot tokens).
- **DB-driven stale checking:** A dedicated `stalechecker` process polls Postgres for monitors whose grace period has expired, marking them "down" and enqueueing alerts atomically. Supports multiple concurrent instances via `FOR UPDATE SKIP LOCKED`.
- **API key security:** Keys are shown only once on creation or rotation and never returned on read operations.
- **CI/CD pipeline:** Automated lint, test, Docker build, canary deploy with smoke tests, and matrix rollout to multiple VMs via GitHub Actions.

### Incomplete and Remaining for the Expo

> **TODO:** Document incomplete work and the remaining scope for the Project Expo.

## System Architecture


## Prerequisites

- [Git](https://git-scm.com/downloads)
- [Docker](https://docs.docker.com/get-docker/) with Docker Compose v2
- [Go](https://go.dev/dl/) v1.25+
- [Node.js](https://nodejs.org/) v20+
- [pnpm](https://pnpm.io/installation) v10.33.0
- OAuth credentials for at least one provider (Google, GitHub, or Discord)

## Installation

```bash
# Clone the repository
git clone https://github.com/vietnguyen2358/DogGO.git
cd DogGO

# Create the root environment file
cp .env.example .env

# Verify the configuration
docker compose config --quiet
```

## Running the Prototype

```bash
# Start the full stack via Docker Compose
docker compose up --build

# Open http://localhost/
```

## Testing

> [!WARNING]
> Backend database tests clear all data from the local PostgreSQL database.

```bash
# Backend: auth, API handlers, heartbeats, alerts, workers, and database queries
cd backend_go
SESSION_SECRET=test go test -v -race ./...
cd ..

# Frontend: routes, API hooks, modals, and status components
docker compose run --rm frontend pnpm test
```

## Demo
Website: [doggo.ink](https://doggo.ink)
| Feature | Screenshot |
|---------|------------|
| Dashboard | ![Dashboard](https://github.com/user-attachments/assets/abd2adcb-f577-47c5-b465-1471ca84174a) |
| Add Service | ![Add Service](https://github.com/user-attachments/assets/afbff7ad-7efe-41a2-b48b-8e77b8ba814d) |
| Edit Service & Alert Channels | ![Edit Service](https://github.com/user-attachments/assets/4811698f-3783-417a-8a0a-85926600ec0b) |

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

<!-- <details> -->
<!-- <summary>Click to expand API endpoints</summary> -->

| Method | Endpoint | Description |
|--------|----------|-------------|
| POST | `/api/heartbeat` | Record a heartbeat (`Authorization: Bearer <api_key>`) |

<!-- </details> -->

## What's Next (195B)
- A cenrtalized database
- Load balancing
- An optimized monitoring core that can utilize multiple VMs
- Get 20 real users (Rn we are at 5)

## License

This project is licensed under the <FILL IN> License - see the [LICENSE](LICENSE) file for details.

---

*CMPE 195A/B - Senior Design Project | San Jose State University | Fall 2026*
