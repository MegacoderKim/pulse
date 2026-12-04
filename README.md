# ⚡ Pulse

[![CI](https://github.com/MegacoderKim/pulse/actions/workflows/ci.yml/badge.svg)](https://github.com/MegacoderKim/pulse/actions/workflows/ci.yml)
[![Security](https://github.com/MegacoderKim/pulse/actions/workflows/security.yml/badge.svg)](https://github.com/MegacoderKim/pulse/actions/workflows/security.yml)
[![Docs](https://github.com/MegacoderKim/pulse/actions/workflows/docs.yml/badge.svg)](https://megacoderkim.github.io/pulse/)
[![Go Reference](https://pkg.go.dev/badge/github.com/MegacoderKim/pulse.svg)](https://pkg.go.dev/github.com/MegacoderKim/pulse)
[![License: MIT](https://img.shields.io/badge/License-MIT-indigo.svg)](LICENSE)

**Build live, reactive web apps and internal tools entirely in Go — one static binary, zero JavaScript build pipeline, and zero third-party Go dependencies.**

Declare typed inputs, compose memoized derived models, and bind server-rendered HTML outputs directly in idiomatic Go. When a user moves a slider, filters a table, or triggers a role-guarded action, Pulse recalculates **only the invalidated dependency subgraph** in microseconds and streams surgical HTML fragment updates over standard HTTP using HTMX `hx-swap-oob`.

📖 **Documentation:** [https://megacoderkim.github.io/pulse/](https://megacoderkim.github.io/pulse/)

---

## Highlights

- **Zero external Go dependencies** — 100% Go 1.25+ stdlib (`net/http`, `html/template`, `embed.FS`, `log/slog`, `http.CrossOriginProtection`).
- **Glitch-free, race-checked reactive kernel (`reactive/`)** — explicit `*reactive.ReadCtx` dependency tracking, `2.6 µs/op` diamond recomputes, cycle detection, atomic `Batch`, non-blocking `Task[T]`, and server-rendered DAG `Graph.SVG()`.
- **Reactive Graph → HTMX OOB bridge (`app/`)** — unified `POST /_pulse/input/{name}` & `POST /_pulse/action/{name}` endpoints, HTTP `422` field validation, RBAC role guards, namespaced modules, and URL query bookmarking.
- **Full RFC-001 infrastructure ports** — `events.Bus`, `sse.Broker` live streaming, durable `session.FileStore` + TTL `MemoryStore`, and Prometheus `/metrics` telemetry.
- **AI- & developer-legible introspection (`agent/` + `pulse mcp`)** — automatic `AppManifest`, Mermaid DAG, `pulse inspect`, and a built-in zero-dependency stdio MCP server.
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

## Run All 6 Examples Locally (No Docker)

```bash
git clone https://github.com/MegacoderKim/pulse.git
cd pulse

# Launch all 6 examples at once (Ctrl-C stops all of them cleanly)
make examples
# or directly: ./scripts/run-examples.sh
```

| # | Example | Local URL | Capabilities Showcased |
|---:|---|---|---|
| 1 | **Population Projection** | `http://localhost:8080` | Memoized SVG chart, 8 selective OOB outputs, dark mode, live trace & DAG SVG |
| 2 | **SSE Background Task Runner** | `http://localhost:8081` | Non-blocking `reactive.Task[T]` Monte Carlo simulation + live SSE progress |
| 3 | **CSV Data Explorer** | `http://localhost:8082` | Multipart CSV upload Action, live filter/sort table, category bars |
| 4 | **Incident Ops Console** | `http://localhost:8083` | Role-guarded RBAC Actions, `events.Bus` audit log, `app.Namespace` SLA cards |
| 5 | **Multi-App Suite** | `http://localhost:8084` | `/pricing/` & `/capacity/` multi-mount, durable `FileStore`, URL bookmarks, `/metrics` |
| 6 | **Charts Studio** | `http://localhost:8085` | 6 complex SVG charts (Candlestick+SMA+Volume, Forecast Fan, 7×24 Heatmap, OLS Bubble Scatter, Waterfall, Donut) + Dark Mode |

Or run a single example directly:

```bash
go run ./examples/population --dev
```

Or run everything with Docker:

```bash
docker compose up --build
```

---

## Install CLI & Inspect Any Running App

```bash
go install github.com/MegacoderKim/pulse/cmd/pulse@latest

pulse new my-dashboard
cd my-dashboard
go mod tidy
pulse dev --addr :8080

# In a second terminal:
pulse inspect --url http://localhost:8080 --format mermaid
pulse mcp --url http://localhost:8080
```

---

## Testing & Benchmarks

```bash
make test    # go test -race -timeout=30s -cover ./...
make bench   # BenchmarkDiamondRecompute-8 (~2.6 µs/op on Apple M3)
make docs    # mkdocs serve (http://127.0.0.1:8000)
```

---

## Contributing

All changes to `main` go through a focused Pull Request (one change per PR) verified by CI (`go test -race`, `mkdocs build --strict`, `govulncheck`, and `gosec`). See [CONTRIBUTING.md](CONTRIBUTING.md) for the full branch & PR workflow.

---

## License

[MIT](LICENSE)
