package main

import (
	"context"
	"embed"
	"flag"
	"io/fs"
	"log/slog"
	"os"

	"github.com/harrisonkimani/pulse/app"
	"github.com/harrisonkimani/pulse/render"
)

//go:embed templates/*
var embeddedTemplates embed.FS

func buildApp(devMode bool) (*app.App, error) {
	var tmplFS fs.FS
	if devMode {
		// In dev mode, read templates directly from disk for instant template edits.
		if _, err := os.Stat("templates"); err == nil {
			tmplFS = os.DirFS("templates")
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
		Reload: devMode,
	})
	if err != nil {
		return nil, err
	}

	a := app.New(app.Config{
		Name:           "Pulse — Population Projection",
		Version:        "0.1.0",
		Description:    "Interactive demographic projection dashboard demonstrating Go-native reactive graphs, memoized computed models, and HTMX out-of-band partial updates.",
		IndexPage:      "index",
		Renderer:       renderer,
		DevMode:        devMode,
		EnableManifest: true,
	})
	if err := a.Mount(&PopulationModule{}); err != nil {
		return nil, err
	}
	return a, nil
}

func main() {
	addr := flag.String("addr", ":8080", "HTTP listen address")
	dev := flag.Bool("dev", os.Getenv("PULSE_DEV") == "1", "Enable dev mode (live template reload + verbose errors)")
	flag.Parse()

	a, err := buildApp(*dev)
	if err != nil {
		slog.Error("failed to initialize pulse app", "err", err)
		os.Exit(1)
	}

	if err := a.ListenAndServe(context.Background(), *addr); err != nil {
		slog.Error("server exited with error", "err", err)
		os.Exit(1)
	}
}
