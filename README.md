# ⚡ Pulse

[![CI](https://github.com/MegacoderKim/pulse/actions/workflows/ci.yml/badge.svg)](https://github.com/MegacoderKim/pulse/actions/workflows/ci.yml)
[![Security](https://github.com/MegacoderKim/pulse/actions/workflows/security.yml/badge.svg)](https://github.com/MegacoderKim/pulse/actions/workflows/security.yml)
[![Docs](https://github.com/MegacoderKim/pulse/actions/workflows/docs.yml/badge.svg)](https://megacoderkim.github.io/pulse/)
[![Go Reference](https://pkg.go.dev/badge/github.com/MegacoderKim/pulse.svg)](https://pkg.go.dev/github.com/MegacoderKim/pulse)
[![License: MIT](https://img.shields.io/badge/License-MIT-indigo.svg)](LICENSE)

**Turn Go into live dashboards, internal tools, and interactive microsites.**

Build fast, interactive web apps directly on top of your Go business logic — one static binary, zero JavaScript build pipeline, zero third-party Go dependencies, and zero vendor lock-in.

Internal dashboards, ops consoles, calculators, and team microsites shouldn't wait on a separate frontend codebase, a throwaway API layer, or per-seat tool licenses. With Pulse, the engineers who already own your Go data and services ship interactive web apps directly — with live charts, role-based workflows, company SSO, and real-time updates streamed surgically over plain HTTP via HTMX `hx-swap-oob`.

🚀 **Live Showcase (25 Interactive Apps):** [https://pulse-gallery.fly.dev](https://pulse-gallery.fly.dev)  
📖 **Documentation:** [https://megacoderkim.github.io/pulse/](https://megacoderkim.github.io/pulse/)

---

## Walkthrough: Run the Deployable Incident Ops Console

Go from a fresh checkout to a running, role-guarded internal operations console in under a minute — then connect it to PostgreSQL, company OIDC sign-in, and a single HTTPS VM with zero rewrite.

### 1. Start the Console

```bash
git clone https://github.com/MegacoderKim/pulse.git
cd pulse
go run ./examples/incident-console --dev
```

Open **`http://127.0.0.1:8083`**. The local development binary binds loopback by default and mounts an explicit demo role switcher (`viewer`, `operator`, `admin`) so you can exercise every RBAC guard immediately. In shared deployments (`adapters/postgres/cmd/incident-console`), the demo switcher is disabled and users authenticate via [OIDC login](docs/guide/oidc-auth.md).

### 2. Sign In & Verify Role Enforcement

- Switch to **`viewer (read-only)`** (or sign in via `/auth/login` with a group mapped to `viewer`) and click **Ack** on `INC-101` — Pulse rejects the action with **HTTP `403 Forbidden`** and renders a toast inside `#pulse-toast`.
- Switch to **`operator (can ack)`** (or sign in via `/auth/login` with a group mapped to `operator`) so you are authorized to acknowledge incidents.

### 3. Filter Incidents (`SEV-1`)

Select **`SEV-1`** in the severity dropdown (`POST /_pulse/input/severity`):

- Pulse updates only the `severity` reactive signal in your session's DAG.
- Only **`#incident_table`** (`<div id="incident_table" hx-swap-oob="innerHTML">`) is recomputed and streamed back — showing only `SEV-1` incidents (`INC-101`, `INC-104`).
- **`#audit_feed`**, **`#us_east__budget`**, and **`#eu_west__budget`** have zero dependency on `severity`, so Pulse skips re-evaluating and re-rendering them completely.

### 4. Acknowledge an Incident & See Which HTML Fragments Update

Click **Ack** on **`INC-101`** (`POST /_pulse/action/ack_incident`):

1. Pulse verifies your `Principal` carries the `operator` role, atomically updates `INC-101` (`status: open → acked`, `owner: <your name>`) **and** records an `incident.acked` audit row in one transaction, and calls `ac.Refresh("incident_table", "audit_feed")`.
2. In a single HTTP `200` response, Pulse streams back **exactly three surgical out-of-band HTML fragments** (leaving the rest of the page and both SLA widgets untouched):

```html
<!-- 1. Updated incident row: INC-101 now shows status "acked" and your operator name -->
<div id="incident_table" hx-swap-oob="innerHTML">...</div>

<!-- 2. Prepended committed audit entry: [incident.acked] <operator> acknowledged INC-101 -->
<div id="audit_feed" hx-swap-oob="innerHTML">...</div>

<!-- 3. Confirmation banner -->
<div id="pulse-toast" hx-swap-oob="innerHTML">Acknowledged INC-101</div>
```

3. Open a second browser session and click **↻ Refresh** (`POST /_pulse/action/refresh_incidents`) — the second operator immediately sees the new owner, status, and audit entry while preserving their own selected severity filter.

### Deploy It to Production

- **PostgreSQL persistence (transactional incidents + audit log):** [docs/guide/postgres-persistence.md](docs/guide/postgres-persistence.md) (`adapters/postgres`)
- **Company OIDC login & explicit role mapping (`viewer` / `operator` / `admin`):** [docs/guide/oidc-auth.md](docs/guide/oidc-auth.md) (`auth/oidc`)
- **Enterprise SAML 2.0 brokering via Keycloak:** [docs/guide/saml-keycloak.md](docs/guide/saml-keycloak.md) (`deploy/keycloak`)
- **Single-VM HTTPS deployment (Hetzner + Docker Compose + Caddy):** [docs/guide/docker-deployment.md](docs/guide/docker-deployment.md)

---

## Highlights

- **Zero external Go dependencies** — root `go.mod` is 100% Go 1.25+ stdlib (`net/http`, `html/template`, `embed.FS`, `log/slog`, `http.CrossOriginProtection`, `crypto/rsa`, `crypto/ecdsa`). Optional database drivers live in isolated submodules (`adapters/postgres`).
- **Glitch-free, race-checked reactive kernel (`reactive/`)** — explicit `*reactive.ReadCtx` dependency tracking, `2.6 µs/op` diamond recomputes, cycle detection, atomic `Batch`, non-blocking `Task[T]`, and server-rendered DAG `Graph.SVG()`.
- **Reactive Graph → HTMX OOB bridge (`app/`)** — unified `POST /_pulse/input/{name}` & `POST /_pulse/action/{name}` endpoints, HTTP `422` field validation, RBAC role guards, `RequireAuth`, namespaced modules, and URL query bookmarking.
- **Built-in OIDC + infrastructure ports** — zero-dependency PKCE S256 / JWKS `auth/oidc`, `events.Bus`, `sse.Broker` live streaming, durable `session.FileStore` + TTL `MemoryStore`, and Prometheus `/metrics` telemetry.
- **Zero-I/O AI- & developer-legible introspection (`agent/` + `pulse mcp`)** — automatic `AppManifest`, Mermaid DAG, `pulse inspect` free of DB/HTTP queries, and a built-in stdio MCP server.
- **Browserless deterministic testing (`app.NewTestSession`)** — test reactive transitions and rendered HTML fragments in milliseconds without launching a browser.

---

## Minimal Example

```go
var (
	InputRate  = app.FloatInput("rate", "Growth Rate (%)", 4.2, app.FloatRange(0, 20))
	InputYears = app.IntInput("years", "Horizon (Years)", 10, app.IntRange(1, 50))
)

a.RegisterInputs(InputRate, InputYears)
a.OnSession(func(rt *app.Runtime) {
	rate := app.Bind(rt, InputRate)
	years := app.Bind(rt, InputYears)

	// Shared memoized model — computes once per change across all downstream outputs
	model := reactive.NewComputed(rt.Graph, "projection", func(r *reactive.ReadCtx) (Result, error) {
		return Calculate(rate.Get(r), years.Get(r)), nil
	})

	rt.Output("kpi_cards", "kpi_cards", func(r *reactive.ReadCtx) (any, error) {
		return model.Get(r)
	})
	rt.Output("chart", "chart", func(r *reactive.ReadCtx) (any, error) {
		return model.Get(r)
	})
})
```

---

## Scaffold a New App & Deploy to a Single VM

```bash
go install github.com/MegacoderKim/pulse/cmd/pulse@latest

pulse new my-dashboard
cd my-dashboard
go mod tidy
pulse dev --addr :8080

# Inspect the reactive DAG in a second terminal (zero DB/HTTP queries):
pulse inspect --url http://localhost:8080 --format mermaid
pulse mcp --url http://localhost:8080
```

Every `pulse new` project also includes a production `Dockerfile`, `docker-compose.yml`, `Caddyfile`, and `.env.example` ready for [single-VM HTTPS deployment](docs/guide/docker-deployment.md).

---

## Explore All 25 Interactive Examples

Try all **25 live showcase apps** right now at **[https://pulse-gallery.fly.dev](https://pulse-gallery.fly.dev)**, or launch the unified **Examples Gallery Hub** locally — a single zero-dependency Go binary mounting every app under `/demos/<slug>/` with instant search, category tabs, Light/Dark mode, and manifest links:

```bash
# Browse all 25 live examples on http://localhost:8090
go run ./examples/gallery
# or: make gallery
```

| Category | Count | Highlights |
|---|---:|---|
| **Start Simple & Core** | 6 | `hello-histogram`, `reactive-lab` (diamond DAG + `Batch` + `Effect`), `inputs-cookbook` (all 5 types + 422 + `BookmarkURL`), `htmx-patterns`, `layouts-theming`, `composable-modules` |
| **Platform Extensions** | 7 | `events-workspace` (`events.Bus`), `security-hardening` (`RateLimiter` 429 + CSP), `oidc-rbac-playground` (live loopback PKCE S256 + RS256 JWKS), `session-cas-replicas` (`CASStore`), `telemetry-monitor` (`/metrics` + SSE), `agent-mcp-workbench` (MCP + `AuditLog`), `http-webhook-connector` (REST retries + HMAC webhooks) |
| **Real-World Business Apps** | 6 | `incident-console`, `expense-approvals` (RBAC + CSV), `support-desk` (ticketing + SSE), `inventory-invoicing` (CRUD + print invoice), `onboarding-wizard` (4-step validation), `multi-app` |
| **Analytics & Visualization** | 6 | `charts-studio` (6 zero-JS SVG charts), `regional-revenue-map` (vendored Leaflet + OpenStreetMap pan/zoom), `population`, `ab-test-simulator` (power calculator + `FanBand`), `csv-explorer` (multipart upload), `task-stream` (`reactive.Task[T]` + SSE) |

See the full [Examples Gallery](docs/examples/gallery.md) for standalone commands (`go run ./examples/<slug>`), ports, and Docker Compose profiles (`make examples` / `docker compose up --build`).

---

## Testing & Benchmarks

```bash
make test    # go test -race -timeout=60s -cover ./...
make bench   # BenchmarkDiamondRecompute-8 (~2.6 µs/op on Apple M3)
make docs    # mkdocs serve (http://127.0.0.1:8000)
```

---

## Contributing

All changes to `main` go through a focused Pull Request (one change per PR) verified by CI (`go test -race`, `mkdocs build --strict`, `PostgreSQL Persistence Integration`, `Keycloak SAML Broker Compose E2E`, `govulncheck`, and `gosec`). See [CONTRIBUTING.md](CONTRIBUTING.md) for the full branch & PR workflow.

---

## License

[MIT](LICENSE)
