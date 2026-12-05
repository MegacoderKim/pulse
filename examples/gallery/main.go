// Command gallery launches the unified Pulse Examples Gallery Hub: a single
// zero-dependency Go binary mounting all 25 interactive Pulse showcase
// applications under /demos/<slug>/ with live category filtering, instant
// search, Light/Dark mode, and manifest inspection links.
package main

import (
	"context"
	"embed"
	"flag"
	"fmt"
	"io/fs"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/MegacoderKim/pulse/app"
	abdemo "github.com/MegacoderKim/pulse/examples/ab-test-simulator/demo"
	agentdemo "github.com/MegacoderKim/pulse/examples/agent-mcp-workbench/demo"
	chartsdemo "github.com/MegacoderKim/pulse/examples/charts-studio/demo"
	compdemo "github.com/MegacoderKim/pulse/examples/composable-modules/demo"
	csvdemo "github.com/MegacoderKim/pulse/examples/csv-explorer/demo"
	eventsdemo "github.com/MegacoderKim/pulse/examples/events-workspace/demo"
	expensedemo "github.com/MegacoderKim/pulse/examples/expense-approvals/demo"
	hellodemo "github.com/MegacoderKim/pulse/examples/hello-histogram/demo"
	htmxdemo "github.com/MegacoderKim/pulse/examples/htmx-patterns/demo"
	webhookdemo "github.com/MegacoderKim/pulse/examples/http-webhook-connector/demo"
	"github.com/MegacoderKim/pulse/examples/incident-console/console"
	incidentstore "github.com/MegacoderKim/pulse/examples/incident-console/store"
	inputsdemo "github.com/MegacoderKim/pulse/examples/inputs-cookbook/demo"
	"github.com/MegacoderKim/pulse/examples/internal/demokit"
	invdemo "github.com/MegacoderKim/pulse/examples/inventory-invoicing/demo"
	layoutsdemo "github.com/MegacoderKim/pulse/examples/layouts-theming/demo"
	multiappdemo "github.com/MegacoderKim/pulse/examples/multi-app/demo"
	oidcdemo "github.com/MegacoderKim/pulse/examples/oidc-rbac-playground/demo"
	wizarddemo "github.com/MegacoderKim/pulse/examples/onboarding-wizard/demo"
	popdemo "github.com/MegacoderKim/pulse/examples/population/demo"
	reactivedemo "github.com/MegacoderKim/pulse/examples/reactive-lab/demo"
	mapdemo "github.com/MegacoderKim/pulse/examples/regional-revenue-map/demo"
	secdemo "github.com/MegacoderKim/pulse/examples/security-hardening/demo"
	casdemo "github.com/MegacoderKim/pulse/examples/session-cas-replicas/demo"
	deskdemo "github.com/MegacoderKim/pulse/examples/support-desk/demo"
	taskdemo "github.com/MegacoderKim/pulse/examples/task-stream/demo"
	telemdemo "github.com/MegacoderKim/pulse/examples/telemetry-monitor/demo"
	"github.com/MegacoderKim/pulse/reactive"
)

//go:embed templates/*
var embeddedTemplates embed.FS

func incidentConsoleDemo() demokit.Demo {
	return demokit.Demo{
		Slug:        "incident-console",
		Title:       "Incident Ops Console",
		Category:    demokit.CategoryBusiness,
		Tagline:     "Role-guarded RBAC Ack/Resolve, transactional audit trail, live SSE sync, and namespaced SLA modules.",
		Description: "Pulse's flagship operations console featuring RBAC role switching, bounded pagination, cross-session live SSE updates, multi-region SLA namespaces, and injectable Memory, HTTP/JSON, or PostgreSQL stores.",
		DefaultPort: 8083,
		Badges:      []string{"RBAC Actions", "Live SSE", "Audit Store", "Postgres / HTTP Ready"},
		SourcePath:  "examples/incident-console",
		Build: func(opts demokit.Options) (*demokit.Instance, error) {
			bp := demokit.NormalizeBasePath(opts.BasePath)
			a, err := console.BuildApp(console.Config{
				DevMode:       opts.DevMode,
				AllowDemoAuth: true,
				BasePath:      bp,
				Store:         incidentstore.NewMemoryStore(),
				CookieCodec:   demokit.CookieCodec("incident-console", bp),
			})
			if err != nil {
				return nil, err
			}
			return &demokit.Instance{App: a}, nil
		},
	}
}

// allDemos returns the ordered catalog of all 25 Pulse showcase applications.
func allDemos() []demokit.Demo {
	return []demokit.Demo{
		// Start Simple & Core Mechanics (6)
		hellodemo.Demo(),
		reactivedemo.Demo(),
		inputsdemo.Demo(),
		htmxdemo.Demo(),
		layoutsdemo.Demo(),
		compdemo.Demo(),

		// Platform Extensions Showcase (7)
		eventsdemo.Demo(),
		secdemo.Demo(),
		oidcdemo.Demo(),
		casdemo.Demo(),
		telemdemo.Demo(),
		agentdemo.Demo(),
		webhookdemo.Demo(),

		// Real-World Business Apps (6)
		incidentConsoleDemo(),
		expensedemo.Demo(),
		deskdemo.Demo(),
		invdemo.Demo(),
		wizarddemo.Demo(),
		multiappdemo.Demo(),

		// Analytics & Data Visualization (6)
		chartsdemo.Demo(),
		mapdemo.Demo(),
		popdemo.Demo(),
		abdemo.Demo(),
		csvdemo.Demo(),
		taskdemo.Demo(),
	}
}

type cardView struct {
	demokit.Demo
	LaunchURL   string
	ManifestURL string
	RunCmd      string
}

func buildGallery(dataDir string, devMode bool) (http.Handler, *app.App, func() error, error) {
	sub, err := fs.Sub(embeddedTemplates, "templates")
	if err != nil {
		return nil, nil, nil, err
	}
	renderer, err := demokit.NewRenderer(sub, devMode, nil)
	if err != nil {
		return nil, nil, nil, err
	}

	demos := allDemos()
	root := http.NewServeMux()
	var closers []func() error

	cards := make([]cardView, 0, len(demos))
	catCounts := map[string]int{
		"all":                       len(demos),
		demokit.CategoryStartSimple: 0,
		demokit.CategoryExtensions:  0,
		demokit.CategoryBusiness:    0,
		demokit.CategoryAnalytics:   0,
	}

	for _, d := range demos {
		prefix := "/demos/" + d.Slug
		inst, err := d.Build(demokit.Options{
			BasePath: prefix,
			DevMode:  devMode,
			DataDir:  dataDir,
		})
		if err != nil {
			for _, c := range closers {
				_ = c()
			}
			return nil, nil, nil, fmt.Errorf("build demo %q: %w", d.Slug, err)
		}
		closers = append(closers, inst.Shutdown)
		root.Handle(prefix+"/", demokit.MountHandler(prefix, inst.HTTPHandler()))
		root.Handle(prefix, demokit.MountHandler(prefix, inst.HTTPHandler()))

		manifestURL := prefix + "/_pulse/manifest"
		if d.Slug == "multi-app" {
			manifestURL = prefix + "/pricing/_pulse/manifest"
		}
		catCounts[d.Category]++
		cards = append(cards, cardView{
			Demo:        d,
			LaunchURL:   prefix + "/",
			ManifestURL: manifestURL,
			RunCmd:      "go run ./" + d.SourcePath,
		})
	}

	hubApp := app.New(app.Config{
		Name:           "Pulse Examples Gallery",
		Version:        "0.5.0",
		Description:    "Interactive gallery portal hosting all 25 Pulse showcase applications in one binary.",
		Renderer:       renderer,
		CookieCodec:    demokit.CookieCodec("gallery", ""),
		DevMode:        devMode,
		EnableManifest: true,
		BookmarkURL:    true,
	})

	catIn := app.SelectInput("category", "Category", "all", []string{
		"all",
		demokit.CategoryStartSimple,
		demokit.CategoryExtensions,
		demokit.CategoryBusiness,
		demokit.CategoryAnalytics,
	})
	qIn := app.StringInput("q", "Search Examples", "", nil)
	hubApp.RegisterInputs(catIn, qIn)
	hubApp.RegisterOutputs(
		app.OutputDef{ID: "gallery_tabs", TargetID: "gallery_tabs", Template: "gallery_tabs", Deps: []string{"category"}},
		app.OutputDef{ID: "gallery_grid", TargetID: "gallery_grid", Template: "gallery_grid", Deps: []string{"category", "q"}},
	)

	hubApp.OnSession(func(rt *app.Runtime) {
		cat := app.Bind(rt, catIn)
		query := app.Bind(rt, qIn)

		rt.Output("gallery_tabs", "gallery_tabs", func(r *reactive.ReadCtx) (any, error) {
			return map[string]any{
				"Active": cat.Get(r),
				"Counts": catCounts,
				"Tabs": []struct {
					Key   string
					Label string
					Count int
				}{
					{"all", "All Examples", catCounts["all"]},
					{demokit.CategoryStartSimple, demokit.CategoryStartSimple, catCounts[demokit.CategoryStartSimple]},
					{demokit.CategoryExtensions, demokit.CategoryExtensions, catCounts[demokit.CategoryExtensions]},
					{demokit.CategoryBusiness, demokit.CategoryBusiness, catCounts[demokit.CategoryBusiness]},
					{demokit.CategoryAnalytics, demokit.CategoryAnalytics, catCounts[demokit.CategoryAnalytics]},
				},
			}, nil
		}, app.WithInputDeps(catIn))

		rt.Output("gallery_grid", "gallery_grid", func(r *reactive.ReadCtx) (any, error) {
			activeCat := cat.Get(r)
			q := strings.ToLower(strings.TrimSpace(query.Get(r)))
			var filtered []cardView
			for _, c := range cards {
				if activeCat != "all" && c.Category != activeCat {
					continue
				}
				if q != "" {
					hay := strings.ToLower(c.Title + " " + c.Slug + " " + c.Tagline + " " + c.Description + " " + strings.Join(c.Badges, " "))
					if !strings.Contains(hay, q) {
						continue
					}
				}
				filtered = append(filtered, c)
			}
			return map[string]any{
				"Items":    filtered,
				"Total":    len(cards),
				"Shown":    len(filtered),
				"Category": activeCat,
				"Query":    query.Get(r),
			}, nil
		}, app.WithInputDeps(catIn, qIn))
	})

	root.Handle("/", hubApp.Handler())

	cleanup := func() error {
		_ = hubApp.Close()
		for _, c := range closers {
			_ = c()
		}
		return nil
	}
	return root, hubApp, cleanup, nil
}

func main() {
	defaultDataDir := strings.TrimSpace(os.Getenv("PULSE_DATA_DIR"))
	if defaultDataDir == "" {
		defaultDataDir = filepath.Join(os.TempDir(), "pulse-gallery-data")
	}
	addr := flag.String("addr", ":8090", "HTTP listen address")
	dev := flag.Bool("dev", os.Getenv("PULSE_DEV") == "1", "Enable dev mode")
	dataDir := flag.String("data", defaultDataDir, "Data directory for persistent FileStore demos")
	flag.Parse()

	handler, _, cleanup, err := buildGallery(*dataDir, *dev)
	if err != nil {
		slog.Error("gallery init failed", "err", err)
		os.Exit(1)
	}
	defer func() { _ = cleanup() }()

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	srv := &http.Server{
		Addr:              *addr,
		Handler:           handler,
		ReadHeaderTimeout: 10 * time.Second,
	}

	errCh := make(chan error, 1)
	go func() {
		displayURL := "http://" + *addr
		if strings.HasPrefix(*addr, ":") {
			displayURL = "http://localhost" + *addr
		}
		slog.Info("pulse gallery hub listening", "addr", *addr, "demos", len(allDemos()), "dev", *dev)
		fmt.Printf("\nPulse Interactive Examples Gallery (25 live apps): %s\n\n", displayURL)
		if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			errCh <- err
		}
	}()

	select {
	case err := <-errCh:
		slog.Error("server error", "err", err)
		os.Exit(1)
	case <-ctx.Done():
	}

	shutCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = srv.Shutdown(shutCtx)
	fmt.Println("pulse gallery hub stopped cleanly")
}
