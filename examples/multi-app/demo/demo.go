package demo

import (
	"embed"
	"html/template"
	"io/fs"
	"math"
	"net/http"
	"os"
	"path/filepath"

	"github.com/MegacoderKim/pulse/app"
	"github.com/MegacoderKim/pulse/examples/internal/demokit"
	"github.com/MegacoderKim/pulse/reactive"
	"github.com/MegacoderKim/pulse/render"
	"github.com/MegacoderKim/pulse/session"
	"github.com/MegacoderKim/pulse/telemetry"
)

//go:embed templates/*
var embeddedTemplates embed.FS

// Demo returns the gallery metadata and constructor for Multi-App Suite.
func Demo() demokit.Demo {
	return demokit.Demo{
		Slug:        "multi-app",
		Title:       "Multi-App Suite (Pricing + Capacity)",
		Category:    demokit.CategoryBusiness,
		Tagline:     "Two independent Pulse apps mounted under /pricing/ and /capacity/ with FileStore & shared /metrics.",
		Description: "Mount multiple independent Pulse applications inside a single net/http mux with distinct reactive graphs, durable session.FileStore persistence, URL query bookmarking, and one shared Prometheus /metrics collector.",
		DefaultPort: 8084,
		Badges:      []string{"Multi-App BasePath", "FileStore", "BookmarkURL", "Shared /metrics"},
		SourcePath:  "examples/multi-app",
		Build:       Build,
	}
}

// BuildSuite constructs the Multi-App Suite HTTP handler rooted at opts.BasePath.
func BuildSuite(opts demokit.Options) (http.Handler, func() error, error) {
	suitePrefix := demokit.NormalizeBasePath(opts.BasePath)
	sub, err := fs.Sub(embeddedTemplates, "templates")
	if err != nil {
		return nil, nil, err
	}
	renderer, err := render.NewTemplateRenderer(render.Config{
		FS:     sub,
		Reload: opts.DevMode,
		Funcs: template.FuncMap{
			"suitePrefix": func() string { return suitePrefix },
		},
	})
	if err != nil {
		return nil, nil, err
	}

	storeDir := opts.DataDir
	tempDir := false
	if storeDir == "" {
		dir, err := os.MkdirTemp("", "pulse-multi-app-*")
		if err != nil {
			return nil, nil, err
		}
		storeDir = dir
		tempDir = true
	} else {
		storeDir = filepath.Join(storeDir, "multi-app")
	}

	col := telemetry.NewCollector(nil)
	codec := demokit.CookieCodec("multi-app", suitePrefix)

	pricingStore, err := session.NewFileStore(filepath.Join(storeDir, "pricing"))
	if err != nil {
		return nil, nil, err
	}
	capacityStore, err := session.NewFileStore(filepath.Join(storeDir, "capacity"))
	if err != nil {
		return nil, nil, err
	}

	pricingApp := app.New(app.Config{
		Name:           "SaaS Pricing Estimator",
		Version:        "0.5.0",
		BasePath:       suitePrefix + "/pricing",
		IndexPage:      "pricing",
		Renderer:       renderer,
		SessionStore:   pricingStore,
		CookieCodec:    codec,
		Telemetry:      col,
		DevMode:        opts.DevMode,
		EnableManifest: true,
		BookmarkURL:    true,
	})
	seatsIn := app.IntInput("seats", "Team Seats", 25, app.IntRange(1, 500))
	tierIn := app.SelectInput("tier", "Plan Tier", "pro", []string{"starter", "pro", "enterprise"})
	annualIn := app.BoolInput("annual", "Annual Billing (20% off)", true)
	pricingApp.RegisterInputs(seatsIn, tierIn, annualIn)
	pricingApp.OnSession(func(rt *app.Runtime) {
		seats := app.Bind(rt, seatsIn)
		tier := app.Bind(rt, tierIn)
		annual := app.Bind(rt, annualIn)

		rt.Output("pricing_summary", "pricing_summary", func(r *reactive.ReadCtx) (any, error) {
			unit := 29.0
			switch tier.Get(r) {
			case "starter":
				unit = 15.0
			case "enterprise":
				unit = 79.0
			}
			monthly := float64(seats.Get(r)) * unit
			if annual.Get(r) {
				monthly *= 0.80
			}
			return map[string]any{
				"Monthly": monthly,
				"Annual":  monthly * 12,
				"Seats":   seats.Get(r),
				"Tier":    tier.Get(r),
			}, nil
		})
	})

	capApp := app.New(app.Config{
		Name:           "Cluster Capacity Planner",
		Version:        "0.5.0",
		BasePath:       suitePrefix + "/capacity",
		IndexPage:      "capacity",
		Renderer:       renderer,
		SessionStore:   capacityStore,
		CookieCodec:    codec,
		Telemetry:      col,
		DevMode:        opts.DevMode,
		EnableManifest: true,
		BookmarkURL:    true,
	})
	rpsIn := app.IntInput("rps", "Peak Requests/sec", 1200, app.IntRange(100, 50000))
	headroomIn := app.FloatInput("headroom", "Safety Headroom (%)", 35, app.FloatRange(10, 100), app.FloatStep(5))
	capApp.RegisterInputs(rpsIn, headroomIn)
	capApp.OnSession(func(rt *app.Runtime) {
		rps := app.Bind(rt, rpsIn)
		headroom := app.Bind(rt, headroomIn)
		rt.Output("capacity_summary", "capacity_summary", func(r *reactive.ReadCtx) (any, error) {
			effective := float64(rps.Get(r)) * (1.0 + headroom.Get(r)/100.0)
			nodes := int(math.Ceil(effective / 600.0))
			if nodes < 2 {
				nodes = 2
			}
			return map[string]any{
				"Nodes":       nodes,
				"Effective":   int(math.Round(effective)),
				"MonthlyCost": float64(nodes) * 68.0,
			}, nil
		})
	})

	root := http.NewServeMux()
	root.Handle("/pricing/", http.StripPrefix("/pricing", pricingApp.Handler()))
	root.Handle("/capacity/", http.StripPrefix("/capacity", capApp.Handler()))
	root.Handle("GET /metrics", col.MetricsHandler())
	root.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) {
		body, err := renderer.RenderPage(r.Context(), "portal", map[string]any{
			"AppName":  "Pulse — Multi-App Suite",
			"BasePath": suitePrefix + "/pricing",
		})
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write(body)
	})

	cleanup := func() error {
		_ = pricingApp.Close()
		_ = capApp.Close()
		if tempDir {
			_ = os.RemoveAll(storeDir)
		}
		return nil
	}
	return root, cleanup, nil
}

// Build returns a demokit.Instance for Gallery Hub mounting.
func Build(opts demokit.Options) (*demokit.Instance, error) {
	h, closeFn, err := BuildSuite(opts)
	if err != nil {
		return nil, err
	}
	return &demokit.Instance{Handler: h, Close: closeFn}, nil
}
