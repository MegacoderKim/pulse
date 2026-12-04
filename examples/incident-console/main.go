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
	"strings"
	"sync"
	"time"

	"github.com/MegacoderKim/pulse/app"
	"github.com/MegacoderKim/pulse/events"
	"github.com/MegacoderKim/pulse/reactive"
	"github.com/MegacoderKim/pulse/render"
	"github.com/MegacoderKim/pulse/telemetry"
)

//go:embed templates/*
var embeddedTemplates embed.FS

type Incident struct {
	ID       string
	Title    string
	Region   string
	Severity string // SEV-1 | SEV-2 | SEV-3
	Status   string // open | acked | resolved
	Owner    string
}

type IncidentStore struct {
	mu    sync.RWMutex
	items []*Incident
}

func NewIncidentStore() *IncidentStore {
	return &IncidentStore{
		items: []*Incident{
			{ID: "INC-101", Title: "Elevated P99 latency on checkout API", Region: "us_east", Severity: "SEV-1", Status: "open", Owner: "Unassigned"},
			{ID: "INC-102", Title: "Read replica lag > 15s", Region: "eu_west", Severity: "SEV-2", Status: "open", Owner: "Unassigned"},
			{ID: "INC-103", Title: "Webhook retry queue spiking", Region: "us_east", Severity: "SEV-2", Status: "acked", Owner: "Amina"},
			{ID: "INC-104", Title: "TLS cert renewal warning (14d)", Region: "eu_west", Severity: "SEV-3", Status: "resolved", Owner: "David"},
		},
	}
}

func (s *IncidentStore) List(severity string) []Incident {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var out []Incident
	for _, it := range s.items {
		if severity != "" && severity != "all" && it.Severity != severity {
			continue
		}
		out = append(out, *it)
	}
	return out
}

func (s *IncidentStore) UpdateStatus(id, status, actor string) (Incident, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, it := range s.items {
		if it.ID == id {
			it.Status = status
			if actor != "" {
				it.Owner = actor
			}
			return *it, true
		}
	}
	return Incident{}, false
}

// RegionSLAModule is mounted TWICE using app.Namespace ("us_east" and "eu_west")
// to demonstrate collision-free composable modules.
type RegionSLAModule struct {
	ns    app.Namespace
	label string
}

func (m *RegionSLAModule) Name() string { return "sla-" + m.ns.Prefix() }

func (m *RegionSLAModule) Mount(a *app.App) error {
	targetInput := m.ns.FloatInput("target", m.label+" Error Budget (%)", 99.9, app.FloatRange(95.0, 99.99), app.FloatStep(0.05))
	a.RegisterInputs(targetInput)
	a.RegisterOutputs(app.OutputDef{
		ID:       m.ns.Key("budget"),
		Template: "sla_card",
		Deps:     []string{targetInput.Name()},
	})
	a.OnSessionInit(func(rt *app.Runtime) {
		target := app.Bind(rt, targetInput)
		m.ns.Output(rt, "budget", "sla_card", func(r *reactive.ReadCtx) (any, error) {
			pct := target.Get(r)
			allowedDowntimeMin := (1.0 - pct/100.0) * 30.0 * 24.0 * 60.0
			return map[string]any{
				"Label":    m.label,
				"Target":   fmt.Sprintf("%.2f%%", pct),
				"Downtime": fmt.Sprintf("%.1f min / 30d", allowedDowntimeMin),
			}, nil
		}, app.WithInputDeps(targetInput))
	})
	return nil
}

var InputSeverity = app.SelectInput("severity", "Severity Filter", "all", []string{"all", "SEV-1", "SEV-2", "SEV-3"})

type IncidentModule struct {
	store *IncidentStore
}

func (m *IncidentModule) Name() string { return "incidents" }

func (m *IncidentModule) Mount(a *app.App) error {
	a.RegisterInputs(InputSeverity)
	a.RegisterOutputs(
		app.OutputDef{ID: "incident_table", Template: "incident_table", Deps: []string{InputSeverity.Name()}},
		app.OutputDef{ID: "audit_feed", Template: "audit_feed"},
	)
	a.OnSessionInit(func(rt *app.Runtime) {
		sev := app.Bind(rt, InputSeverity)
		rt.Output("incident_table", "incident_table", func(r *reactive.ReadCtx) (any, error) {
			return m.store.List(sev.Get(r)), nil
		}, app.WithInputDeps(InputSeverity))
		rt.Output("audit_feed", "audit_feed", func(r *reactive.ReadCtx) (any, error) {
			return a.Bus().History(8), nil
		})
	})

	// Typed Server Actions with Role Guards + EventBus publishing!
	a.RegisterAction(app.ActionDef{
		Name:         "ack_incident",
		Description:  "Acknowledge an incident (requires operator role)",
		RequiredRole: "operator",
		Handler: func(ac *app.ActionContext) error {
			id := ac.Params.Get("id")
			inc, ok := m.store.UpdateStatus(id, "acked", ac.Principal.Name)
			if !ok {
				return fmt.Errorf("incident %q not found", id)
			}
			_ = ac.Bus.Publish(ac, events.Event{
				Topic:     "incident.acked",
				Source:    ac.Principal.Name,
				SessionID: ac.Runtime.SessionID,
				Payload:   fmt.Sprintf("%s acknowledged %s (%s)", ac.Principal.Name, inc.ID, inc.Title),
				Timestamp: time.Now().UTC(),
			})
			ac.Refresh("incident_table", "audit_feed")
			ac.Toast("is-info", fmt.Sprintf("Acknowledged %s", inc.ID))
			return nil
		},
	})

	a.RegisterAction(app.ActionDef{
		Name:         "resolve_incident",
		Description:  "Resolve an incident (requires admin role)",
		RequiredRole: "admin",
		Handler: func(ac *app.ActionContext) error {
			id := ac.Params.Get("id")
			inc, ok := m.store.UpdateStatus(id, "resolved", ac.Principal.Name)
			if !ok {
				return fmt.Errorf("incident %q not found", id)
			}
			_ = ac.Bus.Publish(ac, events.Event{
				Topic:     "incident.resolved",
				Source:    ac.Principal.Name,
				SessionID: ac.Runtime.SessionID,
				Payload:   fmt.Sprintf("%s resolved %s", ac.Principal.Name, inc.ID),
				Timestamp: time.Now().UTC(),
			})
			ac.Refresh("incident_table", "audit_feed")
			ac.Toast("is-success", fmt.Sprintf("Resolved %s", inc.ID))
			return nil
		},
	})

	// Demo role switcher cookie so users can test viewer vs operator vs admin guards live.
	a.Handle("POST", "/demo-role", "Switch demo RBAC role cookie (viewer | operator | admin)", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		role := r.FormValue("role")
		if role != "viewer" && role != "operator" && role != "admin" {
			role = "operator"
		}
		_, _ = a.RotateSession(w, r)
		http.SetCookie(w, &http.Cookie{
			Name:     "pulse_demo_role",
			Value:    role,
			Path:     "/",
			HttpOnly: true,
			Secure:   r.TLS != nil || strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https"),
			SameSite: http.SameSiteLaxMode,
		})
		http.Redirect(w, r, "/", http.StatusSeeOther)
	}))
	return nil
}

func buildApp(devMode bool) (*app.App, error) {
	sub, err := fs.Sub(embeddedTemplates, "templates")
	if err != nil {
		return nil, err
	}
	renderer, err := render.NewTemplateRenderer(render.Config{FS: sub, Reload: devMode})
	if err != nil {
		return nil, err
	}

	a := app.New(app.Config{
		Name:           "Pulse — Incident Ops Console",
		Version:        "0.2.0",
		Description:    "Internal operations console with role-guarded Server Actions, live EventBus audit log, and namespaced multi-region SLA modules.",
		Renderer:       renderer,
		Telemetry:      telemetry.NewCollector(nil),
		DevMode:        devMode,
		EnableManifest: true,
		Authenticator: func(r *http.Request) (*app.Principal, error) {
			role := "operator"
			if hdr := r.Header.Get("X-Pulse-Role"); hdr != "" {
				role = hdr
			} else if c, err := r.Cookie("pulse_demo_role"); err == nil && c.Value != "" {
				role = c.Value
			}
			return &app.Principal{ID: "demo-user", Name: "Harrison (" + role + ")", Roles: []string{role}}, nil
		},
	})

	for _, mod := range []app.Module{
		&IncidentModule{store: NewIncidentStore()},
		&RegionSLAModule{ns: app.NewNamespace("us_east"), label: "US-East"},
		&RegionSLAModule{ns: app.NewNamespace("eu_west"), label: "EU-West"},
	} {
		if err := a.Mount(mod); err != nil {
			return nil, err
		}
	}
	return a, nil
}

func main() {
	addr := flag.String("addr", ":8083", "HTTP listen address")
	dev := flag.Bool("dev", os.Getenv("PULSE_DEV") == "1", "Enable dev mode")
	flag.Parse()

	a, err := buildApp(*dev)
	if err != nil {
		slog.Error("init failed", "err", err)
		os.Exit(1)
	}
	if err := a.ListenAndServe(context.Background(), *addr); err != nil {
		slog.Error("server error", "err", err)
		os.Exit(1)
	}
}
