# The app connects as one non-superuser database role

Every DogGO process connected to Postgres as `watchemgo`, the container's superuser. No query builds SQL from user input today, but with a superuser one future injection bug, compromised dependency or leaked `DATABASE_URL` would let an attacker run commands on the database server (`COPY ... TO PROGRAM`), read its files, create roles or change its configuration. We now connect as `doggo_app`: `LOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE NOREPLICATION NOBYPASSRLS`. It owns schema `public` and every object in it, so the API still runs migrations at startup, and the API, stale checker and alert worker all use it.

A one-shot step, `./dbsetup` (`cmd/dbsetup`, package `db/provision`), runs as the superuser before the app starts, on every deploy and every `docker compose up`. In one transaction it creates `doggo_app` if missing, re-applies its attributes, sets its password from `DOGGO_APP_DB_PASSWORD` (hashed to a SCRAM-SHA-256 verifier in Go, so the plain text never reaches the server or its logs), hands schema `public` and everything in it to `doggo_app` (skipping extension members and column-owned sequences; `REASSIGN OWNED` would also move the superuser's system objects) and revokes `CREATE` on `public` from `PUBLIC`. It does not migrate. It is idempotent, so it also takes over an existing database whose objects the superuser owns. The API and worker binaries do not import `db/provision`.

## Considered Options

All three were built in an earlier version of this change (PR #184) and deferred:

- **One role per process** (a migration owner, the API, each worker), each granted only the tables it uses. Without row-level security the API role can read every user's data anyway, so separate roles mainly limit the workers, at the cost of four secrets, a grant migration that every new table must update, and a guard test for it.
- **Column-level grants** (e.g. only the alert worker reads OAuth tokens): the same cost, plus a grant decision for every new column, and a query that touches an ungranted column fails only at runtime.
- **Row-level security** keyed on a per-request `app.user_id`: every request needs a transaction to set it, cross-user paths (login lookup, heartbeats by API key, workers) need `SECURITY DEFINER` functions or a bypassing role, and every table needs its own policies.

Revisit them when DogGO adds teams/organisations or gives anything other than our own processes direct database access. Until then the cheaper guard against cross-user access is tests that one user's IDs return 404 for another.

## Consequences

- One new secret, `DOGGO_APP_DB_PASSWORD`. Passwords go into URLs, so only letters, digits and `. _ ~ -` are accepted.
- The bootstrap runs on each deploy and each local start, before the app containers are replaced; if it fails, the running containers are left alone. Only its first run on an existing database changes owners (and briefly locks each table); later runs find nothing to move.
- Images from before this change still run against a bootstrapped database with `doggo_app`'s URL, since they only read `DATABASE_URL` and `doggo_app` owns the tables, so rollbacks keep working.
- Roles are per server, so the database-backed tests reset `doggo_app`'s password on whatever server `DATABASE_URL` names. Point them at a throwaway server.
