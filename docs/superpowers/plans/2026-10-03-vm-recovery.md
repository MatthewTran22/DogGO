# VM Recovery Implementation Plan

> **For agentic workers:** Use superpowers:executing-plans to implement this plan task-by-task.

**Goal:** Recover after a whole-VM outage without fabricating pings or depending on retries.
**Architecture:** Persist an API service checkpoint and database boot identity. Gate stale scans and alert dequeue until the API reconciles coverage gaps atomically; expose unresolved gaps on monitors and in history. Keep existing deadlines and confirmed down states.
**Tech Stack:** Go, PostgreSQL 17/sqlc, React/TypeScript, Docker.
**Spec:** docs/design/vm-recovery.pdf (approved design 0.4).

## Global Constraints
- No added ingress service or client retry requirement.
- Never shift last_ping_at or trigger_at on restart.
- Existing down, pending and paused states survive.
- Gaps remain visible until a new accepted heartbeat; their history remains afterward.
- Escalation timing is intentionally undecided: emit a coverage-gap notice, never synthesize service failure.
- PostgreSQL volume must survive. This does not implement disk-loss recovery.

## Review Focus
- Workers start before API after a database reboot: no stale transition or dequeue.
- A fresh ping races reconciliation: serialize and never overwrite fresh evidence.
- Multiple restarts and repeated checks: preserve unresolved coverage, avoid duplicate notices per gap.
- Pre-gap queued alerts: retain real incidents and partial-delivery bookkeeping.
- Late requests and health-check failures: fail closed, don't rewind a newer heartbeat.

### Task 1: Durable recovery and worker barrier
**Files:** backend_go/db/migrations/000014_monitoring_recovery.*, db/queries/*.sql, db/sqlc/*, recovery/*, main.go.
**Interfaces:** recovery.Start(ctx, pool) owns a dedicated database connection and API readiness lifecycle; recovery.Manager.Checkpoint(ctx) refreshes readiness, reclassifying a missed checkpoint; sqlc queries gate stale and dequeue operations through the persisted state. Monitor fields monitoring_gap_started_at / monitoring_gap_ended_at expose unresolved coverage.
- [x] Write database tests using real PostgreSQL: seed a last checkpoint 30 minutes ago, active expired and future monitors, and down/pending/paused monitors; assert preserved timestamps, gap classification, and no fabricated down/recovery jobs.
- [x] Run `SESSION_SECRET=test DATABASE_URL=$TEST_DATABASE_URL go test ./recovery ./db/sqlc` and observe the new recovery tests fail before implementation.
- [x] Add the migration and recovery coordinator; regenerate with `sqlc generate`. Start API listener before reconciliation, serve after commit, checkpoint every five seconds; use a fifteen-second lease and database boot identity. A dedicated session lock prevents two coordinators from owning the same database.
- [x] Gate query work, preserve pre-gap jobs, and clear coverage only on a newer accepted heartbeat. Test duplicate/older pings and worker-before-API ordering.
- [x] Run database and Go race suites, then commit the durable recovery implementation.

### Task 2: User-visible gap state and notification
**Files:** backend_go/handlers/servers.go, notify/*, cmd/alertworker/*, frontend/src/types.ts, components/ServiceCard.*, StatusBadge.*, MonitorEventLog.*.
**Interfaces:** Public monitor status is `unknown` for expired active monitors with unresolved gap fields; storage retains the prior confirmed status. New event and alert type is `monitoring_gap`; new history event `monitoring_resumed` accompanies fresh evidence without a recovery alert.
- [x] Add failing API/UI tests asserting unknown instead of down, gap notice visibility before deadlines, and persistence of historical events after a fresh ping.
- [x] Run focused tests and inspect failures.
- [x] Map API fields, add amber coverage UI and honest gap notifications through existing channels. No automatic unresolved-gap escalation.
- [x] Run full frontend tests/build/lint and backend race tests, then commit.

### Task 3: E2E outage harness and documentation
**Files:** tests/recovery/*, docs/api-design.md, .claude/rules/architecture.md, CLAUDE.md.
**Interfaces:** Isolated Docker Compose project with PostgreSQL, real API/workers and a local notification sink. No production credentials or external notifications.
- [x] Create an executable outage test: start services, seed states, stop every process and PostgreSQL, age persisted checkpoint/deadlines by 30 minutes, restart PostgreSQL and workers before API, assert gate, then restart API and verify the design through HTTP/database/notification observations.
- [x] Cover fresh pings, repeated restarts, genuine subsequent stale alerts, queued pre-gap alerts, and unchanged six-hour deadlines.
- [x] Run end-to-end suite and record exact results. Update architecture/API docs and deployment/rollback limitations.
- [x] Request one independent whole-branch review, address material findings with regression tests, rerun affected checks, commit and show the branch/results.
