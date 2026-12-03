# Pulse vs. Shiny

Pulse draws direct inspiration from [Shiny for Python](https://shiny.posit.co/py/) and Shiny for R, bringing reactive server-driven UIs into the Go ecosystem. It is **not** meant to replace Shiny for Python data science—each tool shines in a different environment.

## Tradeoff Matrix

| Dimension | Pulse (Go + HTMX) | Shiny (Python / R) |
|---|---|---|
| **Primary audience** | Go backend, product, platform, and infrastructure engineers | Data scientists and analysts working in Python or R |
| **Ecosystem fit** | Direct in-process calls to Go services, gRPC clients, SQL/Go domain packages | Native pandas, Polars, scikit-learn, PyTorch, Plotly, Altair, ggplot2 |
| **Deployment model** | Single static executable (`embed.FS` assets, zero runtime deps) | Python/R runtime, virtualenv/container, ASGI/Uvicorn or Shiny Server |
| **Transport (v1)** | Standard HTTP + HTMX `hx-swap-oob` partial fragments | Persistent WebSocket session protocol |
| **Frontend stack** | Application-owned `html/template`, Bulma CSS, server-rendered SVG | Shiny JS client runtime, Bootstrap/bslib, HTML widgets |
| **Dependency tracking** | Explicit `*reactive.ReadCtx` (race-free across goroutines, honors `context.Context`) | Implicit `contextvars` / R reactive context |
| **Testing** | Browserless `app.NewTestSession` + `go test -race` | `pytest` + Playwright |
| **AI-native tooling** | Built-in `AppManifest` + Mermaid DAG (`/_pulse/manifest`, `pulse inspect`) | Agent skills & documentation |

## When to Choose Pulse

- Your domain logic, auth, and services already live in Go and you don't want to stand up a separate SPA or Python service.
- You want a **single binary** with predictable memory, `slog` logs, `/healthz`, graceful shutdown, and zero JS build tooling.
- You want inspectable HTML fragments and explicit, race-checked dependency graphs.

## When to Choose Shiny

- Your workflow depends heavily on Python/R data frames, Jupyter/Quarto notebooks, or interactive Python charting libraries (Plotly, Bokeh, Vega).
- You need rich bidirectional WebSocket widgets or browser-only WebAssembly export (Shinylive) out of the box.
