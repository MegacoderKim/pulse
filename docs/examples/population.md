# Population Projection Example

The flagship example in `examples/population/` demonstrates every core Pulse capability in a single 14 MB zero-dependency executable.

## Reactive Graph

```mermaid
flowchart LR
  n_base_pop(["base_pop (signal)"]) --> n_projection_model["projection_model (computed)"]
  n_growth_rate(["growth_rate (signal)"]) --> n_projection_model
  n_net_migration(["net_migration (signal)"]) --> n_projection_model
  n_horizon(["horizon (signal)"]) --> n_projection_model
  n_scenario(["scenario (signal)"]) --> n_projection_model

  n_base_pop --> n_out_val_base_pop["out:val_base_pop"]
  n_growth_rate --> n_out_val_growth_rate["out:val_growth_rate"]
  n_net_migration --> n_out_val_net_migration["out:val_net_migration"]
  n_horizon --> n_out_val_horizon["out:val_horizon"]

  n_projection_model --> n_out_kpi_cards["out:kpi_cards"]
  n_projection_model --> n_out_projection_chart["out:projection_chart"]
  n_projection_model --> n_out_milestone_table["out:milestone_table"]
  n_projection_model --> n_out_scenario_insight["out:scenario_insight"]
```

## What It Demonstrates

- **Pure Go domain separation (`domain.go`):** `CalculateProjection` and `buildProjectionSVG` have zero HTTP or template dependencies and can be reused in CLIs or batch jobs.
- **Shared memoized intermediate (`module.go`):** `projection_model` computes once per interaction even though 4 analytical views consume it.
- **Selective invalidation:** Dragging `horizon` updates `val_horizon` + the 4 projection views while skipping `val_base_pop`, `val_growth_rate`, and `val_net_migration`.
- **Zero JS charting libraries:** The responsive trajectory chart (solid scenario curve, area gradient, dashed baseline reference curve, milestone markers, endpoint callout) is pure server-rendered SVG.
- **Live introspection:** Click **Manifest JSON** in the navbar or expand **Reactive Dependency Graph** in the sidebar to view the live Mermaid graph.

## Run It

```bash
go run ./examples/population --dev --addr :8080
```
