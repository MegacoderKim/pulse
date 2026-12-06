# CLI Reference (`cmd/pulse`)

Install or run the Pulse CLI directly from the repository:

```bash
go install ./cmd/pulse
# or run without installing:
go run ./cmd/pulse <command> [flags]
```

## `pulse new`

Scaffolds a ready-to-run Pulse application with embedded templates, typed inputs, HTMX OOB wiring, and single-VM Docker/Caddy packaging.

```bash
pulse new my-dashboard
cd my-dashboard
go mod tidy
pulse dev --addr :8080
```

Pick a focused starting architecture with `--template`:

```bash
pulse new incident-ops --template ops-console
pulse new revenue-model --template analytics
pulse new territory-map --template map
```

Full syntax:

```bash
pulse new <app-name> [--template starter|ops-console|analytics|map] [--module <go-module-path>] [--pulse-dir <local-pulse-repo>] [--pulse-version <vX.Y.Z>]
```

| Flag | Description |
|---|---|
| `--template` | Starter template: `starter` (default), `ops-console`, `analytics`, or `map` |
| `--module` | Custom Go module path (defaults to `<app-name>`) |
| `--pulse-dir` | Adds a local `replace` directive in `go.mod` pointing to a local checkout of Pulse |
| `--pulse-version` | Overrides the Pulse module version written to `go.mod` (defaults to the latest published release) |

### Available Templates

| Template | What It Scaffolds |
|---|---|
| `starter` | Minimal reactive compound-growth app with typed range sliders, OOB KPI cards, `/events` SSE, and single-VM packaging |
| `ops-console` | Internal operations queue with multi-filter table, RBAC-guarded actions (`operator` create/ack, `admin` resolve), live SSE cross-session sync, audit feed, and local-dev role switcher |
| `analytics` | Executive scenario dashboard with typed sliders, preset actions, bookmarkable URL state (`BookmarkURL`), and zero-JS SVG `charts.FanBand` + `charts.Donut` visualizations |
| `map` | Interactive vendored Leaflet 1.9.4 + OpenStreetMap JS-Island synced over hidden OOB payloads (`window.PulseIsland.mount`), selective city drill-down, Dark Mode tile filter, and strict nonce CSP |

Flags may be passed either before or after `<app-name>`.

## `pulse dev`

Watches `.go`, `.tmpl`, `.html`, `.css`, and `go.mod` files using a lightweight zero-dependency Go watcher:

```bash
pulse dev [--addr :8080] [--dir .] [--interval 500ms]
```

- Editing `.go` or `go.mod` rebuilds the binary cleanly and restarts it with `PULSE_DEV=1` (connected browsers automatically reload via `/_pulse/dev/reload` SSE).
- Editing `.tmpl` files is picked up immediately on refresh by `render.TemplateRenderer` (`Reload: true`).

## `pulse inspect`

Fetches `/_pulse/manifest` from a running Pulse app and displays its structure and reactive DAG.

```bash
pulse inspect [--url http://localhost:8080] [--format text|json|mermaid]
```

| Flag | Default | Description |
|---|---|---|
| `--url` | `http://localhost:8080` | Base URL of the running Pulse app |
| `--format` | `text` | Output format: `text`, `json`, or `mermaid` |

## `pulse mcp`

Starts a zero-dependency, read-only JSON-RPC 2.0 stdio MCP server exposing Pulse's introspection tools (`pulse.inspect_app`, `pulse.inspect_reactive_graph`, `pulse.list_routes`, `pulse.list_actions`, `pulse.explain_output`) against a running Pulse app.

```bash
pulse mcp [--url http://localhost:8080]
```

## `pulse version`

Prints the installed Pulse CLI version (`pulse v0.6.0`).
