# ticket

A concurrent cinema ticketing API in Go + PostgreSQL.

The point of the project is the hard part: **many people trying to buy the same
seat at the same time, with the database — not the application code — as the
final authority on what is true.** No Redis, no Docker, no message broker, no
payment provider. One Go binary, one PostgreSQL database, and a schema that
refuses to hold invalid data.

---

## Status

| Area | State |
|---|---|
| HTTP server, config, logging, graceful shutdown | done |
| Migration runner (advisory-locked, transactional) | done |
| Catalog schema + constraints + seeded dev data | done |
| Registration / login / logout / session auth | done |
| Read API: cinemas, movies, screenings | done |
| Seat map for a screening | done |
| Seat holds (temporary reservation, 10 min TTL) | done |
| Bookings / ticket purchase | done |
| Payments | simulated (no provider) |
| Booking cancellation / refund | not built |
| Login rate limiting, expired-session sweep | not built |

**The full purchase flow works:** browse → pick seats → hold → confirm. Payment is
simulated, and cancelling a confirmed booking is not implemented (see
[Known gaps](#known-gaps)).

---

## Requirements

- **Go 1.27+**
- **PostgreSQL 13+** (tested on 18.2). PostgreSQL 13 is the floor because
  `btree_gist` must be a *trusted* extension so a non-superuser database owner
  can install it.
- No Docker required.

## Setup

Create the role and the two databases. `cinema_dev` is for development;
`cinema_test` is used by the integration tests and must be a **separate**
database, because the tests write real rows.

```sql
CREATE ROLE cinema LOGIN PASSWORD 'cinema';
CREATE DATABASE cinema_dev  OWNER cinema;
CREATE DATABASE cinema_test OWNER cinema;
```

Copy the sample environment file and adjust if your values differ:

```bash
cp .env.example .env
```

`.env` is loaded at startup and is git-ignored. Every key can also be supplied
as a real environment variable, which wins only if the file does not set it —
the file is loaded first and never overwrites an existing variable.

## Run

```bash
go run ./cmd/api
```

Logs are written as JSON to `logs/app.log` and echoed to the terminal. To watch
the file on Windows PowerShell, run `Get-Content logs/app.log -Wait`. Set
`LOG_FILE` in `.env` to choose a different path.

On startup the binary:

1. loads `.env` and validates configuration;
2. opens a connection pool and **pings** (so a bad database fails immediately);
3. applies pending migrations under a PostgreSQL advisory lock;
4. starts the HTTP server and waits for `SIGINT` / `SIGTERM`, then drains
   in-flight requests within `SHUTDOWN_TIMEOUT`.

Migrations run automatically. There is no separate migrate command and there
are no down migrations: the project is forward-only by design.

### Seed data

```bash
psql "postgres://cinema:cinema@localhost:5432/cinema_dev?sslmode=disable" -f scripts/seed.sql
```

Seeds 1 cinema, 2 halls (40 and 24 seats), 3 movies, 6 screenings and 208
inventory rows. It is re-runnable: it truncates and restarts identities first.

> The seeded users have a *placeholder* password hash, so they cannot log in.
> Register your own account through the API.

---

## API

Base path: `/v1`. All responses are JSON. Timestamps are RFC 3339 in **UTC**;
each cinema carries the IANA timezone a client should use for display.

### Error shape

Every error uses one envelope:

```json
{ "error": { "code": "invalid_request", "message": "limit must be a non-negative integer, got \"abc\"" } }
```

| Status | When |
|---|---|
| `400` | malformed JSON, bad query parameter, failed validation |
| `401` | missing/expired/revoked token, wrong credentials |
| `404` | unknown resource |
| `409` | conflict (email already registered, seat unavailable) |
| `500` | unexpected server error (details are logged, never returned) |

### Health

| Method | Path | Response |
|---|---|---|
| GET | `/healthz` | `200 {"status":"ok"}` — process is alive |
| GET | `/readyz` | `200 {"status":"ready"}` or `503` — database reachable |

### Authentication

Opaque bearer tokens, not JWTs. The token is returned **once**; the database
stores only its SHA-256 hash, so a leaked table is not a leaked credential set.
Sessions are revoked by timestamp, which makes logout idempotent and keeps an
audit trail.

| Method | Path | Auth | Body | Success |
|---|---|---|---|---|
| POST | `/v1/auth/register` | — | `{email, password, full_name}` | `201 {user, token}` |
| POST | `/v1/auth/login` | — | `{email, password}` | `200 {user, token}` |
| POST | `/v1/auth/logout` | Bearer | — | `204` |
| GET | `/v1/auth/me` | Bearer | — | `200 {user}` |

Rules: valid email address; password 8–72 **bytes** (bcrypt truncates past 72);
full name non-empty, at most 120 characters. Emails are lower-cased and
uniqueness is enforced on `lower(email)`.

```bash
curl -s -X POST http://localhost:8080/v1/auth/register \
  -H 'Content-Type: application/json' \
  -d '{"email":"ada@example.com","password":"correct horse","full_name":"Ada Okafor"}'
```

Send the token on protected routes:

```bash
curl -s http://localhost:8080/v1/auth/me -H "Authorization: Bearer $TOKEN"
```

### Catalog (read-only)

| Method | Path | Filters |
|---|---|---|
| GET | `/v1/cinemas` | `limit`, `offset` |
| GET | `/v1/movies` | `limit`, `offset` |
| GET | `/v1/screenings` | `cinema_id`, `hall_id`, `movie_id`, `from`, `to`, `status`, `limit`, `offset` |
| GET | `/v1/screenings/{id}` | — |

Lists use a page envelope. `total` is the count ignoring pagination.

```json
{
  "data": [ ... ],
  "page": { "limit": 20, "offset": 0, "total": 6 }
}
```

Single resources are `{ "data": { ... } }`.

Screening filter semantics:

- `from` (inclusive) and `to` (exclusive) are RFC 3339 timestamps. The
  exclusive upper bound matches the `'[)'` convention used by the
  no-overlap constraint, so day windows are clean.
- `status` defaults to `scheduled`. Accepts `scheduled`, `cancelled`, or `all`.
  Cancelled screenings are hidden from browsing by default.
- `limit` defaults to 20 and is clamped to 100; `offset` must be non-negative.
  The response echoes the **clamped** values.
- Screenings are ordered by `starts_at, id`.

A screening is returned fully resolved, so a client does not perform N+1
lookups:

```bash
curl -s http://localhost:8080/v1/screenings/1
```

```json
{
  "data": {
    "id": 1,
    "movie": { "id": 1, "title": "The Lagos Heist", "duration_minutes": 120, "certificate": "PG-13" },
    "hall": { "id": 1, "name": "Hall A" },
    "cinema": { "id": 1, "name": "Silverbird Ikeja", "city": "Lagos", "timezone": "Africa/Lagos" },
    "starts_at": "2026-12-06T17:00:00Z",
    "ends_at": "2026-12-06T19:00:00Z",
    "base_price_cents": 500000,
    "status": "scheduled",
    "seats_total": 40
  }
}
```

`seats_total` is the size of the screening's inventory, **not** availability.
Use the seat map for availability.

> Windows PowerShell aliases `curl` to `Invoke-RestMethod`; use `curl.exe` for
> the commands above.

### Ticketing

The purchase flow is **hold → confirm**. A hold reserves specific seats for
`HOLD_TTL` (10 minutes by default); confirming turns the hold into a booking and
marks the seats sold.

| Method | Path | Auth | Body / query | Success |
|---|---|---|---|---|
| GET | `/v1/screenings/{id}/seats` | — | — | `200 {data: {screening, seats}}` |
| POST | `/v1/holds` | Bearer | `{screening_id, seat_ids}` | `201 {data: hold}` |
| DELETE | `/v1/holds/{id}` | Bearer | — | `204` |
| POST | `/v1/bookings` | Bearer | `{hold_id}` | `201` new, `200` retry |
| GET | `/v1/bookings` | Bearer | `limit`, `offset` | `200` page envelope |
| GET | `/v1/bookings/{id}` | Bearer | — | `200 {data: booking}` |

Seat states are `available`, `held` and `sold`. A hold is only "held" until its
deadline: an abandoned checkout releases itself, with no background job.

```bash
# 1. Look at the seats.
curl -s http://localhost:8080/v1/screenings/1/seats

# 2. Reserve two of them. Returns an opaque hold id and an expiry.
curl -s -X POST http://localhost:8080/v1/holds \
  -H "Authorization: Bearer $TOKEN" -H 'Content-Type: application/json' \
  -d '{"screening_id":1,"seat_ids":[1,6]}'

# 3. Pay (simulated) and get the ticket.
curl -s -X POST http://localhost:8080/v1/bookings \
  -H "Authorization: Bearer $TOKEN" -H 'Content-Type: application/json' \
  -d '{"hold_id":"<hold id>"}'
```

```json
{
  "data": {
    "id": 1,
    "reference": "TKT-HT5KAOXL",
    "status": "confirmed",
    "screening_id": 1,
    "movie_title": "The Lagos Heist",
    "hall_name": "Hall A",
    "cinema_name": "Silverbird Ikeja",
    "starts_at": "2026-12-06T17:00:00Z",
    "total_cents": 1000000,
    "seats": [
      { "id": 1, "row": "A", "number": 1, "price_cents": 500000 },
      { "id": 6, "row": "A", "number": 2, "price_cents": 500000 }
    ],
    "created_at": "2026-12-05T02:22:14Z"
  }
}
```

Sending the same `hold_id` again is safe: it returns the **existing** booking with
`200` instead of creating a second ticket. That is the idempotency guarantee.

Conflict responses use `409`:

| Code | Meaning |
|---|---|
| `seats_unavailable` | someone else holds or bought one of the requested seats |
| `hold_expired` | the hold expired, was released, or was already confirmed |
| `screening_not_bookable` | the screening is cancelled or has already started |

---

## Project layout

```
cmd/api/                 composition root: config → pool → migrations → server → shutdown
internal/
  api/                   HTTP layer: routing, DTOs, query parsing, status-code mapping
  auth/                  business rules: validation, bcrypt, token creation, sessions
  booking/               holds and confirmations: the transaction boundary and the race
  catalog/               pagination rules and read-service surface
  domain/                plain entities and read models; no imports from store/api
  store/                 SQL. One file per aggregate, every method takes a Querier
  config/                env parsing and validation (fails fast, lists every error)
  platform/
    db/                  pgxpool setup, runtime per-connection guards
    httpx/               JSON helpers, request-id, access log, panic recovery
migrations/              embedded *.sql + the advisory-locked runner
scripts/seed.sql         dev-only fixture data
```

Dependency direction is one-way: `api → service → store → domain`. The HTTP
layer never writes SQL, and `store` never decides status codes.

A few conventions that repeat everywhere:

- `BIGINT GENERATED ALWAYS AS IDENTITY` primary keys.
- `TIMESTAMPTZ` only, never `TIMESTAMP`; money in integer cents, never floats.
- **Every** constraint is explicitly named, so tests assert on SQLSTATE *and*
  constraint name rather than parsing message text.

---

## Design decisions

### The database enforces the invariants

An invariant that lives only in Go survives exactly until the next code path,
the next migration, or the next `psql` session. So the schema owns them:

- **No overlapping screenings in a hall.** An exclusion constraint over
  `tstzrange(starts_at, ends_at, '[)')`, filtered to `status = 'scheduled'`.
  Half-open ranges make 18:00–20:00 and 20:00–22:00 legal. Cancelling a
  screening frees its slot.
- **No cross-hall seats.** `screening_seats` has two composite foreign keys
  sharing `hall_id`: one ties the screening to its hall, the other ties the
  seat to the same hall. A plain FK cannot express that; this pair can.
- **Case-insensitive unique emails.** A functional unique index on
  `lower(email)`, not a plain `UNIQUE(email)`.
- **Money and windows.** `CHECK (ends_at > starts_at)`,
  `CHECK (base_price_cents >= 0)`.

### Transactions belong to services

`store` methods take a `Querier` (satisfied by both `*pgxpool.Pool` and
`pgx.Tx`). A service can therefore compose several store calls into one unit of
work, and the transaction boundary is visible in business code instead of being
hidden inside a repository method.

### Sessions instead of JWTs

Revocation is a real requirement (logout must actually invalidate the token),
and JWTs cannot be revoked without extra infrastructure. A `sessions` table with
`expires_at` and `revoked_at` gives exact lookup on the hot path via a unique
index on the token hash, and logout is a single `UPDATE`.

### Runtime guards on every connection

The pool sets `statement_timeout`, `lock_timeout` and `idle_in_transaction_session_timeout`
per connection (as integer milliseconds — PostgreSQL rejects Go-style duration
strings). A stuck query or a transaction left open by a panic dies on its own
instead of pinning a connection forever.

### Forward-only migrations

Applied inside a transaction, one file at a time, under an advisory lock taken
*and used on the same acquired connection*. `schema_migrations` records what
ran. There is no down path: fixing a mistake means a new migration.

---

## How a ticket purchase works

This is the core of the project, and it is built around one fact:
**availability is not a property you can read and then trust.** By the time you
act on a `SELECT`, another transaction may have taken the seat. So the decision
must be made by an atomic write, inside a transaction, under a row lock.

### The flow

```
GET  /v1/screenings/{id}/seats     public   seat map: available | held | sold
POST /v1/holds                     auth     {screening_id, seat_ids[]}   → hold, HOLD_TTL
POST /v1/bookings                  auth     {hold_id}                    → confirmed booking
DELETE /v1/holds/{id}              auth     release early
GET  /v1/bookings                  auth     my bookings
GET  /v1/bookings/{id}             auth     one booking + seats
```

1. **Browse.** The seat map reads `screening_seats`. A seat is available when it
   is not sold and its hold has expired (or it never had one). Expiry is
   evaluated in the query, so no background job is required for correctness.

2. **Hold.** The customer submits the seats they want. In one transaction the
   server locks exactly those inventory rows, confirms none is sold or actively
   held by somebody else, and stamps one opaque `hold_id` plus
   `held_by` and `hold_expires_at = now() + HOLD_TTL` onto every row. If *any*
   requested seat is unavailable the whole transaction rolls back with `409` —
   no partial holds. A customer retrying with their own live hold may refresh it.

3. **Confirm.** The customer pays (simulated in this project). Another
   transaction locks the hold's rows, verifies the hold is still live, inserts
   the booking and one `booking_seats` row per ticket with a price snapshot, and
   marks the inventory sold. The hold is cleared. Sending the same `hold_id`
   again returns the existing booking with `200` instead of selling twice.

4. **Expire.** An abandoned hold becomes available again the moment
   `hold_expires_at` passes. A sweeper may clear the columns for tidiness, but it
   is an optimisation, never a correctness dependency.

### The concurrency mechanism

This is the actual sequence in `internal/booking/service.go` and
`internal/store/booking.go`:

```sql
BEGIN;

-- 1. Lock the requested rows in a deterministic order.
--    ORDER BY before FOR UPDATE is what prevents two overlapping
--    multi-seat requests from deadlocking each other.
SELECT seat_id, sold_booking_id, hold_id, held_by, hold_expires_at
FROM screening_seats
WHERE screening_id = $1
  AND seat_id = ANY($2::bigint[])
ORDER BY seat_id
FOR UPDATE;

-- 2. The service checks every row: sold? actively held by someone else?
--    If anything is wrong, ROLLBACK and return 409.

-- 3. Take the hold. The WHERE clause is the compare-and-swap: the row lock
--    guarantees nothing changed since step 1.
UPDATE screening_seats
SET hold_id         = $3,
    held_by         = $4,
    hold_expires_at = now() + make_interval(secs => $5)
WHERE screening_id = $1
  AND seat_id = ANY($2::bigint[])
  AND sold_booking_id IS NULL
  AND (hold_id IS NULL OR hold_expires_at <= now() OR held_by = $4);

-- 4. Confirm: the same rows, now becoming permanent.
UPDATE screening_seats
SET sold_booking_id = $booking,
    hold_id = NULL, held_by = NULL, hold_expires_at = NULL
WHERE hold_id = $hold AND held_by = $user;

COMMIT;
```

Why this works under `READ COMMITTED`:

- Two transactions requesting the same seat serialize on that row's lock.
- The loser re-evaluates the `WHERE` against the winner's committed row, sees a
  live hold, matches zero rows, and rolls back.
- `DB_LOCK_TIMEOUT` (2s default) bounds the wait, so a pathological case fails
  fast instead of queueing forever.
- Sorting seats before locking prevents the classic deadlock where A holds seat
  1 and wants 2 while B holds 2 and wants 1.
- `TestConcurrentHolds` fires eight distinct buyers at one seat and asserts that
  exactly one wins.

### Where each guarantee lives

```
bookings        id, reference UNIQUE, user_id, screening_id,
                status, total_cents, hold_id UNIQUE, created_at, cancelled_at
booking_seats   (booking_id, seat_id) PK, screening_id, unit_price_cents
screening_seats hold_id, held_by, hold_expires_at, sold_booking_id
```

The database, not the service, enforces:

- **`hold_id` unique on `bookings`** — a hold can be confirmed at most once, so
  a duplicated confirmation cannot create a second ticket.
- **Prices are snapshotted** into `booking_seats` at confirmation, so a later
  price change never rewrites an existing order.
- **`booking_seats` references `screening_seats (screening_id, seat_id)`** — a
  booking can never name a seat that was not in that screening's inventory.
- **`screening_seats` hold state is all-or-nothing** and a seat cannot be held
  and sold at the same time (`CHECK` constraints).

One rule is *not* an index: "a seat can have at most one live hold". A partial
unique index would need `hold_expires_at > now()` in its predicate, and `now()`
is not immutable, so PostgreSQL will not allow it. The honest alternatives are
an exclusion constraint over a per-hold time range, or the lock-and-compare-and-
swap above. The latter keeps the lock target and the held state in the same row,
and makes the critical section visible in the code a reader is learning from.

### What "payment" means here

There is no external provider in scope. Confirmation *is* the simulated payment:
`POST /v1/bookings` succeeds and the booking is `confirmed`. The schema also
allows `cancelled`, but no cancellation/refund endpoint exists yet, because the
refund policy is a product decision rather than a database one.

---

## Testing

Unit and HTTP tests run without a database. Everything that touches SQL skips
unless `TEST_DATABASE_URL` is set, and applies migrations to that database once
per package.

```bash
# bash
TEST_DATABASE_URL='postgres://cinema:cinema@localhost:5432/cinema_test?sslmode=disable' \
  go test ./... -race -count=1
```

```powershell
$env:TEST_DATABASE_URL='postgres://cinema:cinema@localhost:5432/cinema_test?sslmode=disable'
go test ./... -race -count=1
```

What the suites cover:

- **Schema tests** — every constraint is asserted by SQLSTATE **and** constraint
  name (overlaps, cross-hall seats, duplicate emails, invalid enums, ...), each
  inside a rolled-back transaction.
- **Store tests** — real SQL against a real Postgres, also rolled back.
- **Service tests** — validation rules, pagination clamps, token/session
  behaviour, and the full hold → confirm → idempotent-retry flow.
- **Concurrency test** — `TestConcurrentHolds` launches eight distinct buyers at
  one seat and asserts exactly one hold exists afterwards.
- **HTTP tests** — status codes, query parsing and JSON shape against a stub,
  plus a full auth flow over a real database.
- **Lifecycle test** — the real binary starts, serves, and shuts down cleanly.

Other useful commands:

```bash
gofmt -l .      # should print nothing
go vet ./...
go build ./...
```

---

## Configuration

`DATABASE_URL` and the pool/guard durations are **required**; the binary refuses
to start without them and reports every invalid key at once. Defaults are marked.

| Key | Example | Notes |
|---|---|---|
| `HTTP_ADDR` | `:8080` | listen address (default `:8080`) |
| `DATABASE_URL` | `postgres://cinema:cinema@localhost:5432/cinema_dev?sslmode=disable` | required |
| `TEST_DATABASE_URL` | `.../cinema_test?...` | used only by tests |
| `DB_MAX_CONNS` | `20` | required, > 0 |
| `DB_MIN_CONNS` | `2` | required, ≥ 0, ≤ max |
| `DB_MAX_CONN_LIFETIME` | `30m` | required |
| `DB_MAX_CONN_IDLE_TIME` | `5m` | required |
| `DB_STATEMENT_TIMEOUT` | `5s` | required, > 0 |
| `DB_LOCK_TIMEOUT` | `2s` | required, > 0 — bounds row-lock waits |
| `DB_IDLE_IN_TX_TIMEOUT` | `10s` | required, > 0 |
| `SHUTDOWN_TIMEOUT` | `15s` | required, > 0 |
| `SESSION_TTL` | `168h` | default 7 days |
| `HOLD_TTL` | `10m` | default 10 minutes — how long a seat stays reserved |
| `LOG_LEVEL` | `info` | `debug\|info\|warn\|error` |
| `LOG_FILE` | `logs/app.log` | log file path; logs are also written to stdout |

---

## Known gaps

Deliberately out of scope for now, in rough priority order:

- **Cancellation and refunds** — the `bookings.status` enum allows `cancelled`
  and the free-seat update is a single statement, but the refund policy and
  endpoint do not exist yet.
- **Hold sweeper** — expired holds are ignored by every query but their columns
  are never cleared, so `screening_seats` accumulates stale tokens. Purely
  cosmetic, not a correctness issue.
- **Per-seat pricing** — `seats.seat_type` exists (standard/premium/accessible)
  but every seat in a screening currently costs `base_price_cents`.
- **Login rate limiting** — brute-force protection is not implemented. This
  matters before the API is exposed to the internet.
- **Expired-session sweeper** — expired sessions are rejected on read but never
  deleted, so the table grows.
- **Email verification and password reset** — no mail infrastructure.
- **TLS** — bearer tokens must travel over TLS in production; the binary itself
  speaks plain HTTP and is meant to sit behind a TLS-terminating proxy.
