# PostgreSQL Persistence (`adapters/postgres`)

Pulse keeps its **core framework module (`go.mod`) 100% Go standard library**. Database drivers live in optional modules—starting with `adapters/postgres` powered by `pgx/v5/stdlib`—while the Incident Console's SQL store (`examples/incident-console/store`) uses only Go's standard `database/sql` package.

---

## Architecture

- **`examples/incident-console/store` (zero external deps):**
  - Defines `store.Repository` (`Init`, `List`, `UpdateStatusWithAudit`, `ListAudit`, `Close`).
  - `store.MemoryStore` runs out of the box for local development.
  - `store.SQLStore` wraps a shared `*sql.DB` pool (`store.ConfigurePool`), runs parameterized PostgreSQL queries (`$1`, `$2`, `$3`), honors the caller's request `context.Context`, clamps pagination (`MaxPageSize = 50`), and commits incident updates + audit log rows in **one SQL transaction** (`BeginTx` / `Commit` / `Rollback`).
- **`adapters/postgres` (optional Go module):**
  - Imports `github.com/jackc/pgx/v5/stdlib` so the root `github.com/MegacoderKim/pulse` module stays zero-dependency.
  - Exposes `postgres.Open(ctx, dsn)` and `postgres.OpenIncidentStore(ctx, dsn, initSchema)` plus a ready-to-run `cmd/incident-console` binary.

---

## Run Locally with Docker Compose

Launch PostgreSQL 17 and the PostgreSQL-backed Incident Console together using the optional `postgres` profile:

```bash
docker compose --profile postgres up --build
```

Open `http://localhost:8086`. Acknowledge or resolve an incident, restart the container (`docker compose --profile postgres restart incident-console-pg`), and refresh the browser—both the updated incident status/owner and its committed audit entry survive the restart.

---

## Run Against an Existing PostgreSQL Database

```bash
export DATABASE_URL="postgres://pulse:pulse@localhost:5432/pulse?sslmode=disable"
export PULSE_COOKIE_SECRET="$(openssl rand -hex 32)"

cd adapters/postgres
go run ./cmd/incident-console --addr :8083 --init-db
```

---

## Run PostgreSQL Integration Tests

Unit tests for `SQLStore` (transactional commit, rollback, pagination, and context cancellation) run automatically in `go test -race ./...` using an in-process transactional `database/sql/driver`.

To run the full integration suite against a live PostgreSQL server (also run automatically on every PR in CI via `postgres:17-alpine`):

```bash
cd adapters/postgres
PULSE_TEST_POSTGRES_DSN="postgres://pulse:pulse@127.0.0.1:5432/pulse?sslmode=disable" \
  go test -race -v ./...
```
