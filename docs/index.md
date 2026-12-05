# ⚡ Pulse

**Turn Go into live dashboards, internal tools, and interactive microsites.**

Build fast, interactive web apps directly on top of your Go business logic — one static binary, zero JavaScript build pipeline, zero third-party Go dependencies, and zero vendor lock-in.

Internal dashboards, ops consoles, calculators, and microsites shouldn't wait on a separate frontend team, a throwaway API layer, or per-seat tool licenses. With Pulse, the engineers who already own your Go data and services ship interactive web apps directly — with live charts, role-based actions, company SSO, and real-time updates compiled into one self-contained binary.

!!! tip "Try All 25 Live Apps in Your Browser"
    Explore the live **Pulse Examples Gallery** at **[https://pulse-gallery.fly.dev](https://pulse-gallery.fly.dev)** — all 25 interactive dashboards, internal tools, maps, and microsites served from one zero-dependency Go binary.

---

## What Teams Build With Pulse

- **Internal Ops & Approval Consoles** — Incident triage, support desks, expense approvals, and admin workflows with audit logs, company SSO, and role checks built in.
- **Live Business Dashboards** — KPI trackers, revenue bridges, and interactive charts that respond smoothly as stakeholders slice filters.
- **Interactive Microsites & Calculators** — Pricing configurators, ROI estimators, experiment simulators, and multi-step onboarding flows on a shareable URL.
- **Self-Serve Data Portals** — Upload CSVs, filter and inspect live, and export clean reports without filing engineering tickets.

---

## Why Teams Choose Pulse

- **One binary, zero external Go deps** — Built 100% on the Go 1.25+ standard library (`net/http`, `html/template`, `embed.FS`, `log/slog`, `http.CrossOriginProtection`). HTMX 2.0.4, Bulma 1.0.2, and the Light/Dark theme embed right into your ~20 MB executable.
- **Microsecond, race-free reactivity (`reactive/`)** — Goroutine-safe `*reactive.ReadCtx` dependency tracking, glitch-free diamond memoization (`~2.6 µs/op`), cycle detection, atomic `Batch` updates, and cancellable `Task[T]` background jobs.
- **Surgical HTMX OOB updates (`app/`)** — Controls post to `/_pulse/input/{name}` and `/_pulse/action/{name}`; Pulse evaluates shared models once and streams only changed HTML regions back in a single response.
- **Request protection and metrics** — Pulse enables nonce-based CSP, CSRF protection, bounded session runtimes, and request body limits by default. Set `Config.RateLimiter` for rate limiting, supply `Config.Telemetry` to expose `/metrics`, and set `ActionDef.RequiredRole` on restricted actions.
- **Zero-JS interactive SVG charts (`charts/`)** — Six dark-mode-aware server-rendered SVG visualizations (Candlestick + SMA + Volume, Forecast Fan, 7×24 Heatmap, OLS Bubble Scatter, Waterfall, and Donut) with zero charting JS libraries.
- **Built for developers and AI agents (`agent/` + `pulse mcp`)** — Every app auto-generates a typed `AppManifest`, server-rendered SVG & Mermaid dependency graphs, millisecond browserless tests (`app.NewTestSession`), and a built-in stdio MCP server.

---

## How Pulse Works

```mermaid
flowchart LR
  Input(["Typed InputDef - POST /_pulse/input/name"]) --> Signal["Per-Session Signal"]
  Signal --> Computed["Memoized Computed - runs once per change"]
  Computed --> OutA["Output: kpi_cards - hx-swap-oob"]
  Computed --> OutB["Output: projection_chart - hx-swap-oob"]
  Computed --> OutC["Output: milestone_table - hx-swap-oob"]
```

---

## Next Steps

- [Why Pulse?](getting-started/why-pulse.md) — how Pulse lets Go teams ship dashboards, internal tools, and microsites without frontend sprawl or vendor lock-in.
- [Quick Start](getting-started/quickstart.md) — run the flagship dashboard or scaffold your own app in under 5 minutes.
- [Internal Tools & Capabilities](getting-started/building-internal-tools.md) — RBAC actions, SSE background tasks, namespaced modules, and durable sessions.
- [Examples Gallery](examples/gallery.md) — try all 25 apps live at [pulse-gallery.fly.dev](https://pulse-gallery.fly.dev) or run them locally in one binary (`make gallery`).
- [Architecture & ADR-001](architecture/overview.md) — explore the hexagonal boundaries and reactive kernel design.
