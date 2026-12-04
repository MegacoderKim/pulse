package main

import (
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

func runNew(args []string) error {
	// Support flags placed either before or after <app-name> (Go's flag package
	// stops parsing at the first positional argument).
	var flagArgs, posArgs []string
	for i := 0; i < len(args); i++ {
		a := args[i]
		if strings.HasPrefix(a, "-") {
			flagArgs = append(flagArgs, a)
			if !strings.Contains(a, "=") && i+1 < len(args) {
				i++
				flagArgs = append(flagArgs, args[i])
			}
		} else {
			posArgs = append(posArgs, a)
		}
	}

	fs := flag.NewFlagSet("new", flag.ContinueOnError)
	modulePath := fs.String("module", "", "Go module path (defaults to app name)")
	pulseDir := fs.String("pulse-dir", "", "Optional local path to Pulse repo (adds go.mod replace directive)")
	pulseVersion := fs.String("pulse-version", "", "Optional Pulse module version to require (defaults to latest published release)")
	if err := fs.Parse(flagArgs); err != nil {
		return err
	}
	if len(posArgs) < 1 {
		return fmt.Errorf("usage: pulse new <app-name> [--module <path>] [--pulse-dir <local-pulse-path>] [--pulse-version <vX.Y.Z>]")
	}

	name := strings.TrimSpace(posArgs[0])
	if name == "" || name == "." || name == ".." || strings.Contains(name, "..") || strings.ContainsAny(name, `/\`) || filepath.Base(name) != name {
		return fmt.Errorf("invalid app name %q", name)
	}

	mod := *modulePath
	if mod == "" {
		mod = name
	}

	targetDir, err := filepath.Abs(name)
	if err != nil {
		return err
	}
	// #nosec G703 -- CLI scaffolder intentionally targets a single validated subdirectory name under cwd.
	if _, err := os.Stat(targetDir); err == nil {
		return fmt.Errorf("directory %q already exists", targetDir)
	}

	reqVersion := strings.TrimSpace(*pulseVersion)
	if reqVersion == "" {
		_, reqVersion = effectiveVersions()
	}
	if !strings.HasPrefix(reqVersion, "v") {
		return fmt.Errorf("invalid --pulse-version %q: must start with 'v'", reqVersion)
	}
	replaceLine := ""
	if *pulseDir != "" {
		absPulse, err := filepath.Abs(*pulseDir)
		if err != nil {
			return err
		}
		reqVersion = "v0.0.0"
		replaceLine = fmt.Sprintf("\nreplace github.com/MegacoderKim/pulse => %s\n", absPulse)
	}

	files := map[string]string{
		"go.mod": fmt.Sprintf(`module %s

go 1.25

require github.com/MegacoderKim/pulse %s
%s`, mod, reqVersion, replaceLine),

		"main.go": fmt.Sprintf(`package main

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
`, name),

		"Dockerfile": `FROM golang:1.27-alpine AS builder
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
`,

		"docker-compose.yml": `services:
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
`,

		"Caddyfile": `{$APP_DOMAIN:localhost} {
	encode zstd gzip
	reverse_proxy app:8080 {
		# Disable response buffering so Pulse SSE streams reach browsers immediately.
		flush_interval -1
		header_up X-Forwarded-Proto {scheme}
	}
}
`,

		".env.example": `# Public DNS name pointed at your VM (Caddy obtains Let's Encrypt TLS automatically)
APP_DOMAIN=app.example.com

# Persistent >=32-byte HMAC signing secret for session cookies (required; run: openssl rand -hex 32)
PULSE_COOKIE_SECRET=
`,

		".dockerignore": `.git
.env
*.log
`,

		"templates/base.tmpl": `{{define "base"}}<!DOCTYPE html>
<html lang="en" data-theme="light">
<head>
  <meta charset="utf-8">
  <meta name="viewport" content="width=device-width, initial-scale=1">
  <title>{{.AppName}}</title>
  <link rel="stylesheet" href="/_pulse/assets/bulma.min.css">
  <link rel="stylesheet" href="/_pulse/assets/pulse.css">
  <script src="/_pulse/assets/pulse.js"></script>
  <script src="/_pulse/assets/htmx.min.js" defer></script>
</head>
<body>
  <nav class="navbar pulse-navbar">
    <div class="container is-max-desktop">
      <div class="navbar-brand">
        <a class="navbar-item" href="/"><span class="pulse-brand-badge"><span class="pulse-brand-dot"></span><span>{{.AppName}}</span></span></a>
      </div>
      <div class="navbar-menu is-active">
        <div class="navbar-end">
          <div class="navbar-item"><button type="button" class="button is-small is-light pulse-theme-btn" data-pulse-theme-toggle>☾ Dark</button></div>
        </div>
      </div>
    </div>
  </nav>
  <section class="section">
    <div class="container is-max-desktop">
      <div id="pulse-global-error"></div>
      {{template "content" .}}
    </div>
  </section>
</body>
</html>{{end}}
`,

		"templates/partials/outputs.tmpl": `{{define "val_badge"}}<span>{{.}}</span>{{end}}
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
`,

		"templates/pages/index.tmpl": `{{define "content"}}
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
`,
	}

	for rel, content := range files {
		full := filepath.Join(targetDir, rel)
		// #nosec G703 -- rel is a hardcoded scaffold filename joined under validated targetDir.
		if err := os.MkdirAll(filepath.Dir(full), 0o750); err != nil {
			return err
		}
		// #nosec G703 -- rel is a hardcoded scaffold filename joined under validated targetDir.
		if err := os.WriteFile(full, []byte(content), 0o600); err != nil {
			return err
		}
	}

	fmt.Print(formatNewNextSteps(targetDir, name))
	return nil
}

func formatNewNextSteps(targetDir, name string) string {
	return fmt.Sprintf("Created Pulse app in %s\n\nNext steps:\n  cd %s\n  go mod tidy\n  pulse dev --addr :8080\n", targetDir, name)
}
