package main

import (
	"context"
	"embed"
	"flag"
	"fmt"
	"io/fs"
	"log/slog"
	"math"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"github.com/MegacoderKim/pulse/app"
	"github.com/MegacoderKim/pulse/reactive"
	"github.com/MegacoderKim/pulse/render"
	"github.com/MegacoderKim/pulse/session"
	"github.com/MegacoderKim/pulse/telemetry"
)

//go:embed templates/*
var embeddedTemplates embed.FS

func buildSuite(storeDir string, devMode bool) (http.Handler, func() error, error) {
	sub, err := fs.Sub(embeddedTemplates, "templates")
	if err != nil {
		return nil, nil, err
	}
	renderer, err := render.NewTemplateRenderer(render.Config{FS: sub, Reload: devMode})
	if err != nil {
		return nil, nil, err
	}

	col := telemetry.NewCollector(nil)
	// Read shared HMAC signing key from PULSE_COOKIE_SECRET; falls back to a
	// cryptographic random ephemeral key when unset (no hardcoded literal secret).
	codec := session.NewCookieCodec([]byte(os.Getenv("PULSE_COOKIE_SECRET")))

	pricingStore, err := session.NewFileStore(filepath.Join(storeDir, "pricing"))
	if err != nil {
		return nil, nil, err
	}
	capacityStore, err := session.NewFileStore(filepath.Join(storeDir, "capacity"))
	if err != nil {
		return nil, nil, err
	}

	// App 1: SaaS Pricing Calculator mounted at /pricing
	pricingApp := app.New(app.Config{
		Name:           "SaaS Pricing Estimator",
		Version:        "0.2.0",
		BasePath:       "/pricing",
		IndexPage:      "pricing",
		Renderer:       renderer,
		SessionStore:   pricingStore,
		CookieCodec:    codec,
		Telemetry:      col,
		DevMode:        devMode,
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

	// App 2: Infrastructure Capacity Planner mounted at /capacity
	capApp := app.New(app.Config{
		Name:           "Cluster Capacity Planner",
		Version:        "0.2.0",
		BasePath:       "/capacity",
		IndexPage:      "capacity",
		Renderer:       renderer,
		SessionStore:   capacityStore,
		CookieCodec:    codec,
		Telemetry:      col,
		DevMode:        devMode,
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
			"AppName": "Pulse — Multi-App Suite",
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
		return nil
	}
	return root, cleanup, nil
}

func main() {
	addr := flag.String("addr", ":8084", "HTTP listen address")
	dataDir := flag.String("data", filepath.Join(os.TempDir(), "pulse-multi-app-sessions"), "Durable FileStore directory")
	dev := flag.Bool("dev", os.Getenv("PULSE_DEV") == "1", "Enable dev mode")
	flag.Parse()

	handler, cleanup, err := buildSuite(*dataDir, *dev)
	if err != nil {
		slog.Error("init failed", "err", err)
		os.Exit(1)
	}
	defer cleanup()

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	srv := &http.Server{Addr: *addr, Handler: handler, ReadHeaderTimeout: 10 * time.Second}
	go func() {
		slog.Info("multi-app suite listening", "addr", *addr, "sessions_dir", *dataDir)
		if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			slog.Error("server error", "err", err)
			os.Exit(1)
		}
	}()
	<-ctx.Done()
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = srv.Shutdown(shutdownCtx)
	fmt.Println("multi-app suite stopped cleanly")
}
