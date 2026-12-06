package demo

import (
	"embed"
	"io/fs"
	"os"

	"github.com/MegacoderKim/pulse/app"
	"github.com/MegacoderKim/pulse/examples/internal/demokit"
	"github.com/MegacoderKim/pulse/render"
)

//go:embed templates/*
var embeddedTemplates embed.FS

// Demo returns the gallery metadata and constructor for Population Projection.
func Demo() demokit.Demo {
	return demokit.Demo{
		Slug:        "population",
		Title:       "Population Projection",
		Category:    demokit.CategoryAnalytics,
		Tagline:     "5 typed inputs, memoized projection model, 8 granular OOB outputs, and SVG comparison chart.",
		Description: "Interactive demographic projection dashboard demonstrating Go-native reactive graphs, selective OOB partial invalidation (only changed readouts re-render), server-rendered SVG comparison charts, and live DAG inspection.",
		DefaultPort: 8080,
		Badges:      []string{"5 Typed Inputs", "Memoized Model", "8 OOB Outputs", "SVG Chart"},
		SourcePath:  "examples/population",
		Build:       Build,
	}
}

// BuildApp constructs the Population Projection Pulse application.
func BuildApp(opts demokit.Options) (*app.App, error) {
	var tmplFS fs.FS
	if opts.DevMode && opts.BasePath == "" {
		if _, err := os.Stat("demo/templates"); err == nil {
			tmplFS = os.DirFS("demo/templates")
		}
	}
	if tmplFS == nil {
		sub, err := fs.Sub(embeddedTemplates, "templates")
		if err != nil {
			return nil, err
		}
		tmplFS = sub
	}

	renderer, err := render.NewTemplateRenderer(render.Config{
		FS:     tmplFS,
		Reload: opts.DevMode,
	})
	if err != nil {
		return nil, err
	}

	basePath := demokit.NormalizeBasePath(opts.BasePath)
	a := app.New(app.Config{
		Name:           "Pulse — Population Projection",
		Version:        "0.6.0",
		Description:    "Interactive demographic projection dashboard demonstrating Go-native reactive graphs, memoized computed models, and HTMX out-of-band partial updates.",
		BasePath:       basePath,
		IndexPage:      "index",
		Renderer:       renderer,
		CookieCodec:    demokit.CookieCodec("population", basePath),
		DevMode:        opts.DevMode,
		EnableManifest: true,
	})
	if err := a.Mount(&PopulationModule{}); err != nil {
		return nil, err
	}
	return a, nil
}

// Build returns a demokit.Instance for Gallery Hub mounting.
func Build(opts demokit.Options) (*demokit.Instance, error) {
	a, err := BuildApp(opts)
	if err != nil {
		return nil, err
	}
	return &demokit.Instance{App: a}, nil
}
