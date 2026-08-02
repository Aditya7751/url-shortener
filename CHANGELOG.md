# Changelog

## v0.7 — Automated tests (2026-08-02)

Added the test coverage that was the project's most-cited gap across every doc.
Chose real integration tests over mocking, per the roadmap's own call: "mocking
SQL isn't worth the effort at this scale." Every package that talks to
infrastructure connects to the real thing (Postgres, Redis) via a `TEST_*` env
var, and skips (not fails) cleanly when that var isn't set — so `go test ./...`
is always safe to run on a fresh clone with no infra configured; it just skips
the integration suites and runs the pure unit tests.

**New: `utils/validate_test.go`, `utils/shortcode_test.go`** — pure unit tests,
no infra required. Table-driven coverage for `ValidateURL` (scheme, host,
length boundary, whitespace trimming) and `ValidateAlias` (length, character
set, reserved words, case-insensitivity), plus `GenerateShortCode` (exact
length, alphabet-only output, rejects non-positive length, 1000-code
uniqueness check).

**New: `storage/storage_test.go`** — integration tests against a real Postgres
via `TEST_DATABASE_URL`. `setupTestStorage` truncates the `urls` table before
each test (an internal-package test file, so it can reach the unexported `db`
field directly for that). Covers `Save` (random code length, custom alias,
alias-taken conflict), `Get` (not-found, expired, future-expiry returned
correctly), `Delete` (including that a second delete is `ErrNotFound`, not a
silent no-op), `IncrementClicks`, and `GetAll`.

**New: `cache/redis_test.go`** — integration tests against a real Redis via
`TEST_REDIS_URL`. Covers `Get` miss, `Set`+`Get` hit, that a nil `expiresAt`
produces no TTL (`TTL` == -1), that a real `expiresAt` produces a matching TTL,
that an already-expired `expiresAt` is never cached at all (`Set` returns
early), `Delete`, and that deleting a nonexistent key is a silent no-op.

**New: `handlers/handlers_test.go`** — HTTP-level integration tests. Exercises
the real `h.Routes()` `ServeMux` via `httptest` (no real network socket) against
real storage and, for cache-specific tests, real Redis too. Two setup helpers:
`setupTestHandler` (storage only, cache left `nil`) and
`setupTestHandlerWithCache` (both). Rather than truncating between tests here
(handlers has no access to storage's unexported fields from another package),
every test generates a unique alias via a nanosecond-timestamp-plus-atomic-
counter helper, so tests never collide even across repeated runs against a
database that isn't wiped in between. Covers the full request surface: shorten
(success, invalid URL, missing URL, invalid expiry, reserved alias, duplicate
alias → 409), redirect (302, 404, 410 after a live `expiry=1s` wait), get-one,
delete (200 then 404 on a second delete), list-all, health, and — the two most
important cache-specific behaviors — a redirect showing `X-Cache: MISS` then
`X-Cache: HIT` on the next request, and that deleting a link removes it from
cache too (a redirect right after delete is 404, not a stale cached 302).

**Verified for real**, not just compiled: created a dedicated `urlshortener_test`
Postgres database and a dedicated `redis-test` Docker container (port 6380, kept
separate from the app's own dev Postgres/Redis) and ran the entire suite against
them.

| Package | Tests | Result |
|---|---|---|
| `utils` | 4 top-level (18 subtests) | all pass, no infra needed |
| `storage` | 9 | all pass against real Postgres |
| `cache` | 7 | all pass against real Redis |
| `handlers` | 14 | all pass against real Postgres (+ Redis for 2 cache-specific tests) |

`go test -race ./...` was attempted but fails to build in this environment —
`cc1.exe: sorry, unimplemented: 64-bit mode not compiled in` — the race
detector needs cgo with a 64-bit C toolchain that isn't set up on this
machine. Same underlying class of gap as the ThreadSanitizer unavailability
already documented for the unrelated C++ projects on this machine. Not
something this session fixed; noted as a known limitation rather than silently
skipped.

### Not done in this pass

The only item left on `v0.7 — Polish` is a **README rewrite** with Docker
instructions and curl examples — genuinely the last item on the whole roadmap.

---

## v0.5 + v0.6 — Redis caching and Dockerize (2026-08-01)

Implemented both remaining pre-polish roadmap milestones in one session: cache-aside
Redis in front of redirects, then a multi-stage Docker image and a
`docker-compose.yml` that runs the whole stack.

### v0.5 — Redis caching

**New: `cache/redis.go`**
- `Cache` wraps `redis/go-redis/v9`. Three methods — `Get`, `Set`, `Delete` — all
  designed to degrade to a logged no-op rather than propagate an error: a cache
  read error is treated as a miss, a cache write/delete error is logged and
  swallowed. The cache is an optimization, never a new failure mode for the
  primary read path.
- `Set` takes the row's `expiresAt` and computes the Redis key's TTL as
  `time.Until(*expiresAt)` when present, so Redis's own expiry mechanism doubles
  as a consistency check against Postgres's `ErrExpired` logic — a cached entry
  disappears at (approximately) the same moment Postgres would start reporting it
  expired. Links with no expiry get no TTL.

**`storage/storage.go`**
- `Get`'s signature changed from `(string, error)` to `(string, *time.Time,
  error)` — it now also returns the row's expiry so the handler can pass it to
  `cache.Set` for TTL matching. `GetOne` (which doesn't need the expiry) just
  discards the second return value.

**`handlers/handlers.go`**
- `Handler` gained a nilable `cache *cache.Cache` field — nil means "no Redis
  configured," and every call site checks for that before touching it.
- `Redirect` now does cache-aside: check Redis first (`X-Cache: HIT` header on a
  hit, click count incremented, respond immediately without touching Postgres);
  on a miss, fall through to `storage.Get`, populate the cache
  (`X-Cache: MISS`), then respond. The `X-Cache` header exists specifically so
  cache behavior is observable with `curl -i` during development/verification.
- `Delete` now also calls `cache.Delete` after a successful Postgres delete, so a
  removed link can't keep serving a stale cached redirect.

**`main.go`**
- New optional `REDIS_URL` env var. Unset → app runs without a cache (logs "REDIS_URL
  not set; running without caching"). Set but unreachable → `log.Fatal`, the same
  fail-fast philosophy as `DATABASE_URL` — an *unconfigured* cache is fine, a
  *misconfigured* one is a mistake worth surfacing at startup, not on the first
  request. The Redis client is closed via `defer` alongside the Postgres pool.

**Verified against real Postgres + Redis** (Redis run via
`docker run --name redis-dev -p 6379:6379 -d redis:7`, since Redis has no
first-party native Windows build):

| Case | Result |
|---|---|
| 1st redirect for a code | `X-Cache: MISS`, 302 |
| 2nd+ redirect, same code | `X-Cache: HIT`, 302, Postgres not queried |
| `expiry=3s` link — Redis TTL right after caching | `TTL` ≈ 2 (matches remaining lifetime) |
| ...after expiry — Redis key | gone on its own (`EXISTS` → 0) |
| ...after expiry — app redirect | **410**, not a stale cached redirect |
| Delete a cached link, then redirect | Redis key removed by `Delete`; redirect → **404** |

### v0.6 — Dockerize

**New: `Dockerfile`** — multi-stage build. Builder stage `golang:1.26-alpine` with
`CGO_ENABLED=0 GOOS=linux go build` for a static binary; runtime stage `alpine:3.20`
with `ca-certificates` added and a non-root `appuser` (`adduser -D -u 1000`) the
process runs as. `storage/schema.sql` is copied into the runtime image alongside the
binary, since `storage.New` reads it from disk at startup rather than embedding it.

**New: `docker-compose.yml`** — three services:
- `app` — built from the `Dockerfile`, publishes `${PORT:-8080}:8080`, `DATABASE_URL`
  and `REDIS_URL` assembled from `.env` values against the `postgres`/`redis`
  service hostnames (not `localhost` — that's the Docker-internal network).
  `depends_on` both other services with `condition: service_healthy`, so the app
  doesn't start until Postgres and Redis are actually ready, not just running.
- `postgres` — official `postgres:17`, healthcheck via `pg_isready`, named volume
  `pgdata` for persistence. **No host port published** — deliberately, both to avoid
  colliding with a native Postgres already on port 5432 on this machine, and because
  nothing outside the compose network needs to reach it directly.
- `redis` — official `redis:7` with `--appendonly yes` for persistence, healthcheck
  via `redis-cli ping`, named volume `redisdata`. Also no host port published, for
  the same reason.

**New: `.env.example`** — documents `POSTGRES_USER`, `POSTGRES_PASSWORD`,
`POSTGRES_DB`, `PORT`, `BASE_URL`. **New: `.gitignore`** — added (didn't exist
before), ignoring `.env` and `*.exe`, since `.env` now holds real credentials.
**New: `.dockerignore`** — excludes docs, the learning-guides folder, and Docker's
own files from the build context.

**Verified end-to-end**, including a from-scratch clean-clone simulation:

| Check | Result |
|---|---|
| `docker compose config` | resolves `.env` substitution correctly |
| `docker compose up -d --build` | all three services reach `healthy`/`Up` |
| App startup log | `Redis cache enabled` + `Listening on :8080` |
| Full curl regression suite against the containerized stack | shorten, cache MISS→HIT, alias 409, invalid URL 400, expiry 410, delete 404 — all pass |
| `docker compose down` (no `-v`) then `up` | data survives — same rows, same click counts |
| `docker compose down -v` (wipes volumes) then `up -d --build` | fresh Postgres, schema auto-applies with zero manual steps, `/urls` starts empty, shortening immediately works |

Test data and containers were cleaned up (`docker compose down -v`) after
verification; the standalone `redis-dev` container used for the v0.5 pre-Docker
testing pass was also stopped and removed.

### Not done in this pass

Only **v0.7 — Polish** remains: README rewrite with Docker instructions, and
table-driven automated tests for `storage.go`/`cache.go` run against a dockerized
Postgres/Redis instead of relying on manual verification.

---

## v0.4 — Postgres migration (2026-07-30)

Replaced the SQLite storage backend with PostgreSQL. `storage/schema.sql` had already
been converted to Postgres types before this session started; everything else below is
new.

### `storage/storage.go` — full rewrite

- **Driver:** swapped `modernc.org/sqlite` for `jackc/pgx/v5`'s stdlib adapter
  (`_ "github.com/jackc/pgx/v5/stdlib"`, `sql.Open("pgx", dsn)`). All the existing
  `database/sql` calls (`ExecContext`, `QueryRowContext`, `QueryContext`) kept working
  unchanged — only the driver name and connection string format changed.
- **Placeholders:** every query's `?` became `$1`, `$2`, `$3` (`insert`, `Get`,
  `Delete`, `IncrementClicks`).
- **Unique-violation detection:** `isUniqueViolation` no longer inspects SQLite's
  `*sqlite.Error.Code()`. It now does `errors.As(err, &pgErr)` against
  `*pgconn.PgError` and checks `pgErr.Code == "23505"` (Postgres's `unique_violation`
  SQLSTATE). `ErrAliasTaken` → 409 behavior is unchanged from the caller's side.
- **Time handling simplified:** `expires_at`/`created_at` are `TIMESTAMPTZ` columns
  now, so pgx scans them straight into `time.Time` / `sql.NullTime`. Deleted the
  RFC3339 string formatting on insert, the `timeLayout` constant, and the
  `parseSQLiteTime` helper — none of that manual (de)serialization is needed with a
  real timestamp type. `Save` now takes `expiresAt *time.Time` directly instead of
  formatting it into `any` first; `database/sql`'s default converter handles a nil
  vs. non-nil `*time.Time` correctly on its own.
- **Dropped `migrateExpiresAt`.** That function existed only to patch old SQLite
  files that predated the `expires_at` column. Postgres starts from `schema.sql`
  fresh, so there's nothing to patch.
- **Added `db.Ping()`** in `New` right after `sql.Open`, so a bad `DATABASE_URL` or
  unreachable Postgres fails immediately at startup with a clear error — pgx's stdlib
  adapter connects lazily by default and would otherwise surface a confusing error on
  the first request instead.

### `main.go`

- Replaced `DB_PATH` with `DATABASE_URL`. Deliberately **no default value** — the app
  calls `log.Fatal` if it's unset, rather than falling back to a baked-in credential.
  (An earlier draft of this change accidentally hardcoded the dev password as a
  fallback string in source; caught and reverted before commit — worth knowing if you
  ever diff against local history.)
- `SCHEMA_PATH` and `PORT` config unchanged.

### `handlers/handlers.go`

- One-line fix: `ListAll`'s expiry display now calls `.UTC()` before
  `Format(time.RFC3339)`. Postgres's `time.Time` values come back in the local zone
  by default; without the explicit `.UTC()` the `/urls` listing would show
  `+05:30`-style offsets instead of the `Z`-suffixed UTC timestamps it showed before
  (comparison logic for 410 was already correct either way — this was a display-only
  fix).

### `go.mod` / `go.sum`

- Added `github.com/jackc/pgx/v5` as a direct dependency.
- `go mod tidy` dropped `modernc.org/sqlite`, `github.com/mattn/go-sqlite3`, and
  `github.com/golang-migrate/migrate/v4` — the last one had been added to `go.mod` at
  some point but was never actually used in code (this migration doesn't use a
  migration tool; see the "no migration tool" note in `ARCHITECTURE.md` §9).

### Local environment

- Confirmed **PostgreSQL 18** is already installed and running natively (not in
  Docker) — `C:\Program Files\PostgreSQL\18`, listening on `5432`.
- Created the `urlshortener` database via `psql` under the `postgres` superuser. No
  dedicated app user/role was created — the dev setup connects as `postgres` directly,
  which is fine for local development but worth revisiting if this ever goes further
  than your machine.

### Verified end-to-end against real Postgres

Ran the same regression suite used for the SQLite version — every check passed
including the new pgx error path:

| Case | Result |
|---|---|
| Valid shorten → random 7-char code | 200 |
| Invalid URL (bad scheme) | 400 |
| Custom alias → redirect | 200, 302 |
| Duplicate alias | **409** (via `pgconn.PgError` path) |
| Reserved alias | 400 |
| `expiry=2s` → after 2.5s | **410** |
| `/urls` listing | shows UTC timestamps, `(expired)` flag |
| Delete, then re-delete / redirect | 200, then 404 |
| Unknown code | 404 |
| `/health`, `/` | 200 |

Test rows were deleted from the real `urlshortener` database afterward.

### Not done in this pass

Per the roadmap, these are still open:

- **v0.5 — Redis caching** (optional)
- **v0.6 — Dockerize** (Dockerfile, docker-compose, and likely where a real migration
  tool finally gets added)
- **v0.7 — Polish** (README, automated tests)
