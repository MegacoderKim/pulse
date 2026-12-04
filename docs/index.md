# ⚡ Pulse

**Build live, reactive web apps and internal tools entirely in Go — one static binary, zero JavaScript build pipeline, and zero third-party Go dependencies.**

Declare typed inputs, compose memoized derived models, and bind server-rendered HTML outputs in idiomatic Go. When a user interacts with your UI, Pulse recalculates only the invalidated dependency subgraph in microseconds and streams surgical HTML fragment updates over standard HTTP via HTMX `hx-swap-oob`.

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

- [Why Pulse?](getting-started/why-pulse.md) — how Pulse replaces split SPA + API complexity with single-binary reactive Go.
- [Quick Start](getting-started/quickstart.md) — run the flagship dashboard or scaffold your own app in under 5 minutes.
- [Internal Tools & Capabilities](getting-started/building-internal-tools.md) — RBAC actions, SSE background tasks, namespaced modules, and durable sessions.
- [Examples Gallery](examples/gallery.md) — browse all 24 runnable apps in one binary (`make gallery`) or launch standalone examples locally.
- [Architecture & ADR-001](architecture/overview.md) — explore the hexagonal boundaries and reactive kernel design.
