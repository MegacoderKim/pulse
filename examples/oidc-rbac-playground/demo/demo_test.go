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
}
