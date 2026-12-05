# Architecture & ADR-001

Pulse uses an **onion-style core** with **hexagonal ports and adapters** at infrastructure boundaries—100% Go standard library in the root module, with optional database drivers isolated in submodules (`adapters/postgres`).

## System Layers

```mermaid
flowchart TB
  subgraph Edge["Adapters: HTTP, HTMX, Templates, Assets"]
    HTMX["htmx, render, sse, assets"]
  end
  subgraph AppPlane["Application Plane: app and agent"]
    App["App, Module, InputDef, Action, Runtime, Manifest, MCP"]
  end
  subgraph Core["Innermost Reactive Kernel: reactive"]
    Kernel["Graph, ReadCtx, Signal, Computed, Effect, Batch, Task"]
  end
  subgraph Ports["Infrastructure Ports: session, events, telemetry"]
    Store["SessionStore, MemoryBus, Prometheus Metrics"]
  end

  Edge --> AppPlane
  AppPlane --> Core
  AppPlane --> Ports
```

## Package Layout

```text
pulse/
├── reactive/          # Innermost reactive kernel (zero HTTP/HTML/session deps)
├── session/           # Serializable Snapshot Store + CASStore port, MemoryStore, FileStore, HMAC cookies
├── htmx/              # HTMX 2.0 request/response helpers (escaped WrapOOB, SafeRedirect, 422)
├── render/            # Application-owned html/template Renderer (embed.FS + bytes.Buffer)
├── app/               # Modules, typed InputDefs, Actions, per-session Runtime, OOB dispatch, Manifest, TestKit
├── assets/            # Embedded HTMX 2.0.4, Bulma 1.0.2, and Pulse Light/Dark theme CSS & JS
├── auth/oidc/         # Zero-dependency OIDC Authorization Code + PKCE S256 + JWKS provider
├── charts/            # Six dark-mode-aware server-rendered SVG charts
├── events/            # Pub/sub EventBus port + MemoryBus
├── sse/               # W3C Server-Sent Events Broker with client/topic caps
├── security/          # Nonce CSP headers and bounded token-bucket RateLimiter
├── telemetry/         # Prometheus /metrics collector and Observer hooks
├── agent/             # Read-only AI Agent policy, context compiler, and AuditLog
├── cmd/pulse/         # Developer CLI: pulse new, pulse dev, pulse inspect, pulse mcp, pulse version
├── adapters/postgres/ # Optional pgx/v5 submodule keeping root go.mod zero-dependency
└── examples/          # Unified Gallery Hub + 25 race-tested showcase apps
```

## Key Decisions (ADR-001)

1. **Unified input endpoint + HTMX OOB dispatch** — Forms and sliders never hardcode which outputs depend on them. They post to `POST /_pulse/input/{name}` with `hx-swap="none"`; the server computes the exact invalidated subgraph and returns all affected fragments via `hx-swap-oob="innerHTML"`.
2. **Explicit `*reactive.ReadCtx` instead of global stacks** — Go intentionally has no goroutine-local storage. Passing `*reactive.ReadCtx` (which embeds `context.Context`) into `Computed` and `Effect` functions guarantees zero cross-session races, cancellation support, and glitch-free diamond evaluation.
3. **Immutable `InputDef[T]` vs. per-session `Runtime`** — Applications declare typed input schemas once; `a.OnSession(func(rt *app.Runtime))` instantiates an isolated `reactive.Graph` per user session via `app.Bind(rt, def)`.
4. **Serializable `Snapshot` persistence** — `session.Store` persists only plain `map[string]any` input snapshots. Live reactive graphs (Go closures, memo caches) rehydrate deterministically from module definitions + snapshot on any replica.
5. **Zero-I/O `AppManifest`** — Rather than maintaining static YAML or executing live database/network queries during introspection, `App.Manifest` combines registered inputs, outputs, actions, static dependency links (`app.WithInputDeps`, `app.WithDeps`, `Graph.Link`), and read-only observed edges to expose the exact Mermaid DAG via `GET /_pulse/manifest` and `pulse inspect`.
6. **Production defaults built in** — Go stdlib `http.NewCrossOriginProtection()` CSRF protection, HTTP `422` field error swaps (preserving last valid signal values), buffered template execution (`bytes.Buffer`), `X-Request-ID`, `slog` logs, `/healthz`, and graceful `SIGINT`/`SIGTERM` shutdown.
