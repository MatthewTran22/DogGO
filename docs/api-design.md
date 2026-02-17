# WatchEmGo API Design

## Project Overview

WatchEmGo is a server monitoring system using a **heartbeat/dead-man's-switch** pattern. Registered servers must ping WatchEmGo within a configurable interval. If a server goes silent, the system sends alert notifications.

## Architecture Decisions

- **Heartbeat model:** Servers ping us (we do NOT ping them). The token is the server's identity — no need to know IPs. Works behind NAT, VPNs, firewalls, dynamic IPs.
- **Routing:** Go 1.22+ enhanced `http.ServeMux` (project is on Go 1.23). Supports `GET /path/{id}` natively, zero dependencies. Replaces the current manual `strings.Split` routing.
- **Notifications:** Email only for MVP. Discord webhooks and SMS (Twilio) are future additions. Provider TBD (SMTP, SendGrid, SES).
- **Database:** TBD. All handler stubs are DB-agnostic with TODO placeholders.
- **Heartbeat endpoint:** UUID v4 tokens, supports both GET and POST, path is `/api/heartbeat/{token}`.
- **Ownership verification:** First-heartbeat model — server stays `pending` until first ping arrives. Installing the token requires server access, which IS the proof. No DNS/HTTP challenges needed.

---

## Server Registration Model

No IP or hostname required. A registered server is:

| Field | Type | Purpose |
|---|---|---|
| `ID` | `string` (UUID) | Internal identifier |
| `UserID` | `string` | Owner (from OAuth session) |
| `Name` | `string` | Human label (e.g. "prod-api", "db-replica-2") |
| `Token` | `string` (UUID) | Secret URL token the server pings |
| `IntervalSec` | `int` | Expected heartbeat interval in seconds |
| `GracePeriod` | `int` | Number of missed intervals before alerting |
| `Status` | `string` | `pending` / `active` / `down` / `paused` |
| `LastPingAt` | `time.Time` | Timestamp of most recent heartbeat |
| `LastPingIP` | `string` | Source IP of most recent heartbeat (metadata only) |
| `PinnedIP` | `string` | Optional — if set, reject heartbeats from other IPs |
| `NotifyEmail` | `string` | Email address for alerts |
| `CreatedAt` | `time.Time` | Registration timestamp |

### Multi-Server Per User

Tokens live on the **monitor**, not the user. A single user registers multiple monitors via `POST /api/servers`, and each gets its own independent UUID token. There is no shared "account-level" key.

| Monitor | Name | Token | Interval |
|---------|------|-------|----------|
| 1 | `prod-api` | `a3f8b2c1-...` | 60s |
| 2 | `db-replica-2` | `7e1d4f92-...` | 120s |
| 3 | `staging-web` | `c9a2b3e8-...` | 300s |

Each server's crontab curls its own unique URL:

```
# on prod-api
* * * * * curl -s https://watchemgo.com/api/heartbeat/a3f8b2c1-...

# on db-replica-2
*/2 * * * * curl -s https://watchemgo.com/api/heartbeat/7e1d4f92-...
```

Why per-monitor tokens (not per-user):

- Each server can have different intervals, grace periods, and alert emails
- Rotating one token doesn't affect the others
- If one token leaks, only that monitor is compromised
- IP pinning can be set per-server
- The user relationship is handled entirely through the OAuth session on the management endpoints (`/api/servers/*`)

---

## Security

### Threat Model

| Attack Vector | Likelihood | Impact | Mitigation |
|---|---|---|---|
| Brute force token guess | Near zero | High | UUID v4 = 122 bits of entropy |
| MITM / network sniffing | Low | High | HTTPS via nginx + Let's Encrypt |
| Token leaked in logs/git/config | **Most likely** | High | Token rotation + IP pinning |
| Compromised server | Medium | High | Out of scope |

### Security Stack (Layered)

```
Layer 1: UUID v4 tokens              → unguessable
Layer 2: HTTPS                       → can't sniff (already done)
Layer 3: Token rotation via API      → limit exposure window
Layer 4: Source IP logging            → detect anomalies
Layer 5: Optional IP pinning          → opt-in lockdown (reject heartbeats from non-pinned IPs, 403)
```

**Rejected approaches:** HMAC-signed heartbeats and agent-based challenge-response were both rejected because they kill the core simplicity (`curl` one-liner). Documented as future options if the threat model changes.

---

## API Routes

### Heartbeat (Unauthenticated — external servers call this)

```
GET/POST  /api/heartbeat/{token}    Record a heartbeat
```

- No authentication — the token itself is the credential
- Logs source IP as metadata
- If IP pinning is enabled and IP doesn't match, returns 403
- First heartbeat transitions server status from `pending` → `active`

### Server Management (Authenticated — requires OAuth session)

```
POST      /api/servers               Register a new server to monitor
GET       /api/servers               List the authenticated user's servers
GET       /api/servers/{id}          Get server details + current status
PUT       /api/servers/{id}          Update server config (name, interval, notifications)
DELETE    /api/servers/{id}          Unregister a server
POST      /api/servers/{id}/rotate   Regenerate the heartbeat token
```

- All routes require a valid session cookie (from existing OAuth flow)
- Users can only access their own servers (filter by UserID from session)

### Status & History (Authenticated)

```
GET       /api/servers/{id}/events   Get alert history for a server
```

---

## File Structure

```
backend_go/
├── main.go                  # Route registration (Go 1.22+ ServeMux), server startup
├── auth/auth.go             # Existing OAuth setup (untouched)
├── encrypt/encrypt.go       # Existing encryption (untouched)
├── handlers/
│   ├── heartbeat.go         # Heartbeat endpoint handler
│   └── servers.go           # Server CRUD + token rotation handlers
├── middleware/
│   └── auth.go              # Session-based auth middleware for /api/servers
├── models/
│   └── server.go            # Server struct, status constants
└── static/index.html        # Frontend
```

---

## Auth Middleware Split

```
/api/heartbeat/{token}   → NO auth (external servers call this)
/api/servers/*            → Auth required (check OAuth session cookie)
```

The middleware reads the session cookie set during OAuth login, extracts the user identity, and injects it into the request context. Unauthenticated requests to `/api/servers/*` get a 401.

---

## Server Status Lifecycle

```
pending  ──(first heartbeat)──►  active  ──(missed heartbeats)──►  down
   │                                │                                 │
   │                                ◄──(heartbeat received)───────────┘
   │
   └── (user deletes) ──► removed
```

- `pending`: registered but never pinged — no alerts fire
- `active`: heartbeats arriving on time
- `down`: missed heartbeat window (interval * grace period) — alerts fire
- `paused`: user manually paused monitoring — no alerts fire

---

## Monitor Loop (Background Goroutine)

A background goroutine runs on a tick interval (e.g. every 30 seconds):

1. Query all servers with status `active`
2. For each, check if `now - LastPingAt > IntervalSec * GracePeriod`
3. If yes → transition to `down`, send email alert
4. For servers that were `down` and received a new heartbeat → transition to `active`, send recovery email

---

## Email Notifications

Triggered by the monitor loop:

- **Down alert:** "Your server {name} has not sent a heartbeat in {duration}. Last seen: {timestamp}"
- **Recovery alert:** "Your server {name} is back online. Downtime: {duration}"

---

## Example User Flow

```
1. User logs in via Google OAuth
2. User navigates to dashboard, clicks "Add Server"
3. User enters: name="prod-api", interval=60s, grace=3, email="me@example.com"
4. System generates token, shows URL:
   https://watchemgo.com/api/heartbeat/a3f8b2c1-7d4e-4f89-b2a1-...
5. User adds to their server's crontab:
   * * * * * curl -s https://watchemgo.com/api/heartbeat/a3f8b2c1-7d4e-4f89-b2a1-...
6. First heartbeat arrives → status becomes "active"
7. Server goes down → no heartbeat for 3 minutes → email alert sent
8. Server comes back → heartbeat resumes → recovery email sent
```
