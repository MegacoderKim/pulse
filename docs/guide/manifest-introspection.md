# Manifest & AI Introspection

> *Pulse applications should be legible to both Go developers and AI agents.*

Every Pulse application can expose a machine-readable `AppManifest`—derived automatically from live Go declarations without running database queries or network calls, and with zero duplicate schema files to maintain.

## Keeping Database & Network I/O Outside Inspection

By default, `App.Manifest(ctx)`, `GET /_pulse/manifest`, and `pulse inspect` **never execute output callbacks**. Inspecting a connected dashboard backed by PostgreSQL or an upstream HTTP API triggers **zero database queries and zero outbound HTTP requests**.

### Separating Structural Registration from Live Initialization

Declare your inputs, computed nodes, and outputs structurally at `Mount` time via `a.RegisterInputs`, `a.RegisterComputed`, and `a.RegisterOutputs`, and place live connector setup and output bindings in `a.OnSessionInit`. `App.Manifest` and `pulse inspect` **never invoke `OnSessionInit` hooks**, and structural modules compose seamlessly alongside legacy `OnSession` modules in the same app:

```go
func (m *IncidentModule) Mount(a *app.App) error {
    a.RegisterInputs(InputSeverity)
    a.RegisterOutputs(
        app.OutputDef{ID: "incident_table", Template: "incident_table", Deps: []string{"severity"}},
        app.OutputDef{ID: "audit_feed", Template: "audit_feed"},
    )

    // Live connector/session setup & output wiring only run for real user sessions (never during inspection).
    a.OnSessionInit(func(rt *app.Runtime) {
        m.connector.WarmSession(rt.SessionID)
        sev := app.Bind(rt, InputSeverity)
        rt.Output("incident_table", "incident_table", func(r *reactive.ReadCtx) (any, error) {
            return m.store.List(r, sev.Get(r))
        }, app.WithInputDeps(InputSeverity))
    })
    return nil
}
```

> **Note for legacy `OnSession` hooks:** Output callbacks (`rt.Output`) never evaluate during inspection by default, **however** legacy `a.OnSession` hooks still execute during manifest discovery (with `rt.Inspecting() == true`) so modules that haven't adopted `RegisterOutputs` keep showing up in `AppManifest`. Do not perform database or network I/O directly inside an `OnSession` hook body—move live initialization into `a.OnSessionInit` (preferred) or guard it with `if !rt.Inspecting()`.

For multi-hop graphs with intermediate `reactive.Computed` nodes, `a.RegisterComputed` (or `rt.Graph.Link` + `app.WithDeps`) supports forward references regardless of declaration order:

```go
a.RegisterComputed("remote_query", "region")
a.RegisterOutputs(app.OutputDef{ID: "remote_table", Template: "remote_table", Deps: []string{"remote_query"}})
```

- **Live session edge reuse:** Once real user sessions have evaluated the graph, `App.Manifest` also merges observed dynamic edges from the active session graph read-only—still with zero extra I/O.
- **Pure in-memory opt-in:** Side-effect-free calculators can opt into dry-run evaluation with `Config.ManifestEvaluateOutputs: true` or per-output `app.WithPureManifestEval()`. Even when enabled, connectors can guard any I/O using `if app.IsInspecting(r) { return emptyState, nil }` or `if rt.Inspecting() { ... }`.

## What `AppManifest` Contains

Enable `EnableManifest: true` in `app.Config` (automatically on in `DevMode`) to serve `GET /_pulse/manifest`:

- **App identity & modules:** `name`, `version`, `description`, `modules`.
- **Typed inputs:** `name`, `label`, `kind`, `default`, and `constraints` (`min`, `max`, `step`, `options`).
- **Outputs:** `id`, `target_id`, `template`, `swap` strategy, and exact upstream `deps`.
- **Routes:** built-in Pulse routes plus any custom `App.Handle` routes.
- **Reactive Graph:** full `reactive.GraphSnapshot` (`nodes`, `edges`) and ready-to-render `mermaid` flowchart string.

## Inspecting via CLI

```bash
# Human-readable terminal summary
go run ./cmd/pulse inspect --url http://localhost:8080

# Raw JSON for AI agents & tooling
go run ./cmd/pulse inspect --url http://localhost:8080 --format json

# Mermaid diagram for docs & debugging
go run ./cmd/pulse inspect --url http://localhost:8080 --format mermaid
```

## Live Reactive Trace (`HX-Trigger`)

Every successful HTMX update emits a structured `HX-Trigger` JSON header:

```json
{
  "pulse:updated": {
    "epoch": 3,
    "changed_signals": ["horizon"],
    "invalidated_outputs": ["kpi_cards", "projection_chart", "milestone_table", "scenario_insight", "val_horizon"],
    "skipped_outputs": ["val_base_pop", "val_growth_rate", "val_net_migration"],
    "duration_us": 500
  }
}
```

Both developers and automated browser checks can observe exactly which outputs fired and which were skipped on every interaction.
