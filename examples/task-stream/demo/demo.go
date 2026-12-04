package demo

import (
	"embed"
	"io/fs"
	"time"

	"github.com/MegacoderKim/pulse/app"
	"github.com/MegacoderKim/pulse/examples/internal/demokit"
	"github.com/MegacoderKim/pulse/reactive"
	"github.com/MegacoderKim/pulse/render"
	"github.com/MegacoderKim/pulse/sse"
)

//go:embed templates/*
var embeddedTemplates embed.FS

// Broker exposes the SSE broker for tests.
func (m *TaskStreamModule) Broker() *sse.Broker { return m.broker }

// Demo returns the gallery metadata and constructor for SSE Task Runner.
func Demo() demokit.Demo {
	return demokit.Demo{
		Slug:        "task-stream",
		Title:       "SSE Background Task Runner",
		Category:    demokit.CategoryAnalytics,
		Tagline:     "Non-blocking reactive.Task[T] Monte Carlo simulator with live SSE progress and cancellation.",
		Description: "Run long-running Monte Carlo simulations in background goroutines without blocking HTTP handlers, stream live progress bars via sse.Broker with session-IDOR protection, cancel in-flight runs, and render a final SVG distribution histogram.",
		DefaultPort: 8081,
		Badges:      []string{"reactive.Task[T]", "sse.Broker", "Start/Cancel", "Histogram SVG"},
		SourcePath:  "examples/task-stream",
		Build:       Build,
	}
}

// BuildApp constructs the SSE Background Task Runner Pulse application.
func BuildApp(opts demokit.Options, stepDelay time.Duration) (*app.App, *TaskStreamModule, error) {
	sub, err := fs.Sub(embeddedTemplates, "templates")
	if err != nil {
		return nil, nil, err
	}
	renderer, err := render.NewTemplateRenderer(render.Config{FS: sub, Reload: opts.DevMode})
	if err != nil {
		return nil, nil, err
	}

	mod := &TaskStreamModule{
		broker: sse.NewBroker(),
		tasks:  make(map[string]*reactive.Task[SimSummary]),
		stepMs: stepDelay,
	}
	basePath := demokit.NormalizeBasePath(opts.BasePath)
	a := app.New(app.Config{
		Name:           "Pulse — SSE Background Task Runner",
		Version:        "0.5.0",
		Description:    "Demonstrates non-blocking reactive.Task[T] Monte Carlo simulations with live SSE progress streaming and server Actions.",
		BasePath:       basePath,
		Renderer:       renderer,
		CookieCodec:    demokit.CookieCodec("task-stream", basePath),
		DevMode:        opts.DevMode,
		EnableManifest: true,
	})
	if err := a.Mount(mod); err != nil {
		return nil, nil, err
	}
	return a, mod, nil
}

// Build returns a demokit.Instance for Gallery Hub mounting.
func Build(opts demokit.Options) (*demokit.Instance, error) {
	a, _, err := BuildApp(opts, 120*time.Millisecond)
	if err != nil {
		return nil, err
	}
	return &demokit.Instance{App: a}, nil
}
