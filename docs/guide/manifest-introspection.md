# Manifest & AI Introspection

> *Pulse applications should be legible to both Go developers and AI agents.*

Every Pulse application can expose a machine-readable `AppManifest`—derived automatically from live Go declarations without running database queries or network calls, and with zero duplicate schema files to maintain.

## Keeping Database & Network I/O Outside Inspection

By default, `App.Manifest(ctx)`, `GET /_pulse/manifest`, and `pulse inspect` **never execute output callbacks**. Inspecting a connected dashboard backed by PostgreSQL or an upstream HTTP API triggers **zero database queries and zero outbound HTTP requests**.

To expose full input-to-output dependency lineage even before the first user visits the app, declare static dependencies when wiring your outputs or intermediate `Computed` nodes:

```go
a.OnSession(func(rt *app.Runtime) {
    sev := app.Bind(rt, InputSeverity)

    // Static dependency declaration: pulse inspect sees severity -> out:incident_table
    // without ever executing store.List(r, ...).
    rt.Output("incident_table", "incident_table", func(r *reactive.ReadCtx) (any, error) {
        return store.List(r, sev.Get(r))
    }, app.WithInputDeps(InputSeverity))
})
```

For multi-hop graphs with intermediate `reactive.Computed` nodes, link static edges explicitly with `rt.Graph.Link` and `app.WithDeps`:

```go
remoteModel := reactive.NewComputed(rt.Graph, "remote_query", func(r *reactive.ReadCtx) (Result, error) {
    return client.Fetch(r, region.Get(r))
})
rt.Graph.Link("region", "remote_query")
rt.Output("remote_table", "remote_table", func(r *reactive.ReadCtx) (any, error) {
    return remoteModel.Get(r)
}, app.WithDeps("remote_query"))
```

- **Live session edge reuse:** Once real user sessions have evaluated the graph, `App.Manifest` also merges observed dynamic edges from the active session graph read-only—still with zero extra I/O.
- **Pure in-memory opt-in:** Side-effect-free calculators can opt into dry-run evaluation with `Config.ManifestEvaluateOutputs: true` or per-output `app.WithPureManifestEval()`. Even when enabled, connectors can guard any I/O using `if app.IsInspecting(r) { return emptyState, nil }`.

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
