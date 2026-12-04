// Package demo implements the HTMX Patterns Cookbook showcasing Pulse's
// server-driven UX primitives: cascading dependent controls, inline table row
// editing with HTTP 422 validation, server-rendered modal dialogs, beforeend
// log appends, and htmx.TriggerJSON custom browser events.
package demo

import (
	"embed"
	"fmt"
	"html"
	"io/fs"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/MegacoderKim/pulse/app"
	"github.com/MegacoderKim/pulse/examples/internal/demokit"
	"github.com/MegacoderKim/pulse/htmx"
	"github.com/MegacoderKim/pulse/reactive"
)

//go:embed templates/*
var embeddedTemplates embed.FS

// Demo returns the gallery metadata and constructor for HTMX Patterns Cookbook.
func Demo() demokit.Demo {
	return demokit.Demo{
		Slug:        "htmx-patterns",
		Title:       "HTMX Patterns Cookbook",
		Category:    demokit.CategoryStartSimple,
		Tagline:     "Cascading controls, inline row editing, server modals, TriggerJSON toasts, and swap strategies.",
		Description: "Server-driven UI patterns powered by pulse/htmx with zero client SPA frameworks: cascading provider→region selectors, inline feature-flag row editing with 422 validation, modal drawers, and beforeend stream appends.",
		DefaultPort: 8104,
		Badges:      []string{"htmx.TriggerJSON", "Inline Edit", "Modal", "Cascading UI", "beforeend"},
		SourcePath:  "examples/htmx-patterns",
		Build:       Build,
	}
}

type featureFlag struct {
	ID      string
	Name    string
	Owner   string
	Rollout int
	Enabled bool
}

type flagStore struct {
	mu    sync.RWMutex
	order []string
	flags map[string]*featureFlag
}

func newFlagStore() *flagStore {
	initial := []*featureFlag{
		{ID: "checkout-v2", Name: "One-Click Checkout v2", Owner: "payments", Rollout: 50, Enabled: true},
		{ID: "edge-cache", Name: "Edge Fragment Cache", Owner: "platform", Rollout: 100, Enabled: true},
		{ID: "smart-retry", Name: "Adaptive Backoff Retry", Owner: "reliability", Rollout: 15, Enabled: false},
	}
	fs := &flagStore{flags: make(map[string]*featureFlag, len(initial))}
	for _, f := range initial {
		fs.order = append(fs.order, f.ID)
		fs.flags[f.ID] = f
	}
	return fs
}

func (s *flagStore) list() []featureFlag {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]featureFlag, 0, len(s.order))
	for _, id := range s.order {
		out = append(out, *s.flags[id])
	}
	return out
}

func (s *flagStore) get(id string) (featureFlag, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	f, ok := s.flags[id]
	if !ok {
		return featureFlag{}, false
	}
	return *f, true
}

func (s *flagStore) update(id, owner string, rollout int, enabled bool) (featureFlag, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	f, ok := s.flags[id]
	if !ok {
		return featureFlag{}, false
	}
	f.Owner = owner
	f.Rollout = rollout
	f.Enabled = enabled
	return *f, true
}

var cloudCatalog = map[string]struct {
	Label     string
	Regions   []string
	Instances []string
}{
	"aws": {
		Label:     "Amazon Web Services",
		Regions:   []string{"us-east-1 (N. Virginia)", "eu-central-1 (Frankfurt)", "ap-northeast-1 (Tokyo)"},
		Instances: []string{"c7g.large (ARM64 · $52/mo)", "m7i.xlarge (x86 · $146/mo)", "r7g.2xlarge (Memory · $312/mo)"},
	},
	"gcp": {
		Label:     "Google Cloud Platform",
		Regions:   []string{"us-central1 (Iowa)", "europe-west4 (Netherlands)", "asia-east1 (Taiwan)"},
		Instances: []string{"c3-standard-4 ($128/mo)", "e2-standard-2 ($49/mo)", "n2d-highmem-8 ($285/mo)"},
	},
	"hetzner": {
		Label:     "Hetzner Cloud",
		Regions:   []string{"fsn1 (Falkenstein)", "nbg1 (Nuremberg)", "ash (Ashburn)"},
		Instances: []string{"CAX11 (ARM64 · €3.79/mo)", "CX22 (x86 · €4.35/mo)", "CPX31 (Dedicated · €15.90/mo)"},
	},
}

// Build constructs the HTMX Patterns Cookbook Pulse application.
func Build(opts demokit.Options) (*demokit.Instance, error) {
	sub, err := fs.Sub(embeddedTemplates, "templates")
	if err != nil {
		return nil, err
	}
	renderer, err := demokit.NewRenderer(sub, opts.DevMode, nil)
	if err != nil {
		return nil, err
	}

	flags := newFlagStore()
	basePath := demokit.NormalizeBasePath(opts.BasePath)
	a := app.New(app.Config{
		Name:           "HTMX Patterns Cookbook",
		Version:        "0.5.0",
		Description:    "Cascading inputs, inline row editing, server modals, TriggerJSON toasts, and beforeend appends.",
		BasePath:       basePath,
		Renderer:       renderer,
		CookieCodec:    demokit.CookieCodec("htmx-patterns", basePath),
		DevMode:        opts.DevMode,
		EnableManifest: true,
		BookmarkURL:    true,
	})

	providerIn := app.SelectInput("provider", "Cloud Provider", "hetzner", []string{"hetzner", "aws", "gcp"})
	a.RegisterInputs(providerIn)
	a.RegisterOutputs(
		app.OutputDef{ID: "cascading_panel", TargetID: "cascading_panel", Template: "cascading_panel", Deps: []string{"provider"}},
		app.OutputDef{ID: "flags_table", TargetID: "flags_table", Template: "flags_table"},
	)

	a.OnSession(func(rt *app.Runtime) {
		provider := app.Bind(rt, providerIn)

		rt.Output("cascading_panel", "cascading_panel", func(r *reactive.ReadCtx) (any, error) {
			key := provider.Get(r)
			cat, ok := cloudCatalog[key]
			if !ok {
				cat = cloudCatalog["hetzner"]
			}
			return map[string]any{
				"Provider":  key,
				"Label":     cat.Label,
				"Regions":   cat.Regions,
				"Instances": cat.Instances,
			}, nil
		}, app.WithInputDeps(providerIn))

		rt.Output("flags_table", "flags_table", func(_ *reactive.ReadCtx) (any, error) {
			return map[string]any{
				"BasePath": basePath,
				"Flags":    flags.list(),
			}, nil
		})
	})

	// Inline row edit form (GET /flags/{id}/edit).
	a.Handle("GET", "/flags/{id}/edit", "Render inline edit row for a feature flag", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("id")
		f, ok := flags.get(id)
		if !ok {
			http.NotFound(w, r)
			return
		}
		frag, err := renderer.RenderFragment(r.Context(), "flag_row_edit", map[string]any{
			"BasePath": basePath,
			"Flag":     f,
			"Error":    "",
		})
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		htmx.WriteHTML(w, http.StatusOK, frag)
	}))

	// Inline row view/cancel (GET /flags/{id}).
	a.Handle("GET", "/flags/{id}", "Render read-only row for a feature flag", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("id")
		f, ok := flags.get(id)
		if !ok {
			http.NotFound(w, r)
			return
		}
		frag, err := renderer.RenderFragment(r.Context(), "flag_row", map[string]any{
			"BasePath": basePath,
			"Flag":     f,
		})
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		htmx.WriteHTML(w, http.StatusOK, frag)
	}))

	// Inline row save with validation & HX-Trigger JSON toast (POST /flags/{id}).
	a.Handle("POST", "/flags/{id}", "Validate and save inline edited feature flag row", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("id")
		f, ok := flags.get(id)
		if !ok {
			http.NotFound(w, r)
			return
		}
		if err := r.ParseForm(); err != nil {
			http.Error(w, "bad form", http.StatusBadRequest)
			return
		}
		owner := strings.TrimSpace(r.FormValue("owner"))
		rollout, err := strconv.Atoi(strings.TrimSpace(r.FormValue("rollout")))
		enabled := r.FormValue("enabled") == "true"

		if owner == "" || err != nil || rollout < 0 || rollout > 100 {
			f.Owner = owner
			f.Rollout = rollout
			f.Enabled = enabled
			frag, _ := renderer.RenderFragment(r.Context(), "flag_row_edit", map[string]any{
				"BasePath": basePath,
				"Flag":     f,
				"Error":    "Owner is required and rollout must be between 0 and 100.",
			})
			htmx.WriteValidationError(w, frag)
			return
		}

		updated, _ := flags.update(id, owner, rollout, enabled)
		frag, err := renderer.RenderFragment(r.Context(), "flag_row", map[string]any{
			"BasePath": basePath,
			"Flag":     updated,
		})
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		_ = htmx.TriggerJSON(w, map[string]any{
			"demo:toast": map[string]any{
				"level":   "is-success",
				"message": fmt.Sprintf("Saved %s (%d%% rollout, owner=%s) via HX-Trigger JSON", updated.ID, updated.Rollout, updated.Owner),
			},
		})
		htmx.WriteHTML(w, http.StatusOK, frag)
	}))

	// Server-rendered modal dialog (GET /modal/inspect) + close (GET /modal/close).
	a.Handle("GET", "/modal/inspect", "Open server-rendered HTMX modal dialog", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		frag, err := renderer.RenderFragment(r.Context(), "modal_dialog", map[string]any{
			"BasePath": basePath,
			"Flags":    flags.list(),
			"Time":     time.Now().UTC().Format(time.RFC3339),
		})
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		htmx.WriteHTML(w, http.StatusOK, frag)
	}))

	a.Handle("GET", "/modal/close", "Close server-rendered modal dialog", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		htmx.WriteHTML(w, http.StatusOK, nil)
	}))

	// beforeend log append endpoint using htmx.Reswap + htmx.TriggerJSON.
	a.Handle("POST", "/log/append", "Append one server-rendered log row using beforeend swap", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		note := strings.TrimSpace(r.FormValue("note"))
		if note == "" {
			note = "Heartbeat check"
		}
		row := fmt.Sprintf(`<li class="is-size-7 py-1" style="border-bottom:1px solid var(--pulse-border);"><code>%s</code> — %s</li>`,
			time.Now().UTC().Format("15:04:05.000Z"), html.EscapeString(note))
		htmx.Reswap(w, "beforeend")
		_ = htmx.TriggerJSON(w, map[string]any{
			"demo:toast": map[string]any{
				"level":   "is-info",
				"message": "Appended log item via HX-Reswap: beforeend",
			},
		})
		htmx.WriteHTML(w, http.StatusOK, []byte(row))
	}))

	return &demokit.Instance{App: a}, nil
}
