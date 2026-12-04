package main

import (
	"bufio"
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"math/big"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/MegacoderKim/pulse/auth/oidc"
	"github.com/MegacoderKim/pulse/examples/incident-console/console"
	"github.com/MegacoderKim/pulse/examples/incident-console/store"
	"github.com/MegacoderKim/pulse/session"
)

type testOIDCServer struct {
	srv *httptest.Server
	key *rsa.PrivateKey

	mu    sync.Mutex
	user  struct{ sub, name, email string; groups []string }
	codes map[string]struct{ sub, name, email string; groups []string; nonce, challenge, clientID string }
}

func startTestOIDCServer(t *testing.T) *testOIDCServer {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	s := &testOIDCServer{
		key:   key,
		codes: make(map[string]struct{ sub, name, email string; groups []string; nonce, challenge, clientID string }),
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /.well-known/openid-configuration", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]string{
			"issuer":                 s.srv.URL,
			"authorization_endpoint": s.srv.URL + "/authorize",
			"token_endpoint":         s.srv.URL + "/token",
			"jwks_uri":               s.srv.URL + "/jwks.json",
		})
	})
	mux.HandleFunc("GET /jwks.json", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"keys": []map[string]string{{
				"kty": "RSA",
				"kid": "k1",
				"use": "sig",
				"alg": "RS256",
				"n":   base64.RawURLEncoding.EncodeToString(s.key.PublicKey.N.Bytes()),
				"e":   base64.RawURLEncoding.EncodeToString(big.NewInt(int64(s.key.PublicKey.E)).Bytes()),
			}},
		})
	})
	mux.HandleFunc("GET /authorize", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		var raw [12]byte
		_, _ = rand.Read(raw[:])
		code := base64.RawURLEncoding.EncodeToString(raw[:])
		s.mu.Lock()
		u := s.user
		s.codes[code] = struct{ sub, name, email string; groups []string; nonce, challenge, clientID string }{
			sub: u.sub, name: u.name, email: u.email, groups: append([]string(nil), u.groups...),
			nonce: q.Get("nonce"), challenge: q.Get("code_challenge"), clientID: q.Get("client_id"),
		}
		s.mu.Unlock()
		cb, _ := url.Parse(q.Get("redirect_uri"))
		cbq := cb.Query()
		cbq.Set("code", code)
		cbq.Set("state", q.Get("state"))
		cb.RawQuery = cbq.Encode()
		http.Redirect(w, r, cb.String(), http.StatusFound)
	})
	mux.HandleFunc("POST /token", func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		s.mu.Lock()
		entry, ok := s.codes[r.FormValue("code")]
		delete(s.codes, r.FormValue("code"))
		s.mu.Unlock()
		if !ok {
			http.Error(w, "bad code", http.StatusBadRequest)
			return
		}
		sum := sha256.Sum256([]byte(r.FormValue("code_verifier")))
		if base64.RawURLEncoding.EncodeToString(sum[:]) != entry.challenge {
			http.Error(w, "bad verifier", http.StatusBadRequest)
			return
		}
		hdr, _ := json.Marshal(map[string]string{"alg": "RS256", "kid": "k1", "typ": "JWT"})
		pay, _ := json.Marshal(map[string]any{
			"iss":    s.srv.URL,
			"sub":    entry.sub,
			"aud":    entry.clientID,
			"exp":    time.Now().Add(time.Hour).Unix(),
			"iat":    time.Now().Unix(),
			"nonce":  entry.nonce,
			"name":   entry.name,
			"email":  entry.email,
			"groups": entry.groups,
		})
		in := base64.RawURLEncoding.EncodeToString(hdr) + "." + base64.RawURLEncoding.EncodeToString(pay)
		h := sha256.Sum256([]byte(in))
		sig, _ := rsa.SignPKCS1v15(rand.Reader, s.key, crypto.SHA256, h[:])
		_ = json.NewEncoder(w).Encode(map[string]string{
			"id_token": in + "." + base64.RawURLEncoding.EncodeToString(sig),
		})
	})
	s.srv = httptest.NewServer(mux)
	t.Cleanup(s.srv.Close)
	return s
}

func (s *testOIDCServer) setUser(sub, name, email string, groups []string) {
	s.mu.Lock()
	s.user.sub = sub
	s.user.name = name
	s.user.email = email
	s.user.groups = groups
	s.mu.Unlock()
}

func TestIncidentConsoleOIDCLoginRolesProtectedStreamAndLogout(t *testing.T) {
	idp := startTestOIDCServer(t)
	secret := []byte("0123456789abcdef0123456789abcdef")

	appSrv := httptest.NewServer(nil)
	defer appSrv.Close()

	oidcProvider, err := oidc.New(oidc.Config{
		Issuer:       idp.srv.URL,
		ClientID:     "incident-console",
		ClientSecret: "console-secret",
		RedirectURL:  appSrv.URL + "/auth/callback",
		GroupRoleMap: map[string]string{
			"eng-viewers": "viewer",
			"oncall-ops":  "operator",
			"sre-admins":  "admin",
		},
		CookieSecret: secret,
	})
	if err != nil {
		t.Fatalf("oidc.New: %v", err)
	}

	a, err := console.BuildApp(console.Config{
		AllowDemoAuth: true, // Even if true is passed, OIDC must strictly disable demo auth!
		Store:         store.NewMemoryStore(),
		CookieCodec:   session.NewCookieCodec(secret),
		OIDC:          oidcProvider,
	})
	if err != nil {
		t.Fatalf("console.BuildApp: %v", err)
	}
	defer a.Close()
	appSrv.Config.Handler = a.Handler()

	noRedirect := &http.Client{
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}

	// 1. Unauthenticated browser GET / redirects to /auth/login; reactive & SSE endpoints return 401.
	anonPage, err := noRedirect.Get(appSrv.URL + "/")
	if err != nil {
		t.Fatal(err)
	}
	_ = anonPage.Body.Close()
	if anonPage.StatusCode != http.StatusFound || anonPage.Header.Get("Location") != "/auth/login" {
		t.Fatalf("unauthenticated GET / expected 302 -> /auth/login, got %d %q", anonPage.StatusCode, anonPage.Header.Get("Location"))
	}

	for _, tc := range []struct{ method, path, body string }{
		{http.MethodPost, "/_pulse/input/severity", "severity=SEV-1"},
		{http.MethodPost, "/_pulse/action/ack_incident", "id=INC-101"},
		{http.MethodGet, "/events", ""},
	} {
		req, _ := http.NewRequest(tc.method, appSrv.URL+tc.path, strings.NewReader(tc.body))
		if tc.body != "" {
			req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		}
		resp, err := noRedirect.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusUnauthorized {
			t.Fatalf("unauthenticated %s %s expected 401, got %d", tc.method, tc.path, resp.StatusCode)
		}
	}

	signIn := func(sub, name, email string, groups []string) (*http.Client, string) {
		t.Helper()
		idp.setUser(sub, name, email, groups)
		jar, _ := cookiejar.New(nil)
		c := &http.Client{Jar: jar}
		resp, err := c.Get(appSrv.URL + "/")
		if err != nil {
			t.Fatalf("sign in %s: %v", name, err)
		}
		defer func() { _ = resp.Body.Close() }()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("sign in %s expected 200, got %d", name, resp.StatusCode)
		}
		buf := new(strings.Builder)
		scanner := bufio.NewScanner(resp.Body)
		for scanner.Scan() {
			buf.WriteString(scanner.Text())
		}
		return c, buf.String()
	}

	postForm := func(c *http.Client, path string, vals url.Values) (int, string) {
		t.Helper()
		req, _ := http.NewRequest(http.MethodPost, appSrv.URL+path, strings.NewReader(vals.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Set("HX-Request", "true")
		resp, err := c.Do(req)
		if err != nil {
			t.Fatalf("POST %s: %v", path, err)
		}
		defer func() { _ = resp.Body.Close() }()
		var sb strings.Builder
		sc := bufio.NewScanner(resp.Body)
		for sc.Scan() {
			sb.WriteString(sc.Text())
		}
		return resp.StatusCode, sb.String()
	}

	// 2. Viewer signs in -> can read console, filter, and connect to protected /events stream;
	// demo switcher is disabled; cannot ack (403) or resolve (403).
	viewerClient, viewerHTML := signIn("sub-viewer", "Nadia Viewer", "nadia@corp.example", []string{"eng-viewers"})
	if !strings.Contains(viewerHTML, "INC-101") || !strings.Contains(viewerHTML, "Nadia Viewer") || !strings.Contains(viewerHTML, "/auth/logout") {
		t.Fatalf("viewer page missing expected content/sign-out button")
	}
	if strings.Contains(viewerHTML, "/demo-role") {
		t.Fatalf("production OIDC console must disable demo role switcher")
	}
	if code, _ := postForm(viewerClient, "/demo-role", url.Values{"role": {"admin"}}); code != http.StatusNotFound {
		t.Fatalf("POST /demo-role expected 404 when OIDC enabled, got %d", code)
	}
	if code, _ := postForm(viewerClient, "/_pulse/input/severity", url.Values{"severity": {"SEV-1"}}); code != http.StatusOK {
		t.Fatalf("viewer filter expected 200, got %d", code)
	}
	if code, _ := postForm(viewerClient, "/_pulse/action/ack_incident", url.Values{"id": {"INC-101"}}); code != http.StatusForbidden {
		t.Fatalf("viewer ack expected 403, got %d", code)
	}
	if code, _ := postForm(viewerClient, "/_pulse/action/resolve_incident", url.Values{"id": {"INC-101"}}); code != http.StatusForbidden {
		t.Fatalf("viewer resolve expected 403, got %d", code)
	}

	// Authenticated viewer can open protected /events SSE stream!
	sseCtx, cancelSSE := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancelSSE()
	sseReq, _ := http.NewRequestWithContext(sseCtx, http.MethodGet, appSrv.URL+"/events", nil)
	sseResp, err := viewerClient.Do(sseReq)
	if err != nil {
		t.Fatalf("authenticated GET /events: %v", err)
	}
	if sseResp.StatusCode != http.StatusOK || !strings.Contains(sseResp.Header.Get("Content-Type"), "text/event-stream") {
		_ = sseResp.Body.Close()
		t.Fatalf("authenticated /events expected 200 SSE, got %d %q", sseResp.StatusCode, sseResp.Header.Get("Content-Type"))
	}
	reader := bufio.NewReader(sseResp.Body)
	var frame strings.Builder
	for {
		line, err := reader.ReadString('\n')
		frame.WriteString(line)
		if err != nil || line == "\n" {
			break
		}
	}
	_ = sseResp.Body.Close()
	if !strings.Contains(frame.String(), "event: connected") {
		t.Fatalf("expected initial SSE connected event, got %q", frame.String())
	}

	// 3. Operator signs in -> can acknowledge (200), cannot resolve (403).
	opClient, _ := signIn("sub-op", "Omar Operator", "omar@corp.example", []string{"oncall-ops"})
	if code, body := postForm(opClient, "/_pulse/action/ack_incident", url.Values{"id": {"INC-101"}}); code != http.StatusOK || !strings.Contains(body, "Acknowledged INC-101") {
		t.Fatalf("operator ack failed: %d %s", code, body)
	}
	if code, _ := postForm(opClient, "/_pulse/action/resolve_incident", url.Values{"id": {"INC-101"}}); code != http.StatusForbidden {
		t.Fatalf("operator resolve expected 403, got %d", code)
	}

	// 4. Admin signs in -> can resolve (200).
	adminClient, _ := signIn("sub-admin", "Grace Admin", "grace@corp.example", []string{"sre-admins"})
	if code, body := postForm(adminClient, "/_pulse/action/resolve_incident", url.Values{"id": {"INC-101"}}); code != http.StatusOK || !strings.Contains(body, "Resolved INC-101") {
		t.Fatalf("admin resolve failed: %d %s", code, body)
	}

	// 5. Logout ends access immediately on console, reactive endpoints, and protected event stream!
	logoutNoRedir := &http.Client{
		Jar: adminClient.Jar,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	logoutReq, _ := http.NewRequest(http.MethodPost, appSrv.URL+"/auth/logout", nil)
	logoutResp, err := logoutNoRedir.Do(logoutReq)
	if err != nil {
		t.Fatalf("POST /auth/logout: %v", err)
	}
	_ = logoutResp.Body.Close()
	if logoutResp.StatusCode != http.StatusSeeOther {
		t.Fatalf("logout expected 303, got %d", logoutResp.StatusCode)
	}

	afterPage, _ := logoutNoRedir.Get(appSrv.URL + "/")
	_ = afterPage.Body.Close()
	if afterPage.StatusCode != http.StatusFound {
		t.Fatalf("GET / after logout expected 302 -> /auth/login, got %d", afterPage.StatusCode)
	}
	afterSSE, _ := logoutNoRedir.Get(appSrv.URL + "/events")
	_ = afterSSE.Body.Close()
	if afterSSE.StatusCode != http.StatusUnauthorized {
		t.Fatalf("GET /events after logout expected 401, got %d", afterSSE.StatusCode)
	}
}
