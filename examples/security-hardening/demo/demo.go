// Package demo implements the Security Hardening & Rate-Limit Inspector
// showcasing Pulse's zero-dependency security package: per-client token-bucket
// security.RateLimiter with HTTP 429 + Retry-After, cryptographic per-request
// CSP nonces (security.NonceFromContext), HeadersMiddleware defense-in-depth
// headers, and trusted-proxy ClientIP extraction.
package demo

import (
	"embed"
	"fmt"
	"html"
	"io/fs"
	"net/http"
	"sync"
	"sync/atomic"
	"time"

	"github.com/MegacoderKim/pulse/app"
	"github.com/MegacoderKim/pulse/examples/internal/demokit"
	"github.com/MegacoderKim/pulse/htmx"
	"github.com/MegacoderKim/pulse/reactive"
	"github.com/MegacoderKim/pulse/security"
)

//go:embed templates/*
var embeddedTemplates embed.FS

// Demo returns the gallery metadata and constructor for Security Hardening.
func Demo() demokit.Demo {
	return demokit.Demo{
		Slug:        "security-hardening",
		Title:       "Security & Rate-Limit Inspector",
		Category:    demokit.CategoryExtensions,
		Tagline:     "Live token-bucket RateLimiter (429 Retry-After), per-request CSP nonces, and security headers.",
		Description: "Exercise Pulse's zero-dependency security primitives interactively: fire rapid probe requests to exhaust the memory-bounded security.RateLimiter and observe HTTP 429 responses, inspect cryptographic CSP nonces rotating per request, and audit every defense-in-depth HTTP header.",
		DefaultPort: 8112,
		Badges:      []string{"RateLimiter 429", "CSP Nonce", "HeadersMiddleware", "ClientIP"},
		SourcePath:  "examples/security-hardening",
		Build:       Build,
	}
}

type probeAttempt struct {
	Seq       int64
	Time      string
	ClientIP  string
	Status    int
	Remaining int
	Note      string
}

type probeState struct {
	mu       sync.Mutex
	seq      atomic.Int64
	allowed  atomic.Int64
	blocked  atomic.Int64
	attempts []probeAttempt
}

func (p *probeState) record(ip string, status, remaining int, note string) probeAttempt {
	entry := probeAttempt{
		Seq:       p.seq.Add(1),
		Time:      time.Now().UTC().Format("15:04:05.000"),
		ClientIP:  ip,
		Status:    status,
		Remaining: remaining,
		Note:      note,
	}
	if status == http.StatusOK {
		p.allowed.Add(1)
	} else {
		p.blocked.Add(1)
	}
	p.mu.Lock()
	p.attempts = append([]probeAttempt{entry}, p.attempts...)
	if len(p.attempts) > 15 {
		p.attempts = p.attempts[:15]
	}
	p.mu.Unlock()
	return entry
}

func (p *probeState) snapshot() []probeAttempt {
	p.mu.Lock()
	defer p.mu.Unlock()
	out := make([]probeAttempt, len(p.attempts))
	copy(out, p.attempts)
	return out
}

// Build constructs the Security Hardening & Rate-Limit Inspector Pulse application.
func Build(opts demokit.Options) (*demokit.Instance, error) {
	sub, err := fs.Sub(embeddedTemplates, "templates")
	if err != nil {
		return nil, err
	}
	renderer, err := demokit.NewRenderer(sub, opts.DevMode, nil)
	if err != nil {
		return nil, err
	}

	// Dedicated tight token-bucket limiter on the probe endpoint so users can
	// visibly trigger HTTP 429 Too Many Requests with 5 rapid clicks while the
	// rest of the dashboard stays completely responsive!
	probeLimiter := security.NewRateLimiter(security.RateLimitConfig{
		RequestsPerSecond: 0.5, // Refills 1 token every 2 seconds
		Burst:             4,
		MaxClients:        1024,
		IdleTTL:           5 * time.Minute,
	})
	ps := &probeState{}
	headersCfg := security.DefaultHeadersConfig()

	basePath := demokit.NormalizeBasePath(opts.BasePath)
	a := app.New(app.Config{
		Name:            "Security & Rate-Limit Inspector",
		Version:         "0.5.0",
		Description:     "Interactive security.RateLimiter, CSP nonces, and HeadersMiddleware inspector.",
		BasePath:        basePath,
		Renderer:        renderer,
		CookieCodec:     demokit.CookieCodec("security-hardening", basePath),
		SecurityHeaders: &headersCfg,
		DevMode:         opts.DevMode,
		EnableManifest:  true,
	})

	a.RegisterOutputs(
		app.OutputDef{ID: "limiter_panel", TargetID: "limiter_panel", Template: "limiter_panel"},
		app.OutputDef{ID: "headers_panel", TargetID: "headers_panel", Template: "headers_panel"},
	)

	a.OnSession(func(rt *app.Runtime) {
		rt.Output("limiter_panel", "limiter_panel", func(_ *reactive.ReadCtx) (any, error) {
			return map[string]any{
				"Allowed":  ps.allowed.Load(),
				"Blocked":  ps.blocked.Load(),
				"Tracked":  probeLimiter.TrackedClients(),
				"Attempts": ps.snapshot(),
			}, nil
		})

		rt.Output("headers_panel", "headers_panel", func(_ *reactive.ReadCtx) (any, error) {
			return map[string]any{
				"Headers": []map[string]string{
					{"Header": "Content-Security-Policy", "Value": "default-src 'self'; script-src 'self' 'nonce-<per-request-128bit>'; frame-ancestors 'none'"},
					{"Header": "X-Frame-Options", "Value": headersCfg.FrameOptions},
					{"Header": "X-Content-Type-Options", "Value": "nosniff"},
					{"Header": "Referrer-Policy", "Value": "strict-origin-when-cross-origin"},
					{"Header": "Permissions-Policy", "Value": headersCfg.PermissionsPolicy},
					{"Header": "Strict-Transport-Security", "Value": "max-age=31536000; includeSubDomains (auto-enabled on HTTPS)"},
				},
			}, nil
		})
	})

	// Real rate-limited HTTP probe endpoint demonstrating 200 vs 429 + Retry-After!
	a.Handle("POST", "/probe", "Rate-limited probe endpoint (burst=4, refill=0.5 req/s)", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ip := probeLimiter.ClientIP(r)
		allowed, remaining := probeLimiter.Allow(ip)
		nonce := security.NonceFromContext(r.Context())
		if !allowed {
			entry := ps.record(ip, http.StatusTooManyRequests, 0, "Bucket empty — HTTP 429 Retry-After: 2")
			w.Header().Set("Retry-After", "2")
			msg := fmt.Sprintf(
				`<div class="notification is-danger is-light py-2 px-3 is-size-7 mb-2"><strong>HTTP 429 Too Many Requests</strong> (probe #%d · IP <code>%s</code> · <code>Retry-After: 2</code>) — wait 2 seconds for token refill.</div>`,
				entry.Seq, html.EscapeString(ip),
			)
			frag, _ := renderer.RenderFragment(r.Context(), "limiter_panel", map[string]any{
				"Allowed":  ps.allowed.Load(),
				"Blocked":  ps.blocked.Load(),
				"Tracked":  probeLimiter.TrackedClients(),
				"Attempts": ps.snapshot(),
			})
			body := msg + htmx.WrapOOB("div", "limiter_panel", "innerHTML", string(frag))
			htmx.WriteHTML(w, http.StatusTooManyRequests, []byte(body))
			return
		}

		entry := ps.record(ip, http.StatusOK, remaining, fmt.Sprintf("Allowed · fresh CSP nonce %s…", truncateNonce(nonce)))
		msg := fmt.Sprintf(
			`<div class="notification is-success is-light py-2 px-3 is-size-7 mb-2"><strong>HTTP 200 OK</strong> (probe #%d · remaining burst: <strong>%d</strong> · CSP nonce: <code>%s</code>)</div>`,
			entry.Seq, remaining, html.EscapeString(nonce),
		)
		frag, _ := renderer.RenderFragment(r.Context(), "limiter_panel", map[string]any{
			"Allowed":  ps.allowed.Load(),
			"Blocked":  ps.blocked.Load(),
			"Tracked":  probeLimiter.TrackedClients(),
			"Attempts": ps.snapshot(),
		})
		body := msg + htmx.WrapOOB("div", "limiter_panel", "innerHTML", string(frag))
		htmx.WriteHTML(w, http.StatusOK, []byte(body))
	}))

	// Action that fires a burst of 6 probes server-side to immediately show 429 throttling.
	a.RegisterAction(app.ActionDef{
		Name:        "burst_test",
		Description: "Fire a 6-request synthetic burst against security.RateLimiter to demonstrate token-bucket throttling",
		Handler: func(ac *app.ActionContext) error {
			ip := probeLimiter.ClientIP(ac.Request)
			okCount, blockedCount := 0, 0
			for i := 0; i < 6; i++ {
				ok, rem := probeLimiter.Allow(ip)
				if ok {
					okCount++
					ps.record(ip, http.StatusOK, rem, fmt.Sprintf("Burst %d/6 allowed", i+1))
				} else {
					blockedCount++
					ps.record(ip, http.StatusTooManyRequests, 0, fmt.Sprintf("Burst %d/6 throttled (429)", i+1))
				}
			}
			ac.Refresh("limiter_panel")
			ac.Toast("is-warning", fmt.Sprintf("Fired 6-request burst from %s: %d allowed, %d throttled (HTTP 429).", ip, okCount, blockedCount))
			return nil
		},
	})

	return &demokit.Instance{App: a}, nil
}

func truncateNonce(n string) string {
	if len(n) <= 8 {
		return n
	}
	return n[:8]
}
