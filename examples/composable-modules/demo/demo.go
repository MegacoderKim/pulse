// Package demo implements Composable Namespaced Modules demonstrating how a
// single reusable app.Module backed by app.Namespace can be mounted three times
// (us_east, eu_west, ap_tokyo) inside one Pulse application with zero input,
// computed-node, or DOM target ID collisions.
package demo

import (
	"embed"
	"fmt"
	"io/fs"

	"github.com/MegacoderKim/pulse/app"
	"github.com/MegacoderKim/pulse/examples/internal/demokit"
	"github.com/MegacoderKim/pulse/reactive"
)

//go:embed templates/*
var embeddedTemplates embed.FS

// Demo returns the gallery metadata and constructor for Composable Modules.
func Demo() demokit.Demo {
	return demokit.Demo{
		Slug:        "composable-modules",
		Title:       "Composable Namespaced Modules",
		Category:    demokit.CategoryStartSimple,
		Tagline:     "Mount one reusable app.Module 3× via app.Namespace with zero signal or DOM collisions.",
		Description: "Write a self-contained region capacity module once using app.NewNamespace, mount it three times (US East, EU West, AP Tokyo), and aggregate all three into a live global rollup while keeping each subgraph isolated.",
		DefaultPort: 8106,
		Badges:      []string{"app.Module", "app.Namespace", "Subgraph Isolation", "Rollup"},
		SourcePath:  "examples/composable-modules",
		Build:       Build,
	}
}

type regionSummary struct {
	Code        string
	Label       string
	RPS         int
	ErrorPct    float64
	Tier        string
	Replicas    int
	MonthlyCost float64
	Healthy     bool
}

// RegionModule is a reusable Pulse Module mounted once per geographic region.
type RegionModule struct {
	Code       string
	Label      string
	NS         app.Namespace
	DefaultRPS int
	DefaultErr float64
	BasePath   string

	rpsIn  *app.InputDef[int]
	errIn  *app.InputDef[float64]
	tierIn *app.InputDef[string]
}

// Name returns the unique module name registered in App.Manifest.
func (m *RegionModule) Name() string { return "region:" + m.Code }

// Mount registers namespaced inputs, outputs, and reactive bindings for this region.
func (m *RegionModule) Mount(a *app.App) error {
	m.rpsIn = m.NS.IntInput("rps", m.Label+" RPS", m.DefaultRPS, app.IntRange(100, 20000))
	m.errIn = m.NS.FloatInput("err_pct", m.Label+" Error %", m.DefaultErr, app.FloatRange(0, 15), app.FloatStep(0.1))
	m.tierIn = m.NS.SelectInput("tier", m.Label+" Tier", "standard", []string{"economy", "standard", "dedicated"})

	a.RegisterInputs(m.rpsIn, m.errIn, m.tierIn)
	a.RegisterOutputs(app.OutputDef{
		ID:       m.NS.Key("card"),
		TargetID: m.NS.Key("card"),
		Template: "region_card",
		Deps:     []string{m.rpsIn.Name(), m.errIn.Name(), m.tierIn.Name()},
	})

	a.OnSession(func(rt *app.Runtime) {
		rps := app.Bind(rt, m.rpsIn)
		errPct := app.Bind(rt, m.errIn)
		tier := app.Bind(rt, m.tierIn)

		m.NS.Output(rt, "card", "region_card", func(r *reactive.ReadCtx) (any, error) {
			return m.compute(rps.Get(r), errPct.Get(r), tier.Get(r)), nil
		}, app.WithInputDeps(m.rpsIn, m.errIn, m.tierIn))
	})
	return nil
}

func (m *RegionModule) compute(rps int, errPct float64, tier string) regionSummary {
	capPerNode := 1200
	costPerNode := 65.0
	switch tier {
	case "economy":
		capPerNode = 800
		costPerNode = 38.0
	case "dedicated":
		capPerNode = 2200
		costPerNode = 135.0
	}
	replicas := (rps + capPerNode - 1) / capPerNode
	if replicas < 2 {
		replicas = 2
	}
	return regionSummary{
		Code:        m.Code,
		Label:       m.Label,
		RPS:         rps,
		ErrorPct:    errPct,
		Tier:        tier,
		Replicas:    replicas,
		MonthlyCost: float64(replicas) * costPerNode,
		Healthy:     errPct < 1.5,
	}
}

// Build constructs the Composable Namespaced Modules Pulse application.
func Build(opts demokit.Options) (*demokit.Instance, error) {
	sub, err := fs.Sub(embeddedTemplates, "templates")
	if err != nil {
		return nil, err
	}
	renderer, err := demokit.NewRenderer(sub, opts.DevMode, nil)
	if err != nil {
		return nil, err
	}

	basePath := demokit.NormalizeBasePath(opts.BasePath)
	a := app.New(app.Config{
		Name:           "Composable Namespaced Modules",
		Version:        "0.5.0",
		Description:    "Three independent instances of one reusable app.Module isolated via app.Namespace.",
		BasePath:       basePath,
		Renderer:       renderer,
		CookieCodec:    demokit.CookieCodec("composable-modules", basePath),
		DevMode:        opts.DevMode,
		EnableManifest: true,
		BookmarkURL:    true,
	})

	modules := []*RegionModule{
		{Code: "us_east", Label: "US East (Virginia)", NS: app.NewNamespace("us_east"), DefaultRPS: 4200, DefaultErr: 0.4, BasePath: basePath},
		{Code: "eu_west", Label: "EU West (Frankfurt)", NS: app.NewNamespace("eu_west"), DefaultRPS: 3100, DefaultErr: 0.9, BasePath: basePath},
		{Code: "ap_tokyo", Label: "AP Tokyo", NS: app.NewNamespace("ap_tokyo"), DefaultRPS: 1900, DefaultErr: 1.8, BasePath: basePath},
	}

	var allSpecs []app.InputSpec
	var allDepIDs []string
	for _, m := range modules {
		if err := a.Mount(m); err != nil {
			return nil, fmt.Errorf("mount %s: %w", m.Code, err)
		}
		allSpecs = append(allSpecs, m.rpsIn, m.errIn, m.tierIn)
		allDepIDs = append(allDepIDs, m.rpsIn.Name(), m.errIn.Name(), m.tierIn.Name())
	}

	a.RegisterOutputs(app.OutputDef{
		ID:       "global_rollup",
		TargetID: "global_rollup",
		Template: "global_rollup",
		Deps:     allDepIDs,
	})

	a.OnSession(func(rt *app.Runtime) {
		type boundRegion struct {
			mod    *RegionModule
			rps    *reactive.Signal[int]
			errPct *reactive.Signal[float64]
			tier   *reactive.Signal[string]
		}
		bound := make([]boundRegion, len(modules))
		for i, m := range modules {
			bound[i] = boundRegion{
				mod:    m,
				rps:    app.Bind(rt, m.rpsIn),
				errPct: app.Bind(rt, m.errIn),
				tier:   app.Bind(rt, m.tierIn),
			}
		}

		rt.Output("global_rollup", "global_rollup", func(r *reactive.ReadCtx) (any, error) {
			totalRPS := 0
			totalReplicas := 0
			totalCost := 0.0
			degraded := 0
			for _, b := range bound {
				s := b.mod.compute(b.rps.Get(r), b.errPct.Get(r), b.tier.Get(r))
				totalRPS += s.RPS
				totalReplicas += s.Replicas
				totalCost += s.MonthlyCost
				if !s.Healthy {
					degraded++
				}
			}
			return map[string]any{
				"TotalRPS":      totalRPS,
				"TotalReplicas": totalReplicas,
				"TotalCost":     totalCost,
				"Degraded":      degraded,
				"ModuleCount":   len(modules),
			}, nil
		}, app.WithInputDeps(allSpecs...))
	})

	return &demokit.Instance{App: a}, nil
}
