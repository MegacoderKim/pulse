# Pulse & Anvil: What to Borrow (and What to Skip)

[Anvil](https://anvil.works/) proved that full-stack internal tools and line-of-business apps don't need a sprawling SPA build pipeline. While Anvil targets Python with a hosted visual designer, several of its architectural ideas translate cleanly into idiomatic Go for Pulse.

## Patterns Borrowed from Anvil

| Anvil Concept | Pulse Equivalent | Why It Fits Go + HTMX |
|---|---|---|
| **Server Callables** (`@anvil.server.callable`) | **`app.ActionDef`** (`POST /_pulse/action/{name}`) | Reactive inputs work great for sliders and filters, but internal tools also need imperative business actions (`ack_incident`, `upload_csv`, `start_simulation`). Pulse Actions enforce role guards, run Go logic, emit `events.Bus` notifications, refresh affected outputs via OOB swaps, and show Bulma toasts. |
| **Background Tasks** (`@anvil.server.background_task`) | **`reactive.Task[T]` + `sse.Broker`** | Long-running simulations, exports, or API calls run outside the reactive flush, support cancellation, and stream live HTML progress frames to the browser over pure Server-Sent Events. |
| **Built-in Auth & Role Guards** | **`app.Principal` + `Authenticator` + `RequiredRole`** | Pluggable request authentication attaches typed roles to `context.Context`. Both routes (`app.RequireRole`) and server actions (`ActionDef.RequiredRole`) reject unauthorized callers cleanly with `401`/`403`. |
| **Layouts & Repeating Panels** | **Shared `base.tmpl` + `app.Namespace` + OOB tables** | Application-owned `html/template` base shells plus `app.Namespace` let you compose reusable widgets (like multi-region SLA cards) and reactive CRUD/triage tables with zero ID collisions. |
| **Zero-Friction Persistence** | **`session.FileStore` + clean `session.Store` port** | Atomic JSON file storage survives container restarts out of the box, while keeping the exact same `Store` interface ready for Redis or Postgres in scaled deployments. |
| **Anvil Uplink (Roadmap P2)** | **Remote Worker Adapter (`pulse uplink`)** | Anvil's Uplink lets private/local scripts register callable functions into a web app. Pulse's `Action` + `EventBus` ports leave a clean seam for a future mTLS/HTTP2 remote Go/Python worker bridge. |

## Patterns Deliberately Skipped

- **No proprietary drag-and-drop IDE lock-in:** Pulse apps remain plain Git-tracked `.go` and `.tmpl` files so code reviews, refactoring, linters, and AI coding agents work natively.
- **No client-side language runtime (Skulpt/Pyodide):** Pulse keeps browser payloads tiny (embedded HTMX + Bulma + server-rendered HTML/SVG) with instant first paint.
