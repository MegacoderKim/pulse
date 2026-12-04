package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestValidateStartupConfigSecurityGuards(t *testing.T) {
	strongSecret := strings.Repeat("a1b2", 16)
	validDSN := "postgres://pulse:pw@127.0.0.1:5432/pulse?sslmode=disable"

	// Missing DSN -> error.
	if err := validateStartupConfig(startupConfig{Addr: "127.0.0.1:8083", CookieSecret: strongSecret, AllowDemoAuth: true}); err == nil {
		t.Fatalf("expected error for missing DSN")
	}

	// Missing or weak or placeholder PULSE_COOKIE_SECRET -> error.
	for _, badSecret := range []string{"", "short", "change-me-in-production-32-byte-secret"} {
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
