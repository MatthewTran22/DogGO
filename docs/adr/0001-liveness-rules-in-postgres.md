# Monitor liveness rules live in Postgres functions

When a **Monitor** is **Due**, when its **Deadline** is, and whether it is **Unknown** used to be restated in four SQL queries, a Go helper (using the API server's clock) and the frontend, and the copies had already drifted. We put these rules in Postgres functions that take the current time as an argument: the stalechecker decides **Down** in SQL anyway, so making SQL the single owner gives one place and one clock. The API returns the results (`due_at`, `deadline_at`, effective status), and Go and TypeScript only read them.

## Considered Options

- **A Go package building the SQL and the Go-side status**: one language, but SQL and Go would still evaluate the rules separately, on two clocks.
- **Removing only the Go and TypeScript copies**: the formula would still be written twice in SQL.

## Consequences

Changing a liveness rule (the grace cap, the 24-minute allowance after a **Monitoring gap**) is a migration, not a code edit. The stored deadline column stays, written through the same function.
