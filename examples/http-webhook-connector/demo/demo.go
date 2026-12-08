// Package demo implements the HTTP/JSON API Connector & Webhook Receiver
// showcasing zero-dependency net/http JSON API consumption with retry & fault
// tolerance alongside a public HMAC-SHA256-verified webhook ingestion endpoint
// (HandlePublic) that streams live webhook deliveries to connected browsers via
// sse.Broker.
package demo

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"embed"
	"fmt"
	"html"
	"io"
	"io/fs"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/MegacoderKim/pulse/app"
	"github.com/MegacoderKim/pulse/examples/internal/demokit"
	"github.com/MegacoderKim/pulse/reactive"
	"github.com/MegacoderKim/pulse/sse"
)

//go:embed templates/*
var embeddedTemplates embed.FS

// Demo returns the gallery metadata and constructor for HTTP & Webhook Connector.
func Demo() demokit.Demo {
	return demokit.Demo{
		Slug:        "http-webhook-connector",
		Title:       "HTTP/JSON & Webhook Connector",
		Category:    demokit.CategoryExtensions,
		Tagline:     "Zero-dep JSON REST client with retry/error boundary + HMAC-verified webhook receiver over SSE.",
		Description: "Connect Pulse to external REST APIs using Go's stdlib net/http with fault injection, automatic retries, and graceful error states, while ingesting HMAC-SHA256-signed webhooks via HandlePublic and streaming events live via sse.Broker.",
		DefaultPort: 8117,
		Badges:      []string{"net/http JSON", "Retry & Faults", "HandlePublic", "HMAC Webhook", "SSE"},
		SourcePath:  "examples/http-webhook-connector",
		Build:       Build,
	}
}

type deploymentRecord struct {
	ID      string `json:"id"`
	Service string `json:"service"`
	Env     string `json:"env"`
	Version string `json:"version"`
	Status  string `json:"status"`
}

type webhookEntry struct {
	Time    string
	Event   string
	Source  string
	Status  string
	Summary string
}

// Build constructs the HTTP/JSON API Connector & Webhook Receiver Pulse app.
func Build(opts demokit.Options) (*demokit.Instance, error) {
	sub, err := fs.Sub(embeddedTemplates, "templates")
	if err != nil {
		return nil, err
	}
	renderer, err := demokit.NewRenderer(sub, opts.DevMode, nil)
	if err != nil {
		return nil, err
	}

	// Self-contained loopback mock JSON REST upstream so the demo works offline
	// with zero external setup and lets users toggle fault-injection modes live!
	var faultMode atomic.Value
	faultMode.Store("healthy")
	var flakyCounter atomic.Int64

	upstreamMux := http.NewServeMux()
	upstreamMux.HandleFunc("GET /v1/deployments", func(w http.ResponseWriter, r *http.Request) {
		mode, _ := faultMode.Load().(string)
		switch mode {
		case "down":
			http.Error(w, `{"error":"upstream maintenance 503"}`, http.StatusServiceUnavailable)
			return
		case "flaky":
			// Fail odd attempts, succeed on retry!
			if flakyCounter.Add(1)%2 == 1 {
				http.Error(w, `{"error":"transient 503 — retry"}`, http.StatusServiceUnavailable)
				return
			}
		}
		envFilter := r.URL.Query().Get("env")
		all := []deploymentRecord{
			{ID: "dep-901", Service: "checkout-api", Env: "production", Version: "v2.14.0", Status: "healthy"},
			{ID: "dep-902", Service: "billing-worker", Env: "production", Version: "v1.8.3", Status: "healthy"},
			{ID: "dep-903", Service: "search-indexer", Env: "staging", Version: "v3.0.0-rc2", Status: "canary"},
			{ID: "dep-904", Service: "edge-router", Env: "staging", Version: "v1.22.1", Status: "healthy"},
		}
		var out []deploymentRecord
		for _, d := range all {
			if envFilter == "" || envFilter == "all" || d.Env == envFilter {
				out = append(out, d)
			}
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(out)
	})

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	upstreamSrv := &http.Server{Handler: upstreamMux, ReadHeaderTimeout: 5 * time.Second}
	go func() { _ = upstreamSrv.Serve(ln) }()
	upstreamBase := "http://" + ln.Addr().String()

	httpClient := &http.Client{Timeout: 3 * time.Second}
	fetchDeployments := func(ctx context.Context, env string) ([]deploymentRecord, int, error) {
		var lastErr error
		attempts := 0
		for attempt := 1; attempt <= 2; attempt++ {
			attempts = attempt
			req, err := http.NewRequestWithContext(ctx, http.MethodGet, upstreamBase+"/v1/deployments?env="+url.QueryEscape(env), nil)
			if err != nil {
				return nil, attempts, err
			}
			resp, err := httpClient.Do(req)
			if err != nil {
				lastErr = err
				continue
			}
			body, readErr := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
			_ = resp.Body.Close()
			if readErr != nil {
				lastErr = readErr
				continue
			}
			if resp.StatusCode != http.StatusOK {
				lastErr = fmt.Errorf("upstream HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
				continue
			}
			var items []deploymentRecord
			if err := json.Unmarshal(body, &items); err != nil {
				return nil, attempts, err
			}
			return items, attempts, nil
		}
		return nil, attempts, lastErr
	}

	// Random ephemeral webhook signing secret for HMAC-SHA256 verification.
	webhookSecret := make([]byte, 32)
	_, _ = rand.Read(webhookSecret)

	signBody := func(body []byte) string {
		mac := hmac.New(sha256.New, webhookSecret)
		mac.Write(body)
		return "sha256=" + hex.EncodeToString(mac.Sum(nil))
	}

	broker := sse.NewBroker(sse.WithHeartbeat(15 * time.Second))
	var whMu sync.RWMutex
	var webhooks []webhookEntry
	appendWebhook := func(entry webhookEntry) {
		whMu.Lock()
		webhooks = append([]webhookEntry{entry}, webhooks...)
		if len(webhooks) > 12 {
			webhooks = webhooks[:12]
		}
		whMu.Unlock()
		row := fmt.Sprintf(`<li class="is-size-7 py-1" style="border-bottom:1px solid var(--pulse-border);"><code>%s</code> <strong>%s</strong> (%s) — %s</li>`,
			html.EscapeString(entry.Time), html.EscapeString(entry.Event), html.EscapeString(entry.Status), html.EscapeString(entry.Summary))
		broker.Publish("webhooks", sse.Event{Name: "webhook", Data: row})
	}

	basePath := demokit.NormalizeBasePath(opts.BasePath)
	a := app.New(app.Config{
		Name:           "HTTP/JSON & Webhook Connector",
		Version:        "0.7.0",
		Description:    "Stdlib net/http JSON connector with retries + HMAC-verified webhook receiver over SSE.",
		BasePath:       basePath,
		Renderer:       renderer,
		CookieCodec:    demokit.CookieCodec("http-webhook-connector", basePath),
		DevMode:        opts.DevMode,
		EnableManifest: true,
	})

	envIn := app.SelectInput("env", "Environment Filter", "all", []string{"all", "production", "staging"})
	modeIn := app.SelectInput("upstream_mode", "Upstream Mode", "healthy", []string{"healthy", "flaky", "down"})
	a.RegisterInputs(envIn, modeIn)
	a.RegisterOutputs(
		app.OutputDef{ID: "deployments_panel", TargetID: "deployments_panel", Template: "deployments_panel", Deps: []string{"env", "upstream_mode"}},
		app.OutputDef{ID: "webhook_panel", TargetID: "webhook_panel", Template: "webhook_panel"},
	)

	a.OnSession(func(rt *app.Runtime) {
		envSig := app.Bind(rt, envIn)
		modeSig := app.Bind(rt, modeIn)

		rt.Output("deployments_panel", "deployments_panel", func(r *reactive.ReadCtx) (any, error) {
			mode := modeSig.Get(r)
			faultMode.Store(mode)
			items, attempts, fetchErr := fetchDeployments(context.Background(), envSig.Get(r))
			errText := ""
			if fetchErr != nil {
				errText = fetchErr.Error()
			}
			return map[string]any{
				"BasePath": basePath,
				"Upstream": upstreamBase + "/v1/deployments",
				"Mode":     mode,
				"Attempts": attempts,
				"Items":    items,
				"Error":    errText,
			}, nil
		}, app.WithInputDeps(envIn, modeIn))

		rt.Output("webhook_panel", "webhook_panel", func(_ *reactive.ReadCtx) (any, error) {
			whMu.RLock()
			cp := append([]webhookEntry(nil), webhooks...)
			whMu.RUnlock()
			return map[string]any{"Webhooks": cp}, nil
		})
	})

	// Public HMAC-SHA256-verified webhook ingestion endpoint.
	a.HandlePublic("POST", "/webhooks/ingest", "Receive HMAC-SHA256 signed webhooks (X-Pulse-Signature)", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(io.LimitReader(r.Body, 256<<10))
		if err != nil {
			http.Error(w, "read failed", http.StatusBadRequest)
			return
		}
		gotSig := strings.TrimSpace(r.Header.Get("X-Pulse-Signature"))
		wantSig := signBody(body)
		if !hmac.Equal([]byte(gotSig), []byte(wantSig)) {
			appendWebhook(webhookEntry{
				Time:    time.Now().UTC().Format("15:04:05"),
				Event:   "rejected",
				Source:  "webhook",
				Status:  "401 Bad HMAC",
				Summary: "Invalid X-Pulse-Signature rejected",
			})
			http.Error(w, `{"error":"invalid signature"}`, http.StatusUnauthorized)
			return
		}
		var payload struct {
			Event   string `json:"event"`
			Service string `json:"service"`
			Message string `json:"message"`
		}
		if err := json.Unmarshal(body, &payload); err != nil {
			http.Error(w, "invalid json", http.StatusBadRequest)
			return
		}
		appendWebhook(webhookEntry{
			Time:    time.Now().UTC().Format("15:04:05"),
			Event:   payload.Event,
			Source:  payload.Service,
			Status:  "202 Verified",
			Summary: payload.Message,
		})
		w.WriteHeader(http.StatusAccepted)
		_, _ = w.Write([]byte(`{"accepted":true}`))
	}))

	a.Handle("GET", "/events", "SSE stream delivering accepted webhook notifications live", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		broker.ServeTopic(w, r, "webhooks", &sse.Event{Name: "status", Data: "Webhook SSE live"})
	}))

	a.RegisterAction(app.ActionDef{
		Name:        "retry_fetch",
		Description: "Retry upstream JSON fetch immediately",
		Handler: func(ac *app.ActionContext) error {
			ac.Refresh("deployments_panel")
			ac.Toast("is-info", "Refetched JSON deployments from upstream REST API.")
			return nil
		},
	})

	a.RegisterAction(app.ActionDef{
		Name:        "send_webhook",
		Description: "Dispatch a signed or tampered test webhook into /webhooks/ingest",
		Handler: func(ac *app.ActionContext) error {
			tamper := ac.Params.Get("tamper") == "1"
			raw, _ := json.Marshal(map[string]string{
				"event":   "deploy.completed",
				"service": "checkout-api",
				"message": "Rolled out v2.14.1 across 6 pods",
			})
			sig := signBody(raw)
			if tamper {
				sig = "sha256=deadbeef0000"
			}
			// Call our own webhook handler cleanly via in-process request.
			req, _ := http.NewRequestWithContext(ac, http.MethodPost, "/webhooks/ingest", bytes.NewReader(raw))
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("X-Pulse-Signature", sig)
			rec := &statusRecorder{header: make(http.Header)}
			a.Handler().ServeHTTP(rec, req)
			ac.Refresh("webhook_panel")
			if rec.status == http.StatusAccepted {
				ac.Toast("is-success", "Signed webhook verified (HMAC-SHA256 matched -> HTTP 202 Accepted) and broadcast via SSE!")
			} else {
				ac.Toast("is-danger", fmt.Sprintf("Tampered webhook rejected with HTTP %d Unauthorized!", rec.status))
			}
			return nil
		},
	})

	return &demokit.Instance{
		App: a,
		Close: func() error {
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			_ = upstreamSrv.Shutdown(ctx)
			return a.Close()
		},
	}, nil
}

type statusRecorder struct {
	header http.Header
	status int
}

func (s *statusRecorder) Header() http.Header         { return s.header }
func (s *statusRecorder) Write(b []byte) (int, error) { return len(b), nil }
func (s *statusRecorder) WriteHeader(code int)        { s.status = code }
