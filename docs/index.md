# ⚡ Pulse

**Go-native reactive web apps with server-rendered HTML, HTMX, and Bulma — compiled into a single zero-dependency binary.**

Pulse adapts the reactive application model pioneered by [Shiny](https://shiny.posit.co/py/)—declare typed inputs, derive memoized computed values, and re-render only invalidated outputs—to idiomatic Go and standard HTTP.

## Why Pulse?

- **Zero external Go dependencies** — built entirely on the Go 1.25+ standard library (`net/http`, `html/template`, `embed.FS`, `log/slog`, `http.CrossOriginProtection`).
- **Explicit, race-free reactivity (`reactive/`)** — goroutine-safe `*reactive.ReadCtx` dependency tracking, glitch-free diamond memoization (`2.6 µs/op`), cycle detection, cancellation, atomic `Batch` transactions, and non-blocking `Task[T]` jobs.
- **Reactive Graph → HTMX OOB bridge (`app/`)** — inputs post to `/_pulse/input/{name}`; Pulse computes shared intermediates once and streams **only invalidated output regions** back in one HTTP response via `hx-swap-oob`.
- **Single-binary offline deployment (`assets/`)** — HTMX 2.0.4, Bulma 1.0.2, and the Pulse CSS theme embed directly into your Go executable.
- **Legible to developers and AI agents** — every Pulse app automatically derives a typed `AppManifest` and Mermaid dependency DAG (`GET /_pulse/manifest` and `pulse inspect`).
- **Browserless unit testing (`app.NewTestSession`)** — test full reactive updates and rendered HTML fragments in milliseconds without launching a server or browser.

## Minimal Mental Model

```mermaid
flowchart LR
  Input(["Typed InputDef[T]<br/>(POST /_pulse/input/{name})"]) --> Signal["Per-Session Signal[T]"]
  Signal --> Computed["Memoized Computed[T]<br/>(runs once per change)"]
  Computed --> OutA["Output: #kpi_cards<br/>(hx-swap-oob)"]
  Computed --> OutB["Output: #projection_chart<br/>(hx-swap-oob)"]
  Computed --> OutC["Output: #milestone_table<br/>(hx-swap-oob)"]
```

## Next Steps

- [Quick Start](getting-started/quickstart.md) — run the flagship dashboard or scaffold your own app in under 5 minutes.
- [Architecture & ADR-001](architecture/overview.md) — understand the Onion/Hexagonal boundaries and core design decisions.
- [Reactive Kernel](guide/reactive-kernel.md) — deep dive into `Graph`, `ReadCtx`, `Signal[T]`, `Computed[T]`, `Effect`, `Batch`, and `Task[T]`.
- [Pulse vs. Shiny](getting-started/pulse-vs-shiny.md) — when to pick Pulse and when Shiny is the better fit.
