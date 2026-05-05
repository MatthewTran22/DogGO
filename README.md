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

## Proof of Concept Scope
### What This PoC Demonstrates

- **Heartbeat monitoring:** Servers register with DogGo and send periodic pings via an authenticated API endpoint. If a ping is missed beyond the configured grace period, the monitor is marked "down."
- **OAuth login:** Users authenticate via Google, GitHub, or Discord using the `goth` library.
- **Dashboard:** A web-based UI for creating, editing, deleting, and viewing monitors with real-time status, search, sort, and pagination.
- **Multi-channel alerts:** Notifications on monitor down and recovery events are dispatched via Email (SMTP), Discord (bot DMs and channel messages), and Slack (per-workspace bot tokens).
<<<<<<< HEAD
- **DB-driven stale checking:** A dedicated `stalechecker` process polls Postgres for monitors whose grace period has expired, marking them "down" and enqueueing alerts atomically. Supports multiple concurrent instances via `FOR UPDATE SKIP LOCKED`.
=======
- **Per-monitor stale timers:** Each monitor gets its own in-memory timer instead of a global polling loop, enabling accurate per-monitor grace periods.
>>>>>>> origin/main
- **API key security:** Keys are shown only once on creation or rotation and never returned on read operations.
- **CI/CD pipeline:** Automated lint, test, Docker build, canary deploy with smoke tests, and matrix rollout to multiple VMs via GitHub Actions.

### Not Yet Included

<<<<<<< HEAD
- A centralized database
=======
- A cenrtalized database
>>>>>>> origin/main
- Load balancing
- An optimized monitoring core that can utilize multiple VMs

## Prerequisites

<<<<<<< HEAD
- [Go](https://go.dev/dl/) v1.25+
=======
- [Go](https://go.dev/dl/) v1.23+
>>>>>>> origin/main
- [Docker](https://docs.docker.com/get-docker/)
- [Git](https://git-scm.com/downloads)
- OAuth credentials for at least one provider (Google, GitHub, or Discord)

## Installation

```bash
# Clone the repository
git clone https://github.com/MatthewTran22/group-project-watchemgo.git
cd group-project-watchemgo

# Create a .env file in backend_go/ with the required environment variables
cp backend_go/.env.example backend_go/.env
# Edit backend_go/.env and fill in:
#   SESSION_SECRET       — a random secret string for session cookies
#   POSTGRES_PASSWORD    — password for the local Postgres database
#   At least one OAuth provider's CLIENT_ID, CLIENT_SECRET, and CALLBACK_URL
```

## Running the PoC

```bash
# Start the full stack (app + Postgres + Nginx) via Docker Compose
docker compose up --build

# The app will be available at http://localhost:8080
# Nginx (with SSL termination) runs on https://localhost:443

# To run tests (no Postgres needed)
cd backend_go
SESSION_SECRET=test go test -v -race ./...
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
| Backend | Go 1.23 (`net/http`, sqlc, golang-migrate) |
| Frontend | HTML, CSS, vanilla JavaScript |
| Database | PostgreSQL (pgxpool) |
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

*CMPE 195A/B - Senior Design Project | San Jose State University | Spring 2026*
