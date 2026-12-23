# LLM Gateway (Go)

Go implementation of the LLM Gateway — same HTTP surface, same PostgreSQL
schema, drop-in replacement for the existing admin UI and LLM SDKs.

## Why

Go gives us a single statically-linked binary, native concurrency, and an
order-of-magnitude reduction in memory + cold-start.

## Tech stack

| Layer       | Choice                                                 |
|-------------|--------------------------------------------------------|
| Web         | [Gin](https://github.com/gin-gonic/gin)                |
| DB          | [pgx v5](https://github.com/jackc/pgx) (pgxpool)       |
| JWT         | [golang-jwt/jwt v5](https://github.com/golang-jwt/jwt) |
| Password    | pbkdf2:sha256:600000 (Werkzeug-compatible)             |
| Token est.  | [tiktoken-go](https://github.com/pkoukk/tiktoken-go)   |
| Logging     | `log/slog` (stdlib)                                    |
| Config      | env vars + .env (godotenv)                             |

## Layout

```
backend/
├── cmd/
│   └── gateway/         main HTTP server
├── internal/
│   ├── auth/            password + JWT + API key helpers
│   ├── config/          env loading
│   ├── db/              pgx pool + schema + CRUD
│   ├── handlers/        gin handlers (chat, anthropic, admin, auth, test)
│   ├── middleware/      auth + CORS
│   ├── models/          domain types
│   ├── proxy/           OpenAI / Anthropic forwarding + SSE
│   └── token/           tiktoken + usage normalization
├── Dockerfile
├── go.mod
└── README.md
```

## Quick start

```bash
# 1. Start PostgreSQL
cd ..
docker compose -f docker/docker-compose.db.yml up -d

# 2. Create / upgrade the schema (required; the server does not migrate on boot)
cd backend
cp -n .env.example .env
# Set JWT_SECRET_KEY and BOOTSTRAP_ROOT_PASSWORD in .env.
# Verify the local database target (port 35432 in the sample).
go run ./cmd/gateway migrate -status
go run ./cmd/gateway migrate

# 3. Start the Go server
go run ./cmd/gateway
```

`gateway migrate -status` prints the applied versions and any drift without
touching anything.

### Hot reload (local dev)

Install [Air](https://github.com/air-verse/air) once, then run it from
`backend/`. It watches `cmd/` and `internal/`, rebuilds on save, and
restarts the binary — kill with Ctrl-C.

```bash
go install github.com/air-verse/air@latest
export PATH=$PATH:$(go env GOPATH)/bin
cd backend
air
```

Config lives in [`.air.toml`](.air.toml). `tmp/` is excluded so SQL/test edits don't trigger a rebuild.

The server reads its config from env vars (or a local `.env`). The
relevant keys are:

| Var               | Default              |
|-------------------|----------------------|
| `PORT`            | `5002`               |
| `DB_HOST`         | `localhost`          |
| `DB_PORT`         | `5432`               |
| `DB_NAME`         | `llm_gateway`        |
| `DB_USER`         | `postgres`           |
| `DB_PASSWORD`     | `password`           |
| `DB_TIMEZONE`     | `Asia/Shanghai`      |
| `DB_CONNECT_TIMEOUT` | `60`              |
| `JWT_SECRET_KEY`  | Required, random, at least 32 bytes |
| `BOOTSTRAP_ROOT_PASSWORD` | Required only when the users table is empty |
| `LOG_LEVEL`       | `info`               |

Generate a separate JWT secret with `openssl rand -hex 32`. Set a unique
initial password for `root` with at least 12 bytes and no surrounding
whitespace. Remove the bootstrap setting after initialization. Existing
passwords remain unchanged. Change any legacy default password manually.

Before applying v5, stop older writers and back up the target database.
The migration permanently clears stored user API key plaintext. Keys
continue to authenticate by hash. New keys are displayed once at creation.

Use `gateway -healthcheck` to check HTTP and database readiness.
