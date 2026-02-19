# Go Database Library Comparison

## Why sqlc Was Chosen

After evaluating four options — **sqlc**, **GORM**, **Bun**, and **sqlx** — the team chose **sqlc** for its compile-time safety, explicit SQL control, zero runtime dependencies, and strongest security posture. This document captures the full comparison.

---

## Pros & Cons

### sqlc

**Pros:**
- You write real SQL — no abstraction hiding what runs
- Compile-time validation catches query errors before runtime
- Generated code is plain Go structs and functions — easy to read/test
- No runtime reflection, fast performance
- Fits naturally with our existing `db/init.sql` approach

**Cons:**
- Every query must be written by hand
- Separate code generation step (`sqlc generate`) in the workflow
- No built-in migrations
- Dynamic queries (optional filters, conditional WHERE clauses) are awkward
- Smaller community than GORM

### GORM

**Pros:**
- Fastest way to go from struct to working CRUD
- Built-in migrations with `AutoMigrate`
- Association handling (preloading, nested creates) out of the box
- Largest Go ORM community — easy to find answers
- Hooks/callbacks for shared logic (e.g., `BeforeCreate`)

**Cons:**
- Implicit behavior — soft deletes, callbacks, default scopes can surprise you
- Generated SQL is opaque; harder to debug performance issues
- N+1 queries easy to introduce accidentally
- Runtime errors for query mistakes (no compile-time checks)
- Heavy dependency for what it does

### Bun

**Pros:**
- Lightweight but full-featured — sits between sqlc and GORM in abstraction
- Type-safe query builder — write Go code, not string SQL, but still see the query structure
- Built-in migrations
- Supports raw SQL when needed — easy escape hatch
- Good performance (no heavy reflection like GORM)
- Struct-based model mapping with explicit tag control

**Cons:**
- Smaller community than GORM — fewer tutorials and Stack Overflow answers
- Query builder syntax has a learning curve
- Less mature than GORM (younger project, more API changes)
- Some features less documented

### sqlx

**Pros:**
- Thinnest wrapper — basically `database/sql` with struct scanning
- Zero magic, you write raw SQL
- Tiny dependency footprint
- Named parameters and `In()` clause expansion

**Cons:**
- No compile-time query validation (typos found at runtime)
- Most boilerplate of all options
- No migrations, no query builder, no associations
- Manual row scanning for complex joins

---

## Tradeoff Comparison

| | sqlc | GORM | Bun | sqlx |
|---|---|---|---|---|
| **Time to first working query** | Slow (config + write SQL + generate) | Fastest (define struct, call method) | Medium (define struct, build query) | Medium (write SQL, scan manually) |
| **Ongoing development speed** | Fast once set up | Fast for simple CRUD, slow when debugging | Fast | Slow (boilerplate) |
| **Debugging** | Trivial — you wrote the SQL | Hard — what query did it generate? | Medium — query builder is readable | Trivial — you wrote the SQL |
| **Correctness** | Compile-time | Runtime | Runtime | Runtime |
| **Learning curve** | Low (just SQL) | Medium (ORM conventions, gotchas) | Medium (query builder API) | Low (just SQL) |
| **Risk of surprises** | None | High (implicit callbacks, soft deletes) | Low | None |
| **Team onboarding** | Anyone who knows SQL | Need to learn GORM patterns | Need to learn Bun API | Anyone who knows SQL |

---

## Security Comparison

### SQL Injection

| | Risk | Why |
|---|---|---|
| **sqlc** | **Lowest** | Queries are static SQL with generated parameterized bindings. Can't build a dynamic string injection — generated code won't allow it. |
| **Bun** | **Low** | Query builder parameterizes by default. But allows raw SQL via `db.QueryContext()` or `bun.Raw()` — a developer could accidentally introduce injection. |
| **GORM** | **Low** | Parameterized by default, but `db.Raw()` and `db.Exec()` with string concatenation are common in tutorials — easy to misuse. |
| **sqlx** | **Medium** | Raw SQL everywhere. Parameterized queries supported but not enforced — nothing stops `fmt.Sprintf` into a query string. |

### Attack Surface (dependency size)

| | Dependencies | Risk |
|---|---|---|
| **sqlc** | **Zero runtime deps** — code generator only. Output is plain `database/sql`. | Smallest supply chain risk. |
| **sqlx** | **Minimal** — thin wrapper, few deps. | Small surface. |
| **Bun** | **Moderate** — query builder, migrations, hooks. | More code to audit, but actively maintained. |
| **GORM** | **Largest** — ORM core + dialects + plugins. | Biggest supply chain surface. More transitive dependencies. |

### Implicit Data Exposure

| | Risk | Why |
|---|---|---|
| **sqlc** | **Lowest** | You explicitly `SELECT` the columns you need. No accidental `SELECT *`. |
| **sqlx** | **Low** | You write the SQL, so you control column selection. |
| **Bun** | **Medium** | `db.NewSelect().Model(&user)` selects all columns by default. Could leak sensitive fields. |
| **GORM** | **Highest** | `db.Find(&users)` selects everything. Soft-delete scopes can silently include/exclude data. |

### Auth Boundary Enforcement

| | Risk | Why |
|---|---|---|
| **sqlc** | **Lowest** | Every query is written explicitly — `WHERE user_id = $1` is visible and reviewable. |
| **sqlx** | **Low** | Same — you write the WHERE clause yourself. |
| **Bun** | **Medium** | Easy to forget `.Where("user_id = ?", uid)`. No compile-time enforcement. |
| **GORM** | **Medium** | Same issue. Scopes exist but are optional and implicit. |

### Security Ranking

**sqlc > sqlx > Bun > GORM**

sqlc wins because the security properties are structural — parameterization is mandatory, column selection is explicit, and there are zero runtime dependencies to compromise.

---

## Decision

**Chosen: sqlc**

For a heartbeat monitoring service with 3 focused tables and straightforward queries, sqlc provides the right level of engineering — maximum transparency, compile-time correctness, and the strongest security posture with no runtime overhead.
