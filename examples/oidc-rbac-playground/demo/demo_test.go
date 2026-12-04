package demo

import (
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/MegacoderKim/pulse/examples/internal/demokit"
)

func TestOIDCRBACPlaygroundFullPKCEFlowAndRBAC(t *testing.T) {
	// Start server first so we know its exact public origin for real OIDC redirect_uri!
	var handler http.Handler
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		handler.ServeHTTP(w, r)
	}))
	defer srv.Close()

	inst, err := BuildWithOrigin(demokit.Options{BasePath: "/demos/oidc-rbac-playground", DevMode: true}, srv.URL)
	if err != nil {
		t.Fatalf("BuildWithOrigin failed: %v", err)
	}
	defer func() { _ = inst.Shutdown() }()
	handler = demokit.MountHandler("/demos/oidc-rbac-playground", inst.HTTPHandler())

	jar, _ := cookiejar.New(nil)
	client := &http.Client{Jar: jar}

	// 1. Run full 3-legged OIDC PKCE S256 + JWKS RS256 login as Bob (operator).
	resp, err := client.Get(srv.URL + "/demos/oidc-rbac-playground/login-as/bob")
	if err != nil {
		t.Fatalf("OIDC login-as/bob failed: %v", err)
	}
	bodyBytes, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	body := string(bodyBytes)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 after OIDC callback, got %d:\n%s", resp.StatusCode, body)
	}
	if !strings.Contains(body, "Bob Okafor") || !strings.Contains(body, "PKCE S256 Verified: 1") {
		t.Fatalf("expected authenticated Bob Okafor and PKCE verified count 1, got:\n%s", body)
	}

	// 2. Bob (operator) CAN run deploy_canary (200 OK).
	reqOp, _ := http.NewRequest(http.MethodPost, srv.URL+"/demos/oidc-rbac-playground/_pulse/action/deploy_canary", nil)
	reqOp.Header.Set("HX-Request", "true")
	opResp, err := client.Do(reqOp)
	if err != nil {
		t.Fatalf("deploy_canary failed: %v", err)
	}
	_ = opResp.Body.Close()
	if opResp.StatusCode != http.StatusOK {
		t.Fatalf("operator deploy_canary expected 200, got %d", opResp.StatusCode)
	}

	// 3. Bob (operator) CANNOT run purge_keys (admin-only => 403 Forbidden).
	reqAdmin, _ := http.NewRequest(http.MethodPost, srv.URL+"/demos/oidc-rbac-playground/_pulse/action/purge_keys", nil)
	reqAdmin.Header.Set("HX-Request", "true")
	adminResp, err := client.Do(reqAdmin)
	if err != nil {
		t.Fatalf("purge_keys request failed: %v", err)
	}
	_ = adminResp.Body.Close()
	if adminResp.StatusCode != http.StatusForbidden {
		t.Fatalf("operator calling admin action expected 403, got %d", adminResp.StatusCode)
	}

	// 4. Logout revokes the OIDC session cleanly.
	logoutResp, err := client.Post(srv.URL+"/demos/oidc-rbac-playground/auth/logout", "application/x-www-form-urlencoded", nil)
	if err != nil {
		t.Fatalf("logout failed: %v", err)
	}
	logoutBody, _ := io.ReadAll(logoutResp.Body)
	_ = logoutResp.Body.Close()
	if !strings.Contains(string(logoutBody), "Anonymous") {
		t.Fatalf("expected Anonymous after logout")
	}

	// 5. Public /idp/authorize rejects arbitrary external redirect_uri (no open redirect).
	noRedirectClient := &http.Client{
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	evilResp, err := noRedirectClient.Get(srv.URL + "/demos/oidc-rbac-playground/idp/authorize?redirect_uri=https://evil.example/cb&state=s1&code_challenge=c1")
	if err != nil {
		t.Fatalf("evil authorize request failed: %v", err)
	}
	_ = evilResp.Body.Close()
	if evilResp.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400 for untrusted redirect_uri, got %d", evilResp.StatusCode)
	}
}

func TestDefaultPublicOrigin(t *testing.T) {
	t.Setenv("PULSE_PUBLIC_ORIGIN", "")
	t.Setenv("FLY_APP_NAME", "demo-showcase")
	if got := defaultPublicOrigin("/demos/oidc-rbac-playground"); got != "https://demo-showcase.fly.dev" {
		t.Fatalf("expected Fly origin, got %q", got)
	}

	t.Setenv("PULSE_PUBLIC_ORIGIN", "https://demos.example.com/")
	if got := defaultPublicOrigin("/demos/oidc-rbac-playground"); got != "https://demos.example.com" {
		t.Fatalf("expected explicit PULSE_PUBLIC_ORIGIN to win, got %q", got)
	}

	t.Setenv("PULSE_PUBLIC_ORIGIN", "")
	t.Setenv("FLY_APP_NAME", "bad/app")
	if got := defaultPublicOrigin("/demos/oidc-rbac-playground"); got != "http://localhost:8090" {
		t.Fatalf("expected invalid FLY_APP_NAME to fall back to localhost, got %q", got)
	}
}
