package main

import (
	"fmt"

	"github.com/harrisonkimani/pulse/app"
	"github.com/harrisonkimani/pulse/reactive"
)

// Typed input schema definitions (app-scoped; mutable signals are per-session).
var (
	InputBasePop      = app.FloatInput("base_pop", "Starting Population (M)", 56.4, app.FloatRange(1, 2000), app.FloatStep(0.5))
	InputGrowthRate   = app.FloatInput("growth_rate", "Annual Growth Rate (%)", 1.9, app.FloatRange(-3.0, 6.0), app.FloatStep(0.1))
	InputNetMigration = app.FloatInput("net_migration", "Net Migration (K/yr)", 15.0, app.FloatRange(-2000, 2000), app.FloatStep(5))
	InputHorizon      = app.IntInput("horizon", "Projection Horizon (Years)", 30, app.IntRange(5, 80))
	InputScenario     = app.SelectInput("scenario", "Demographic Scenario", "baseline", []string{
		"baseline",
		"demographic_dividend",
		"urban_acceleration",
		"aging_transition",
	})
)

// PopulationModule wires the demographic inputs, shared memoized projection
// computed node, and 8 granular reactive outputs (4 primary analytical views +
// 4 selective slider readout badges).
type PopulationModule struct{}

func (m *PopulationModule) Name() string { return "population" }

func (m *PopulationModule) Mount(a *app.App) error {
	a.RegisterInputs(
		InputBasePop,
		InputGrowthRate,
		InputNetMigration,
		InputHorizon,
		InputScenario,
	)

	a.OnSession(func(rt *app.Runtime) {
		basePop := app.Bind(rt, InputBasePop)
		growthRate := app.Bind(rt, InputGrowthRate)
		netMig := app.Bind(rt, InputNetMigration)
		horizon := app.Bind(rt, InputHorizon)
		scenario := app.Bind(rt, InputScenario)

		// Shared memoized projection computed node: evaluates ONCE per change
		// even though 4 downstream outputs consume it!
		projection := reactive.NewComputed(rt.Graph, "projection_model", func(r *reactive.ReadCtx) (ProjectionResult, error) {
			return CalculateProjection(
				basePop.Get(r),
				growthRate.Get(r),
				netMig.Get(r),
				horizon.Get(r),
				scenario.Get(r),
			), nil
		})

		// 4 analytical output regions driven by the shared projection model.
		rt.Output("kpi_cards", "kpi_cards", func(r *reactive.ReadCtx) (any, error) {
			p, err := projection.Get(r)
			return p.KPIs, err
		})
		rt.Output("projection_chart", "projection_chart", func(r *reactive.ReadCtx) (any, error) {
			p, err := projection.Get(r)
			return p.Chart, err
		})
		rt.Output("milestone_table", "milestone_table", func(r *reactive.ReadCtx) (any, error) {
			p, err := projection.Get(r)
			return p.Milestones, err
		})
		rt.Output("scenario_insight", "scenario_insight", func(r *reactive.ReadCtx) (any, error) {
			p, err := projection.Get(r)
			return p.Insight, err
		})

		// 4 granular control readouts — each depends ONLY on its own signal!
		// Dragging one slider updates ONLY its own readout + the 4 projection
		// panels, leaving the other 3 readouts completely untouched (skipped).
		rt.Output("val_base_pop", "control_value", func(r *reactive.ReadCtx) (any, error) {
			return fmt.Sprintf("%.1fM", basePop.Get(r)), nil
		})
		rt.Output("val_growth_rate", "control_value", func(r *reactive.ReadCtx) (any, error) {
			return fmt.Sprintf("%.1f%%", growthRate.Get(r)), nil
		})
		rt.Output("val_net_migration", "control_value", func(r *reactive.ReadCtx) (any, error) {
			return fmt.Sprintf("%+.0fK/yr", netMig.Get(r)), nil
		})
		rt.Output("val_horizon", "control_value", func(r *reactive.ReadCtx) (any, error) {
			return fmt.Sprintf("%d yrs", horizon.Get(r)), nil
		})
	})

	return nil
}
