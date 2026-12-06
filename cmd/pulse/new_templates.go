package main

import (
	"embed"
	"fmt"
	"strings"
)

//go:embed mapassets/*
var embeddedMapAssets embed.FS

// validTemplates lists the supported `--template` values for `pulse new`.
var validTemplates = []string{"starter", "ops-console", "analytics", "map"}

func normalizeTemplate(raw string) (string, error) {
	t := strings.ToLower(strings.TrimSpace(raw))
	if t == "" {
		return "starter", nil
	}
	for _, v := range validTemplates {
		if t == v {
			return t, nil
		}
	}
	return "", fmt.Errorf("invalid --template %q: valid templates are %s", raw, strings.Join(validTemplates, ", "))
}

func buildScaffoldFiles(tmpl, name, mod, reqVersion, replaceLine string) (map[string][]byte, error) {
	files := commonScaffoldFiles(mod, reqVersion, replaceLine)

	switch tmpl {
	case "starter":
		addStarterFiles(files, name)
	case "ops-console":
		addOpsConsoleFiles(files, name)
	case "analytics":
		addAnalyticsFiles(files, name)
	case "map":
		if err := addMapFiles(files, name); err != nil {
			return nil, err
		}
	default:
		return nil, fmt.Errorf("unsupported template %q", tmpl)
	}
	return files, nil
}

func commonScaffoldFiles(mod, reqVersion, replaceLine string) map[string][]byte {
	return map[string][]byte{
		"go.mod": []byte(fmt.Sprintf(`module %s

go 1.25

require github.com/MegacoderKim/pulse %s
%s`, mod, reqVersion, replaceLine)),

		"Dockerfile": []byte(`FROM golang:1.27-alpine AS builder
WORKDIR /src
COPY go.mod go.sum* ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w" -o /out/app .

FROM alpine:3.24
RUN apk add --no-cache ca-certificates wget \
  && adduser -D -H -u 10001 pulse \
  && mkdir -p /data/sessions \
  && chown -R pulse:pulse /data/sessions
COPY --from=builder /out/app /usr/local/bin/app
USER pulse
EXPOSE 8080
HEALTHCHECK --interval=15s --timeout=3s --start-period=5s --retries=3 \
  CMD wget -qO- http://127.0.0.1:8080/healthz > /dev/null || exit 1
ENTRYPOINT ["/usr/local/bin/app"]
CMD ["--addr", ":8080", "--data", "/data/sessions"]
`),

		"docker-compose.yml": []byte(`services:
  app:
    build:
      context: .
      dockerfile: Dockerfile
    environment:
      # Generate once on the VM: openssl rand -hex 32
      PULSE_COOKIE_SECRET: "${PULSE_COOKIE_SECRET:?Set PULSE_COOKIE_SECRET in .env (e.g. openssl rand -hex 32)}"
      PULSE_DATA_DIR: /data/sessions
    volumes:
      - pulse-sessions:/data/sessions
    expose:
      - "8080"
    healthcheck:
      test: ["CMD-SHELL", "wget -qO- http://127.0.0.1:8080/healthz > /dev/null || exit 1"]
      interval: 15s
      timeout: 3s
      retries: 3
    restart: unless-stopped

  caddy:
    image: caddy:2-alpine
    depends_on:
      app:
        condition: service_healthy
    environment:
      APP_DOMAIN: "${APP_DOMAIN:-localhost}"
    ports:
      - "80:80"
      - "443:443"
      - "443:443/udp"
    volumes:
      - ./Caddyfile:/etc/caddy/Caddyfile:ro
      - caddy-data:/data
      - caddy-config:/config
    restart: unless-stopped

volumes:
  pulse-sessions:
  caddy-data:
  caddy-config:
`),

		"Caddyfile": []byte(`{$APP_DOMAIN:localhost} {
	encode zstd gzip
	reverse_proxy app:8080 {
		# Disable response buffering so Pulse SSE streams reach browsers immediately.
		flush_interval -1
		header_up X-Forwarded-Proto {scheme}
	}
}
`),

		".env.example": []byte(`# Public DNS name pointed at your VM (Caddy obtains Let's Encrypt TLS automatically)
APP_DOMAIN=app.example.com

# Persistent >=32-byte HMAC signing secret for session cookies (required; run: openssl rand -hex 32)
PULSE_COOKIE_SECRET=
`),

		".dockerignore": []byte(`.git
.env
*.log
`),

		"templates/base.tmpl": []byte(`{{define "base"}}<!DOCTYPE html>
<html lang="en" data-theme="light">
<head>
  <meta charset="utf-8">
  <meta name="viewport" content="width=device-width, initial-scale=1">
  <title>{{.AppName}}</title>
  <link rel="stylesheet" href="/_pulse/assets/bulma.min.css">
  <link rel="stylesheet" href="/_pulse/assets/pulse.css">
  <script src="/_pulse/assets/pulse.js"></script>
  <script src="/_pulse/assets/htmx.min.js" defer></script>
  {{block "head_extra" .}}{{end}}
</head>
<body>
  <nav class="navbar pulse-navbar">
    <div class="container is-max-widescreen">
      <div class="navbar-brand">
        <a class="navbar-item" href="/"><span class="pulse-brand-badge"><span class="pulse-brand-dot"></span><span>{{.AppName}}</span></span></a>
      </div>
      <div class="navbar-menu is-active">
        <div class="navbar-end">
          {{block "nav_extra" .}}{{end}}
          <div class="navbar-item"><button type="button" class="button is-small is-light pulse-theme-btn" data-pulse-theme-toggle>☾ Dark</button></div>
        </div>
      </div>
    </div>
  </nav>
  <section class="section py-5">
    <div class="container is-max-widescreen">
      <div id="pulse-global-error"></div>
      <div id="pulse-toast"></div>
      {{template "content" .}}
    </div>
  </section>
  {{block "scripts_extra" .}}{{end}}
</body>
</html>{{end}}
`),
	}
}

func addStarterFiles(files map[string][]byte, name string) {
	files["main.go"] = []byte(fmt.Sprintf(`package main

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
	"time"

	"github.com/MegacoderKim/pulse/app"
	"github.com/MegacoderKim/pulse/reactive"
	"github.com/MegacoderKim/pulse/render"
	"github.com/MegacoderKim/pulse/session"
	"github.com/MegacoderKim/pulse/sse"
)

//go:embed templates/*
var embeddedTemplates embed.FS

var (
	InputRate  = app.FloatInput("rate", "Growth Rate (%%)", 4.2, app.FloatRange(0, 20), app.FloatStep(0.1))
	InputYears = app.IntInput("years", "Horizon (Years)", 10, app.IntRange(1, 50))
)

type StarterModule struct{}

func (m *StarterModule) Name() string { return "starter" }

func (m *StarterModule) Mount(a *app.App) error {
	a.RegisterInputs(InputRate, InputYears)
	a.OnSession(func(rt *app.Runtime) {
		rate := app.Bind(rt, InputRate)
		years := app.Bind(rt, InputYears)

		multiplier := reactive.NewComputed(rt.Graph, "multiplier", func(r *reactive.ReadCtx) (float64, error) {
			factor := 1.0
			rateVal := rate.Get(r) / 100.0
			for i := 0; i < years.Get(r); i++ {
				factor *= (1.0 + rateVal)
			}
			return factor, nil
		})

		rt.Output("result_card", "result_card", func(r *reactive.ReadCtx) (any, error) {
			m, err := multiplier.Get(r)
			if err != nil {
				return nil, err
			}
			return map[string]any{
				"Multiplier": fmt.Sprintf("%%.2fx", m),
				"Final100":   fmt.Sprintf("$%%.2f", 100.0*m),
			}, nil
		})
		rt.Output("val_rate", "val_badge", func(r *reactive.ReadCtx) (any, error) {
			return fmt.Sprintf("%%.1f%%%%", rate.Get(r)), nil
		})
		rt.Output("val_years", "val_badge", func(r *reactive.ReadCtx) (any, error) {
			return fmt.Sprintf("%%d yrs", years.Get(r)), nil
		})

		// Static dependency links (v0.4.0+ compatible) expose full graph lineage on
		// cold /_pulse/manifest and pulse inspect without evaluating outputs.
		rt.Graph.Link("rate", "multiplier")
		rt.Graph.Link("years", "multiplier")
		rt.Graph.Link("multiplier", "out:result_card")
		rt.Graph.Link("rate", "out:val_rate")
		rt.Graph.Link("years", "out:val_years")
	})

	broker := sse.NewBroker()
	a.Handle("GET", "/events", "Session-verified SSE status stream", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sid, err := a.VerifySession(r)
		if err != nil {
			http.Error(w, "Unauthorized", http.StatusUnauthorized)
			return
		}
		broker.ServeTopic(w, r, sid, &sse.Event{Name: "ready", Data: "connected"})
	}))
	return nil
}

func isPlaceholderCookieSecret(secret string) bool {
	lower := strings.ToLower(secret)
	return lower == "replace-with-openssl-rand-hex-32" ||
		strings.Contains(lower, "replace-with") ||
		strings.Contains(lower, "change-me")
}

func main() {
	addr := flag.String("addr", ":8080", "HTTP listen address")
	dataDir := flag.String("data", os.Getenv("PULSE_DATA_DIR"), "Optional directory for durable session.FileStore")
	dev := flag.Bool("dev", os.Getenv("PULSE_DEV") == "1", "Enable dev mode")
	flag.Parse()

	secret := strings.TrimSpace(os.Getenv("PULSE_COOKIE_SECRET"))
	if !*dev {
		if *dataDir != "" && len(secret) < 32 {
			slog.Error("PULSE_COOKIE_SECRET must be at least 32 bytes when --data is configured (generate with: openssl rand -hex 32)")
			os.Exit(1)
		}
		if secret != "" && isPlaceholderCookieSecret(secret) {
			slog.Error("PULSE_COOKIE_SECRET must not use a published placeholder value (generate with: openssl rand -hex 32)")
			os.Exit(1)
		}
	}

	var sessStore session.Store
	if *dataDir != "" {
		fsStore, err := session.NewFileStore(*dataDir, session.WithFileTTL(24*time.Hour))
		if err != nil {
			slog.Error("session file store", "err", err)
			os.Exit(1)
		}
		sessStore = fsStore
	}
	var codec *session.CookieCodec
	if secret != "" {
		codec = session.NewCookieCodec([]byte(secret))
	}

	sub, err := fs.Sub(embeddedTemplates, "templates")
	if err != nil {
		slog.Error("templates", "err", err)
		os.Exit(1)
	}
	renderer, err := render.NewTemplateRenderer(render.Config{FS: sub, Reload: *dev})
	if err != nil {
		slog.Error("renderer", "err", err)
		os.Exit(1)
	}

	a := app.New(app.Config{
		Name:           %q,
		Renderer:       renderer,
		SessionStore:   sessStore,
		CookieCodec:    codec,
		DevMode:        *dev,
		EnableManifest: true,
	})
	if err := a.Mount(&StarterModule{}); err != nil {
		slog.Error("mount", "err", err)
		os.Exit(1)
	}

	if err := a.ListenAndServe(context.Background(), *addr); err != nil {
		slog.Error("server", "err", err)
		os.Exit(1)
	}
}
`, name))

	files["templates/partials/outputs.tmpl"] = []byte(`{{define "val_badge"}}<span>{{.}}</span>{{end}}
{{define "result_card"}}
<div class="pulse-kpi-grid">
  <div class="pulse-kpi">
    <div class="pulse-kpi-label">Growth Multiplier</div>
    <div class="pulse-kpi-value pulse-kpi-accent">{{.Multiplier}}</div>
  </div>
  <div class="pulse-kpi">
    <div class="pulse-kpi-label">$100 Becomes</div>
    <div class="pulse-kpi-value pulse-kpi-positive">{{.Final100}}</div>
  </div>
</div>
{{end}}
`)

	files["templates/pages/index.tmpl"] = []byte(`{{define "content"}}
<h1 class="title is-4 mb-4">{{.AppName}}</h1>
<div class="columns">
  <div class="column is-5">
    <div class="pulse-card">
      <div class="pulse-control-group">
        <div class="pulse-control-header">
          <label class="pulse-control-label">Growth Rate (%)</label>
          <span id="val_rate" class="pulse-control-value">{{template "val_badge" .Outputs.val_rate}}</span>
        </div>
        <input class="pulse-range" type="range" name="rate" min="0" max="20" step="0.1" value="{{.Inputs.rate}}"
          hx-post="/_pulse/input/rate" hx-trigger="input changed delay:100ms" hx-swap="none">
        <div id="error-rate"></div>
      </div>
      <div class="pulse-control-group mb-0">
        <div class="pulse-control-header">
          <label class="pulse-control-label">Horizon (Years)</label>
          <span id="val_years" class="pulse-control-value">{{template "val_badge" .Outputs.val_years}}</span>
        </div>
        <input class="pulse-range" type="range" name="years" min="1" max="50" step="1" value="{{.Inputs.years}}"
          hx-post="/_pulse/input/years" hx-trigger="input changed delay:100ms" hx-swap="none">
        <div id="error-years"></div>
      </div>
    </div>
  </div>
  <div class="column is-7">
    <div id="result_card">{{template "result_card" .Outputs.result_card}}</div>
  </div>
</div>
{{end}}
`)
}

func addOpsConsoleFiles(files map[string][]byte, name string) {
	files["main.go"] = []byte(fmt.Sprintf(`package main

import (
	"context"
	"embed"
	"flag"
	"fmt"
	"html/template"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/MegacoderKim/pulse/app"
	"github.com/MegacoderKim/pulse/events"
	"github.com/MegacoderKim/pulse/reactive"
	"github.com/MegacoderKim/pulse/render"
	"github.com/MegacoderKim/pulse/session"
	"github.com/MegacoderKim/pulse/sse"
)

//go:embed templates/*
var embeddedTemplates embed.FS

var (
	InputSeverity = app.SelectInput("severity", "Severity", "all", []string{"all", "SEV-1", "SEV-2", "SEV-3"})
	InputStatus   = app.SelectInput("status", "Status", "all", []string{"all", "open", "acked", "resolved"})
	InputSearch   = app.StringInput("search", "Search", "", func(s string) error {
		if len(s) > 80 {
			return fmt.Errorf("search query too long (max 80 chars)")
		}
		return nil
	})
)

type OpsItem struct {
	ID        string
	Title     string
	Service   string
	Severity  string
	Status    string
	Owner     string
	UpdatedAt string
}

type AuditEntry struct {
	Timestamp string
	Actor     string
	Topic     string
	Message   string
}

type OpsStore struct {
	mu      sync.RWMutex
	nextID  int
	items   []OpsItem
	audits  []AuditEntry
}

func newOpsStore() *OpsStore {
	now := time.Now().UTC().Format("15:04:05 UTC")
	return &OpsStore{
		nextID: 105,
		items: []OpsItem{
			{ID: "OPS-101", Title: "Checkout p99 latency above 900ms", Service: "payments-api", Severity: "SEV-1", Status: "open", Owner: "unassigned", UpdatedAt: now},
			{ID: "OPS-102", Title: "Worker queue backlog on eu-west-1", Service: "billing-jobs", Severity: "SEV-2", Status: "acked", Owner: "operator", UpdatedAt: now},
			{ID: "OPS-103", Title: "Certificate renewal approaching 14d", Service: "edge-proxy", Severity: "SEV-3", Status: "open", Owner: "unassigned", UpdatedAt: now},
			{ID: "OPS-104", Title: "Read replica lag recovered", Service: "analytics-db", Severity: "SEV-2", Status: "resolved", Owner: "admin", UpdatedAt: now},
		},
		audits: []AuditEntry{
			{Timestamp: now, Actor: "system", Topic: "ops.seed", Message: "Initialized operations queue with 4 sample items"},
		},
	}
}

func (s *OpsStore) Snapshot(severity, status, search string) ([]OpsItem, map[string]int) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	q := strings.ToLower(strings.TrimSpace(search))
	counts := map[string]int{"total": len(s.items), "open": 0, "acked": 0, "resolved": 0}
	filtered := make([]OpsItem, 0, len(s.items))
	for _, it := range s.items {
		counts[it.Status]++
		if severity != "all" && it.Severity != severity {
			continue
		}
		if status != "all" && it.Status != status {
			continue
		}
		if q != "" && !strings.Contains(strings.ToLower(it.ID+" "+it.Title+" "+it.Service), q) {
			continue
		}
		filtered = append(filtered, it)
	}
	return filtered, counts
}

func (s *OpsStore) Audits(limit int) []AuditEntry {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if len(s.audits) <= limit {
		out := make([]AuditEntry, len(s.audits))
		copy(out, s.audits)
		return out
	}
	out := make([]AuditEntry, limit)
	copy(out, s.audits[:limit])
	return out
}

func (s *OpsStore) UpdateStatus(id, nextStatus, actor, topic string) (OpsItem, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now().UTC().Format("15:04:05 UTC")
	for i := range s.items {
		if s.items[i].ID == id {
			s.items[i].Status = nextStatus
			s.items[i].Owner = actor
			s.items[i].UpdatedAt = now
			msg := fmt.Sprintf("%%s marked %%s as %%s", actor, id, nextStatus)
			s.audits = append([]AuditEntry{{Timestamp: now, Actor: actor, Topic: topic, Message: msg}}, s.audits...)
			if len(s.audits) > 25 {
				s.audits = s.audits[:25]
			}
			return s.items[i], nil
		}
	}
	return OpsItem{}, fmt.Errorf("item %%q not found", id)
}

func (s *OpsStore) Create(title, service, severity, actor string) (OpsItem, error) {
	title = strings.TrimSpace(title)
	service = strings.TrimSpace(service)
	if title == "" {
		return OpsItem{}, fmt.Errorf("title is required")
	}
	if len(title) > 120 {
		return OpsItem{}, fmt.Errorf("title must be 120 characters or fewer")
	}
	if service == "" {
		service = "core-api"
	}
	if severity != "SEV-1" && severity != "SEV-2" && severity != "SEV-3" {
		severity = "SEV-2"
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now().UTC().Format("15:04:05 UTC")
	it := OpsItem{
		ID:        fmt.Sprintf("OPS-%%d", s.nextID),
		Title:     title,
		Service:   service,
		Severity:  severity,
		Status:    "open",
		Owner:     actor,
		UpdatedAt: now,
	}
	s.nextID++
	s.items = append([]OpsItem{it}, s.items...)
	msg := fmt.Sprintf("%%s created %%s (%%s): %%s", actor, it.ID, it.Severity, it.Title)
	s.audits = append([]AuditEntry{{Timestamp: now, Actor: actor, Topic: "ops.created", Message: msg}}, s.audits...)
	return it, nil
}

type OpsModule struct {
	store     *OpsStore
	demoAuth  bool
	changeSeq atomic.Uint64
}

func (m *OpsModule) Name() string { return "ops-console" }

func (m *OpsModule) Mount(a *app.App) error {
	a.RegisterInputs(InputSeverity, InputStatus, InputSearch)
	a.RegisterOutputs(
		app.OutputDef{ID: "ops_kpis", Template: "ops_kpis", Deps: []string{"severity", "status", "search"}},
		app.OutputDef{ID: "ops_table", Template: "ops_table", Deps: []string{"severity", "status", "search"}},
		app.OutputDef{ID: "audit_feed", Template: "audit_feed"},
	)

	a.OnSession(func(rt *app.Runtime) {
		sev := app.Bind(rt, InputSeverity)
		st := app.Bind(rt, InputStatus)
		q := app.Bind(rt, InputSearch)

		rt.Output("ops_kpis", "ops_kpis", func(r *reactive.ReadCtx) (any, error) {
			items, counts := m.store.Snapshot(sev.Get(r), st.Get(r), q.Get(r))
			return map[string]any{
				"Shown":    len(items),
				"Total":    counts["total"],
				"Open":     counts["open"],
				"Acked":    counts["acked"],
				"Resolved": counts["resolved"],
			}, nil
		}, app.WithInputDeps(InputSeverity, InputStatus, InputSearch))

		rt.Output("ops_table", "ops_table", func(r *reactive.ReadCtx) (any, error) {
			items, _ := m.store.Snapshot(sev.Get(r), st.Get(r), q.Get(r))
			return map[string]any{
				"Items":       items,
				"RefreshedAt": time.Now().UTC().Format("15:04:05 UTC"),
			}, nil
		}, app.WithInputDeps(InputSeverity, InputStatus, InputSearch))

		rt.Output("audit_feed", "audit_feed", func(r *reactive.ReadCtx) (any, error) {
			return m.store.Audits(10), nil
		})
	})

	a.RegisterAction(app.ActionDef{
		Name:        "refresh_ops",
		Description: "Refresh queue and audit log while preserving active filters",
		Handler: func(ac *app.ActionContext) error {
			ac.Refresh("ops_kpis", "ops_table", "audit_feed")
			return nil
		},
	})

	a.RegisterAction(app.ActionDef{
		Name:         "create_item",
		Description:  "Create a new queue item (requires operator role)",
		RequiredRole: "operator",
		Handler: func(ac *app.ActionContext) error {
			it, err := m.store.Create(
				ac.Params.Get("title"),
				ac.Params.Get("service"),
				ac.Params.Get("severity"),
				ac.Principal.Name,
			)
			if err != nil {
				return err
			}
			_ = ac.Bus.Publish(ac, events.Event{
				Topic:     "ops.created",
				Source:    ac.Principal.Name,
				SessionID: ac.Runtime.SessionID,
				Payload:   it.ID,
				Timestamp: time.Now().UTC(),
			})
			ac.Refresh("ops_kpis", "ops_table", "audit_feed")
			ac.Toast("is-success", fmt.Sprintf("Created %%s", it.ID))
			return nil
		},
	})

	a.RegisterAction(app.ActionDef{
		Name:         "ack_item",
		Description:  "Acknowledge an item (requires operator role)",
		RequiredRole: "operator",
		Handler: func(ac *app.ActionContext) error {
			it, err := m.store.UpdateStatus(ac.Params.Get("id"), "acked", ac.Principal.Name, "ops.acked")
			if err != nil {
				return err
			}
			_ = ac.Bus.Publish(ac, events.Event{
				Topic:     "ops.acked",
				Source:    ac.Principal.Name,
				SessionID: ac.Runtime.SessionID,
				Payload:   it.ID,
				Timestamp: time.Now().UTC(),
			})
			ac.Refresh("ops_kpis", "ops_table", "audit_feed")
			ac.Toast("is-info", fmt.Sprintf("Acknowledged %%s", it.ID))
			return nil
		},
	})

	a.RegisterAction(app.ActionDef{
		Name:         "resolve_item",
		Description:  "Resolve an item (requires admin role)",
		RequiredRole: "admin",
		Handler: func(ac *app.ActionContext) error {
			it, err := m.store.UpdateStatus(ac.Params.Get("id"), "resolved", ac.Principal.Name, "ops.resolved")
			if err != nil {
				return err
			}
			_ = ac.Bus.Publish(ac, events.Event{
				Topic:     "ops.resolved",
				Source:    ac.Principal.Name,
				SessionID: ac.Runtime.SessionID,
				Payload:   it.ID,
				Timestamp: time.Now().UTC(),
			})
			ac.Refresh("ops_kpis", "ops_table", "audit_feed")
			ac.Toast("is-success", fmt.Sprintf("Resolved %%s", it.ID))
			return nil
		},
	})

	broker := sse.NewBroker()
	a.Bus().Subscribe("*", func(_ context.Context, ev events.Event) error {
		if strings.HasPrefix(ev.Topic, "ops.") {
			rev := strconv.FormatUint(m.changeSeq.Add(1), 10)
			broker.Publish("ops", sse.Event{ID: rev, Name: "ops_changed", Data: rev})
		}
		return nil
	})
	a.Handle("GET", "/events", "Session-verified SSE live operations stream", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, err := a.VerifySession(r); err != nil {
			http.Error(w, "Unauthorized", http.StatusUnauthorized)
			return
		}
		rev := strconv.FormatUint(m.changeSeq.Load(), 10)
		broker.ServeTopic(w, r, "ops", &sse.Event{ID: rev, Name: "connected", Data: rev})
	}))

	if m.demoAuth {
		a.Handle("POST", "/demo-role", "Switch local development RBAC role (viewer | operator | admin)", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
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
	}
	return nil
}

func isLoopbackAddr(addr string) bool {
	host, _, err := net.SplitHostPort(strings.TrimSpace(addr))
	if err != nil {
		return false
	}
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func isPlaceholderCookieSecret(secret string) bool {
	lower := strings.ToLower(secret)
	return lower == "replace-with-openssl-rand-hex-32" ||
		strings.Contains(lower, "replace-with") ||
		strings.Contains(lower, "change-me")
}

func main() {
	addr := flag.String("addr", "127.0.0.1:8080", "HTTP listen address")
	dataDir := flag.String("data", os.Getenv("PULSE_DATA_DIR"), "Optional directory for durable session.FileStore")
	dev := flag.Bool("dev", os.Getenv("PULSE_DEV") == "1", "Enable dev mode")
	flag.Parse()

	secret := strings.TrimSpace(os.Getenv("PULSE_COOKIE_SECRET"))
	if !*dev {
		if *dataDir != "" && len(secret) < 32 {
			slog.Error("PULSE_COOKIE_SECRET must be at least 32 bytes when --data is configured (generate with: openssl rand -hex 32)")
			os.Exit(1)
		}
		if secret != "" && isPlaceholderCookieSecret(secret) {
			slog.Error("PULSE_COOKIE_SECRET must not use a published placeholder value (generate with: openssl rand -hex 32)")
			os.Exit(1)
		}
	}

	var sessStore session.Store
	if *dataDir != "" {
		fsStore, err := session.NewFileStore(*dataDir, session.WithFileTTL(24*time.Hour))
		if err != nil {
			slog.Error("session file store", "err", err)
			os.Exit(1)
		}
		sessStore = fsStore
	}
	var codec *session.CookieCodec
	if secret != "" {
		codec = session.NewCookieCodec([]byte(secret))
	}

	// Demo RBAC switcher is enabled automatically in dev mode or on loopback addresses.
	// Replace Authenticator with auth/oidc or your reverse-proxy identity check for production.
	demoAuth := *dev || isLoopbackAddr(*addr) || os.Getenv("PULSE_DEMO_AUTH") == "1"
	var authFn app.Authenticator
	if demoAuth {
		authFn = func(r *http.Request) (*app.Principal, error) {
			role := "operator"
			if hdr := r.Header.Get("X-Pulse-Role"); hdr != "" {
				role = hdr
			} else if c, err := r.Cookie("pulse_demo_role"); err == nil && c.Value != "" {
				role = c.Value
			}
			return &app.Principal{ID: "demo-user", Name: "Ops (" + role + ")", Roles: []string{role}}, nil
		}
	} else {
		authFn = func(_ *http.Request) (*app.Principal, error) {
			return &app.Principal{ID: "viewer", Name: "Read-Only Viewer", Roles: []string{"viewer"}}, nil
		}
	}

	sub, err := fs.Sub(embeddedTemplates, "templates")
	if err != nil {
		slog.Error("templates", "err", err)
		os.Exit(1)
	}
	renderer, err := render.NewTemplateRenderer(render.Config{
		FS:     sub,
		Reload: *dev,
		Funcs: template.FuncMap{
			"demoAuth": func() bool { return demoAuth },
		},
	})
	if err != nil {
		slog.Error("renderer", "err", err)
		os.Exit(1)
	}

	a := app.New(app.Config{
		Name:           %q,
		Description:    "Role-guarded internal operations console with live SSE sync and audit trail.",
		Renderer:       renderer,
		SessionStore:   sessStore,
		CookieCodec:    codec,
		Authenticator:  authFn,
		DevMode:        *dev,
		EnableManifest: true,
	})
	if err := a.Mount(&OpsModule{store: newOpsStore(), demoAuth: demoAuth}); err != nil {
		slog.Error("mount", "err", err)
		os.Exit(1)
	}

	if err := a.ListenAndServe(context.Background(), *addr); err != nil {
		slog.Error("server", "err", err)
		os.Exit(1)
	}
}
`, name))

	files["templates/partials/outputs.tmpl"] = []byte(`{{define "ops_kpis"}}
<div class="pulse-kpi-grid">
  <div class="pulse-kpi">
    <div class="pulse-kpi-label">Open Queue</div>
    <div class="pulse-kpi-value pulse-kpi-negative">{{.Open}}</div>
  </div>
  <div class="pulse-kpi">
    <div class="pulse-kpi-label">Acknowledged</div>
    <div class="pulse-kpi-value pulse-kpi-accent">{{.Acked}}</div>
  </div>
  <div class="pulse-kpi">
    <div class="pulse-kpi-label">Resolved</div>
    <div class="pulse-kpi-value pulse-kpi-positive">{{.Resolved}}</div>
  </div>
  <div class="pulse-kpi">
    <div class="pulse-kpi-label">Matching Filter</div>
    <div class="pulse-kpi-value">{{.Shown}} / {{.Total}}</div>
  </div>
</div>
{{end}}

{{define "ops_table"}}
<div class="table-container mb-0">
  <table class="table is-fullwidth is-hoverable is-striped is-size-7">
    <thead>
      <tr>
        <th>ID</th>
        <th>Summary</th>
        <th>Service</th>
        <th>Severity</th>
        <th>Status</th>
        <th>Owner</th>
        <th class="has-text-right">Actions</th>
      </tr>
    </thead>
    <tbody>
      {{range .Items}}
      <tr>
        <td class="has-text-weight-semibold">{{.ID}}</td>
        <td>{{.Title}}</td>
        <td><code>{{.Service}}</code></td>
        <td><span class="tag is-light {{if eq .Severity "SEV-1"}}is-danger{{else if eq .Severity "SEV-2"}}is-warning{{else}}is-info{{end}}">{{.Severity}}</span></td>
        <td><span class="tag is-light {{if eq .Status "open"}}is-danger{{else if eq .Status "acked"}}is-info{{else}}is-success{{end}}">{{.Status}}</span></td>
        <td>{{.Owner}}</td>
        <td class="has-text-right">
          <div class="buttons are-small is-right mb-0">
            {{if eq .Status "open"}}
            <button type="button" class="button is-info is-light"
              hx-post="/_pulse/action/ack_item" hx-vals='{"id":"{{.ID}}"}' hx-swap="none">Ack</button>
            {{end}}
            {{if ne .Status "resolved"}}
            <button type="button" class="button is-success is-light"
              hx-post="/_pulse/action/resolve_item" hx-vals='{"id":"{{.ID}}"}' hx-swap="none">Resolve</button>
            {{end}}
          </div>
        </td>
      </tr>
      {{else}}
      <tr><td colspan="7" class="has-text-centered has-text-grey py-4">No queue items match the active filters.</td></tr>
      {{end}}
    </tbody>
  </table>
</div>
<p class="is-size-7 has-text-grey mt-2">Synced at {{.RefreshedAt}}</p>
{{end}}

{{define "audit_feed"}}
<div class="content is-size-7 mb-0">
  {{range .}}
  <div class="py-2" style="border-bottom: 1px solid var(--pulse-border);">
    <div class="is-flex is-justify-content-space-between">
      <strong>{{.Actor}}</strong>
      <span class="has-text-grey">{{.Timestamp}}</span>
    </div>
    <div>{{.Message}}</div>
  </div>
  {{else}}
  <p class="has-text-grey">No audit events yet.</p>
  {{end}}
</div>
{{end}}
`)

	files["templates/pages/index.tmpl"] = []byte(`{{define "nav_extra"}}
{{if demoAuth}}
<div class="navbar-item">
  <form id="demo-role-form" method="post" action="/demo-role" class="is-flex is-align-items-center" style="gap:0.4rem;">
    <span class="is-size-7 has-text-grey">Role:</span>
    <div class="select is-small">
      <select id="demo-role-select" name="role">
        <option value="viewer" {{if and .Principal (eq (index .Principal.Roles 0) "viewer")}}selected{{end}}>viewer (read-only)</option>
        <option value="operator" {{if and .Principal (eq (index .Principal.Roles 0) "operator")}}selected{{end}}>operator (create/ack)</option>
        <option value="admin" {{if and .Principal (eq (index .Principal.Roles 0) "admin")}}selected{{end}}>admin (resolve)</option>
      </select>
    </div>
  </form>
</div>
{{end}}
{{end}}

{{define "content"}}
<div class="is-flex is-justify-content-space-between is-align-items-flex-end is-flex-wrap-wrap mb-4" style="gap: 0.75rem;">
  <div>
    <h1 class="title is-4 mb-1">{{.AppName}}</h1>
    <p class="is-size-7 has-text-grey">Role-guarded server actions (<code>operator</code> ack/create, <code>admin</code> resolve), live SSE sync, and audit trail.</p>
  </div>
  <button type="button" class="button is-small is-light" hx-post="/_pulse/action/refresh_ops" hx-swap="none">Refresh</button>
</div>

<div id="ops_kpis" class="mb-4">{{template "ops_kpis" .Outputs.ops_kpis}}</div>

<div class="columns">
  <div class="column is-8">
    <div class="pulse-card mb-4">
      <div class="columns is-variable is-2 mb-3">
        <div class="column is-3">
          <label class="label is-small" for="filter-severity">Severity</label>
          <div class="select is-small is-fullwidth">
            <select id="filter-severity" name="severity" hx-post="/_pulse/input/severity" hx-trigger="change" hx-swap="none">
              <option value="all" {{if eq .Inputs.severity "all"}}selected{{end}}>All Severities</option>
              <option value="SEV-1" {{if eq .Inputs.severity "SEV-1"}}selected{{end}}>SEV-1</option>
              <option value="SEV-2" {{if eq .Inputs.severity "SEV-2"}}selected{{end}}>SEV-2</option>
              <option value="SEV-3" {{if eq .Inputs.severity "SEV-3"}}selected{{end}}>SEV-3</option>
            </select>
          </div>
        </div>
        <div class="column is-3">
          <label class="label is-small" for="filter-status">Status</label>
          <div class="select is-small is-fullwidth">
            <select id="filter-status" name="status" hx-post="/_pulse/input/status" hx-trigger="change" hx-swap="none">
              <option value="all" {{if eq .Inputs.status "all"}}selected{{end}}>All Statuses</option>
              <option value="open" {{if eq .Inputs.status "open"}}selected{{end}}>Open</option>
              <option value="acked" {{if eq .Inputs.status "acked"}}selected{{end}}>Acknowledged</option>
              <option value="resolved" {{if eq .Inputs.status "resolved"}}selected{{end}}>Resolved</option>
            </select>
          </div>
        </div>
        <div class="column is-6">
          <label class="label is-small" for="filter-search">Search</label>
          <input id="filter-search" class="input is-small" type="search" name="search" value="{{.Inputs.search}}" placeholder="Filter by ID, summary, or service..."
            hx-post="/_pulse/input/search" hx-trigger="input changed delay:150ms" hx-swap="none">
        </div>
      </div>
      <div id="ops_table">{{template "ops_table" .Outputs.ops_table}}</div>
    </div>
  </div>

  <div class="column is-4">
    <div class="pulse-card mb-4">
      <div class="pulse-card-title mb-3">Log Queue Item</div>
      <form hx-post="/_pulse/action/create_item" hx-swap="none">
        <div class="field">
          <label class="label is-small" for="new-title">Summary</label>
          <input id="new-title" class="input is-small" type="text" name="title" placeholder="e.g. Webhook retries elevated" required>
        </div>
        <div class="columns is-variable is-2">
          <div class="column">
            <label class="label is-small" for="new-service">Service</label>
            <input id="new-service" class="input is-small" type="text" name="service" value="core-api">
          </div>
          <div class="column">
            <label class="label is-small" for="new-sev">Severity</label>
            <div class="select is-small is-fullwidth">
              <select id="new-sev" name="severity">
                <option value="SEV-1">SEV-1</option>
                <option value="SEV-2" selected>SEV-2</option>
                <option value="SEV-3">SEV-3</option>
              </select>
            </div>
          </div>
        </div>
        <button type="submit" class="button is-small is-primary is-fullwidth">Create Item</button>
      </form>
    </div>

    <div class="pulse-card">
      <div class="pulse-card-title mb-2">Audit Log</div>
      <div id="audit_feed">{{template "audit_feed" .Outputs.audit_feed}}</div>
    </div>
  </div>
</div>
{{end}}

{{define "scripts_extra"}}
<script nonce="{{.CSPNonce}}">
(function() {
  var sel = document.getElementById("demo-role-select");
  if (sel && sel.form) {
    sel.addEventListener("change", function() { sel.form.submit(); });
  }
  if (typeof EventSource !== "undefined" && typeof htmx !== "undefined") {
    var es = new EventSource("/events");
    es.addEventListener("ops_changed", function() {
      htmx.ajax("POST", "/_pulse/action/refresh_ops", { swap: "none" });
    });
  }
})();
</script>
{{end}}
`)
}

func addAnalyticsFiles(files map[string][]byte, name string) {
	files["main.go"] = []byte(fmt.Sprintf(`package main

import (
	"context"
	"embed"
	"flag"
	"fmt"
	"html/template"
	"io/fs"
	"log/slog"
	"math"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/MegacoderKim/pulse/app"
	"github.com/MegacoderKim/pulse/charts"
	"github.com/MegacoderKim/pulse/reactive"
	"github.com/MegacoderKim/pulse/render"
	"github.com/MegacoderKim/pulse/session"
	"github.com/MegacoderKim/pulse/sse"
)

//go:embed templates/*
var embeddedTemplates embed.FS

var (
	InputSegment   = app.SelectInput("segment", "Customer Segment", "all", []string{"all", "enterprise", "midmarket", "selfserve"})
	InputGrowth    = app.FloatInput("growth", "Annualized Growth (%%)", 22.0, app.FloatRange(-10, 50), app.FloatStep(1))
	InputRetention = app.FloatInput("retention", "Net Retention (%%)", 114.0, app.FloatRange(85, 135), app.FloatStep(1))
	InputHorizon   = app.IntInput("horizon", "Forecast Horizon (Months)", 12, app.IntRange(6, 24))
)

type ScenarioView struct {
	Segment       string
	StartARR      string
	ProjectedARR  string
	NetNewARR     string
	CAGR          string
	FanSVG        template.HTML
	MixSVG        template.HTML
	GrowthLabel   string
	RetLabel      string
	HorizonLabel  string
}

func buildScenario(segment string, growthPct, retentionPct float64, horizon int) ScenarioView {
	baseEnt, baseMid, baseSelf := 24.0, 14.5, 7.5
	switch segment {
	case "enterprise":
		baseMid, baseSelf = 0, 0
	case "midmarket":
		baseEnt, baseSelf = 0, 0
	case "selfserve":
		baseEnt, baseMid = 0, 0
	}
	start := baseEnt + baseMid + baseSelf

	// Combine growth and net retention delta into monthly compounding rate.
	annualRate := (growthPct + (retentionPct-100.0)*0.35) / 100.0
	monthlyRate := math.Pow(math.Max(0.2, 1.0+annualRate), 1.0/12.0) - 1.0

	points := make([]charts.BandPoint, 0, 4+horizon)
	for i := -3; i <= 0; i++ {
		v := start / math.Pow(1.0+math.Max(-0.05, monthlyRate*0.8), float64(-i))
		lbl := fmt.Sprintf("M%%d", i)
		if i == 0 {
			lbl = "Now"
		}
		points = append(points, charts.BandPoint{
			Label:      lbl,
			IsForecast: false,
			Median:     v,
			P25:        v,
			P75:        v,
			P10:        v,
			P90:        v,
		})
	}

	cur := start
	for m := 1; m <= horizon; m++ {
		cur *= (1.0 + monthlyRate)
		spread := 0.035 * math.Sqrt(float64(m))
		points = append(points, charts.BandPoint{
			Label:      fmt.Sprintf("+%%dm", m),
			IsForecast: true,
			Median:     cur,
			P25:        cur * (1.0 - spread*0.55),
			P75:        cur * (1.0 + spread*0.55),
			P10:        cur * (1.0 - spread*1.15),
			P90:        cur * (1.0 + spread*1.25),
		})
	}

	scale := 1.0
	if start > 0 {
		scale = cur / start
	}
	slices := make([]charts.DonutSlice, 0, 3)
	if baseEnt > 0 {
		slices = append(slices, charts.DonutSlice{Label: "Enterprise", Value: baseEnt * scale * 1.04, Color: "#4f46e5"})
	}
	if baseMid > 0 {
		slices = append(slices, charts.DonutSlice{Label: "Mid-Market", Value: baseMid * scale, Color: "#0d9488"})
	}
	if baseSelf > 0 {
		slices = append(slices, charts.DonutSlice{Label: "Self-Serve", Value: baseSelf * scale * 0.96, Color: "#f59e0b"})
	}

	netNew := cur - start
	return ScenarioView{
		Segment:      segment,
		StartARR:     fmt.Sprintf("$%%.1fM", start),
		ProjectedARR: fmt.Sprintf("$%%.1fM", cur),
		NetNewARR:    fmt.Sprintf("+$%%.1fM", netNew),
		CAGR:         fmt.Sprintf("%%.1f%%%%", annualRate*100.0),
		FanSVG:       charts.FanBand(points, "M"),
		MixSVG:       charts.Donut(slices, "Projected ARR", fmt.Sprintf("$%%.1fM", cur)),
		GrowthLabel:  fmt.Sprintf("%%.0f%%%%", growthPct),
		RetLabel:     fmt.Sprintf("%%.0f%%%%", retentionPct),
		HorizonLabel: fmt.Sprintf("%%d mo", horizon),
	}
}

type AnalyticsModule struct{}

func (m *AnalyticsModule) Name() string { return "analytics" }

func (m *AnalyticsModule) Mount(a *app.App) error {
	a.RegisterInputs(InputSegment, InputGrowth, InputRetention, InputHorizon)
	a.RegisterComputed("forecast_model", "segment", "growth", "retention", "horizon")
	a.RegisterOutputs(
		app.OutputDef{ID: "kpi_strip", Template: "kpi_strip", Deps: []string{"forecast_model"}},
		app.OutputDef{ID: "forecast_chart", Template: "forecast_chart", Deps: []string{"forecast_model"}},
		app.OutputDef{ID: "mix_chart", Template: "mix_chart", Deps: []string{"forecast_model"}},
		app.OutputDef{ID: "val_growth", Template: "val_badge", Deps: []string{"growth"}},
		app.OutputDef{ID: "val_retention", Template: "val_badge", Deps: []string{"retention"}},
		app.OutputDef{ID: "val_horizon", Template: "val_badge", Deps: []string{"horizon"}},
	)

	a.OnSession(func(rt *app.Runtime) {
		seg := app.Bind(rt, InputSegment)
		growth := app.Bind(rt, InputGrowth)
		ret := app.Bind(rt, InputRetention)
		hor := app.Bind(rt, InputHorizon)

		model := reactive.NewComputed(rt.Graph, "forecast_model", func(r *reactive.ReadCtx) (ScenarioView, error) {
			return buildScenario(seg.Get(r), growth.Get(r), ret.Get(r), hor.Get(r)), nil
		})

		rt.Output("kpi_strip", "kpi_strip", func(r *reactive.ReadCtx) (any, error) {
			return model.Get(r)
		}, app.WithDeps("forecast_model"))

		rt.Output("forecast_chart", "forecast_chart", func(r *reactive.ReadCtx) (any, error) {
			return model.Get(r)
		}, app.WithDeps("forecast_model"))

		rt.Output("mix_chart", "mix_chart", func(r *reactive.ReadCtx) (any, error) {
			return model.Get(r)
		}, app.WithDeps("forecast_model"))

		rt.Output("val_growth", "val_badge", func(r *reactive.ReadCtx) (any, error) {
			return fmt.Sprintf("%%.0f%%%%", growth.Get(r)), nil
		}, app.WithInputDeps(InputGrowth))

		rt.Output("val_retention", "val_badge", func(r *reactive.ReadCtx) (any, error) {
			return fmt.Sprintf("%%.0f%%%%", ret.Get(r)), nil
		}, app.WithInputDeps(InputRetention))

		rt.Output("val_horizon", "val_badge", func(r *reactive.ReadCtx) (any, error) {
			return fmt.Sprintf("%%d mo", hor.Get(r)), nil
		}, app.WithInputDeps(InputHorizon))
	})

	a.RegisterAction(app.ActionDef{
		Name:        "apply_preset",
		Description: "Apply conservative, base, or upside forecast scenario",
		Handler: func(ac *app.ActionContext) error {
			switch strings.ToLower(strings.TrimSpace(ac.Params.Get("preset"))) {
			case "conservative":
				app.Bind(ac.Runtime, InputGrowth).Set(10.0)
				app.Bind(ac.Runtime, InputRetention).Set(102.0)
				ac.Toast("is-info", "Applied Conservative plan (10%% growth, 102%% NRR)")
			case "base":
				app.Bind(ac.Runtime, InputGrowth).Set(22.0)
				app.Bind(ac.Runtime, InputRetention).Set(114.0)
				ac.Toast("is-info", "Applied Base plan (22%% growth, 114%% NRR)")
			case "upside":
				app.Bind(ac.Runtime, InputGrowth).Set(38.0)
				app.Bind(ac.Runtime, InputRetention).Set(124.0)
				ac.Toast("is-success", "Applied Upside plan (38%% growth, 124%% NRR)")
			default:
				return fmt.Errorf("unknown preset %%q", ac.Params.Get("preset"))
			}
			ac.Refresh("kpi_strip", "forecast_chart", "mix_chart", "val_growth", "val_retention")
			return nil
		},
	})

	broker := sse.NewBroker()
	a.Handle("GET", "/events", "Session-verified SSE status stream", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sid, err := a.VerifySession(r)
		if err != nil {
			http.Error(w, "Unauthorized", http.StatusUnauthorized)
			return
		}
		broker.ServeTopic(w, r, sid, &sse.Event{Name: "ready", Data: "connected"})
	}))
	return nil
}

func isPlaceholderCookieSecret(secret string) bool {
	lower := strings.ToLower(secret)
	return lower == "replace-with-openssl-rand-hex-32" ||
		strings.Contains(lower, "replace-with") ||
		strings.Contains(lower, "change-me")
}

func main() {
	addr := flag.String("addr", ":8080", "HTTP listen address")
	dataDir := flag.String("data", os.Getenv("PULSE_DATA_DIR"), "Optional directory for durable session.FileStore")
	dev := flag.Bool("dev", os.Getenv("PULSE_DEV") == "1", "Enable dev mode")
	flag.Parse()

	secret := strings.TrimSpace(os.Getenv("PULSE_COOKIE_SECRET"))
	if !*dev {
		if *dataDir != "" && len(secret) < 32 {
			slog.Error("PULSE_COOKIE_SECRET must be at least 32 bytes when --data is configured (generate with: openssl rand -hex 32)")
			os.Exit(1)
		}
		if secret != "" && isPlaceholderCookieSecret(secret) {
			slog.Error("PULSE_COOKIE_SECRET must not use a published placeholder value (generate with: openssl rand -hex 32)")
			os.Exit(1)
		}
	}

	var sessStore session.Store
	if *dataDir != "" {
		fsStore, err := session.NewFileStore(*dataDir, session.WithFileTTL(24*time.Hour))
		if err != nil {
			slog.Error("session file store", "err", err)
			os.Exit(1)
		}
		sessStore = fsStore
	}
	var codec *session.CookieCodec
	if secret != "" {
		codec = session.NewCookieCodec([]byte(secret))
	}

	sub, err := fs.Sub(embeddedTemplates, "templates")
	if err != nil {
		slog.Error("templates", "err", err)
		os.Exit(1)
	}
	renderer, err := render.NewTemplateRenderer(render.Config{FS: sub, Reload: *dev})
	if err != nil {
		slog.Error("renderer", "err", err)
		os.Exit(1)
	}

	a := app.New(app.Config{
		Name:           %q,
		Description:    "Executive scenario analytics dashboard with zero-JS SVG FanBand and Donut charts.",
		Renderer:       renderer,
		SessionStore:   sessStore,
		CookieCodec:    codec,
		DevMode:        *dev,
		EnableManifest: true,
		BookmarkURL:    true,
	})
	if err := a.Mount(&AnalyticsModule{}); err != nil {
		slog.Error("mount", "err", err)
		os.Exit(1)
	}

	if err := a.ListenAndServe(context.Background(), *addr); err != nil {
		slog.Error("server", "err", err)
		os.Exit(1)
	}
}
`, name))

	files["templates/partials/outputs.tmpl"] = []byte(`{{define "val_badge"}}<span>{{.}}</span>{{end}}

{{define "kpi_strip"}}
<div class="pulse-kpi-grid">
  <div class="pulse-kpi">
    <div class="pulse-kpi-label">Starting ARR</div>
    <div class="pulse-kpi-value">{{.StartARR}}</div>
  </div>
  <div class="pulse-kpi">
    <div class="pulse-kpi-label">Projected ARR</div>
    <div class="pulse-kpi-value pulse-kpi-accent">{{.ProjectedARR}}</div>
  </div>
  <div class="pulse-kpi">
    <div class="pulse-kpi-label">Net-New ARR</div>
    <div class="pulse-kpi-value pulse-kpi-positive">{{.NetNewARR}}</div>
  </div>
  <div class="pulse-kpi">
    <div class="pulse-kpi-label">Effective Rate</div>
    <div class="pulse-kpi-value">{{.CAGR}}</div>
  </div>
</div>
{{end}}

{{define "forecast_chart"}}
<div>{{.FanSVG}}</div>
{{end}}

{{define "mix_chart"}}
<div>{{.MixSVG}}</div>
{{end}}
`)

	files["templates/pages/index.tmpl"] = []byte(`{{define "content"}}
<div class="is-flex is-justify-content-space-between is-align-items-flex-end is-flex-wrap-wrap mb-4" style="gap: 0.75rem;">
  <div>
    <h1 class="title is-4 mb-1">{{.AppName}}</h1>
    <p class="is-size-7 has-text-grey">Zero-JS server-rendered SVG <code>charts.FanBand</code> &amp; <code>charts.Donut</code> with bookmarkable URL scenario state.</p>
  </div>
  <div class="buttons are-small mb-0">
    <button type="button" class="button is-light" hx-post="/_pulse/action/apply_preset" hx-vals='{"preset":"conservative"}' hx-swap="none">Conservative</button>
    <button type="button" class="button is-info is-light" hx-post="/_pulse/action/apply_preset" hx-vals='{"preset":"base"}' hx-swap="none">Base Plan</button>
    <button type="button" class="button is-primary is-light" hx-post="/_pulse/action/apply_preset" hx-vals='{"preset":"upside"}' hx-swap="none">Upside</button>
  </div>
</div>

<div id="kpi_strip" class="mb-4">{{template "kpi_strip" .Outputs.kpi_strip}}</div>

<div class="columns">
  <div class="column is-4">
    <div class="pulse-card">
      <div class="pulse-card-title mb-4">Scenario Assumptions</div>
      <div class="pulse-control-group">
        <label class="pulse-control-label" for="input-segment">Customer Segment</label>
        <div class="select is-small is-fullwidth mt-1">
          <select id="input-segment" name="segment" hx-post="/_pulse/input/segment" hx-trigger="change" hx-swap="none">
            <option value="all" {{if eq .Inputs.segment "all"}}selected{{end}}>All Segments</option>
            <option value="enterprise" {{if eq .Inputs.segment "enterprise"}}selected{{end}}>Enterprise</option>
            <option value="midmarket" {{if eq .Inputs.segment "midmarket"}}selected{{end}}>Mid-Market</option>
            <option value="selfserve" {{if eq .Inputs.segment "selfserve"}}selected{{end}}>Self-Serve</option>
          </select>
        </div>
      </div>

      <div class="pulse-control-group">
        <div class="pulse-control-header">
          <label class="pulse-control-label" for="input-growth">Annualized Growth (%)</label>
          <span id="val_growth" class="pulse-control-value">{{template "val_badge" .Outputs.val_growth}}</span>
        </div>
        <input id="input-growth" class="pulse-range" type="range" name="growth" min="-10" max="50" step="1" value="{{.Inputs.growth}}"
          hx-post="/_pulse/input/growth" hx-trigger="input changed delay:100ms" hx-swap="none">
      </div>

      <div class="pulse-control-group">
        <div class="pulse-control-header">
          <label class="pulse-control-label" for="input-retention">Net Retention (%)</label>
          <span id="val_retention" class="pulse-control-value">{{template "val_badge" .Outputs.val_retention}}</span>
        </div>
        <input id="input-retention" class="pulse-range" type="range" name="retention" min="85" max="135" step="1" value="{{.Inputs.retention}}"
          hx-post="/_pulse/input/retention" hx-trigger="input changed delay:100ms" hx-swap="none">
      </div>

      <div class="pulse-control-group mb-0">
        <div class="pulse-control-header">
          <label class="pulse-control-label" for="input-horizon">Horizon (Months)</label>
          <span id="val_horizon" class="pulse-control-value">{{template "val_badge" .Outputs.val_horizon}}</span>
        </div>
        <input id="input-horizon" class="pulse-range" type="range" name="horizon" min="6" max="24" step="1" value="{{.Inputs.horizon}}"
          hx-post="/_pulse/input/horizon" hx-trigger="input changed delay:100ms" hx-swap="none">
      </div>
    </div>
  </div>

  <div class="column is-8">
    <div class="pulse-card mb-4">
      <div class="pulse-card-title mb-2">Probabilistic ARR Trajectory (P10–P90)</div>
      <div id="forecast_chart">{{template "forecast_chart" .Outputs.forecast_chart}}</div>
    </div>
    <div class="pulse-card">
      <div class="pulse-card-title mb-2">Projected Segment Mix</div>
      <div id="mix_chart">{{template "mix_chart" .Outputs.mix_chart}}</div>
    </div>
  </div>
</div>
{{end}}
`)
}

func addMapFiles(files map[string][]byte, name string) error {
	for _, assetName := range []string{"leaflet.js", "leaflet.css", "LICENSE.leaflet"} {
		data, err := embeddedMapAssets.ReadFile("mapassets/" + assetName)
		if err != nil {
			return fmt.Errorf("read embedded map asset %s: %w", assetName, err)
		}
		files["assets/"+assetName] = data
	}

	files["main.go"] = []byte(fmt.Sprintf(`package main

import (
	"context"
	"embed"
	"encoding/json"
	"flag"
	"fmt"
	"io/fs"
	"log/slog"
	"math"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/MegacoderKim/pulse/app"
	"github.com/MegacoderKim/pulse/reactive"
	"github.com/MegacoderKim/pulse/render"
	"github.com/MegacoderKim/pulse/security"
	"github.com/MegacoderKim/pulse/session"
	"github.com/MegacoderKim/pulse/sse"
)

//go:embed templates/*
var embeddedTemplates embed.FS

//go:embed assets/*
var embeddedAssets embed.FS

type Market struct {
	ID      string  `+"`json:\"id\"`"+`
	City    string  `+"`json:\"city\"`"+`
	Country string  `+"`json:\"country\"`"+`
	Region  string  `+"`json:\"region\"`"+`
	Lat     float64 `+"`json:\"lat\"`"+`
	Lng     float64 `+"`json:\"lng\"`"+`
	BaseM   float64 `+"`json:\"base_m\"`"+`
	ProjM   float64 `+"`json:\"proj_m\"`"+`
	Radius  float64 `+"`json:\"radius\"`"+`
	Color   string  `+"`json:\"color\"`"+`
}

var seedMarkets = []Market{
	{ID: "sf", City: "San Francisco", Country: "United States", Region: "Americas", Lat: 37.7749, Lng: -122.4194, BaseM: 14.8, Color: "#4f46e5"},
	{ID: "nyc", City: "New York", Country: "United States", Region: "Americas", Lat: 40.7128, Lng: -74.0060, BaseM: 12.6, Color: "#4f46e5"},
	{ID: "london", City: "London", Country: "United Kingdom", Region: "EMEA", Lat: 51.5072, Lng: -0.1276, BaseM: 11.4, Color: "#0d9488"},
	{ID: "berlin", City: "Berlin", Country: "Germany", Region: "EMEA", Lat: 52.5200, Lng: 13.4050, BaseM: 7.2, Color: "#0d9488"},
	{ID: "nairobi", City: "Nairobi", Country: "Kenya", Region: "Africa", Lat: -1.2921, Lng: 36.8219, BaseM: 3.4, Color: "#d97706"},
	{ID: "lagos", City: "Lagos", Country: "Nigeria", Region: "Africa", Lat: 6.5244, Lng: 3.3792, BaseM: 3.8, Color: "#d97706"},
	{ID: "singapore", City: "Singapore", Country: "Singapore", Region: "APAC", Lat: 1.3521, Lng: 103.8198, BaseM: 8.1, Color: "#e11d48"},
	{ID: "tokyo", City: "Tokyo", Country: "Japan", Region: "APAC", Lat: 35.6762, Lng: 139.6503, BaseM: 6.8, Color: "#e11d48"},
}

var (
	InputRegion   = app.SelectInput("region", "Region Focus", "all", []string{"all", "Americas", "EMEA", "Africa", "APAC"})
	InputGrowth   = app.FloatInput("growth_boost", "Scenario Growth Boost (%%)", 10.0, app.FloatRange(-20, 50), app.FloatStep(1))
	InputSelected = app.SelectInput("selected_city", "Selected City", "all", []string{"all", "sf", "nyc", "london", "berlin", "nairobi", "lagos", "singapore", "tokyo"})
)

type MapScenario struct {
	Region     string
	GrowthPct  float64
	Markets    []Market
	TotalBaseM float64
	TotalProjM float64
}

type MapPayload struct {
	Region   string   `+"`json:\"region\"`"+`
	Selected string   `+"`json:\"selected_city\"`"+`
	Markers  []Market `+"`json:\"markers\"`"+`
}

type MapModule struct{}

func (m *MapModule) Name() string { return "map" }

func (m *MapModule) Mount(a *app.App) error {
	a.HandlePublic("GET", "/assets/{file}", "Serve vendored Leaflet 1.9.4 JS and CSS", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var path, contentType string
		switch r.PathValue("file") {
		case "leaflet.js":
			path = "assets/leaflet.js"
			contentType = "application/javascript; charset=utf-8"
		case "leaflet.css":
			path = "assets/leaflet.css"
			contentType = "text/css; charset=utf-8"
		default:
			http.NotFound(w, r)
			return
		}
		data, err := embeddedAssets.ReadFile(path)
		if err != nil {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", contentType)
		w.Header().Set("Cache-Control", "public, max-age=86400")
		_, _ = w.Write(data)
	}))

	a.RegisterInputs(InputRegion, InputGrowth, InputSelected)
	a.RegisterComputed("scenario_model", "region", "growth_boost")
	a.RegisterComputed("drilldown_model", "scenario_model", "selected_city")
	a.RegisterOutputs(
		app.OutputDef{ID: "map_kpis", Template: "map_kpis", Deps: []string{"scenario_model"}},
		app.OutputDef{ID: "map_payload", Template: "map_payload", Deps: []string{"scenario_model", "selected_city"}},
		app.OutputDef{ID: "city_drilldown", Template: "city_drilldown", Deps: []string{"drilldown_model"}},
		app.OutputDef{ID: "val_growth", Template: "val_badge", Deps: []string{"growth_boost"}},
	)

	a.OnSession(func(rt *app.Runtime) {
		regionSig := app.Bind(rt, InputRegion)
		growthSig := app.Bind(rt, InputGrowth)
		selSig := app.Bind(rt, InputSelected)

		scenario := reactive.NewComputed(rt.Graph, "scenario_model", func(r *reactive.ReadCtx) (MapScenario, error) {
			reg := regionSig.Get(r)
			boost := growthSig.Get(r)
			mult := 1.0 + boost/100.0
			sc := MapScenario{Region: reg, GrowthPct: boost}
			for _, seed := range seedMarkets {
				if reg != "all" && seed.Region != reg {
					continue
				}
				mk := seed
				mk.ProjM = math.Max(0.5, seed.BaseM*mult)
				mk.Radius = math.Max(8, math.Min(26, 7+math.Sqrt(mk.ProjM)*3.6))
				sc.Markets = append(sc.Markets, mk)
				sc.TotalBaseM += mk.BaseM
				sc.TotalProjM += mk.ProjM
			}
			return sc, nil
		})

		drilldown := reactive.NewComputed(rt.Graph, "drilldown_model", func(r *reactive.ReadCtx) (map[string]any, error) {
			sc, err := scenario.Get(r)
			if err != nil {
				return nil, err
			}
			sel := selSig.Get(r)
			for _, mk := range sc.Markets {
				if mk.ID == sel {
					return map[string]any{"HasSelection": true, "Market": mk, "Region": sc.Region}, nil
				}
			}
			return map[string]any{"HasSelection": false, "Count": len(sc.Markets), "Region": sc.Region}, nil
		})

		rt.Output("map_kpis", "map_kpis", func(r *reactive.ReadCtx) (any, error) {
			sc, err := scenario.Get(r)
			if err != nil {
				return nil, err
			}
			return map[string]any{
				"Markets": len(sc.Markets),
				"BaseARR": fmt.Sprintf("$%%.1fM", sc.TotalBaseM),
				"ProjARR": fmt.Sprintf("$%%.1fM", sc.TotalProjM),
				"Delta":   fmt.Sprintf("%%+.1fM", sc.TotalProjM-sc.TotalBaseM),
			}, nil
		}, app.WithDeps("scenario_model"))

		rt.Output("map_payload", "map_payload", func(r *reactive.ReadCtx) (any, error) {
			sc, err := scenario.Get(r)
			if err != nil {
				return nil, err
			}
			raw, err := json.Marshal(MapPayload{
				Region:   sc.Region,
				Selected: selSig.Get(r),
				Markers:  sc.Markets,
			})
			if err != nil {
				return nil, err
			}
			return string(raw), nil
		}, app.WithDeps("scenario_model"), app.WithInputDeps(InputSelected))

		rt.Output("city_drilldown", "city_drilldown", func(r *reactive.ReadCtx) (any, error) {
			return drilldown.Get(r)
		}, app.WithDeps("drilldown_model"))

		rt.Output("val_growth", "val_badge", func(r *reactive.ReadCtx) (any, error) {
			return fmt.Sprintf("%%+.0f%%%%", growthSig.Get(r)), nil
		}, app.WithInputDeps(InputGrowth))
	})

	broker := sse.NewBroker()
	a.Handle("GET", "/events", "Session-verified SSE status stream", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sid, err := a.VerifySession(r)
		if err != nil {
			http.Error(w, "Unauthorized", http.StatusUnauthorized)
			return
		}
		broker.ServeTopic(w, r, sid, &sse.Event{Name: "ready", Data: "connected"})
	}))
	return nil
}

func isPlaceholderCookieSecret(secret string) bool {
	lower := strings.ToLower(secret)
	return lower == "replace-with-openssl-rand-hex-32" ||
		strings.Contains(lower, "replace-with") ||
		strings.Contains(lower, "change-me")
}

func main() {
	addr := flag.String("addr", ":8080", "HTTP listen address")
	dataDir := flag.String("data", os.Getenv("PULSE_DATA_DIR"), "Optional directory for durable session.FileStore")
	dev := flag.Bool("dev", os.Getenv("PULSE_DEV") == "1", "Enable dev mode")
	flag.Parse()

	secret := strings.TrimSpace(os.Getenv("PULSE_COOKIE_SECRET"))
	if !*dev {
		if *dataDir != "" && len(secret) < 32 {
			slog.Error("PULSE_COOKIE_SECRET must be at least 32 bytes when --data is configured (generate with: openssl rand -hex 32)")
			os.Exit(1)
		}
		if secret != "" && isPlaceholderCookieSecret(secret) {
			slog.Error("PULSE_COOKIE_SECRET must not use a published placeholder value (generate with: openssl rand -hex 32)")
			os.Exit(1)
		}
	}

	var sessStore session.Store
	if *dataDir != "" {
		fsStore, err := session.NewFileStore(*dataDir, session.WithFileTTL(24*time.Hour))
		if err != nil {
			slog.Error("session file store", "err", err)
			os.Exit(1)
		}
		sessStore = fsStore
	}
	var codec *session.CookieCodec
	if secret != "" {
		codec = session.NewCookieCodec([]byte(secret))
	}

	sub, err := fs.Sub(embeddedTemplates, "templates")
	if err != nil {
		slog.Error("templates", "err", err)
		os.Exit(1)
	}
	renderer, err := render.NewTemplateRenderer(render.Config{FS: sub, Reload: *dev})
	if err != nil {
		slog.Error("renderer", "err", err)
		os.Exit(1)
	}

	headersCfg := security.DefaultHeadersConfig()
	headersCfg.CustomCSP = "default-src 'self'; script-src 'self' 'nonce-{NONCE}'; style-src 'self' 'unsafe-inline'; img-src 'self' data: https://tile.openstreetmap.org; font-src 'self'; connect-src 'self'; object-src 'none'; base-uri 'self'; form-action 'self'; frame-ancestors 'none'"

	a := app.New(app.Config{
		Name:            %q,
		Description:     "Interactive vendored Leaflet + OpenStreetMap JS-Island bridged to a server-side reactive Go DAG.",
		Renderer:        renderer,
		SessionStore:    sessStore,
		CookieCodec:     codec,
		SecurityHeaders: &headersCfg,
		DevMode:         *dev,
		EnableManifest:  true,
		BookmarkURL:     true,
	})
	if err := a.Mount(&MapModule{}); err != nil {
		slog.Error("mount", "err", err)
		os.Exit(1)
	}

	if err := a.ListenAndServe(context.Background(), *addr); err != nil {
		slog.Error("server", "err", err)
		os.Exit(1)
	}
}
`, name))

	files["templates/partials/outputs.tmpl"] = []byte(`{{define "val_badge"}}<span>{{.}}</span>{{end}}

{{define "map_kpis"}}
<div class="pulse-kpi-grid">
  <div class="pulse-kpi">
    <div class="pulse-kpi-label">Active Markets</div>
    <div class="pulse-kpi-value">{{.Markets}}</div>
  </div>
  <div class="pulse-kpi">
    <div class="pulse-kpi-label">Baseline ARR</div>
    <div class="pulse-kpi-value">{{.BaseARR}}</div>
  </div>
  <div class="pulse-kpi">
    <div class="pulse-kpi-label">Projected ARR</div>
    <div class="pulse-kpi-value pulse-kpi-accent">{{.ProjARR}}</div>
  </div>
  <div class="pulse-kpi">
    <div class="pulse-kpi-label">Scenario Delta</div>
    <div class="pulse-kpi-value pulse-kpi-positive">{{.Delta}}</div>
  </div>
</div>
{{end}}

{{define "map_payload"}}<span data-island="{{.}}"></span>{{end}}

{{define "city_drilldown"}}
{{if .HasSelection}}
<div>
  <div class="is-flex is-justify-content-space-between is-align-items-center mb-2">
    <div>
      <div class="title is-5 mb-0">{{.Market.City}}</div>
      <div class="is-size-7 has-text-grey">{{.Market.Country}} · {{.Market.Region}}</div>
    </div>
    <button type="button" class="button is-small is-light"
      hx-post="/_pulse/input/selected_city" hx-vals='{"selected_city":"all"}' hx-swap="none">Clear</button>
  </div>
  <div class="columns is-mobile is-variable is-2 mt-2 mb-0">
    <div class="column">
      <div class="is-size-7 has-text-grey">Baseline ARR</div>
      <div class="has-text-weight-bold">${{printf "%.1f" .Market.BaseM}}M</div>
    </div>
    <div class="column">
      <div class="is-size-7 has-text-grey">Projected ARR</div>
      <div class="has-text-weight-bold">${{printf "%.1f" .Market.ProjM}}M</div>
    </div>
  </div>
</div>
{{else}}
<p class="is-size-7 has-text-grey mb-0">Click any bubble on the map to inspect a market via selective OOB drill-down ({{.Count}} markets shown).</p>
{{end}}
{{end}}
`)

	files["templates/pages/index.tmpl"] = []byte(`{{define "head_extra"}}
<link rel="stylesheet" href="/assets/leaflet.css">
<script src="/assets/leaflet.js"></script>
<style>
  #pulse-map-canvas { width: 100%; height: 420px; border-radius: 8px; z-index: 1; }
  html[data-theme="dark"] .leaflet-tile-pane {
    filter: invert(100%) hue-rotate(180deg) brightness(92%) contrast(90%) saturate(75%);
  }
  html[data-theme="dark"] .leaflet-container { background: #0f172a; }
</style>
{{end}}

{{define "content"}}
<div class="mb-4">
  <h1 class="title is-4 mb-1">{{.AppName}}</h1>
  <p class="is-size-7 has-text-grey">Vendored Leaflet 1.9.4 + OpenStreetMap JS-Island synced over HTMX OOB payloads with strict nonce CSP.</p>
</div>

<div id="map_kpis" class="mb-4">{{template "map_kpis" .Outputs.map_kpis}}</div>

<div class="columns">
  <div class="column is-4">
    <div class="pulse-card mb-4">
      <div class="pulse-card-title mb-3">Map Scenario</div>
      <div class="pulse-control-group">
        <label class="pulse-control-label" for="input-region">Region Focus</label>
        <div class="select is-small is-fullwidth mt-1">
          <select id="input-region" name="region" hx-post="/_pulse/input/region" hx-trigger="change" hx-swap="none">
            <option value="all" {{if eq .Inputs.region "all"}}selected{{end}}>Global (All Regions)</option>
            <option value="Americas" {{if eq .Inputs.region "Americas"}}selected{{end}}>Americas</option>
            <option value="EMEA" {{if eq .Inputs.region "EMEA"}}selected{{end}}>EMEA</option>
            <option value="Africa" {{if eq .Inputs.region "Africa"}}selected{{end}}>Africa</option>
            <option value="APAC" {{if eq .Inputs.region "APAC"}}selected{{end}}>APAC</option>
          </select>
        </div>
      </div>

      <div class="pulse-control-group mb-0">
        <div class="pulse-control-header">
          <label class="pulse-control-label" for="input-growth">Scenario Growth Boost (%)</label>
          <span id="val_growth" class="pulse-control-value">{{template "val_badge" .Outputs.val_growth}}</span>
        </div>
        <input id="input-growth" class="pulse-range" type="range" name="growth_boost" min="-20" max="50" step="1" value="{{.Inputs.growth_boost}}"
          hx-post="/_pulse/input/growth_boost" hx-trigger="input changed delay:100ms" hx-swap="none">
      </div>
    </div>

    <div class="pulse-card">
      <div class="pulse-card-title mb-2">Market Drill-Down</div>
      <div id="city_drilldown">{{template "city_drilldown" .Outputs.city_drilldown}}</div>
    </div>
  </div>

  <div class="column is-8">
    <div class="pulse-card">
      <div id="pulse-map-canvas"></div>
    </div>
  </div>
</div>

<div id="map_payload" hidden>{{template "map_payload" .Outputs.map_payload}}</div>
{{end}}

{{define "scripts_extra"}}
<script nonce="{{.CSPNonce}}">
(function() {
  if (typeof L === "undefined") return;
  var map = L.map("pulse-map-canvas", { worldCopyJump: true }).setView([20, 10], 2);
  L.tileLayer("https://tile.openstreetmap.org/{z}/{x}/{y}.png", {
    maxZoom: 18,
    attribution: "&copy; OpenStreetMap contributors"
  }).addTo(map);

  var layer = L.layerGroup().addTo(map);
  var lastRegion = null;

  function escapeHTML(str) {
    return String(str).replace(/&/g, "&amp;").replace(/</g, "&lt;").replace(/>/g, "&gt;").replace(/"/g, "&quot;");
  }

  function render(data, animate) {
    if (!data || !Array.isArray(data.markers)) return;
    layer.clearLayers();
    var isDark = document.documentElement.getAttribute("data-theme") === "dark";
    data.markers.forEach(function(m) {
      var selected = data.selected_city === m.id;
      var circle = L.circleMarker([m.lat, m.lng], {
        radius: m.radius,
        color: selected ? (isDark ? "#f8fafc" : "#0f172a") : "#ffffff",
        weight: selected ? 2.5 : 1.5,
        fillColor: m.color,
        fillOpacity: selected ? 0.92 : 0.78
      });
      circle.bindTooltip("<strong>" + escapeHTML(m.city) + "</strong><br>Projected: $" + m.proj_m.toFixed(1) + "M");
      circle.on("click", function() {
        if (typeof htmx !== "undefined") {
          htmx.ajax("POST", "/_pulse/input/selected_city", { values: { selected_city: m.id }, swap: "none" });
        }
      });
      circle.addTo(layer);
    });

    var regionChanged = lastRegion !== null && lastRegion !== data.region;
    if ((lastRegion === null || (animate && regionChanged)) && data.markers.length > 0) {
      var bounds = L.latLngBounds(data.markers.map(function(m) { return [m.lat, m.lng]; }));
      map.fitBounds(bounds, { padding: [36, 36], maxZoom: 6, animate: !!animate });
    }
    lastRegion = data.region;
  }

  if (window.PulseIsland && typeof window.PulseIsland.mount === "function") {
    window.PulseIsland.mount("map_payload", function(data, ctx) {
      render(data, ctx.reason === "oob");
    }, { watchTheme: true });
  } else {
    function readAndRender(animate) {
      var host = document.getElementById("map_payload");
      var el = host && host.querySelector("[data-island]");
      if (!el) return;
      try { render(JSON.parse(el.getAttribute("data-island")), animate); } catch (_) {}
    }
    document.body.addEventListener("htmx:oobAfterSwap", function(evt) {
      if (evt.detail && evt.detail.target && evt.detail.target.id === "map_payload") {
        readAndRender(true);
      }
    });
    readAndRender(false);
  }
})();
</script>
{{end}}
`)
	return nil
}
