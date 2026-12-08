// Package console builds the Pulse Incident Ops Console application with an
// injectable store.Repository (in-memory by default, PostgreSQL via
// adapters/postgres in production).
package console

import (
	"context"
	"embed"
	"errors"
	"fmt"
	"html/template"
	"io/fs"
	"math"
	"net/http"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/MegacoderKim/pulse/app"
	"github.com/MegacoderKim/pulse/auth/oidc"
	"github.com/MegacoderKim/pulse/events"
	"github.com/MegacoderKim/pulse/examples/incident-console/store"
	"github.com/MegacoderKim/pulse/reactive"
	"github.com/MegacoderKim/pulse/render"
	"github.com/MegacoderKim/pulse/session"
	"github.com/MegacoderKim/pulse/sse"
	"github.com/MegacoderKim/pulse/telemetry"
)

//go:embed templates/*
var embeddedTemplates embed.FS

// Config configures the Incident Console app instance.
type Config struct {
	DevMode       bool
	AllowDemoAuth bool // Explicit local-development opt-in for demo role switcher cookie/header.
	BasePath      string
	Store         store.Repository
	PageSize      int
	SessionStore  session.Store
	CookieCodec   *session.CookieCodec
	Authenticator app.Authenticator
	OIDC          *oidc.Provider // Optional built-in OIDC login, callback, and logout provider.
}

// IncidentTableView wraps an IncidentPage with an optional read error so failed
// refreshes keep filter state and surface an inline Retry action.
type IncidentTableView struct {
	store.IncidentPage
	RefreshedAt string
	LoadError   string
}

// AuditFeedView wraps committed audit records with an optional read error.
type AuditFeedView struct {
	Items       []store.AuditRecord
	RefreshedAt string
	LoadError   string
}

var (
	InputSeverity = app.SelectInput("severity", "Severity Filter", "all", []string{"all", "SEV-1", "SEV-2", "SEV-3"})
	// Keep page size strictly bounded (store.MaxPageSize) while allowing navigation
	// across arbitrarily large incident tables (beyond page 1,000).
	InputPage = app.IntInput("page", "Page", 1, app.IntRange(1, math.MaxInt32))
)

// RegionSLAModule is mounted twice using app.Namespace ("us_east" and "eu_west")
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

// IncidentModule mounts incident browsing (severity filter + bounded pagination),
// role-guarded transactional Ack/Resolve actions, manual Refresh/Retry, and
// durable audit history.
type IncidentModule struct {
	repo          store.Repository
	pageSize      int
	allowDemoAuth bool
	basePath      string
	changeSeq     atomic.Uint64
}

func (m *IncidentModule) Name() string { return "incidents" }

func (m *IncidentModule) Mount(a *app.App) error {
	a.RegisterInputs(InputSeverity, InputPage)
	a.RegisterOutputs(
		app.OutputDef{
			ID:       "incident_table",
			Template: "incident_table",
			Deps:     []string{InputSeverity.Name(), InputPage.Name()},
		},
		app.OutputDef{
			ID:       "audit_feed",
			Template: "audit_feed",
		},
	)
	a.OnSessionInit(func(rt *app.Runtime) {
		sev := app.Bind(rt, InputSeverity)
		page := app.Bind(rt, InputPage)

		rt.Output("incident_table", "incident_table", func(r *reactive.ReadCtx) (any, error) {
			res, err := m.repo.List(r, store.ListFilter{
				Severity: sev.Get(r),
				Page:     page.Get(r),
				PageSize: m.pageSize,
			})
			synced := time.Now().UTC().Format("15:04:05 UTC")
			if err != nil {
				return IncidentTableView{RefreshedAt: synced, LoadError: err.Error()}, nil
			}
			return IncidentTableView{IncidentPage: res, RefreshedAt: synced}, nil
		}, app.WithInputDeps(InputSeverity, InputPage))
		rt.Output("audit_feed", "audit_feed", func(r *reactive.ReadCtx) (any, error) {
			items, err := m.repo.ListAudit(r, store.DefaultAuditLimit)
			synced := time.Now().UTC().Format("15:04:05 UTC")
			if err != nil {
				return AuditFeedView{RefreshedAt: synced, LoadError: err.Error()}, nil
			}
			return AuditFeedView{Items: items, RefreshedAt: synced}, nil
		})
	})

	// Explicit Refresh action invalidates both incident_table and audit_feed for
	// this session while preserving the operator's active severity filter & page.
	a.RegisterAction(app.ActionDef{
		Name:        "refresh_incidents",
		Description: "Re-read committed incidents and audit history from the repository",
		Handler: func(ac *app.ActionContext) error {
			ac.Refresh("incident_table", "audit_feed")
			return nil
		},
	})

	// Typed Server Actions with Role Guards + atomic DB transaction + EventBus publishing.
	a.RegisterAction(app.ActionDef{
		Name:         "ack_incident",
		Description:  "Acknowledge an incident (requires operator role)",
		RequiredRole: "operator",
		Handler: func(ac *app.ActionContext) error {
			id := ac.Params.Get("id")
			payload := fmt.Sprintf("%s acknowledged %s", ac.Principal.Name, id)
			inc, _, err := m.repo.UpdateStatusWithAudit(ac, id, "acked", ac.Principal.Name, "incident.acked", payload)
			if err != nil {
				return fmt.Errorf("acknowledge %q: %w", id, err)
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
			payload := fmt.Sprintf("%s resolved %s", ac.Principal.Name, id)
			inc, _, err := m.repo.UpdateStatusWithAudit(ac, id, "resolved", ac.Principal.Name, "incident.resolved", payload)
			if err != nil {
				return fmt.Errorf("resolve %q: %w", id, err)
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

	// Protected live incident update stream (requires verified Principal when RequireAuth
	// is enabled and a valid signed session cookie). Publishes monotonic revision IDs so
	// other open sessions refresh their own filtered/scoped views automatically, and
	// browsers that reconnect with Last-Event-ID after a disconnect immediately catch up.
	broker := sse.NewBroker()
	a.Bus().Subscribe("*", func(_ context.Context, ev events.Event) error {
		if strings.HasPrefix(ev.Topic, "incident.") {
			rev := m.changeSeq.Add(1)
			revStr := strconv.FormatUint(rev, 10)
			broker.Publish("incidents", sse.Event{
				ID:   revStr,
				Name: "incident_changed",
				Data: revStr,
			})
		}
		return nil
	})
	a.Handle("GET", "/events", "Protected SSE stream for live cross-session incident updates", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, err := a.VerifySession(r); err != nil {
			http.Error(w, "Unauthorized", http.StatusUnauthorized)
			return
		}
		curRev := m.changeSeq.Load()
		curStr := strconv.FormatUint(curRev, 10)
		initial := &sse.Event{ID: curStr, Name: "connected", Data: curStr}

		// Reconnecting browsers send Last-Event-ID (or ?last_event_id=). If commits
		// happened while disconnected, emit an immediate incident_changed catch-up frame!
		lastRaw := strings.TrimSpace(r.Header.Get("Last-Event-ID"))
		if lastRaw == "" {
			lastRaw = strings.TrimSpace(r.URL.Query().Get("last_event_id"))
		}
		if lastRaw != "" {
			if lastRev, err := strconv.ParseUint(lastRaw, 10, 64); err != nil || lastRev < curRev {
				initial = &sse.Event{ID: curStr, Name: "incident_changed", Data: curStr}
			}
		}
		broker.ServeTopic(w, r, "incidents", initial)
	}))

	// Demo role switcher is mounted ONLY when AllowDemoAuth is explicitly opted in.
	if m.allowDemoAuth {
		a.Handle("POST", "/demo-role", "Switch demo RBAC role cookie (viewer | operator | admin)", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_ = r.ParseForm()
			role := r.FormValue("role")
			if role != "viewer" && role != "operator" && role != "admin" {
				role = "operator"
			}
			_, _ = a.RotateSession(w, r)
			cookiePath := m.basePath
			if cookiePath == "" {
				cookiePath = "/"
			}
			http.SetCookie(w, &http.Cookie{
				Name:     "pulse_demo_role",
				Value:    role,
				Path:     cookiePath,
				HttpOnly: true,
				Secure:   r.TLS != nil || strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https"),
				SameSite: http.SameSiteLaxMode,
			})
			redirectTarget := m.basePath + "/"
			if m.basePath == "" {
				redirectTarget = "/"
			}
			http.Redirect(w, r, redirectTarget, http.StatusSeeOther)
		}))
	}
	return nil
}

// BuildApp constructs a runnable Incident Ops Console app.
// An Authenticator or OIDC provider is required unless cfg.AllowDemoAuth is
// explicitly enabled for local development.
func BuildApp(cfg Config) (*app.App, error) {
	allowDemo := cfg.AllowDemoAuth && cfg.OIDC == nil && cfg.Authenticator == nil
	if cfg.OIDC == nil && cfg.Authenticator == nil && !allowDemo {
		return nil, errors.New("console: Authenticator or OIDC provider is required (enable AllowDemoAuth only for local development)")
	}

	logoutPath := ""
	loginPath := ""
	if cfg.OIDC != nil {
		loginPath = cfg.OIDC.LoginPath()
		logoutPath = cfg.OIDC.LogoutPath()
	}

	basePath := strings.TrimRight(strings.TrimSpace(cfg.BasePath), "/")
	if basePath != "" && !strings.HasPrefix(basePath, "/") {
		basePath = "/" + basePath
	}

	sub, err := fs.Sub(embeddedTemplates, "templates")
	if err != nil {
		return nil, err
	}
	renderer, err := render.NewTemplateRenderer(render.Config{
		FS:     sub,
		Reload: cfg.DevMode,
		Funcs: template.FuncMap{
			"allowDemoAuth":  func() bool { return allowDemo },
			"oidcLogoutPath": func() string { return logoutPath },
			"basePath":       func() string { return basePath },
		},
	})
	if err != nil {
		return nil, err
	}

	repo := cfg.Store
	if repo == nil {
		repo = store.NewMemoryStore()
	}
	pageSize := cfg.PageSize
	if pageSize <= 0 {
		pageSize = store.DefaultPageSize
	}

	auth := cfg.Authenticator
	if cfg.OIDC != nil {
		auth = cfg.OIDC.Authenticator()
	}
	if auth == nil && allowDemo {
		auth = func(r *http.Request) (*app.Principal, error) {
			role := "operator"
			if hdr := r.Header.Get("X-Pulse-Role"); hdr != "" {
				role = hdr
			} else if c, err := r.Cookie("pulse_demo_role"); err == nil && c.Value != "" {
				role = c.Value
			}
			return &app.Principal{ID: "demo-user", Name: "Harrison (" + role + ")", Roles: []string{role}}, nil
		}
	}

	a := app.New(app.Config{
		Name:           "Pulse — Incident Ops Console",
		Version:        "0.7.0",
		Description:    "Internal operations console with role-guarded Server Actions, transactional audit persistence, bounded pagination, and namespaced multi-region SLA modules.",
		BasePath:       basePath,
		Renderer:       renderer,
		SessionStore:   cfg.SessionStore,
		CookieCodec:    cfg.CookieCodec,
		Telemetry:      telemetry.NewCollector(nil),
		DevMode:        cfg.DevMode,
		EnableManifest: true,
		Authenticator:  auth,
		RequireAuth:    !allowDemo,
		LoginPath:      loginPath,
	})

	if cfg.OIDC != nil {
		cfg.OIDC.Mount(a)
	}

	for _, mod := range []app.Module{
		&IncidentModule{repo: repo, pageSize: pageSize, allowDemoAuth: allowDemo, basePath: basePath},
		&RegionSLAModule{ns: app.NewNamespace("us_east"), label: "US-East"},
		&RegionSLAModule{ns: app.NewNamespace("eu_west"), label: "EU-West"},
	} {
		if err := a.Mount(mod); err != nil {
			return nil, err
		}
	}
	return a, nil
}
