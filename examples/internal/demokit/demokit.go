// Package demokit provides lightweight, zero-dependency scaffolding shared by
// Pulse's example applications so every example runs seamlessly both standalone
// (`go run ./examples/<name>`) and mounted under a BasePath inside the unified
// interactive Gallery Hub (`examples/gallery`).
package demokit

import (
	"context"
	"embed"
	"flag"
	"fmt"
	"html/template"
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
	"github.com/MegacoderKim/pulse/render"
	"github.com/MegacoderKim/pulse/session"
)

//go:embed templates/*
var defaultBaseTemplates embed.FS

// Category constants keep Gallery Hub sections consistent across demos.
const (
	CategoryStartSimple = "Start Simple"
	CategoryExtensions  = "Extensions"
	CategoryBusiness    = "Business Apps"
	CategoryAnalytics   = "Analytics & Viz"
)

// Options configures an example instance for either standalone execution
// (BasePath == "") or mounted execution inside the Gallery Hub
// (BasePath == "/demos/<slug>").
type Options struct {
	BasePath string
	DevMode  bool
	DataDir  string
}

// Instance holds a constructed runnable example returned by Demo.Build.
type Instance struct {
	App     *app.App
	Handler http.Handler
	Close   func() error
}

// HTTPHandler returns the instance's HTTP handler, falling back to App.Handler().
func (in *Instance) HTTPHandler() http.Handler {
	if in.Handler != nil {
		return in.Handler
	}
	if in.App != nil {
		return in.App.Handler()
	}
	return http.NotFoundHandler()
}

// Shutdown releases any resources held by the instance.
func (in *Instance) Shutdown() error {
	if in.Close != nil {
		return in.Close()
	}
	if in.App != nil {
		return in.App.Close()
	}
	return nil
}

// Demo describes one Pulse showcase application for both standalone serving and
// Gallery Hub discovery.
type Demo struct {
	Slug        string
	Title       string
	Category    string
	Tagline     string
	Description string
	DefaultPort int
	Badges      []string
	SourcePath  string
	Build       func(opts Options) (*Instance, error)
}

// NormalizeBasePath cleans a mount prefix into "" (root) or "/prefix".
func NormalizeBasePath(p string) string {
	p = strings.TrimSpace(p)
	if p == "" || p == "/" {
		return ""
	}
	return "/" + strings.Trim(p, "/")
}

// CookieCodec returns an HMAC-signed CookieCodec scoped to slug + BasePath so
// multiple demos mounted inside the same Gallery Hub host never overwrite each
// other's session cookies.
func CookieCodec(slug, basePath string) *session.CookieCodec {
	codec := session.NewCookieCodec([]byte(os.Getenv("PULSE_COOKIE_SECRET")))
	cleanSlug := strings.NewReplacer("-", "_", "/", "_").Replace(slug)
	if cleanSlug != "" {
		codec.Name = "pulse_sid_" + cleanSlug
	}
	bp := NormalizeBasePath(basePath)
	if bp != "" {
		codec.Path = bp
	}
	return codec
}

// NewRenderer builds a Pulse TemplateRenderer from a demo's embedded template
// filesystem, falling back to demokit's shared Light/Dark + BasePath-aware
// base.tmpl whenever the demo does not supply its own base.tmpl.
func NewRenderer(demoTemplates fs.FS, devMode bool, funcs template.FuncMap) (*render.TemplateRenderer, error) {
	baseSub, err := fs.Sub(defaultBaseTemplates, "templates")
	if err != nil {
		return nil, fmt.Errorf("demokit: open default base templates: %w", err)
	}
	mergedFuncs := template.FuncMap{
		"dict": func(pairs ...any) (map[string]any, error) {
			if len(pairs)%2 != 0 {
				return nil, fmt.Errorf("dict requires an even number of arguments")
			}
			m := make(map[string]any, len(pairs)/2)
			for i := 0; i < len(pairs); i += 2 {
				k, ok := pairs[i].(string)
				if !ok {
					return nil, fmt.Errorf("dict keys must be strings")
				}
				m[k] = pairs[i+1]
			}
			return m, nil
		},
	}
	for k, v := range funcs {
		mergedFuncs[k] = v
	}
	merged := UnionFS(demoTemplates, baseSub)
	return render.NewTemplateRenderer(render.Config{
		FS:     merged,
		Reload: devMode,
		Funcs:  mergedFuncs,
	})
}

// NewStandaloneRenderer builds a renderer solely from demoTemplates without
// merging demokit's default base.tmpl (useful for completely self-contained
// starters such as hello-histogram).
func NewStandaloneRenderer(demoTemplates fs.FS, devMode bool, funcs template.FuncMap) (*render.TemplateRenderer, error) {
	return render.NewTemplateRenderer(render.Config{
		FS:     demoTemplates,
		Reload: devMode,
		Funcs:  funcs,
	})
}

// MountHandler wraps an Instance's handler for mounting at prefix inside a
// parent http.ServeMux (redirecting bare "/demos/<slug>" to "/demos/<slug>/").
func MountHandler(prefix string, h http.Handler) http.Handler {
	clean := NormalizeBasePath(prefix)
	if clean == "" {
		return h
	}
	stripped := http.StripPrefix(clean, h)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == clean {
			target := clean + "/"
			if r.URL.RawQuery != "" {
				target += "?" + r.URL.RawQuery
			}
			http.Redirect(w, r, target, http.StatusMovedPermanently)
			return
		}
		stripped.ServeHTTP(w, r)
	})
}

// Serve runs a single Demo as a standalone CLI executable with --addr, --dev,
// and --data flags plus graceful SIGINT/SIGTERM shutdown.
func Serve(d Demo) {
	defaultAddr := fmt.Sprintf(":%d", d.DefaultPort)
	if d.DefaultPort <= 0 {
		defaultAddr = ":8080"
	}
	addr := flag.String("addr", defaultAddr, "HTTP listen address")
	dev := flag.Bool("dev", os.Getenv("PULSE_DEV") == "1", "Enable dev mode (live manifest & template reload)")
	dataDir := flag.String("data", filepath.Join(os.TempDir(), "pulse-demo-"+d.Slug), "Data directory for persistent demos")
	flag.Parse()

	inst, err := d.Build(Options{
		BasePath: "",
		DevMode:  *dev,
		DataDir:  *dataDir,
	})
	if err != nil {
		slog.Error("demo init failed", "demo", d.Slug, "err", err)
		os.Exit(1)
	}
	defer func() { _ = inst.Shutdown() }()

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	srv := &http.Server{
		Addr:              *addr,
		Handler:           inst.HTTPHandler(),
		ReadHeaderTimeout: 10 * time.Second,
	}

	errCh := make(chan error, 1)
	go func() {
		slog.Info("pulse example listening", "demo", d.Slug, "title", d.Title, "addr", *addr, "dev", *dev)
		if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			errCh <- err
		}
	}()

	select {
	case err := <-errCh:
		slog.Error("server error", "demo", d.Slug, "err", err)
		os.Exit(1)
	case <-ctx.Done():
	}

	shutCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = srv.Shutdown(shutCtx)
	fmt.Printf("%s stopped cleanly\n", d.Slug)
}
