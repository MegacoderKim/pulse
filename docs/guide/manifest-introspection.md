# Manifest & AI Introspection

> *Pulse applications should be legible to both Go developers and AI agents.*

Every Pulse application can expose a machine-readable `AppManifest`—derived automatically from live Go declarations and a primed dry-run `Runtime`, with zero duplicate schema files to maintain.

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
