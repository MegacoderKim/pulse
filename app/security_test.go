package app_test

import (
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/MegacoderKim/pulse/app"
	"github.com/MegacoderKim/pulse/reactive"
	"github.com/MegacoderKim/pulse/render"
	"github.com/MegacoderKim/pulse/security"
	"github.com/MegacoderKim/pulse/telemetry"
)

func TestSecurityRuntimeCapBodyLimitPrincipalBindingOpsRoleAndRateLimit(t *testing.T) {
	fsys := fstest.MapFS{
		"base.tmpl":         &fstest.MapFile{Data: []byte(`{{define "base"}}<script nonce="{{.CSPNonce}}"></script>{{template "content" .}}{{end}}`)},
		"partials/out.tmpl": &fstest.MapFile{Data: []byte(`{{define "val"}}R={{fmtFloat 1 .}}{{end}}`)},
		"pages/index.tmpl":  &fstest.MapFile{Data: []byte(`{{define "content"}}<div id="val">{{template "val" .Outputs.val}}</div>{{end}}`)},
	}
	renderer, err := render.NewTemplateRenderer(render.Config{FS: fsys})
	if err != nil {
		t.Fatal(err)
	}

	rateIn := app.FloatInput("rate", "Rate", 2.0, app.FloatRange(0, 10))
	a := app.New(app.Config{
		Name:              "HardenedApp",
		Renderer:          renderer,
		Telemetry:         telemetry.NewCollector(nil),
		EnableManifest:    true,
		OpsRole:           "admin",
		MaxActiveRuntimes: 3,
		MaxBodyBytes:      64,
		RateLimiter: security.NewRateLimiter(security.RateLimitConfig{
			RequestsPerSecond: 100,
			Burst:             50,
		}),
		Logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
		Authenticator: func(r *http.Request) (*app.Principal, error) {
			u := r.Header.Get("X-User")
			if u == "" {
				return nil, nil
			}
			role := r.Header.Get("X-Role")
			return &app.Principal{ID: u, Name: u, Roles: []string{role}}, nil
		},
	})
	defer a.Close()

	a.RegisterInputs(rateIn)
	a.OnSession(func(rt *app.Runtime) {
		sig := app.Bind(rt, rateIn)
		rt.Output("val", "val", func(r *reactive.ReadCtx) (any, error) {
			return sig.Get(r), nil
		})
	})
	a.RegisterAction(app.ActionDef{
		Name:    "echo",
		Handler: func(ac *app.ActionContext) error { return nil },
	})

	h := a.Handler()

	// 1. Security headers + nonce CSP match PageData.CSPNonce.
	rec1 := httptest.NewRecorder()
	h.ServeHTTP(rec1, httptest.NewRequest(http.MethodGet, "/", nil))
	if rec1.Header().Get("X-Frame-Options") != "DENY" {
		t.Fatalf("missing X-Frame-Options: DENY")
	}
	csp := rec1.Header().Get("Content-Security-Policy")
	if !strings.Contains(csp, "script-src 'self' 'nonce-") || !strings.Contains(rec1.Body.String(), `<script nonce="`) {
		t.Fatalf("expected nonce CSP matching rendered script tag: csp=%q body=%q", csp, rec1.Body.String())
	}

	// 2. Bounded runtime cache (MaxActiveRuntimes = 3): 10 cookie-less GETs never exceed 3 active runtimes.
	for i := 0; i < 10; i++ {
		r := httptest.NewRecorder()
		h.ServeHTTP(r, httptest.NewRequest(http.MethodGet, "/", nil))
	}
	hRec := httptest.NewRecorder()
	h.ServeHTTP(hRec, httptest.NewRequest(http.MethodGet, "/healthz", nil))
	var health map[string]any
	_ = json.Unmarshal(hRec.Body.Bytes(), &health)
	if int(health["active_sessions"].(float64)) > 3 {
		t.Fatalf("active_sessions exceeded MaxActiveRuntimes=3: %+v", health)
	}

	// 3. Oversized body (> 64 bytes) rejected with 413 Payload Too Large across input, batch, and action.
	huge := "rate=" + strings.Repeat("1", 128)
	for _, ep := range []string{"/_pulse/input/rate", "/_pulse/inputs", "/_pulse/action/echo"} {
		req := httptest.NewRequest(http.MethodPost, ep, strings.NewReader(huge))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Set("HX-Request", "true")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusRequestEntityTooLarge {
			t.Fatalf("POST %s oversized payload expected 413, got %d", ep, rec.Code)
		}
	}

	// 4. Session fixation defense & cross-user hijack rejection:
	// Anonymous sets rate=7.5 -> logs in as alice -> cookie rotates & keeps rate=7.5 -> bob replays alice's cookie -> rejected (gets default 2.0).
	anonGet := httptest.NewRecorder()
	h.ServeHTTP(anonGet, httptest.NewRequest(http.MethodGet, "/", nil))
	anonCookie := anonGet.Result().Cookies()[0]

	anonSet := httptest.NewRequest(http.MethodPost, "/_pulse/input/rate", strings.NewReader("rate=7.5"))
	anonSet.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	anonSet.Header.Set("HX-Request", "true")
	anonSet.AddCookie(anonCookie)
	h.ServeHTTP(httptest.NewRecorder(), anonSet)

	aliceLogin := httptest.NewRequest(http.MethodGet, "/", nil)
	aliceLogin.Header.Set("X-User", "alice")
	aliceLogin.Header.Set("X-Role", "viewer")
	aliceLogin.AddCookie(anonCookie)
	aliceRec := httptest.NewRecorder()
	h.ServeHTTP(aliceRec, aliceLogin)
	if !strings.Contains(aliceRec.Body.String(), "R=7.5") {
		t.Fatalf("alice should keep migrated state R=7.5, got %s", aliceRec.Body.String())
	}
	aliceCookies := aliceRec.Result().Cookies()
	if len(aliceCookies) == 0 || aliceCookies[0].Value == anonCookie.Value {
		t.Fatalf("expected rotated session cookie on anonymous->authenticated transition")
	}

	// Bob tries to replay Alice's signed cookie -> must NOT see Alice's R=7.5!
	bobHijack := httptest.NewRequest(http.MethodGet, "/", nil)
	bobHijack.Header.Set("X-User", "bob")
	bobHijack.Header.Set("X-Role", "viewer")
	bobHijack.AddCookie(aliceCookies[0])
	bobRec := httptest.NewRecorder()
	h.ServeHTTP(bobRec, bobHijack)
	if !strings.Contains(bobRec.Body.String(), "R=2.0") {
		t.Fatalf("bob replaying alice's cookie leaked state! got %s", bobRec.Body.String())
	}

	// 5. OpsRole gating on /_pulse/manifest and /metrics: anon -> 401, viewer -> 403, admin -> 200.
	for _, ep := range []string{"/_pulse/manifest", "/metrics"} {
		r401 := httptest.NewRecorder()
		h.ServeHTTP(r401, httptest.NewRequest(http.MethodGet, ep, nil))
		if r401.Code != http.StatusUnauthorized {
			t.Fatalf("anon %s expected 401, got %d", ep, r401.Code)
		}

		req403 := httptest.NewRequest(http.MethodGet, ep, nil)
		req403.Header.Set("X-User", "bob")
		req403.Header.Set("X-Role", "viewer")
		r403 := httptest.NewRecorder()
		h.ServeHTTP(r403, req403)
		if r403.Code != http.StatusForbidden {
			t.Fatalf("viewer %s expected 403, got %d", ep, r403.Code)
		}

		req200 := httptest.NewRequest(http.MethodGet, ep, nil)
		req200.Header.Set("X-User", "root")
		req200.Header.Set("X-Role", "admin")
		r200 := httptest.NewRecorder()
		h.ServeHTTP(r200, req200)
		if r200.Code != http.StatusOK {
			t.Fatalf("admin %s expected 200, got %d", ep, r200.Code)
		}
	}
}

func TestRequireAuthEnforcesVerifiedPrincipalExceptHealthAndAssets(t *testing.T) {
	fsys := fstest.MapFS{
		"base.tmpl":         &fstest.MapFile{Data: []byte(`{{define "base"}}{{template "content" .}}{{end}}`)},
		"partials/out.tmpl": &fstest.MapFile{Data: []byte(`{{define "val"}}secret-data:{{fmtFloat 1 .}}{{end}}`)},
		"pages/index.tmpl":  &fstest.MapFile{Data: []byte(`{{define "content"}}<div id="val">{{template "val" .Outputs.val}}</div>{{end}}`)},
	}
	renderer, err := render.NewTemplateRenderer(render.Config{FS: fsys})
	if err != nil {
		t.Fatal(err)
	}

	rateIn := app.FloatInput("rate", "Rate", 2.0, app.FloatRange(0, 10))
	a := app.New(app.Config{
		Name:           "ProtectedApp",
		Renderer:       renderer,
		Telemetry:      telemetry.NewCollector(nil),
		EnableManifest: true,
		RequireAuth:    true,
		Logger:         slog.New(slog.NewTextHandler(io.Discard, nil)),
		Authenticator: func(r *http.Request) (*app.Principal, error) {
			u := r.Header.Get("X-Forwarded-User")
			if u == "" {
				return nil, nil
			}
			return &app.Principal{ID: u, Name: u, Roles: []string{"viewer"}}, nil
		},
	})
	defer a.Close()

	a.RegisterInputs(rateIn)
	a.OnSession(func(rt *app.Runtime) {
		sig := app.Bind(rt, rateIn)
		rt.Output("val", "val", func(r *reactive.ReadCtx) (any, error) {
			return sig.Get(r), nil
		})
	})
	a.RegisterAction(app.ActionDef{
		Name:    "ping",
		Handler: func(ac *app.ActionContext) error { return nil },
	})
	a.Handle("GET", "/custom-data", "Private custom endpoint", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("private-custom-payload"))
	}))

	h := a.Handler()

	// 1. Anonymous requests to all data/ops/custom routes MUST return 401 without leaking data.
	anonCases := []struct {
		method string
		path   string
		body   string
	}{
		{http.MethodGet, "/", ""},
		{http.MethodPost, "/_pulse/input/rate", "rate=4.0"},
		{http.MethodPost, "/_pulse/inputs", "rate=4.0"},
		{http.MethodPost, "/_pulse/action/ping", ""},
		{http.MethodPost, "/_pulse/reset", ""},
		{http.MethodGet, "/_pulse/manifest", ""},
		{http.MethodGet, "/metrics", ""},
		{http.MethodGet, "/custom-data", ""},
	}
	for _, tc := range anonCases {
		req := httptest.NewRequest(tc.method, tc.path, strings.NewReader(tc.body))
		if tc.body != "" {
			req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("anonymous %s %s expected 401, got %d (%s)", tc.method, tc.path, rec.Code, rec.Body.String())
		}
		if strings.Contains(rec.Body.String(), "secret-data") || strings.Contains(rec.Body.String(), "private-custom-payload") {
			t.Fatalf("anonymous %s %s leaked response data", tc.method, tc.path)
		}
	}

	// 2. Operational health probe and static Pulse assets remain reachable anonymously.
	healthRec := httptest.NewRecorder()
	h.ServeHTTP(healthRec, httptest.NewRequest(http.MethodGet, "/healthz", nil))
	if healthRec.Code != http.StatusOK || !strings.Contains(healthRec.Body.String(), `"status":"ok"`) {
		t.Fatalf("anonymous GET /healthz expected 200 ok, got %d %s", healthRec.Code, healthRec.Body.String())
	}
	assetRec := httptest.NewRecorder()
	h.ServeHTTP(assetRec, httptest.NewRequest(http.MethodGet, "/_pulse/assets/pulse.css", nil))
	if assetRec.Code != http.StatusOK {
		t.Fatalf("anonymous GET /_pulse/assets/pulse.css expected 200, got %d", assetRec.Code)
	}

	// 3. Authenticated principal succeeds on data and custom routes.
	authReq := httptest.NewRequest(http.MethodGet, "/", nil)
	authReq.Header.Set("X-Forwarded-User", "viewer@corp.example")
	authRec := httptest.NewRecorder()
	h.ServeHTTP(authRec, authReq)
	if authRec.Code != http.StatusOK || !strings.Contains(authRec.Body.String(), "secret-data:2.0") {
		t.Fatalf("authenticated GET / expected 200 with output, got %d %s", authRec.Code, authRec.Body.String())
	}
}
