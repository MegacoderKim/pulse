# Why Pulse?

**Turn Go into live dashboards, internal tools, and interactive microsites — one static binary, zero JavaScript build pipeline, and zero vendor lock-in.**

---

## The Problem Pulse Solves

Internal dashboards, ops consoles, calculators, and team microsites shouldn't wait on a separate frontend team, a throwaway API layer, or per-seat low-code licenses. Yet most teams still get stuck choosing between **two awkward worlds**:

1. Maintaining a Go backend where the real domain logic, databases, auth, and gRPC/SQL clients already live — then bolting on a separate JavaScript/TypeScript frontend, bundler, client state store, and custom JSON API just to wire sliders, filters, tables, and buttons back to Go.
2. Putting critical internal workflows inside hosted drag-and-drop tools with per-seat pricing, logic trapped outside Git and CI, and painful limits the moment requirements outgrow templates.

Every small product request turns into either a multi-layer chore across two languages and deployment pipelines, or another brittle tool outside engineering's normal workflow.

---

## The Pulse Approach: Reactive Go, Delivered Over Plain HTTP

Pulse eliminates the split. You declare **typed inputs**, compose **memoized computed models**, and bind **HTML outputs** directly in Go:

- When a user drags a slider, edits a filter, or triggers an action, HTMX sends a single lightweight HTTP request.
- Pulse's goroutine-safe reactive kernel recalculates **only the invalidated dependency subgraph** (in microseconds) and memoizes shared intermediate models so expensive computations run once.
- Pulse streams **only the changed HTML regions** back in one response using `hx-swap-oob` — keeping first paint instant and browser payloads tiny.
- Everything — Go code, HTML templates, Bulma CSS, HTMX 2.0, and SVG charts — compiles into **one ~20 MB static executable** with zero external Go dependencies.

---

## How Pulse Compares to Common Approaches

| Approach | Where It Shines | Where Internal Teams Hit Friction |
|---|---|---|
| **Scripting & Notebook App Tools** | Rapid data prototypes | Hard to connect directly to Go services, enforce enterprise RBAC/SSO, or ship a single hardened binary |
| **Hosted Low-Code Builders** | Quick drag-and-drop CRUD screens | Per-seat pricing, logic trapped outside Git/CI, and friction when workflows outgrow templates |
| **Split Frontend + API Stack** | Bespoke consumer products | Heavy tax for internal tools & microsites — two languages, two pipelines, and constant API glue |
| **Pulse (Pure Go)** | **Live dashboards, internal tools & microsites** | **Plain Git-tracked Go, instant interactive UI, built-in OIDC/SAML & RBAC, and one static binary you own** |

### Under the Hood: Split Stack vs. Pulse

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

## What Teams Ship With Pulse

Pulse shines wherever teams want fast, trustworthy interactive apps on top of Go without the frontend tax:

- **Internal Ops & Approval Consoles** — Incident triage, support desks, expense approvals, feature flags, and audit logs with built-in company SSO and RBAC guards.
- **Live Business Dashboards** — Executive KPI trackers, revenue bridges, and multi-chart SVG studios (Candlestick, Forecast Fan, Heatmaps, Waterfalls, Scatter, Donut) with selective recomputation and Light/Dark mode.
- **Interactive Microsites & Calculators** — Pricing configurators, ROI estimators, A/B power simulators, onboarding wizards, and Monte Carlo background jobs streaming live progress over Server-Sent Events (SSE).
- **Self-Serve Data Portals** — Multipart CSV uploads, instant search/filter/sort tables, clean exports, and shareable URL-bookmarked views without filing engineering tickets.
- **AI-Assisted Rapid Delivery** — Self-describing runtime manifests (`/_pulse/manifest`) and a built-in stdio MCP server (`pulse mcp`) let developers and AI agents inspect and evolve apps safely.

---

## Next Steps

- **Live Showcase:** [https://pulse-gallery.fly.dev](https://pulse-gallery.fly.dev) — try all 25 interactive dashboards, internal tools, maps, and microsites live in your browser.
- [Examples Gallery](../examples/gallery.md) — browse the full catalog or run all 25 apps locally in one binary (`make gallery`).
- [Internal Tools & Capabilities](building-internal-tools.md) — see how Pulse handles RBAC actions, background SSE tasks, multi-app mounting, and persistence.
- [Security Hardening](../guide/security.md) — review Pulse's defense-in-depth defaults.
