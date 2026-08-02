# URL Shortener — Architecture

A small HTTP service written in Go that turns long URLs into short codes, redirects
visitors, counts clicks, supports custom aliases, and supports optional time-based
expiration. State lives in PostgreSQL, with an optional Redis cache in front of
redirect lookups. Ships as a multi-stage Docker image with a `docker-compose.yml`
that runs the whole stack (app + Postgres + Redis) in one command.

> **Roadmap status:** implements the roadmap through the automated-tests half of
> **v0.7** — cleanup pass (v0.1), custom aliases (v0.2), URL expiry (v0.3), the
> Postgres migration (v0.4), Redis caching (v0.5), Dockerize (v0.6), and
> integration tests for `utils`/`storage`/`cache`/`handlers` (v0.7). Only a
> **README rewrite** remains on the entire roadmap.

---

## 1. At a glance

| | |
|---|---|
| **Language** | Go (module `url-shortener`, Go 1.26) |
| **HTTP** | standard library `net/http` with a method-aware `ServeMux` (Go 1.22+) |
| **Storage** | PostgreSQL via `jackc/pgx/v5` (stdlib `database/sql` driver adapter) |
| **Cache** | Redis via `redis/go-redis/v9`, cache-aside in front of redirects — optional |
| **DB connection** | `DATABASE_URL` env var (see §7) |
| **Cache connection** | `REDIS_URL` env var, optional (see §7) |
| **Schema** | `storage/schema.sql` (applied at startup via `CREATE TABLE IF NOT EXISTS`) |
| **Short code** | random 7-char base-62 string (or a user-supplied alias) |
| **Packaging** | multi-stage `Dockerfile`; `docker-compose.yml` for app + Postgres + Redis |
| **Config** | environment variables (see §7) |
| **Shutdown** | graceful, on SIGINT/SIGTERM |

---

## 2. Package layout

```
url-shortener/
├── main.go              # config, server setup, graceful shutdown
├── Dockerfile            # multi-stage build (golang:alpine → alpine runtime)
├── docker-compose.yml    # app + postgres + redis, healthchecked
├── .env.example          # documents required compose env vars
├── handlers/
│   └── handlers.go      # HTTP layer: routing, request parsing, error → status mapping
├── storage/
│   ├── storage.go       # data layer: all SQL, code generation, unique-violation handling
│   └── schema.sql       # table definition, applied on startup
├── cache/
│   └── redis.go         # cache-aside layer in front of storage; optional, fails soft
└── utils/
    ├── shortcode.go     # random base-62 code generator
    └── validate.go      # URL and alias validation rules
```

The dependency direction is strictly one-way:

```
main  →  handlers  →  storage  →  utils
              ↓
            cache
```

`utils` depends on nothing internal; `storage` never imports `handlers` or `cache`.
`handlers` is the only package that knows both `storage` and `cache` exist — it
orchestrates the cache-aside pattern between them. This keeps the data layer
testable in isolation and the HTTP layer thin.

**Context propagation.** Every `Storage` and `Cache` method takes a
`context.Context`, threaded through from the incoming `*http.Request`
(`r.Context()`). Requests can therefore be cancelled or time out — this matters for
real now, since every storage query and every cache lookup is a network round trip,
not a local file read.

---

## 3. Routing

Routing uses a single method-aware `http.ServeMux` built in `handlers.Routes()`. Every
route pins its HTTP method, so handlers no longer inspect `r.Method`, and path
parameters come from `r.PathValue` consistently.

| Method & pattern | Handler | Purpose |
|---|---|---|
| `POST /shorten` | `Shorten` | create a short URL |
| `GET /urls` | `ListAll` | list every stored URL |
| `GET /urls/{code}` | `GetOne` | fetch one original URL |
| `DELETE /urls/{code}` | `Delete` | delete a URL (and its cache entry) |
| `GET /health` | `Health` | liveness check (`ok`) |
| `GET /{code}` | `Redirect` | redirect to the original URL (cache-aside) |
| `GET /{$}` | `Root` | usage hint at `/` |

More specific patterns win, so `/urls`, `/health`, and `/shorten` take precedence over
the catch-all `GET /{code}`. That precedence is also why those words are **reserved
aliases** (§5) — a link couldn't be reached at `/shorten` even if it were created.

---

## 4. Request flow

### `POST /shorten` — create a short URL
Form fields: `url` (required), `alias` (optional), `expiry` (optional).

1. `url` is trimmed and checked for emptiness, then validated by `utils.ValidateURL`
   (§5). Invalid → **400** with a message.
2. If `alias` is present it is validated by `utils.ValidateAlias` (§5). Invalid → **400**.
3. If `expiry` is present it must parse as a positive Go duration (`24h`, `30m`, `90s`);
   the absolute expiry is `now (UTC) + expiry`. Bad value → **400**.
4. `storage.Save` writes the row (see §6 for alias-vs-random code selection). A taken
   alias → **409 Conflict**; other errors → **500**.
5. Responds with `Short URL: <base>/<code>`. Nothing is cached yet at create time —
   caching happens lazily on first read (see below).

### `GET /{code}` — redirect (cache-aside)
1. If a cache is configured, check Redis first. **Hit:** respond `X-Cache: HIT`,
   increment the click count, redirect (302). Skip Postgres entirely.
2. **Miss (or no cache configured):** `storage.Get` looks up the code in Postgres.
   Unknown code → **404**. Expired code → **410 Gone**.
3. On a successful Postgres lookup, if a cache is configured: populate it
   (`X-Cache: MISS`), with a TTL matching the row's `expires_at` if it has one (§6).
4. Increment the click count (a failure there is logged, not fatal — the redirect
   still happens) and respond with a **302** redirect.

### `GET /urls` — list all
Dumps every stored URL with its code, original URL, and expiry (`never`, a UTC
timestamp, or a timestamp flagged `(expired)`). Always reads Postgres directly —
listing isn't on the cached hot path.

### `GET /urls/{code}` — fetch one
Returns the original URL as plain text, or **404** / **410**. Also reads Postgres
directly, not the cache.

### `DELETE /urls/{code}` — delete
Removes the row from Postgres, then invalidates the corresponding Redis key if a
cache is configured. Unknown code → **404**.

---

## 5. Validation & code generation (`utils`)

### URL validation — `ValidateURL`
Rejects a URL with a descriptive **400** when it: is empty after trimming; exceeds
`MaxURLLength` (2048); fails `net/url.Parse`; uses a scheme other than `http`/`https`;
has no host; or has a single-label host that isn't `localhost` (catches typos like
`http://notarealhost`).

### Alias validation — `ValidateAlias`
A custom alias must be **base62** (`0-9 A-Z a-z`), between `MinAliasLength` (1) and
`MaxAliasLength` (32) characters, and not a **reserved word** (`shorten`, `urls`,
`health`, compared case-insensitively). Any violation → **400** with a clear message.

### Code generation — `GenerateShortCode`
Returns a random base-62 string of a given length (`DefaultCodeLength` = 7), drawn
uniformly from `Alphabet` via `crypto/rand`. Random rather than sequential codes keep
short URLs **non-enumerable** — you can't walk `/1`, `/2`, `/3` to discover every link.

---

## 6. Data model & storage

`storage/schema.sql`:

```sql
CREATE TABLE IF NOT EXISTS urls (
    id           SERIAL PRIMARY KEY,
    code         TEXT UNIQUE NOT NULL,
    original_url TEXT NOT NULL,
    created_at   TIMESTAMPTZ DEFAULT now(),
    expires_at   TIMESTAMPTZ,          -- NULL = never expires
    click_count  INTEGER DEFAULT 0
);
```

**Code selection & collision handling.** `Save(ctx, url, alias, expiresAt)` inserts the
`code` directly:
- **With an alias:** the alias is the code. A `UNIQUE` violation is detected and mapped
  to `ErrAliasTaken` (→ 409), distinct from other DB errors (→ 500).
- **Without an alias:** a random code is generated and inserted; on the (rare) `UNIQUE`
  collision it retries up to `maxCodeRetries` (5) times before giving up.

Unique-violation detection uses `errors.As` against `*pgconn.PgError` and checks
`Code == "23505"` (Postgres's `unique_violation` SQLSTATE), rather than string matching
on the driver's error text.

**Time handling.** `expires_at`/`created_at` are `TIMESTAMPTZ`, so pgx scans them
directly into `time.Time` / `sql.NullTime` — no manual string formatting or parsing on
either side of the wire. `storage.Get` returns the row's expiry alongside the URL
(`(string, *time.Time, error)`), specifically so the handler layer can pass it to the
cache and set a matching TTL (§below). Expiry comparisons happen in Go
(`time.Now().UTC().After(...)`) rather than in SQL, so a `WHERE` clause never silently
collapses "expired" and "not found" into the same empty result — that distinction is
what lets `Get` return `ErrExpired` (→ 410) instead of `ErrNotFound` (→ 404).

**Schema application.** `storage.New` reads `schema.sql` and runs it with
`CREATE TABLE IF NOT EXISTS` on every startup — safe and idempotent for a table that
never needs a column added after the fact. There's no migration tool (`golang-migrate`)
in play; if a future column needs adding, `schema.sql` will need a manual
`ALTER TABLE` step, since `IF NOT EXISTS` is a no-op against an existing table.

**Sentinel errors.** `ErrNotFound`, `ErrExpired`, and `ErrAliasTaken` let the handler
map outcomes to 404 / 410 / 409 via `errors.Is`, keeping SQL details out of the HTTP
layer.

### Cache-aside layer — `cache/redis.go`

`Cache` wraps a `*redis.Client` with three operations, all designed to degrade to a
logged no-op rather than fail the caller:

- **`Get(ctx, code) (string, bool)`** — returns the cached URL and whether it was a
  hit. Any Redis error (besides a genuine cache miss, `redis.Nil`) is logged and
  treated as a miss, falling through to Postgres.
- **`Set(ctx, code, url, expiresAt)`** — caches the URL. If `expiresAt` is non-nil,
  the Redis key's TTL is set to `time.Until(*expiresAt)`, so **Redis's own expiry
  mechanism doubles as a consistency check** against Postgres's expiry logic — a
  cached entry disappears from Redis at (approximately) the same moment Postgres
  would start reporting it as `ErrExpired`. If `expiresAt` is nil, the key has no
  TTL and persists until explicitly deleted.
- **`Delete(ctx, code)`** — invalidates a key, called from the `Delete` handler so a
  removed link can't keep serving stale redirects from cache.

**Why is the cache optional, not required?** `main.go` only constructs a `*Cache` if
`REDIS_URL` is set; `Handler.cache` is a nilable field, and every call site checks
`if h.cache != nil` first. This means the app runs correctly — just without the
caching optimization — if Redis is absent, misconfigured, or temporarily down after
startup. A cache is meant to be a performance optimization, not a new point of
failure for the primary read path.

---

## 7. Configuration (environment variables)

All read in `main.go`:

| Variable | Default | Meaning |
|---|---|---|
| `PORT` | `8080` | TCP port to listen on |
| `DATABASE_URL` | *(required, no default)* | Postgres connection string, e.g. `postgres://postgres:<password>@localhost:5432/urlshortener?sslmode=disable` |
| `REDIS_URL` | *(optional, unset = no caching)* | Redis connection string, e.g. `redis://localhost:6379/0` |
| `SCHEMA_PATH` | `storage/schema.sql` | schema applied at startup |
| `BASE_URL` | `http://localhost:<PORT>` | prefix used when printing short URLs |

`DATABASE_URL` has no fallback — the app fails fast with `log.Fatal` at startup if
it's unset, rather than defaulting to a baked-in credential. `REDIS_URL` is different:
if it's unset, the app starts normally without a cache; if it **is** set but Redis is
unreachable, startup fails fast the same way `DATABASE_URL` does — the asymmetry is
deliberate: an *unconfigured* cache is a valid state, a *misconfigured* one is a
mistake worth surfacing immediately.

Under `docker-compose.yml`, these are assembled from `.env` (see `.env.example`):
`POSTGRES_USER`/`POSTGRES_PASSWORD`/`POSTGRES_DB` build `DATABASE_URL` against the
`postgres` service hostname, and `REDIS_URL` points at the `redis` service hostname —
both resolved over the compose-internal Docker network, not `localhost`.

---

## 8. Server lifecycle

`main.go` runs an explicit `http.Server` with `ReadTimeout`/`WriteTimeout` (10s) and
`IdleTimeout` (60s) rather than the bare `http.ListenAndServe`, so slow or idle clients
can't tie up resources indefinitely. `storage.New` also calls `db.Ping()` right after
`sql.Open`, and `cache.New` pings Redis right after constructing the client — both so a
bad connection string or an unreachable dependency fails immediately at startup with a
clear error, instead of surfacing as a confusing error on the first request.

**Graceful shutdown.** `signal.NotifyContext` listens for `SIGINT`/`SIGTERM`. On signal,
the server stops accepting new connections and `srv.Shutdown(ctx)` drains in-flight
requests within a 10s budget before exit; the Postgres pool and (if configured) the
Redis client are both closed via `defer`. Docker sends `SIGTERM` on `docker stop`, so
this yields clean shutdowns in a container rather than an abrupt kill — and now that the
app actually runs in a container (§9), this isn't hypothetical anymore.

---

## 9. Docker packaging

### `Dockerfile` — multi-stage build

```dockerfile
FROM golang:1.26-alpine AS build
...
RUN CGO_ENABLED=0 GOOS=linux go build -o /url-shortener .

FROM alpine:3.20
RUN apk add --no-cache ca-certificates && adduser -D -u 1000 appuser
...
USER appuser
ENTRYPOINT ["./url-shortener"]
```

**Why `CGO_ENABLED=0`?** Produces a statically linked binary with no libc
dependency, which is what lets the runtime stage be a minimal `alpine` image rather
than needing the full Debian-based `golang` image at runtime.

**Why `alpine` for the runtime stage instead of `scratch`?** `scratch` gives the
smallest possible image but has no CA certificates, no shell, and no non-root user
support out of the box — every one of those has to be hand-assembled. `alpine` adds
~7MB and gets all of that (`apk add ca-certificates`, `adduser`) essentially for
free, which is worth it for a project this size.

**Why a non-root `appuser`?** Standard container hardening — if the process were
ever compromised, it runs without the privileges a root user inside the container
would have.

**Why is `storage/schema.sql` explicitly copied into the final stage?** The binary
doesn't embed it — `storage.New` reads it from disk at startup via `SCHEMA_PATH`
(default `storage/schema.sql`, a relative path). The image's `WORKDIR /app` plus that
copy step reproduces the same relative layout the binary expects when run locally.

### `docker-compose.yml` — the full stack

Three services: `app` (built from the `Dockerfile`), `postgres` (official
`postgres:17` image), `redis` (official `redis:7` image, `--appendonly yes` for
persistence). Both `postgres` and `redis` have healthchecks (`pg_isready`,
`redis-cli ping`); `app`'s `depends_on` uses `condition: service_healthy` for both,
so the app container doesn't even start until its dependencies are actually ready to
serve traffic — not just "started," which is a meaningfully weaker guarantee.

**Deliberately no host port mapping for `postgres`/`redis`.** The app reaches them
over the compose-internal network by service name (`postgres:5432`, `redis:6379`);
nothing outside the Docker network needs to reach them directly. This also sidesteps
a real conflict on a dev machine that already has a native Postgres bound to host
port 5432.

**Named volumes** (`pgdata`, `redisdata`) persist both stores' data across
`docker compose down` / `up` — verified directly: shortening a URL, tearing the
stack down (without `-v`), bringing it back up, and confirming the row and its
click count survived.

### `.env` / `.env.example`

`docker-compose.yml` reads `POSTGRES_USER`, `POSTGRES_PASSWORD`, `POSTGRES_DB`,
`PORT`, and `BASE_URL` from a `.env` file in the project root (Docker Compose loads
this automatically for `${VAR}` substitution — no explicit `env_file:` directive
needed for that part). `.env` is gitignored; `.env.example` documents the required
keys with placeholder values so a fresh clone knows what to fill in.

---

## 10. Testing

Real integration tests against real infrastructure, not mocked SQL/Redis — the
roadmap's own call, and the right one at this scale: `utils` is pure functions
(no infra needed), while `storage`/`cache`/`handlers` each talk to Postgres
and/or Redis directly in their tests, the same way the production code does.

| Package | Test file | What it needs | What it covers |
|---|---|---|---|
| `utils` | `validate_test.go`, `shortcode_test.go` | nothing | `ValidateURL`/`ValidateAlias` table-driven cases; `GenerateShortCode` length, alphabet, error, and 1000-code uniqueness |
| `storage` | `storage_test.go` | `TEST_DATABASE_URL` | `Save`/`Get`/`Delete`/`IncrementClicks`/`GetAll`, alias conflict, expired vs. not-found, future-expiry round-trip |
| `cache` | `redis_test.go` | `TEST_REDIS_URL` | hit/miss, TTL-matches-expiry, no-TTL-when-no-expiry, already-expired-never-cached, delete |
| `handlers` | `handlers_test.go` | `TEST_DATABASE_URL` (+ `TEST_REDIS_URL` for 2 tests) | full HTTP surface via `httptest` against the real `Routes()` mux: shorten, redirect (302/404/410), alias 409, delete, cache `X-Cache: MISS`→`HIT`, and that delete invalidates the cache |

**Every integration test skips (via `t.Skip`), not fails, when its required
`TEST_*` env var is unset.** `go test ./...` is always safe to run on a fresh
clone with zero infrastructure configured — it just runs the pure `utils`
tests and reports the rest as skipped, rather than erroring out. Point the env
vars at real (ideally dedicated, not the dev database) instances to run the
full suite:

```bash
export TEST_DATABASE_URL="postgres://postgres:<password>@localhost:5432/urlshortener_test?sslmode=disable"
export TEST_REDIS_URL="redis://localhost:6380/0"
go test ./...
```

**Why real infrastructure instead of mocking `database/sql`/`go-redis`?**
Mocking a SQL driver mostly ends up testing that the mock returns what you told
it to — the actual risk in this codebase lives in the parts a mock can't catch:
whether a real `pgconn.PgError.Code` comparison actually matches what Postgres
sends back, whether a real Redis TTL actually counts down the way the code
assumes. Real infrastructure is slower and needs setup, but it's testing the
same integration point that broke (or didn't) during the Postgres migration and
the Redis rollout — this is the same reasoning that led to manual curl
verification at every prior milestone; the tests just make that verification
repeatable instead of re-typed by hand each time.

**Test isolation.** `storage_test.go` can truncate the `urls` table directly
between tests, since it's an internal-package test file with access to
`Storage`'s unexported `db` field. `handlers_test.go` can't reach into
`storage`'s internals from another package, so instead every handler test
generates a unique alias (a nanosecond timestamp plus an atomic counter) —
tests never collide with each other or with leftover rows from a previous run
against a database that isn't wiped in between.

**Known gap: no `-race` run.** `go test -race ./...` fails to *build* in this
environment (`cc1.exe: sorry, unimplemented: 64-bit mode not compiled in`) —
the race detector needs cgo with a 64-bit C toolchain that isn't set up on this
machine. Everything in this codebase is currently single-goroutine-per-request
via `net/http`'s default model, so the risk this specifically leaves
unverified is low, but it's a real, named gap rather than a silently skipped
check.

---

## 11. Key design decisions & trade-offs

- **Standard library only for HTTP.** Routing is a small `ServeMux` in `Routes()`. Fine
  at this size; a third-party router would help only if the route table grows a lot.
- **pgx's stdlib adapter over native `pgxpool`.** Kept `database/sql`'s
  `ExecContext`/`QueryRowContext`/`QueryContext` calls unchanged from the SQLite version
  — only the driver, placeholders, and error-checking changed. `pgxpool` would be more
  idiomatic pgx and give finer pool control, but isn't needed yet at this scale.
- **Cache is optional and fails soft, by design.** Every `Cache` method logs and
  degrades rather than returning an error the caller must handle — Redis being down
  should slow the app back to Postgres-only speed, never take it offline.
- **Random codes over sequential ids.** Non-enumerable at the cost of a collision-retry
  loop (negligible at this scale with a 62⁷ space).
- **Lazy expiration.** Expired URLs are detected at read time (`Get`) and reported as
  **410**, but not deleted; rows accumulate until removed. A background reaper
  (`DELETE FROM urls WHERE expires_at < now()`) is a documented nice-to-have, not
  required.
- **No migration tool.** `schema.sql` re-applied on every startup is still enough for a
  single-table schema with no history of column changes. `golang-migrate` would be the
  next thing to add if the schema ever needs a real migration.
- **No host ports for `postgres`/`redis` in compose.** Keeps the containerized stack
  from colliding with services already running natively on the host, and reflects that
  nothing outside the app needs direct access to either store.

---

## 12. Running it

### Locally, without Docker

Requires a reachable Postgres with a database already created, and optionally a
reachable Redis.

```bash
export DATABASE_URL="postgres://postgres:<password>@localhost:5432/urlshortener?sslmode=disable"
export REDIS_URL="redis://localhost:6379/0"   # optional
go run .          # starts on :8080, applies schema.sql on connect
```

### With Docker Compose (recommended — brings up the whole stack)

```bash
cp .env.example .env   # fill in a real POSTGRES_PASSWORD
docker compose up -d --build
```

That's it — Postgres and Redis start, the app waits for both to report healthy, then
starts and applies `schema.sql` automatically. No manual database setup.

```bash
docker compose ps            # confirm all three services are healthy/up
docker compose logs -f app   # follow app logs
docker compose down          # stop, keep data (named volumes)
docker compose down -v       # stop and wipe all data
```

### Smoke test (same either way)

```bash
# create (random code, never expires)
curl -X POST -d "url=https://example.com" http://localhost:8080/shorten

# create with a custom alias
curl -X POST -d "url=https://example.com&alias=mylink" http://localhost:8080/shorten

# create with a 24-hour expiry (Go duration string)
curl -X POST -d "url=https://example.com&expiry=24h" http://localhost:8080/shorten

# follow a code (302 while live, 410 once expired, 404 if unknown)
# X-Cache: MISS on the first request, X-Cache: HIT on subsequent ones, if Redis is configured
curl -i http://localhost:8080/<code>

# list, fetch, delete
curl http://localhost:8080/urls
curl http://localhost:8080/urls/<code>
curl -X DELETE http://localhost:8080/urls/<code>

# liveness
curl http://localhost:8080/health
```

---

## 13. Known gaps / future work

Tracked in the upgrade roadmap; one item remains on the entire roadmap:

- **v0.7 — README rewrite** with `docker compose up` instructions and curl
  examples. The other half of v0.7 (automated tests) is done — see §10.

Other current gaps: no HTML UI (API is form-encoded / curl-driven); no auth or
rate limiting on `/shorten`; expired Postgres rows and permanently-cached Redis
entries are never garbage-collected (§11); connection pool settings for both
Postgres and Redis are unexamined defaults, not tuned for any particular load;
no `-race` run in this environment (§10); nothing has ever been load tested or
deployed anywhere but one developer's machine.
