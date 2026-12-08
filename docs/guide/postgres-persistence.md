# PostgreSQL Persistence (`adapters/postgres`)

Pulse keeps its **core framework module (`go.mod`) 100% Go standard library**. Database drivers live in optional modules—starting with `adapters/postgres` powered by `pgx/v5/stdlib`—while the Incident Console's SQL store (`examples/incident-console/store`) uses only Go's standard `database/sql` package.

---

## Architecture

- **`examples/incident-console/store` (zero external deps):**
  - Defines `store.Repository` (`Init`, `List`, `UpdateStatusWithAudit`, `ListAudit`, `Close`).
  - `store.MemoryStore` runs out of the box for local development.
  - `store.SQLStore` wraps a shared `*sql.DB` pool (`store.ConfigurePool`), runs parameterized PostgreSQL queries (`$1`, `$2`, `$3`), honors the caller's request `context.Context`, clamps page size (`MaxPageSize = 50`) while supporting arbitrarily deep page numbers, and commits incident updates + audit log rows in **one SQL transaction** (`BeginTx` / `Commit` / `Rollback`).
- **`adapters/postgres` (optional Go module):**
  - Imports `github.com/jackc/pgx/v5/stdlib` so the root `github.com/MegacoderKim/pulse` module stays zero-dependency.
  - Exposes `postgres.Open`, `postgres.OpenWithSchema`, `postgres.OpenIncidentStore`, and `postgres.OpenIncidentStoreWithSchema` plus a runnable `cmd/incident-console` binary.
  - **Coordinated versioning:** `adapters/postgres/go.mod` targets the coordinated root release (`v0.7.0`) containing `examples/incident-console/store` and `console`. Always tag `v0.7.0` and `adapters/postgres/v0.7.0` together so downstream consumers resolve cleanly without `replace` directives (verified in CI).

---

## Security, Authentication & Trusted Proxy Boundary

- **Loopback by default:** Both `examples/incident-console` and `adapters/postgres/cmd/incident-console` bind `127.0.0.1:8083` by default (`examples/incident-console` refuses non-loopback `--addr` values unless `PULSE_ALLOW_NON_LOOPBACK_DEMO=1` is set), and `docker-compose.yml` binds both `incident-console` (`127.0.0.1:8083:8080`) and `incident-console-pg` (`127.0.0.1:8086:8083`) to host loopback by default (`PULSE_DEMO_BIND_HOST` opt-in).
- **Explicit signing secret:** `adapters/postgres/cmd/incident-console` requires a deployment-specific `PULSE_COOKIE_SECRET` (at least 32 bytes) and rejects empty or placeholder values (`replace-with*`, `change-me*`) at startup. In `docker-compose.yml`, the variable uses optional interpolation so the default profile (the six zero-dependency examples) continues to work with `PULSE_COOKIE_SECRET` unset, while `incident-console-pg` refuses to start unless a valid secret is supplied.
- **Verified principal enforced on all application routes:** Demo role switching is disabled by default (`AllowDemoAuth: false`). In shared deployments (`AllowDemoAuth: false`), Pulse sets `app.Config.RequireAuth = true`, rejecting anonymous requests to `/`, `/_pulse/input/*`, `/_pulse/inputs`, `/_pulse/action/*`, `/_pulse/reset`, `/_pulse/manifest`, `/metrics`, and custom routes with **HTTP `401 Unauthorized`** before creating a session or querying PostgreSQL. Only `/healthz` (liveness/readiness probes) and `/_pulse/assets/` (static assets) remain anonymously reachable.
- **Trusted proxy boundary (critical):** When using `--auth-user-header` / `PULSE_AUTH_USER_HEADER` and `--auth-roles-header` / `PULSE_AUTH_ROLES_HEADER` behind an SSO reverse proxy (such as oauth2-proxy, Envoy, Caddy, or Nginx):
  1. **Never expose the Pulse binary directly** to untrusted networks—bind it to loopback (`127.0.0.1:8083`) or a private VPC/pod network reachable **only** by the reverse proxy (using mTLS or network policies on shared hosts).
  2. **Strip and overwrite identity headers at the proxy edge** on every incoming client request so clients cannot spoof `X-Forwarded-User` or `X-Forwarded-Roles`.
  3. **Use least-privilege default roles:** If the roles header is empty or omitted for an authenticated user, the console assigns `viewer` (read-only) and denies `ack_incident` (`operator`) and `resolve_incident` (`admin`) with **HTTP `403 Forbidden`**.
  4. **Prefer native OIDC / SAML brokering when available:** Instead of relying on trusted proxy headers, you can configure Pulse's built-in [OIDC Login (`auth/oidc`)](oidc-auth.md) or [SAML 2.0 via Keycloak](saml-keycloak.md). `adapters/postgres/cmd/incident-console` automatically wires the shared `session.Store` into `oidc.Config.SessionStore` so OIDC session TTLs and logout revocations take effect across replicas.

---

## Multi-Session Live Updates & Manual Refresh

- Each browser session keeps its own memoized reactive runtime and independent severity filter / pagination state.
- **Live SSE updates (`/events`):** When Operator A acknowledges or resolves an incident, Pulse publishes a monotonic revision event (`event: incident_changed`) over the authenticated SSE stream (`/events`). Open browser sessions automatically invoke `POST /_pulse/action/refresh_incidents` inside their own session, updating `#incident_table` and `#audit_feed` while preserving each operator's selected filter and RBAC scope.
- **Reconnect catch-up (`Last-Event-ID`):** If a browser disconnects while another operator commits an update, reconnecting to `/events` with `Last-Event-ID` immediately triggers a catch-up `incident_changed` event so the browser fetches the latest committed state without manual reload.
- **Manual Refresh (`↻ Refresh`) & Retry:** Operators can also click **Refresh** at any time; if a read fails, an inline error alert with a **Retry** button is rendered.
- **Browser reload (`GET /`):** Full-page reloads invalidate cached session outputs so a reloaded browser immediately sees committed updates and audit entries from PostgreSQL.

---

## Run Locally with Docker Compose (Loopback Demo)

Generate a fresh signing key and launch PostgreSQL 17 + the Incident Console bound strictly to `127.0.0.1:8086`:

```bash
export PULSE_COOKIE_SECRET="$(openssl rand -hex 32)"
docker compose --profile postgres up --build
```

Open `http://127.0.0.1:8086`. Acknowledge or resolve an incident, restart the container (`docker compose --profile postgres restart incident-console-pg`), and refresh the browser—both the updated incident status/owner and its committed audit entry survive the restart.

---

## Run Against an Existing PostgreSQL Database

Local loopback development (explicit demo role switcher opt-in):

```bash
export DATABASE_URL="postgres://pulse:pulse@127.0.0.1:5432/pulse?sslmode=disable"
export PULSE_COOKIE_SECRET="$(openssl rand -hex 32)"

cd adapters/postgres
go run ./cmd/incident-console --addr 127.0.0.1:8083 --init-db --allow-demo-auth
```

Shared deployment behind an authenticating reverse proxy (demo auth disabled):

```bash
export DATABASE_URL="postgres://pulse:<strong-password>@db.internal:5432/pulse?sslmode=require"
export PULSE_COOKIE_SECRET="$(openssl rand -hex 32)"
export PULSE_AUTH_USER_HEADER="X-Forwarded-User"
export PULSE_AUTH_ROLES_HEADER="X-Forwarded-Roles"

# Bind on loopback (same-host reverse proxy) or a private network interface reachable ONLY by the proxy:
./incident-console --addr 127.0.0.1:8083 --init-db --data /var/lib/pulse/sessions
```

---

## Run PostgreSQL Integration Tests Safely

Unit tests for `SQLStore` (transactional commit, rollback, pagination, and context cancellation) run automatically in `go test -race ./...` using an in-process transactional `database/sql/driver`.

To run the full integration suite against PostgreSQL, point `PULSE_TEST_POSTGRES_DSN` at a **dedicated test database** (`pulse_test`, separate from your app database `pulse`). As an extra safety net, the integration suite never creates or modifies tables in `public`; each cycle allocates two isolated temporary schemas (`pulse_test_<random>` — a working schema and a sibling sentinel schema), verifies zero cross-schema leakage, checks every `DROP SCHEMA ... CASCADE` cleanup error while the admin pool remains open, runs twice back-to-back, and asserts that no temporary schemas remain and `public` tables are strictly unchanged:

```bash
createdb pulse_test
cd adapters/postgres
PULSE_TEST_POSTGRES_DSN="postgres://pulse:pulse@127.0.0.1:5432/pulse_test?sslmode=disable" \
  go test -race -v ./...
```
