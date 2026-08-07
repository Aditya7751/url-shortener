# URL Shortener

A REST API for shortening URLs, written in Go. Backed by Postgres for
storage and (optionally) Redis for read-through caching, with click
tracking, custom aliases, and expiring links.

## Features

- Shorten a URL to a random base62 short code, or pick your own custom alias
- Optional expiry (`24h`, `30m`, `90s`, ...) — expired links return `410 Gone`
- Click counting on every redirect
- Optional Redis read-through cache in front of Postgres (`X-Cache: HIT`/`MISS`)
- Graceful shutdown on `SIGINT`/`SIGTERM`
- Fully containerized with Docker Compose (app + Postgres + Redis)

## Tech stack

- Go 1.26, standard library `net/http` (method-aware `ServeMux`, no framework)
- [pgx/v5](https://github.com/jackc/pgx) for Postgres
- [go-redis/v9](https://github.com/redis/go-redis) for Redis
- Docker / Docker Compose

## Getting started

### Run with Docker Compose (recommended)

\`\`\`bash
cp .env.example .env
# edit .env and set a real POSTGRES_PASSWORD
docker compose up --build
\`\`\`

The API is now listening on `http://localhost:8080`.

### Run locally

Requires Go 1.26+ and a running Postgres instance.

\`\`\`bash
export DATABASE_URL="postgres://postgres:<password>@localhost:5432/urlshortener?sslmode=disable"
# optional — omit to run without caching
export REDIS_URL="redis://localhost:6379/0"

go run .
\`\`\`

## Configuration

| Env var        | Required | Default                    | Description                                      |
|----------------|----------|-----------------------------|---------------------------------------------------|
| `DATABASE_URL` | yes      | —                           | Postgres connection string                        |
| `REDIS_URL`    | no       | unset (caching disabled)   | Redis connection string                            |
| `PORT`         | no       | `8080`                     | Port the server listens on                         |
| `BASE_URL`     | no       | `http://localhost:<PORT>`  | Prefix used when returning short URLs to callers   |
| `SCHEMA_PATH`  | no       | `storage/schema.sql`       | Path to the SQL schema applied on startup          |

## API

### `POST /shorten`

Form-encoded body:

| Field    | Required | Description                                      |
|----------|----------|---------------------------------------------------|
| `url`    | yes      | The URL to shorten (must be absolute `http(s)`)   |
| `alias`  | no       | Custom short code (1–32 base62 characters)        |
| `expiry` | no       | Go duration string, e.g. `24h`, `30m` (never expires if omitted) |

\`\`\`bash
curl -X POST http://localhost:8080/shorten \\
  -d "url=https://example.com/some/very/long/path" \\
  -d "alias=mylink" \\
  -d "expiry=24h"
\`\`\`

\`\`\`
Short URL: http://localhost:8080/mylink
\`\`\`

### `GET /{code}`

Redirects (`302`) to the original URL and increments its click count.
Returns `404` if the code doesn't exist, `410` if it has expired.

### `GET /urls`

Lists every shortened URL with its original URL and expiry status.

### `GET /urls/{code}`

Returns the original URL for a given short code.

### `DELETE /urls/{code}`

Deletes a shortened URL (and evicts it from cache, if enabled).

### `GET /health`

Health check — returns `ok`.

## Testing

\`\`\`bash
go test ./...
\`\`\`

Pure unit tests (`utils`) always run. Integration tests against Postgres
and Redis (`storage`, `cache`, `handlers`) are skipped automatically unless
`TEST_DATABASE_URL` / `TEST_REDIS_URL` are set, so `go test ./...` is safe
to run on a fresh clone with no infra configured.

## Project structure

\`\`\`
.
├── main.go              # entrypoint, config, graceful shutdown
├── handlers/             # HTTP handlers and routing
├── storage/              # Postgres access layer + schema
├── cache/                # Redis read-through cache
├── utils/                # short code generation, input validation
├── Dockerfile
└── docker-compose.yml
\`\`\`
