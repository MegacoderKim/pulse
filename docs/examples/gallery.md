# Examples Gallery

Pulse ships with **25 complete, race-tested example applications** plus an interactive **Unified Gallery Hub** (`examples/gallery`) that mounts every single example inside one zero-dependency Go binary — all with built-in **Light/Dark mode** and live `/_pulse/manifest` introspection.

!!! tip "Try All 25 Examples Live in Your Browser"
    Explore the hosted showcase at **[https://pulse-gallery.fly.dev](https://pulse-gallery.fly.dev)** — running all 25 interactive apps from a single ~10 MB container (wakes in ~1 second if idle).

## Launch All 25 Examples in One Binary

```bash
go run ./examples/gallery
# or: make gallery
```

Open **`http://localhost:8090`** to browse all 25 live apps by category, search by capability (`OIDC`, `SSE`, `CAS`, `chart`, `map`, `RBAC`, `wizard`), inspect live manifests, and launch any demo under `/demos/<slug>/`. Every example can also be run standalone via `go run ./examples/<slug>`.

---

## 1. Start Simple & Core Mechanics (6 Examples)

| Example | Standalone Port | Run Standalone | Capabilities Showcased |
|---|---:|---|---|
| **Hello Histogram** (`examples/hello-histogram`) | `:8101` | `go run ./examples/hello-histogram` | Minimal 60-second starter: 1 slider + 1 dataset selector driving a memoized server-rendered SVG histogram |
| **Reactive Kernel Lab** (`examples/reactive-lab`) | `:8102` | `go run ./examples/reactive-lab` | Glitch-free diamond DAG, atomic `reactive.Batch`, `NewSignalWithEqual` bucket deduplication, `reactive.Effect` trace, live `Graph.SVG()` + `Graph.Mermaid()` |
| **Inputs & Validation Cookbook** (`examples/inputs-cookbook`) | `:8103` | `go run ./examples/inputs-cookbook` | All 5 typed inputs (`Int`, `Float`, `String` + custom Go regex validator, `Bool`, `Select`), HTTP 422 inline validation, `/_pulse/inputs` batch presets, `BookmarkURL` |
| **HTMX Patterns Cookbook** (`examples/htmx-patterns`) | `:8104` | `go run ./examples/htmx-patterns` | Cascading provider→region controls, inline table row editing (`outerHTML` + 422 validation), server-rendered modal dialogs, `htmx.TriggerJSON` toasts, `HX-Reswap: beforeend` |
| **Layouts & Theming Gallery** (`examples/layouts-theming`) | `:8105` | `go run ./examples/layouts-theming` | Switchable Sidebar / Top-Nav / Split-Pane shells, 4 CSS accent palettes across Light & Dark mode, tabs/accordions, custom `render.TemplateRenderer` `FuncMap` |
| **Composable Namespaced Modules** (`examples/composable-modules`) | `:8106` | `go run ./examples/composable-modules` | Mounting one reusable `app.Module` 3× (`us_east`, `eu_west`, `ap_tokyo`) via `app.Namespace` with zero signal/DOM collisions and isolated subgraph updates |

---

## 2. Platform Extensions Showcase (7 Examples)

| Example | Standalone Port | Run Standalone | Extension & Capabilities Showcased |
|---|---:|---|---|
| **Event-Driven Modular Workspace** (`examples/events-workspace`) | `:8111` | `go run ./examples/events-workspace` | 3 decoupled `app.Module`s (`order-intake` → `risk-scorer` → `ledger-audit`) collaborating strictly via `events.MemoryBus` topics & wildcard `"*"` |
| **Security & Rate-Limit Inspector** (`examples/security-hardening`) | `:8112` | `go run ./examples/security-hardening` | Live `security.RateLimiter` token-bucket meter (`429 Too Many Requests` + `Retry-After`), rotating 128-bit CSP nonces (`NonceFromContext`), `HeadersMiddleware` |
| **OIDC & RBAC Playground** (`examples/oidc-rbac-playground`) | `:8113` | `go run ./examples/oidc-rbac-playground` | Complete 3-legged `auth/oidc` (Authorization Code + PKCE S256 + JWKS RS256) with an embedded loopback RSA-2048 IdP, live `GroupRoleMap` tester, 403 RBAC guards, `RotateSession`, revocable logout |
| **Multi-Replica Session CAS** (`examples/session-cas-replicas`) | `:8114` | `go run ./examples/session-cas-replicas` | Two simulated replicas sharing one `session.FileStore` (`session.CASStore`) + HMAC `CookieCodec`, monotonic `Snapshot.Version`, and `ErrVersionConflict` optimistic merge-and-retry |
| **Observability & Telemetry Monitor** (`examples/telemetry-monitor`) | `:8115` | `go run ./examples/telemetry-monitor` | `telemetry.Collector`, custom `telemetry.Observer` span/flush ring buffer, live SSE Go runtime stream, and embedded Prometheus `/metrics` exposition |
| **AI Agent & MCP Workbench** (`examples/agent-mcp-workbench`) | `:8116` | `go run ./examples/agent-mcp-workbench` | `App.Manifest` explorer, `agent.CompileContext` token-budgeted prompt compiler, `agent.Registry` policy gating (`ReadOnlyPolicy` vs write), live `agent.AuditLog` |
| **HTTP/JSON & Webhook Connector** (`examples/http-webhook-connector`) | `:8117` | `go run ./examples/http-webhook-connector` | Stdlib `net/http` JSON REST client with fault injection (healthy / flaky auto-retry / down error boundary) + `HandlePublic` HMAC-SHA256 webhook receiver over SSE |

---

## 3. Real-World Business Apps (6 Examples)

| Example | Standalone Port | Run Standalone | Capabilities Showcased |
|---|---:|---|---|
| **Incident Ops Console** (`examples/incident-console`) | `:8083` | `go run ./examples/incident-console --dev` | Flagship ops console: role-guarded RBAC Actions, transactional audit trail, live cross-session SSE, namespaced SLA cards, Memory/HTTP/PostgreSQL stores |
| **Expense Approval Workflow** (`examples/expense-approvals`) | `:8121` | `go run ./examples/expense-approvals` | Itemized expense submission, Employee/Manager RBAC approvals (403 enforcement), `charts.Donut` spend chart, `events.Bus` audit feed, `/export.csv` download |
| **Customer Support Helpdesk** (`examples/support-desk`) | `:8122` | `go run ./examples/support-desk` | Multi-role ticketing (Customer / Agent / Admin), SLA badges, status transitions, threaded replies, live cross-tab SSE sync |
| **Inventory & Invoice Portal** (`examples/inventory-invoicing`) | `:8123` | `go run ./examples/inventory-invoicing` | Warehouse SKU CRUD with low-stock alerts, reactive line-item invoice builder (tax & discount sliders), print/PDF-ready HTML invoice (`/invoice/print`), CSV export |
| **Multi-Step Onboarding Wizard** (`examples/onboarding-wizard`) | `:8124` | `go run ./examples/onboarding-wizard` | 4-step server-validated provisioning flow, progress stepper, Back/Next session-persisted navigation, confirmation receipt |
| **Multi-App Suite** (`examples/multi-app`) | `:8084` | `go run ./examples/multi-app --dev` | Two independent Pulse apps mounted under `/pricing/` & `/capacity/`, durable `session.FileStore`, URL query bookmarking, shared `/metrics` |

---

## 4. Analytics & Data Visualization (6 Examples)

| Example | Standalone Port | Run Standalone | Capabilities Showcased |
|---|---:|---|---|
| **Charts Studio** (`examples/charts-studio`) | `:8085` | `go run ./examples/charts-studio --dev` | All 6 zero-JS SVG charts (`Candlestick`, `FanBand`, `Heatmap`, `BubbleScatter`, `Waterfall`, `Donut`) across 3 disjoint reactive subgraphs |
| **Regional Revenue & Growth Map** (`examples/regional-revenue-map`) | `:8126` | `go run ./examples/regional-revenue-map` | Interactive vendored Leaflet 1.9.4 + OpenStreetMap pan/zoom map with Light/Dark mode bridged via OOB JSON payload, scenario sliders, selective drill-down KPIs, `charts.Donut` |
| **Population Projection** (`examples/population`) | `:8080` | `go run ./examples/population --dev` | 5 typed inputs, memoized `projection_model`, 8 selective OOB outputs, SVG comparison chart, live trace pill & DAG SVG |
| **A/B Experiment & Power Simulator** (`examples/ab-test-simulator`) | `:8125` | `go run ./examples/ab-test-simulator` | Two-proportion statistical sample-size & runtime calculator with 12-week cumulative revenue uncertainty fan (`charts.FanBand`), `charts.Donut`, `BookmarkURL` |
| **CSV Data Explorer** (`examples/csv-explorer`) | `:8082` | `go run ./examples/csv-explorer --dev` | Multipart `.csv` file upload Action (`MaxBodyBytes`), instant search/category/min-amount/sort filters, KPIs, progress bars, bookmarkable URL state |
| **SSE Background Task Runner** (`examples/task-stream`) | `:8081` | `go run ./examples/task-stream --dev` | Non-blocking `reactive.Task[T]` Monte Carlo simulation, live SSE progress bars via `sse.Broker`, Start/Cancel Actions, histogram SVG |

---

## Run Every Example Test Suite

```bash
go test -race -timeout=60s -v ./examples/...
```

## Launch Classic 6 Examples on Separate Ports or via Docker

```bash
# Classic 6 examples on loopback ports 127.0.0.1:8080-8085 (set PULSE_EXAMPLES_BIND_HOST to override):
make examples

# Or via Docker Compose (incident-console binds 127.0.0.1:8083 by default; set PULSE_DEMO_BIND_HOST to override):
docker compose up --build
```

See the [Docker & Deployment Guide](../guide/docker-deployment.md) for production builds, persistent volumes, single-VM HTTPS, and [one-command Fly.io showcase deploys](../guide/docker-deployment.md#deploy-to-flyio) (keeping personal Fly config gitignored).
