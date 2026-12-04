// Package demo implements the Layouts, Components & Theming Gallery showcasing
// switchable dashboard shells (sidebar, top-tabs, split-pane), live accent
// palettes (Indigo, Emerald, Amber, Rose) paired with Light/Dark mode,
// accordions, KPI cards, and custom render.TemplateRenderer FuncMap helpers.
package demo

import (
	"embed"
	"fmt"
	"html/template"
	"io/fs"

	"github.com/MegacoderKim/pulse/app"
	"github.com/MegacoderKim/pulse/examples/internal/demokit"
	"github.com/MegacoderKim/pulse/reactive"
)

//go:embed templates/*
var embeddedTemplates embed.FS

// Demo returns the gallery metadata and constructor for Layouts & Theming Gallery.
func Demo() demokit.Demo {
	return demokit.Demo{
		Slug:        "layouts-theming",
		Title:       "Layouts & Theming Gallery",
		Category:    demokit.CategoryStartSimple,
		Tagline:     "Switchable sidebar/top-nav/split layouts, 4 accent palettes, tabs, accordions, and custom FuncMap.",
		Description: "Visual building blocks for Pulse apps: switch between Sidebar, Top-Nav, and Split-Pane shells on the fly, swap CSS accent palettes across Light & Dark mode, and inspect custom render.TemplateRenderer FuncMap helpers.",
		DefaultPort: 8105,
		Badges:      []string{"Layouts", "Custom FuncMap", "CSS Themes", "Tabs & Accordions"},
		SourcePath:  "examples/layouts-theming",
		Build:       Build,
	}
}

type paletteTokens struct {
	Name   string
	Accent string
	Soft   string
	Hover  string
}

var palettes = map[string]paletteTokens{
	"indigo":  {Name: "Indigo (Default)", Accent: "#4f46e5", Soft: "rgba(79,70,229,0.14)", Hover: "#4338ca"},
	"emerald": {Name: "Emerald Ops", Accent: "#059669", Soft: "rgba(5,150,105,0.14)", Hover: "#047857"},
	"amber":   {Name: "Amber Alert", Accent: "#d97706", Soft: "rgba(217,119,6,0.16)", Hover: "#b45309"},
	"rose":    {Name: "Rose Crimson", Accent: "#e11d48", Soft: "rgba(225,29,72,0.14)", Hover: "#be123c"},
}

// Build constructs the Layouts & Theming Gallery Pulse application.
func Build(opts demokit.Options) (*demokit.Instance, error) {
	sub, err := fs.Sub(embeddedTemplates, "templates")
	if err != nil {
		return nil, err
	}

	// Custom application FuncMap merged on top of render.DefaultFuncMap().
	customFuncs := template.FuncMap{
		"fmtUSD": func(v float64) string {
			return fmt.Sprintf("$%.0f", v)
		},
		"badgeTone": func(pct int) string {
			switch {
			case pct >= 85:
				return "is-success"
			case pct >= 60:
				return "is-warning"
			default:
				return "is-danger"
			}
		},
		"clampPct": func(pct int) int {
			if pct < 0 {
				return 0
			}
			if pct > 100 {
				return 100
			}
			return pct
		},
	}

	renderer, err := demokit.NewRenderer(sub, opts.DevMode, customFuncs)
	if err != nil {
		return nil, err
	}

	basePath := demokit.NormalizeBasePath(opts.BasePath)
	a := app.New(app.Config{
		Name:           "Layouts & Theming Gallery",
		Version:        "0.5.0",
		Description:    "Switchable shells, CSS palettes, tabs, accordions, KPI cards, and custom template helpers.",
		BasePath:       basePath,
		Renderer:       renderer,
		CookieCodec:    demokit.CookieCodec("layouts-theming", basePath),
		DevMode:        opts.DevMode,
		EnableManifest: true,
		BookmarkURL:    true,
	})

	layoutIn := app.SelectInput("layout", "Shell Layout", "sidebar", []string{"sidebar", "topnav", "split"})
	paletteIn := app.SelectInput("palette", "Accent Palette", "indigo", []string{"indigo", "emerald", "amber", "rose"})
	tabIn := app.SelectInput("tab", "Active Tab", "overview", []string{"overview", "sla", "components"})
	densityIn := app.SelectInput("density", "Card Density", "comfortable", []string{"comfortable", "compact"})
	a.RegisterInputs(layoutIn, paletteIn, tabIn, densityIn)
	a.RegisterOutputs(
		app.OutputDef{ID: "workspace_shell", TargetID: "workspace_shell", Template: "workspace_shell", Deps: []string{"layout", "palette", "tab", "density"}},
	)

	a.OnSession(func(rt *app.Runtime) {
		layout := app.Bind(rt, layoutIn)
		palette := app.Bind(rt, paletteIn)
		tab := app.Bind(rt, tabIn)
		density := app.Bind(rt, densityIn)

		rt.Output("workspace_shell", "workspace_shell", func(r *reactive.ReadCtx) (any, error) {
			palKey := palette.Get(r)
			pal, ok := palettes[palKey]
			if !ok {
				pal = palettes["indigo"]
			}
			return map[string]any{
				"BasePath": basePath,
				"Layout":   layout.Get(r),
				"Palette":  pal,
				"PalKey":   palKey,
				"Tab":      tab.Get(r),
				"Compact":  density.Get(r) == "compact",
				"Services": []map[string]any{
					{"Name": "Billing API", "Health": 99, "Spend": 1420.0, "Latency": "24 ms"},
					{"Name": "Search Index", "Health": 78, "Spend": 2890.0, "Latency": "61 ms"},
					{"Name": "Webhook Worker", "Health": 54, "Spend": 640.0, "Latency": "148 ms"},
				},
			}, nil
		}, app.WithInputDeps(layoutIn, paletteIn, tabIn, densityIn))
	})

	return &demokit.Instance{App: a}, nil
}
