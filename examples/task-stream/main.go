package main

import (
	"context"
	"embed"
	"flag"
	"io/fs"
	"log/slog"
	"os"
	"time"

	"github.com/harrisonkimani/pulse/app"
	"github.com/harrisonkimani/pulse/reactive"
	"github.com/harrisonkimani/pulse/render"
	"github.com/harrisonkimani/pulse/sse"
)

//go:embed templates/*
var embeddedTemplates embed.FS

func buildApp(devMode bool, stepDelay time.Duration) (*app.App, *TaskStreamModule, error) {
	sub, err := fs.Sub(embeddedTemplates, "templates")
	if err != nil {
		return nil, nil, err
	}
	renderer, err := render.NewTemplateRenderer(render.Config{FS: sub, Reload: devMode})
	if err != nil {
		return nil, nil, err
	}

	mod := &TaskStreamModule{
		broker: sse.NewBroker(),
		tasks:  make(map[string]*reactive.Task[SimSummary]),
		stepMs: stepDelay,
	}
	a := app.New(app.Config{
		Name:           "Pulse — SSE Background Task Runner",
		Version:        "0.2.0",
		Description:    "Demonstrates non-blocking reactive.Task[T] Monte Carlo simulations with live SSE progress streaming and server Actions.",
		Renderer:       renderer,
		DevMode:        devMode,
		EnableManifest: true,
	})
	if err := a.Mount(mod); err != nil {
		return nil, nil, err
	}
	return a, mod, nil
}

func main() {
	addr := flag.String("addr", ":8081", "HTTP listen address")
	dev := flag.Bool("dev", os.Getenv("PULSE_DEV") == "1", "Enable dev mode")
	flag.Parse()

	a, _, err := buildApp(*dev, 120*time.Millisecond)
	if err != nil {
		slog.Error("init failed", "err", err)
		os.Exit(1)
	}
	if err := a.ListenAndServe(context.Background(), *addr); err != nil {
		slog.Error("server error", "err", err)
		os.Exit(1)
	}
}
