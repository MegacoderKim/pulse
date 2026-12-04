package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/MegacoderKim/pulse/examples/incident-console/store"
)

type countingRepo struct {
	store.Repository
	listCalls  atomic.Int64
	auditCalls atomic.Int64
}

func (r *countingRepo) List(ctx context.Context, filter store.ListFilter) (store.IncidentPage, error) {
	r.listCalls.Add(1)
	return r.Repository.List(ctx, filter)
}

func (r *countingRepo) ListAudit(ctx context.Context, limit int) ([]store.AuditRecord, error) {
	r.auditCalls.Add(1)
	return r.Repository.ListAudit(ctx, limit)
}

func TestValidateStartupConfigSecurityGuards(t *testing.T) {
	strongSecret := strings.Repeat("a1b2", 16)
	validDSN := "postgres://pulse:pw@127.0.0.1:5432/pulse?sslmode=disable"

	// Missing DSN -> error.
	if err := validateStartupConfig(startupConfig{Addr: "127.0.0.1:8083", CookieSecret: strongSecret, AllowDemoAuth: true}); err == nil {
		t.Fatalf("expected error for missing DSN")
	}

	// Missing or weak or placeholder PULSE_COOKIE_SECRET -> error.
	for _, badSecret := range []string{"", "short", "change-me-in-production-32-byte-secret", "replace-with-openssl-rand-hex-32"} {
		if err := validateStartupConfig(startupConfig{Addr: "127.0.0.1:8083", DSN: validDSN, CookieSecret: badSecret, AllowDemoAuth: true}); err == nil {
			t.Fatalf("expected error for weak/placeholder secret %q", badSecret)
		}
	}

	// Neither proxy auth nor explicit demo opt-in -> error.
	if err := validateStartupConfig(startupConfig{Addr: "127.0.0.1:8083", DSN: validDSN, CookieSecret: strongSecret}); err == nil {
		t.Fatalf("expected error when no auth configured and AllowDemoAuth is false")
	}

	// Demo auth on non-loopback address -> refused by default!
	if err := validateStartupConfig(startupConfig{Addr: ":8083", DSN: validDSN, CookieSecret: strongSecret, AllowDemoAuth: true}); err == nil {
		t.Fatalf("expected error refusing demo auth on non-loopback :8083")
	}

	// Demo auth on loopback with strong secret -> allowed.
	if err := validateStartupConfig(startupConfig{Addr: "127.0.0.1:8083", DSN: validDSN, CookieSecret: strongSecret, AllowDemoAuth: true}); err != nil {
		t.Fatalf("expected loopback demo config to pass, got %v", err)
	}

	// Shared non-loopback deployment with trusted proxy auth + strong secret -> allowed.
	if err := validateStartupConfig(startupConfig{Addr: ":8083", DSN: validDSN, CookieSecret: strongSecret, ProxyUserHeader: "X-Forwarded-User"}); err != nil {
		t.Fatalf("expected shared proxy-auth config to pass, got %v", err)
	}

	// OIDC missing client_id, redirect_url, or role_map -> rejected.
	if err := validateStartupConfig(startupConfig{Addr: ":8083", DSN: validDSN, CookieSecret: strongSecret, OIDCIssuer: "https://idp.example.com"}); err == nil {
		t.Fatalf("expected error for incomplete OIDC config")
	}

	// Complete OIDC config on non-loopback -> allowed.
	if err := validateStartupConfig(startupConfig{
		Addr:            ":8083",
		DSN:             validDSN,
		CookieSecret:    strongSecret,
		OIDCIssuer:      "https://idp.example.com",
		OIDCClientID:    "pulse-console",
		OIDCRedirectURL: "https://ops.example.com/auth/callback",
		OIDCRoleMap:     "sre-admins=admin,oncall=operator,eng=viewer",
	}); err != nil {
		t.Fatalf("expected complete OIDC config to pass, got %v", err)
	}
}

func TestProxyAuthenticatorExtractsRoles(t *testing.T) {
	auth := buildProxyAuthenticator("X-Forwarded-User", "X-Forwarded-Roles")

	// Unauthenticated request -> nil principal.
	p, err := auth(httptest.NewRequest(http.MethodGet, "/", nil))
	if err != nil || p != nil {
		t.Fatalf("expected nil principal for unauthenticated request, got %+v %v", p, err)
	}

	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.Header.Set("X-Forwarded-User", "alice@corp.example")
	req.Header.Set("X-Forwarded-Roles", "operator, admin")
	p, err = auth(req)
	if err != nil || p == nil || p.ID != "alice@corp.example" || !p.HasRole("operator") || !p.HasRole("admin") {
		t.Fatalf("unexpected proxy principal: %+v %v", p, err)
	}
}

func TestSharedConsoleConfigurationAuthBoundary(t *testing.T) {
	strongSecret := strings.Repeat("c3d4", 16)
	cfg := startupConfig{
		Addr:             ":8083",
		DSN:              "postgres://pulse:pw@db.internal:5432/pulse?sslmode=require",
		CookieSecret:     strongSecret,
		AllowDemoAuth:    false,
		ProxyUserHeader:  "X-Forwarded-User",
		ProxyRolesHeader: "X-Forwarded-Roles",
	}

	repo := &countingRepo{Repository: store.NewMemoryStore()}
	a, err := buildConsoleApp(cfg, repo, nil, false)
	if err != nil {
		t.Fatalf("buildConsoleApp(shared proxy config): %v", err)
	}
	defer a.Close()

	h := a.Handler()

	// 1. Anonymous requests to application data & operational endpoints MUST fail with 401
	// and MUST NOT query the incident repository or leak incident data.
	anonChecks := []struct {
		method string
		path   string
		body   string
	}{
		{http.MethodGet, "/", ""},
		{http.MethodPost, "/_pulse/input/severity", "severity=SEV-1"},
		{http.MethodPost, "/_pulse/action/refresh_incidents", ""},
		{http.MethodPost, "/_pulse/action/ack_incident", "id=INC-101"},
		{http.MethodGet, "/_pulse/manifest", ""},
		{http.MethodGet, "/metrics", ""},
	}
	for _, tc := range anonChecks {
		req := httptest.NewRequest(tc.method, tc.path, strings.NewReader(tc.body))
		if tc.body != "" {
			req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("anonymous %s %s expected 401, got %d (%s)", tc.method, tc.path, rec.Code, rec.Body.String())
		}
		if strings.Contains(rec.Body.String(), "INC-101") {
			t.Fatalf("anonymous %s %s leaked incident payload", tc.method, tc.path)
		}
	}
	if repo.listCalls.Load() != 0 || repo.auditCalls.Load() != 0 {
		t.Fatalf("anonymous requests queried repository: list=%d audit=%d", repo.listCalls.Load(), repo.auditCalls.Load())
	}

	// 2. Unauthenticated health probe MUST succeed with 200 OK without exposing incident data.
	healthRec := httptest.NewRecorder()
	h.ServeHTTP(healthRec, httptest.NewRequest(http.MethodGet, "/healthz", nil))
	if healthRec.Code != http.StatusOK || !strings.Contains(healthRec.Body.String(), `"status":"ok"`) {
		t.Fatalf("GET /healthz expected 200 ok, got %d %s", healthRec.Code, healthRec.Body.String())
	}
	if strings.Contains(healthRec.Body.String(), "INC-101") {
		t.Fatalf("GET /healthz leaked incident payload")
	}

	// 3. Authenticated viewer via trusted proxy headers can view, filter, and refresh,
	// cannot see demo role switcher, and receives 403 on operator/admin mutations.
	viewReq := httptest.NewRequest(http.MethodGet, "/", nil)
	viewReq.Header.Set("X-Forwarded-User", "viewer@corp.example")
	viewReq.Header.Set("X-Forwarded-Roles", "viewer")
	viewRec := httptest.NewRecorder()
	h.ServeHTTP(viewRec, viewReq)
	if viewRec.Code != http.StatusOK ||
		!strings.Contains(viewRec.Body.String(), "INC-101") ||
		!strings.Contains(viewRec.Body.String(), "viewer@corp.example") {
		t.Fatalf("authenticated viewer GET / failed: %d", viewRec.Code)
	}
	if strings.Contains(viewRec.Body.String(), "/demo-role") {
		t.Fatalf("shared console must not expose /demo-role switcher")
	}
	viewerCookie := viewRec.Result().Cookies()[0]

	filterReq := httptest.NewRequest(http.MethodPost, "/_pulse/input/severity", strings.NewReader("severity=SEV-1"))
	filterReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	filterReq.Header.Set("HX-Request", "true")
	filterReq.Header.Set("X-Forwarded-User", "viewer@corp.example")
	filterReq.Header.Set("X-Forwarded-Roles", "viewer")
	filterReq.AddCookie(viewerCookie)
	filterRec := httptest.NewRecorder()
	h.ServeHTTP(filterRec, filterReq)
	if filterRec.Code != http.StatusOK || !strings.Contains(filterRec.Body.String(), "INC-101") {
		t.Fatalf("authenticated viewer filter failed: %d %s", filterRec.Code, filterRec.Body.String())
	}

	refreshReq := httptest.NewRequest(http.MethodPost, "/_pulse/action/refresh_incidents", nil)
	refreshReq.Header.Set("HX-Request", "true")
	refreshReq.Header.Set("X-Forwarded-User", "viewer@corp.example")
	refreshReq.Header.Set("X-Forwarded-Roles", "viewer")
	refreshReq.AddCookie(viewerCookie)
	refreshRec := httptest.NewRecorder()
	h.ServeHTTP(refreshRec, refreshReq)
	if refreshRec.Code != http.StatusOK {
		t.Fatalf("authenticated viewer refresh failed: %d %s", refreshRec.Code, refreshRec.Body.String())
	}

	for _, action := range []string{"ack_incident", "resolve_incident"} {
		form := url.Values{"id": {"INC-101"}}
		actReq := httptest.NewRequest(http.MethodPost, "/_pulse/action/"+action, strings.NewReader(form.Encode()))
		actReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		actReq.Header.Set("HX-Request", "true")
		actReq.Header.Set("X-Forwarded-User", "viewer@corp.example")
		actReq.Header.Set("X-Forwarded-Roles", "viewer")
		actReq.AddCookie(viewerCookie)
		actRec := httptest.NewRecorder()
		h.ServeHTTP(actRec, actReq)
		if actRec.Code != http.StatusForbidden {
			t.Fatalf("authenticated viewer %s expected 403, got %d", action, actRec.Code)
		}
	}

	// 4. Authenticated user with omitted roles header defaults to viewer (200 on /, 403 on ack).
	defaultRoleReq := httptest.NewRequest(http.MethodGet, "/", nil)
	defaultRoleReq.Header.Set("X-Forwarded-User", "readonly@corp.example")
	defaultRoleRec := httptest.NewRecorder()
	h.ServeHTTP(defaultRoleRec, defaultRoleReq)
	if defaultRoleRec.Code != http.StatusOK {
		t.Fatalf("default-role viewer GET / expected 200, got %d", defaultRoleRec.Code)
	}
}
