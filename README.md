# ⚡ Pulse

**Go-native reactive web apps with server-rendered HTML, HTMX, and Bulma — shipped as a single zero-dependency binary.**

Pulse adapts the reactive programming model made famous by [Shiny](https://shiny.posit.co/py/) (declare typed inputs → derive memoized computed values → re-render only affected outputs) to Go's strengths:

- **Zero external Go dependencies** — pure Go standard library (`net/http`, `html/template`, `embed.FS`, `log/slog`, `http.CrossOriginProtection`).
- **Goroutine-safe, glitch-free reactive kernel** (`reactive/`) — explicit `*reactive.ReadCtx` dependency tracking (no global/thread-local magic), diamond memoization, cycle detection, context cancellation, and non-blocking `Task[T]` support.
- **Reactive Graph → HTMX OOB bridge** (`app/`) — inputs post to `/_pulse/input/{name}`; Pulse computes only the dirty subgraph and streams every invalidated output region back in **one HTTP response** via `hx-swap-oob`.
- **Single-binary offline deployment** — HTMX 2.0, Bulma 1.0, and the Pulse theme CSS are embedded directly into `assets/`.
- **AI- and developer-legible introspection** — every Pulse app automatically derives a typed `AppManifest` + Mermaid reactive DAG (`GET /_pulse/manifest` & `pulse inspect`).
- **Browserless deterministic testing** — test reactive transitions and rendered HTML fragments in milliseconds via `app.NewTestSession`.

---

## Quick Start

### 1. Run the Population Projection flagship example

```bash
go run ./examples/population --dev
```

Open `http://localhost:8080`, drag any slider or switch demographic scenarios, and watch the top-right **Reactive Trace** badge show exactly which outputs recomputed, which were skipped, and the server latency in microseconds.

### 2. Inspect the live app manifest & reactive DAG

```bash
go run ./cmd/pulse inspect --url http://localhost:8080
go run ./cmd/pulse inspect --url http://localhost:8080 --format mermaid
```

### 3. Scaffold a new Pulse app

```bash
go run ./cmd/pulse new my-dashboard --pulse-dir .
cd my-dashboard && go run . --dev
```

### 4. Run all tests & race detector + benchmarks

```bash
go test -race ./...
go test -bench=. ./reactive/...
```

---

## Architecture

```text
pulse/
├── reactive/    # Innermost reactive kernel (zero HTTP/HTML/session deps)
├── session/     # Serializable Snapshot store port, MemoryStore TTL adapter, HMAC cookies
├── htmx/        # HTMX 2.0 request/response helpers (OOB, HX-Redirect, 422 validation)
├── render/      # Application-owned html/template renderer (embed.FS + buffered writes)
├── app/         # Modules, typed InputDefs, per-session Runtime, OOB dispatch, Manifest, TestKit
├── assets/      # Embedded HTMX 2.0 + Bulma 1.0 + Pulse theme CSS
├── cmd/pulse/   # Developer CLI: pulse new, pulse dev, pulse inspect
└── examples/
    └── population/  # Interactive Population Projection dashboard with server-rendered SVG chart
```

### Key Architectural Decisions

1. **Explicit `*reactive.ReadCtx` instead of global observer stacks:** Go intentionally omits goroutine-local storage. Passing `*reactive.ReadCtx` (which embeds `context.Context`) into `Computed` and `Effect` callbacks keeps dependency tracking 100% race-free across concurrent sessions while respecting request cancellation.
2. **Serializable state snapshots vs. live reactive graphs:** `session.Store` only persists plain JSON-serializable input snapshots (`map[string]any`). Live reactive graphs (Go closures, memo caches) are deterministically rehydrated from module definitions + snapshot, keeping Redis/Postgres scaling straightforward.
3. **Application-owned templates with buffered writes:** Following the Alex Edwards Go+HTMX pattern, apps own `base.tmpl`, `pages/*.tmpl`, and `partials/*.tmpl`. Every render executes into a `bytes.Buffer` before writing HTTP headers so template failures never produce truncated 200 OK HTML.

---

## Pulse vs. Shiny: Tradeoffs

| Dimension | Pulse (Go + HTMX) | Shiny (Python / R) |
|---|---|---|
| **Best fit** | Go internal tools, ops dashboards, workflow apps, existing Go backends | Python/R data science, pandas/Polars, Plotly, Jupyter/Quarto workflows |
| **Deployment** | One static binary with embedded assets | Python/R runtime, virtualenv/container, ASGI server |
| **Transport (v1)** | Standard HTTP + HTMX `hx-swap-oob` fragments | Persistent WebSocket session protocol |
| **Frontend stack** | Server-rendered HTML, Bulma CSS, zero JS build step | Shiny JS runtime + Bootstrap/bslib widgets |
| **Testing** | Browserless `app.NewTestSession` + `go test -race` | pytest + Playwright |
