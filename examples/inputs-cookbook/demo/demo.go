// Package demo implements the Typed Inputs, Validation & Bookmarking Cookbook
// showcasing all five Pulse input primitives (IntInput, FloatInput,
// StringInput with custom regex validator, BoolInput, SelectInput), atomic
// batch updates via /_pulse/inputs, inline HTTP 422 validation errors, and
// shareable BookmarkURL state.
package demo

import (
	"embed"
	"fmt"
	"io/fs"
	"net/url"
	"regexp"

	"github.com/MegacoderKim/pulse/app"
	"github.com/MegacoderKim/pulse/examples/internal/demokit"
	"github.com/MegacoderKim/pulse/reactive"
)

//go:embed templates/*
var embeddedTemplates embed.FS

var slugPattern = regexp.MustCompile(`^[a-z][a-z0-9-]{2,24}$`)

// Demo returns the gallery metadata and constructor for Inputs & Validation Cookbook.
func Demo() demokit.Demo {
	return demokit.Demo{
		Slug:        "inputs-cookbook",
		Title:       "Inputs & Validation Cookbook",
		Category:    demokit.CategoryStartSimple,
		Tagline:     "All 5 typed inputs, custom Go validators, atomic /_pulse/inputs batching, and URL bookmarking.",
		Description: "Explore every built-in input type with range constraints, custom server-side Go validation returning inline HTTP 422 errors, atomic multi-field batch submissions, session reset, and BookmarkURL deep links.",
		DefaultPort: 8103,
		Badges:      []string{"Int/Float/String/Bool/Select", "422 Validation", "/_pulse/inputs", "BookmarkURL"},
		SourcePath:  "examples/inputs-cookbook",
		Build:       Build,
	}
}

// Build constructs the Inputs Cookbook Pulse application.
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
		Name:           "Inputs & Validation Cookbook",
		Version:        "0.6.0",
		Description:    "All 5 typed inputs, server-side validation, batch submission, and BookmarkURL state.",
		BasePath:       basePath,
		Renderer:       renderer,
		CookieCodec:    demokit.CookieCodec("inputs-cookbook", basePath),
		DevMode:        opts.DevMode,
		EnableManifest: true,
		BookmarkURL:    true,
	})

	slugIn := app.StringInput("project_slug", "Project Slug", "pulse-ops", func(s string) error {
		if !slugPattern.MatchString(s) {
			return fmt.Errorf("must be 3–25 chars, lowercase letters/digits/hyphens, starting with a letter")
		}
		return nil
	})
	teamIn := app.IntInput("team_size", "Team Size", 12, app.IntRange(1, 500))
	budgetIn := app.FloatInput("budget_k", "Monthly Budget ($k)", 45.0, app.FloatRange(5, 1000), app.FloatStep(2.5))
	regionIn := app.SelectInput("region", "Primary Region", "us-east", []string{"us-east", "eu-central", "ap-south"})
	soc2In := app.BoolInput("soc2", "SOC 2 Dedicated Isolation", true)

	a.RegisterInputs(slugIn, teamIn, budgetIn, regionIn, soc2In)
	a.RegisterOutputs(
		app.OutputDef{
			ID: "summary_panel", TargetID: "summary_panel", Template: "summary_panel",
			Deps: []string{"project_slug", "team_size", "budget_k", "region", "soc2"},
		},
		app.OutputDef{
			ID: "bookmark_panel", TargetID: "bookmark_panel", Template: "bookmark_panel",
			Deps: []string{"project_slug", "team_size", "budget_k", "region", "soc2"},
		},
	)

	a.OnSession(func(rt *app.Runtime) {
		slug := app.Bind(rt, slugIn)
		team := app.Bind(rt, teamIn)
		budget := app.Bind(rt, budgetIn)
		region := app.Bind(rt, regionIn)
		soc2 := app.Bind(rt, soc2In)

		rt.Output("summary_panel", "summary_panel", func(r *reactive.ReadCtx) (any, error) {
			t := team.Get(r)
			b := budget.Get(r)
			reg := region.Get(r)
			compliance := soc2.Get(r)

			regionMult := 1.0
			switch reg {
			case "eu-central":
				regionMult = 1.08
			case "ap-south":
				regionMult = 1.12
			}
			baseSeat := 49.0
			if compliance {
				baseSeat += 25.0
			}
			estCost := (float64(t)*baseSeat + 400.0) * regionMult
			headroom := b*1000.0 - estCost

			return map[string]any{
				"Slug":          slug.Get(r),
				"TeamSize":      t,
				"BudgetK":       b,
				"Region":        reg,
				"SOC2":          compliance,
				"EstimatedCost": estCost,
				"Headroom":      headroom,
				"WithinBudget":  headroom >= 0,
				"Rows": []map[string]string{
					{"Name": "project_slug", "Kind": "StringInput (regex)", "GoType": "string", "Value": slug.Get(r)},
					{"Name": "team_size", "Kind": "IntInput (1..500)", "GoType": "int", "Value": fmt.Sprintf("%d", t)},
					{"Name": "budget_k", "Kind": "FloatInput (5..1000)", "GoType": "float64", "Value": fmt.Sprintf("%.1f", b)},
					{"Name": "region", "Kind": "SelectInput (enum)", "GoType": "string", "Value": reg},
					{"Name": "soc2", "Kind": "BoolInput (toggle)", "GoType": "bool", "Value": fmt.Sprintf("%t", compliance)},
				},
			}, nil
		}, app.WithInputDeps(slugIn, teamIn, budgetIn, regionIn, soc2In))

		rt.Output("bookmark_panel", "bookmark_panel", func(r *reactive.ReadCtx) (any, error) {
			q := url.Values{}
			q.Set("project_slug", slug.Get(r))
			q.Set("team_size", fmt.Sprintf("%d", team.Get(r)))
			q.Set("budget_k", fmt.Sprintf("%.1f", budget.Get(r)))
			q.Set("region", region.Get(r))
			q.Set("soc2", fmt.Sprintf("%t", soc2.Get(r)))
			prefix := basePath
			if prefix == "" {
				prefix = ""
			}
			return map[string]any{
				"Query":    q.Encode(),
				"FullPath": prefix + "/?" + q.Encode(),
			}, nil
		}, app.WithInputDeps(slugIn, teamIn, budgetIn, regionIn, soc2In))
	})

	return &demokit.Instance{App: a}, nil
}
