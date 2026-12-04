# Why Pulse?

**Build live, reactive web apps and internal tools entirely in Go — one static binary, zero JavaScript build pipeline, and zero third-party Go dependencies.**

---

## The Problem Pulse Solves

Most teams building internal consoles, analytics dashboards, calculators, or operational portals end up maintaining **two separate worlds**:

1. A Go backend where the real domain logic, databases, auth, and gRPC/SQL clients already live.
2. A sprawling JavaScript/TypeScript frontend with hundreds of `npm` packages, a bundler, client state stores, CORS configuration, and a custom JSON API layer — just to wire sliders, filters, tables, and buttons back to Go.

Every small feature turns into a multi-layer chore across two languages, two test runners, and two deployment pipelines.

---

## The Pulse Approach: Reactive Go, Delivered Over Plain HTTP

Pulse eliminates the split. You declare **typed inputs**, compose **memoized computed models**, and bind **HTML outputs** directly in Go:

- When a user drags a slider, edits a filter, or triggers an action, HTMX sends a single lightweight HTTP request.
- Pulse's goroutine-safe reactive kernel recalculates **only the invalidated dependency subgraph** (in microseconds) and memoizes shared intermediate models so expensive computations run once.
- Pulse streams **only the changed HTML regions** back in one response using `hx-swap-oob` — keeping first paint instant and browser payloads tiny.
- Everything — Go code, HTML templates, Bulma CSS, HTMX 2.0, and SVG charts — compiles into **one ~20 MB static executable** with zero external Go dependencies.

---

## Traditional Split Stack vs. Pulse

| Dimension | Traditional Split SPA + API | Pulse (Pure Go + HTMX) |
|---|---|---|
| **Languages & Tooling** | Go + TypeScript + Node.js + bundler + API schema glue | **Go only** (`go build`, standard `html/template`) |
| **State Synchronization** | Manual REST/GraphQL endpoints + client caches + stale UI bugs | **Automatic server-side reactive DAG** with surgical OOB swaps |
| **Dependency Footprint** | Hundreds of transitive `npm` and backend modules | **Zero external Go dependencies** (100% Go stdlib) |
| **Security Posture** | Client-side XSS exposure + manual CORS/header wiring | **Strict nonce-based CSP, CSRF protection, and body caps by default, with optional rate limiting** |
| **Deployment** | CDN build + API container + reverse-proxy coordination | **Single static binary** (`embed.FS`), ~20 MB Alpine container |
| **Testing** | Slow browser E2E suites + mocked API fixtures | **Millisecond browserless tests** (`app.NewTestSession` + `go test -race`) |
| **AI & Team Legibility** | Scattered state across frontend and backend repos | **Plain Git-tracked `.go`/`.tmpl` files + auto-derived `AppManifest`, SVG/Mermaid DAG, and MCP server** |

---

## Built for Real Production Workloads

Pulse shines wherever Go teams want fast, trustworthy interactive software without the frontend tax:

- **Internal Operations Consoles** — Incident triage, feature flags, approval workflows, and audit logs with built-in RBAC guards.
- **Executive & Product Analytics Dashboards** — Multi-chart SVG studios (Candlestick, Forecast Fan, Heatmaps, Waterfalls, Scatter, Donut) with selective subgraph recomputation and Light/Dark mode.
- **Interactive Simulations & Calculators** — Capacity planners, pricing configurators, and Monte Carlo background jobs streaming live progress over Server-Sent Events (SSE).
- **Data Explorers & Admin Portals** — Multipart CSV uploads, instant search/filter/sort tables, and shareable URL-bookmarked views.
- **AI-Assisted Rapid Delivery** — Self-describing runtime manifests (`/_pulse/manifest`) and a built-in stdio MCP server (`pulse mcp`) let developers and AI agents inspect and evolve apps safely.

---

## Next Steps

- [Examples Gallery](../examples/gallery.md) — run all six interactive examples locally with `make examples`.
- [Internal Tools & Capabilities](building-internal-tools.md) — see how Pulse handles RBAC actions, background SSE tasks, multi-app mounting, and persistence.
- [Security Hardening](../guide/security.md) — review Pulse's defense-in-depth defaults.
