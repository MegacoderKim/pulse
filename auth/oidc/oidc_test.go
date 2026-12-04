package oidc_test

import (
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"io"
	"math/big"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"

	"github.com/MegacoderKim/pulse/app"
	"github.com/MegacoderKim/pulse/auth/oidc"
	"github.com/MegacoderKim/pulse/reactive"
	"github.com/MegacoderKim/pulse/render"
	"github.com/MegacoderKim/pulse/session"
)

type mockUser struct {
	Sub    string
	Name   string
	Email  string
	Groups []string
	// Optional nested Keycloak realm_access.roles
	RealmRoles []string
}

type issuedAuthCode struct {
	User          mockUser
	Nonce         string
	CodeChallenge string
	ClientID      string
	RedirectURI   string
}

type mockOIDCIdP struct {
	t      *testing.T
	srv    *httptest.Server
	rsaKey *rsa.PrivateKey
	ecKey  *ecdsa.PrivateKey

	mu         sync.Mutex
	activeKid  string
	useEC      bool
	nextUser   mockUser
	codes      map[string]issuedAuthCode
	tamperSig  bool
	overrideAl string
	overrideAu string
	overrideEx int64
	overrideNo string
}

func newMockOIDCIdP(t *testing.T) *mockOIDCIdP {
	t.Helper()
	rsaKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("rsa keygen: %v", err)
	}
	ecKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("ecdsa keygen: %v", err)
	}
	idp := &mockOIDCIdP{
		t:         t,
		rsaKey:    rsaKey,
		ecKey:     ecKey,
		activeKid: "rsa-k1",
		codes:     make(map[string]issuedAuthCode),
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /.well-known/openid-configuration", idp.handleDiscovery)
	mux.HandleFunc("GET /jwks.json", idp.handleJWKS)
	mux.HandleFunc("GET /authorize", idp.handleAuthorize)
	mux.HandleFunc("POST /token", idp.handleToken)
	mux.HandleFunc("GET /logout", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("idp-logged-out:" + r.URL.Query().Get("post_logout_redirect_uri")))
	})
	idp.srv = httptest.NewServer(mux)
	t.Cleanup(idp.srv.Close)
	return idp
}

func (m *mockOIDCIdP) Issuer() string { return m.srv.URL }

func (m *mockOIDCIdP) SetNextUser(u mockUser) {
	m.mu.Lock()
	m.nextUser = u
	m.mu.Unlock()
}

func (m *mockOIDCIdP) RotateToECDSA() {
	m.mu.Lock()
	m.useEC = true
	m.activeKid = "ec-k2"
	m.mu.Unlock()
}

func (m *mockOIDCIdP) handleDiscovery(w http.ResponseWriter, r *http.Request) {
	_ = json.NewEncoder(w).Encode(map[string]string{
		"issuer":                 m.srv.URL,
		"authorization_endpoint": m.srv.URL + "/authorize",
		"token_endpoint":         m.srv.URL + "/token",
		"jwks_uri":               m.srv.URL + "/jwks.json",
		"end_session_endpoint":   m.srv.URL + "/logout",
	})
}

func (m *mockOIDCIdP) handleJWKS(w http.ResponseWriter, r *http.Request) {
	m.mu.Lock()
	useEC := m.useEC
	m.mu.Unlock()

	rsaJWK := map[string]string{
		"kty": "RSA",
		"kid": "rsa-k1",
		"use": "sig",
		"alg": "RS256",
		"n":   base64.RawURLEncoding.EncodeToString(m.rsaKey.PublicKey.N.Bytes()),
		"e":   base64.RawURLEncoding.EncodeToString(big.NewInt(int64(m.rsaKey.PublicKey.E)).Bytes()),
	}
	keys := []map[string]string{rsaJWK}
	if useEC {
		keySize := (m.ecKey.Curve.Params().BitSize + 7) / 8
		xBuf := make([]byte, keySize)
		yBuf := make([]byte, keySize)
		m.ecKey.X.FillBytes(xBuf)
		m.ecKey.Y.FillBytes(yBuf)
		keys = append(keys, map[string]string{
			"kty": "EC",
			"kid": "ec-k2",
			"use": "sig",
			"alg": "ES256",
			"crv": "P-256",
			"x":   base64.RawURLEncoding.EncodeToString(xBuf),
			"y":   base64.RawURLEncoding.EncodeToString(yBuf),
		})
	}
	_ = json.NewEncoder(w).Encode(map[string]any{"keys": keys})
}

func (m *mockOIDCIdP) handleAuthorize(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	if q.Get("code_challenge_method") != "S256" || q.Get("code_challenge") == "" {
		http.Error(w, "PKCE S256 required", http.StatusBadRequest)
		return
	}
	var raw [16]byte
	_, _ = rand.Read(raw[:])
	code := base64.RawURLEncoding.EncodeToString(raw[:])

	m.mu.Lock()
	m.codes[code] = issuedAuthCode{
		User:          m.nextUser,
		Nonce:         q.Get("nonce"),
		CodeChallenge: q.Get("code_challenge"),
		ClientID:      q.Get("client_id"),
		RedirectURI:   q.Get("redirect_uri"),
	}
	m.mu.Unlock()

	cb, err := url.Parse(q.Get("redirect_uri"))
	if err != nil {
		http.Error(w, "bad redirect_uri", http.StatusBadRequest)
		return
	}
	cbq := cb.Query()
	cbq.Set("code", code)
	cbq.Set("state", q.Get("state"))
	cb.RawQuery = cbq.Encode()
	http.Redirect(w, r, cb.String(), http.StatusFound)
}

func (m *mockOIDCIdP) handleToken(w http.ResponseWriter, r *http.Request) {
	_ = r.ParseForm()
	code := r.FormValue("code")
	verifier := r.FormValue("code_verifier")

	m.mu.Lock()
	issued, ok := m.codes[code]
	delete(m.codes, code)
	kid := m.activeKid
	useEC := m.useEC
	tamper := m.tamperSig
	ovAlg := m.overrideAl
	ovAud := m.overrideAu
	ovExp := m.overrideEx
	ovNonce := m.overrideNo
	m.mu.Unlock()

	if !ok {
		http.Error(w, "invalid code", http.StatusBadRequest)
		return
	}
	// Verify PKCE S256 challenge.
	sum := sha256.Sum256([]byte(verifier))
	if base64.RawURLEncoding.EncodeToString(sum[:]) != issued.CodeChallenge {
		http.Error(w, "invalid PKCE code_verifier", http.StatusBadRequest)
		return
	}

	alg := "RS256"
	if useEC {
		alg = "ES256"
	}
	if ovAlg != "" {
		alg = ovAlg
	}
	aud := issued.ClientID
	if ovAud != "" {
		aud = ovAud
	}
	exp := time.Now().Add(time.Hour).Unix()
	if ovExp != 0 {
		exp = ovExp
	}
	nonce := issued.Nonce
	if ovNonce != "" {
		nonce = ovNonce
	}

	claims := map[string]any{
		"iss":    m.srv.URL,
		"sub":    issued.User.Sub,
		"aud":    aud,
		"exp":    exp,
		"iat":    time.Now().Unix(),
		"nonce":  nonce,
		"name":   issued.User.Name,
		"email":  issued.User.Email,
		"groups": issued.User.Groups,
	}
	if len(issued.User.RealmRoles) > 0 {
		claims["realm_access"] = map[string]any{"roles": issued.User.RealmRoles}
	}

	hdrJSON, _ := json.Marshal(map[string]string{"alg": alg, "kid": kid, "typ": "JWT"})
	payJSON, _ := json.Marshal(claims)
	signingInput := base64.RawURLEncoding.EncodeToString(hdrJSON) + "." + base64.RawURLEncoding.EncodeToString(payJSON)
	digest := sha256.Sum256([]byte(signingInput))

	var sig []byte
	if alg == "none" {
		sig = nil
	} else if useEC {
		rInt, sInt, err := ecdsa.Sign(rand.Reader, m.ecKey, digest[:])
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		keySize := (m.ecKey.Curve.Params().BitSize + 7) / 8
		sig = make([]byte, 2*keySize)
		rInt.FillBytes(sig[:keySize])
		sInt.FillBytes(sig[keySize:])
	} else {
		var err error
		sig, err = rsa.SignPKCS1v15(rand.Reader, m.rsaKey, crypto.SHA256, digest[:])
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
	}
	if tamper && len(sig) > 0 {
		sig[0] ^= 0xff
	}

	idToken := signingInput + "." + base64.RawURLEncoding.EncodeToString(sig)
	_ = json.NewEncoder(w).Encode(map[string]string{
		"access_token": "mock-access",
		"token_type":   "Bearer",
		"id_token":     idToken,
	})
}

func TestOIDCLoginCallbackRoleMappingKeyRotationAndLogoutRevocation(t *testing.T) {
	idp := newMockOIDCIdP(t)
	secret := []byte("0123456789abcdef0123456789abcdef")

	var appSrv *httptest.Server
	var provider *oidc.Provider
	var err error

	a := app.New(app.Config{
		Name:        "OIDCTestApp",
		RequireAuth: true,
		LoginPath:   "/auth/login",
		Authenticator: func(r *http.Request) (*app.Principal, error) {
			if provider == nil {
				return nil, nil
			}
			return provider.Authenticator()(r)
		},
	})
	defer a.Close()

	a.Handle("GET", "/whoami", "Return authenticated principal JSON", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(app.PrincipalFromContext(r.Context()))
	}))

	appSrv = httptest.NewServer(nil)
	defer appSrv.Close()

	provider, err = oidc.New(oidc.Config{
		Issuer:       idp.Issuer(),
		ClientID:     "pulse-console",
		ClientSecret: "test-client-secret",
		RedirectURL:  appSrv.URL + "/auth/callback",
		GroupRoleMap: map[string]string{
			"sre-admins":  "admin",
			"oncall-ops":  "operator",
			"eng-viewers": "viewer",
		},
		CookieSecret: secret,
	})
	if err != nil {
		t.Fatalf("oidc.New: %v", err)
	}
	provider.Mount(a)
	appSrv.Config.Handler = a.Handler()

	// 1. Unauthenticated access to /whoami returns 401.
	resp, err := appSrv.Client().Get(appSrv.URL + "/whoami")
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("unauthenticated /whoami = %d, want 401", resp.StatusCode)
	}

	// 2. Full login -> callback flow with RS256 and mixed mapped + unmapped groups.
	idp.SetNextUser(mockUser{
		Sub:    "user-42",
		Name:   "Amina Okafor",
		Email:  "amina@corp.example",
		Groups: []string{"oncall-ops", "random-unmapped-group", "admin"}, // "admin" is NOT in GroupRoleMap keys!
	})
	jar, _ := cookiejar.New(nil)
	client := &http.Client{Jar: jar}

	loginResp, err := client.Get(appSrv.URL + "/auth/login?next=/whoami")
	if err != nil {
		t.Fatalf("GET /auth/login: %v", err)
	}
	defer func() { _ = loginResp.Body.Close() }()
	if loginResp.StatusCode != http.StatusOK {
		t.Fatalf("login flow ended with %d", loginResp.StatusCode)
	}

	var p app.Principal
	if err := json.NewDecoder(loginResp.Body).Decode(&p); err != nil {
		t.Fatalf("decode principal: %v", err)
	}
	wantID := oidc.CanonicalSubject(idp.Issuer(), "user-42")
	if p.ID != wantID {
		t.Fatalf("Principal.ID = %q, want canonical issuer|subject %q", p.ID, wantID)
	}
	if len(p.Roles) != 1 || p.Roles[0] != "operator" {
		t.Fatalf("expected only explicitly mapped role [operator] (ignoring unmapped groups), got %v", p.Roles)
	}

	// Capture signed auth cookie before logout to verify server-side revocation on replay.
	appURL, _ := url.Parse(appSrv.URL)
	savedCookies := jar.Cookies(appURL)

	// 3. Logout via POST /auth/logout revokes session immediately.
	noRedirect := &http.Client{
		Jar: jar,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	logoutReq, _ := http.NewRequest(http.MethodPost, appSrv.URL+"/auth/logout", nil)
	logoutResp, err := noRedirect.Do(logoutReq)
	if err != nil {
		t.Fatalf("POST /auth/logout: %v", err)
	}
	_ = logoutResp.Body.Close()
	if logoutResp.StatusCode != http.StatusSeeOther {
		t.Fatalf("logout status = %d, want 303", logoutResp.StatusCode)
	}

	// Replay the previously captured auth cookie -> MUST be rejected (401)!
	replayReq, _ := http.NewRequest(http.MethodGet, appSrv.URL+"/whoami", nil)
	for _, c := range savedCookies {
		replayReq.AddCookie(c)
	}
	replayResp, err := appSrv.Client().Do(replayReq)
	if err != nil {
		t.Fatal(err)
	}
	_ = replayResp.Body.Close()
	if replayResp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("replayed cookie after logout returned %d, want 401", replayResp.StatusCode)
	}

	// 4. Key rotation: IdP rotates to ECDSA ES256 (kid="ec-k2") -> provider refreshes JWKS automatically!
	idp.RotateToECDSA()
	idp.SetNextUser(mockUser{
		Sub:    "user-99",
		Name:   "David Kim",
		Groups: []string{"sre-admins"},
	})
	jar2, _ := cookiejar.New(nil)
	client2 := &http.Client{Jar: jar2}
	rotResp, err := client2.Get(appSrv.URL + "/auth/login?next=/whoami")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rotResp.Body.Close() }()
	if rotResp.StatusCode != http.StatusOK {
		t.Fatalf("post-rotation ES256 login returned %d", rotResp.StatusCode)
	}
	var p2 app.Principal
	_ = json.NewDecoder(rotResp.Body).Decode(&p2)
	if p2.ID != oidc.CanonicalSubject(idp.Issuer(), "user-99") || !p2.HasRole("admin") {
		t.Fatalf("unexpected ES256 principal: %+v", p2)
	}
}

func TestOIDCSecurityRejections(t *testing.T) {
	idp := newMockOIDCIdP(t)
	secret := []byte("0123456789abcdef0123456789abcdef")

	var provider *oidc.Provider
	a := app.New(app.Config{
		Name:        "OIDCSecurityTest",
		RequireAuth: true,
		Authenticator: func(r *http.Request) (*app.Principal, error) {
			if provider == nil {
				return nil, nil
			}
			return provider.Authenticator()(r)
		},
	})
	defer a.Close()

	appSrv := httptest.NewServer(nil)
	defer appSrv.Close()

	var err error
	provider, err = oidc.New(oidc.Config{
		Issuer:       idp.Issuer(),
		ClientID:     "pulse-console",
		RedirectURL:  appSrv.URL + "/auth/callback",
		GroupRoleMap: map[string]string{"eng": "viewer"},
		CookieSecret: secret,
	})
	if err != nil {
		t.Fatal(err)
	}
	provider.Mount(a)
	appSrv.Config.Handler = a.Handler()

	cases := []struct {
		name     string
		setup    func()
		wantCode int
	}{
		{
			name: "tampered signature rejected",
			setup: func() {
				idp.SetNextUser(mockUser{Sub: "u1", Groups: []string{"eng"}})
				idp.tamperSig = true
			},
			wantCode: http.StatusUnauthorized,
		},
		{
			name: "alg none rejected",
			setup: func() {
				idp.SetNextUser(mockUser{Sub: "u1", Groups: []string{"eng"}})
				idp.overrideAl = "none"
			},
			wantCode: http.StatusUnauthorized,
		},
		{
			name: "wrong audience rejected",
			setup: func() {
				idp.SetNextUser(mockUser{Sub: "u1", Groups: []string{"eng"}})
				idp.overrideAu = "other-client"
			},
			wantCode: http.StatusUnauthorized,
		},
		{
			name: "expired token rejected",
			setup: func() {
				idp.SetNextUser(mockUser{Sub: "u1", Groups: []string{"eng"}})
				idp.overrideEx = time.Now().Add(-5 * time.Minute).Unix()
			},
			wantCode: http.StatusUnauthorized,
		},
		{
			name: "nonce mismatch rejected",
			setup: func() {
				idp.SetNextUser(mockUser{Sub: "u1", Groups: []string{"eng"}})
				idp.overrideNo = "wrong-nonce"
			},
			wantCode: http.StatusUnauthorized,
		},
		{
			name: "unmapped groups forbidden",
			setup: func() {
				idp.SetNextUser(mockUser{Sub: "u1", Groups: []string{"unmapped-only"}})
			},
			wantCode: http.StatusForbidden,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			idp.mu.Lock()
			idp.tamperSig = false
			idp.overrideAl = ""
			idp.overrideAu = ""
			idp.overrideEx = 0
			idp.overrideNo = ""
			idp.mu.Unlock()
			tc.setup()

			jar, _ := cookiejar.New(nil)
			c := &http.Client{Jar: jar}
			resp, err := c.Get(appSrv.URL + "/auth/login")
			if err != nil {
				t.Fatal(err)
			}
			_ = resp.Body.Close()
			if resp.StatusCode != tc.wantCode {
				t.Fatalf("%s: got HTTP %d, want %d", tc.name, resp.StatusCode, tc.wantCode)
			}
		})
	}

	// State mismatch on callback rejected with 400.
	resp, err := appSrv.Client().Get(appSrv.URL + "/auth/callback?code=abc&state=forged")
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("forged callback expected 400, got %d", resp.StatusCode)
	}
}

func TestParseGroupRoleMapAndValidation(t *testing.T) {
	m, err := oidc.ParseGroupRoleMap("sre-admins=admin, oncall=operator , eng=viewer")
	if err != nil {
		t.Fatalf("ParseGroupRoleMap: %v", err)
	}
	if m["sre-admins"] != "admin" || m["oncall"] != "operator" || m["eng"] != "viewer" {
		t.Fatalf("unexpected map: %+v", m)
	}
	if _, err := oidc.ParseGroupRoleMap("missing-equals"); err == nil {
		t.Fatalf("expected error on malformed mapping")
	}

	// Non-loopback insecure http issuer rejected by default.
	if _, err := oidc.New(oidc.Config{
		Issuer:       "http://idp.example.com",
		ClientID:     "app",
		RedirectURL:  "https://app.example.com/auth/callback",
		GroupRoleMap: map[string]string{"g": "viewer"},
		CookieSecret: []byte(strings.Repeat("x", 32)),
	}); err == nil {
		t.Fatalf("expected error rejecting non-HTTPS non-loopback issuer")
	}
}

func TestOIDCAccountSwitchDoesNotCarryOverInputs(t *testing.T) {
	idp := newMockOIDCIdP(t)
	secret := []byte("0123456789abcdef0123456789abcdef")

	renderer, err := render.NewTemplateRenderer(render.Config{
		FS: fstest.MapFS{
			"base.tmpl":              {Data: []byte(`{{define "base"}}{{template "content" .}}{{end}}`)},
			"pages/index.tmpl":       {Data: []byte(`{{define "content"}}PRINCIPAL={{if .Principal}}{{.Principal.ID}}{{else}}anon{{end}}|NOTE={{index .Outputs "note_out"}}{{end}}`)},
			"partials/outputs.tmpl":  {Data: []byte(`{{define "note_out"}}{{.}}{{end}}`)},
		},
	})
	if err != nil {
		t.Fatalf("NewTemplateRenderer: %v", err)
	}

	var provider *oidc.Provider
	noteInput := app.StringInput("note", "Note", "default-note", nil)

	a := app.New(app.Config{
		Name:        "OIDCCarryoverTest",
		Renderer:    renderer,
		RequireAuth: false,
		LoginPath:   "/auth/login",
		Authenticator: func(r *http.Request) (*app.Principal, error) {
			if provider == nil {
				return nil, nil
			}
			return provider.Authenticator()(r)
		},
	})
	defer a.Close()
	a.RegisterInputs(noteInput)
	a.OnSession(func(rt *app.Runtime) {
		note := app.Bind(rt, noteInput)
		rt.Output("note_out", "note_out", func(r *reactive.ReadCtx) (any, error) {
			return note.Get(r), nil
		}, app.WithInputDeps(noteInput))
	})

	appSrv := httptest.NewServer(nil)
	defer appSrv.Close()

	provider, err = oidc.New(oidc.Config{
		Issuer:       idp.Issuer(),
		ClientID:     "pulse-console",
		ClientSecret: "test-client-secret",
		RedirectURL:  appSrv.URL + "/auth/callback",
		GroupRoleMap: map[string]string{"ops": "operator"},
		CookieSecret: secret,
	})
	if err != nil {
		t.Fatalf("oidc.New: %v", err)
	}
	provider.Mount(a)
	appSrv.Config.Handler = a.Handler()

	jar, _ := cookiejar.New(nil)
	browser := &http.Client{Jar: jar}

	getHome := func() string {
		t.Helper()
		resp, err := browser.Get(appSrv.URL + "/")
		if err != nil {
			t.Fatalf("GET /: %v", err)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("GET / status=%d body=%s", resp.StatusCode, string(b))
		}
		return string(b)
	}

	setNote := func(val string) {
		t.Helper()
		req, _ := http.NewRequest(http.MethodPost, appSrv.URL+"/_pulse/input/note", strings.NewReader(url.Values{"note": {val}}.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Set("HX-Request", "true")
		resp, err := browser.Do(req)
		if err != nil {
			t.Fatalf("POST note: %v", err)
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			b, _ := io.ReadAll(resp.Body)
			t.Fatalf("POST note status=%d body=%s", resp.StatusCode, string(b))
		}
	}

	loginAs := func(user mockUser) {
		t.Helper()
		idp.mu.Lock()
		idp.nextUser = user
		idp.mu.Unlock()
		resp, err := browser.Get(appSrv.URL + "/auth/login")
		if err != nil {
			t.Fatalf("GET /auth/login: %v", err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("login flow ended with status=%d", resp.StatusCode)
		}
	}

	alice := mockUser{Sub: "sub-alice", Name: "Alice", Email: "alice@example.com", Groups: []string{"ops"}}
	bob := mockUser{Sub: "sub-bob", Name: "Bob", Email: "bob@example.com", Groups: []string{"ops"}}

	aliceID := idp.Issuer() + "|sub-alice"
	bobID := idp.Issuer() + "|sub-bob"

	// 1. Anonymous user sets input before sign-in -> Alice inherits it upon login.
	if body := getHome(); !strings.Contains(body, "PRINCIPAL=anon|NOTE=default-note") {
		t.Fatalf("unexpected initial anonymous view: %s", body)
	}
	setNote("anon-draft")
	loginAs(alice)
	if body := getHome(); !strings.Contains(body, "PRINCIPAL="+aliceID+"|NOTE=anon-draft") {
		t.Fatalf("anonymous->Alice sign-in should migrate input, got: %s", body)
	}

	// 2. Same-account re-login (Alice -> Alice) preserves Alice's input.
	setNote("alice-confidential")
	loginAs(alice)
	if body := getHome(); !strings.Contains(body, "PRINCIPAL="+aliceID+"|NOTE=alice-confidential") {
		t.Fatalf("same-account OIDC rotation should preserve input, got: %s", body)
	}

	// 3. Shared browser switches directly from Alice to Bob -> Bob MUST receive defaults.
	loginAs(bob)
	if body := getHome(); !strings.Contains(body, "PRINCIPAL="+bobID+"|NOTE=default-note") {
		t.Fatalf("OIDC account switch Alice->Bob leaked input! got: %s", body)
	}
}

func TestOIDCMultiReplicaAccessLogoutRevocationAndTTL(t *testing.T) {
	idp := newMockOIDCIdP(t)
	idp.nextUser = mockUser{Sub: "sub-multi", Name: "Multi Replica User", Email: "multi@example.com", Groups: []string{"sre-admins"}}

	secret := []byte("0123456789abcdef0123456789abcdef")
	sharedDir := t.TempDir()

	var clockMu sync.Mutex
	curTime := time.Now()
	nowFn := func() time.Time {
		clockMu.Lock()
		defer clockMu.Unlock()
		return curTime
	}
	advanceClock := func(d time.Duration) {
		clockMu.Lock()
		curTime = curTime.Add(d)
		clockMu.Unlock()
	}

	buildReplica := func() (*httptest.Server, *app.App) {
		t.Helper()
		// Each replica opens its own FileStore handle pointing at the shared directory
		// (simulating two separate processes sharing durable session storage).
		store, err := session.NewFileStore(sharedDir, session.WithFileTTL(24*time.Hour), session.WithFileClock(nowFn))
		if err != nil {
			t.Fatalf("NewFileStore: %v", err)
		}

		var provider *oidc.Provider
		a := app.New(app.Config{
			Name:         "MultiReplicaOIDC",
			RequireAuth:  true,
			LoginPath:    "/auth/login",
			SessionStore: store,
			CookieCodec:  session.NewCookieCodec(secret),
			Authenticator: func(r *http.Request) (*app.Principal, error) {
				if provider == nil {
					return nil, nil
				}
				return provider.Authenticator()(r)
			},
		})
		t.Cleanup(func() { _ = a.Close() })

		a.Handle("GET", "/whoami", "Return authenticated principal JSON", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_ = json.NewEncoder(w).Encode(app.PrincipalFromContext(r.Context()))
		}))

		srv := httptest.NewServer(nil)
		t.Cleanup(srv.Close)

		provider, err = oidc.New(oidc.Config{
			Issuer:       idp.Issuer(),
			ClientID:     "pulse-console",
			ClientSecret: "test-client-secret",
			RedirectURL:  srv.URL + "/auth/callback",
			GroupRoleMap: map[string]string{"sre-admins": "admin"},
			CookieSecret: secret,
			SessionTTL:   10 * time.Minute,
			SessionStore: store,
			Clock:        nowFn,
		})
		if err != nil {
			t.Fatalf("oidc.New: %v", err)
		}
		provider.Mount(a)
		srv.Config.Handler = a.Handler()
		return srv, a
	}

	replicaA, _ := buildReplica()
	replicaB, _ := buildReplica()

	loginOn := func(srv *httptest.Server) *http.Cookie {
		t.Helper()
		jar, _ := cookiejar.New(nil)
		client := &http.Client{
			Jar: jar,
			CheckRedirect: func(req *http.Request, via []*http.Request) error {
				if len(via) >= 10 {
					return http.ErrUseLastResponse
				}
				return nil
			},
		}
		resp, err := client.Get(srv.URL + "/auth/login")
		if err != nil {
			t.Fatalf("login on %s: %v", srv.URL, err)
		}
		_ = resp.Body.Close()

		u, _ := url.Parse(srv.URL)
		for _, c := range jar.Cookies(u) {
			if c.Name == "pulse_auth" && c.Value != "" {
				cp := *c
				return &cp
			}
		}
		t.Fatalf("login on %s did not issue pulse_auth cookie", srv.URL)
		return nil
	}

	whoamiStatus := func(srv *httptest.Server, authCookie *http.Cookie) (int, app.Principal) {
		t.Helper()
		req, _ := http.NewRequest(http.MethodGet, srv.URL+"/whoami", nil)
		req.AddCookie(authCookie)
		resp, err := srv.Client().Do(req)
		if err != nil {
			t.Fatalf("GET /whoami on %s: %v", srv.URL, err)
		}
		defer resp.Body.Close()
		var p app.Principal
		if resp.StatusCode == http.StatusOK {
			_ = json.NewDecoder(resp.Body).Decode(&p)
		}
		return resp.StatusCode, p
	}

	// 1. Login on Replica A -> verify access on Replica B.
	authCookie := loginOn(replicaA)
	codeB, pB := whoamiStatus(replicaB, authCookie)
	if codeB != http.StatusOK || pB.ID != idp.Issuer()+"|sub-multi" || !pB.HasRole("admin") {
		t.Fatalf("Replica B access with Replica A cookie failed: status=%d principal=%+v", codeB, pB)
	}

	// 2. Logout on Replica B -> must revoke session in shared store.
	noFollow := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	logoutReq, _ := http.NewRequest(http.MethodPost, replicaB.URL+"/auth/logout", nil)
	logoutReq.AddCookie(authCookie)
	logoutResp, err := noFollow.Do(logoutReq)
	if err != nil {
		t.Fatalf("POST /auth/logout on Replica B: %v", err)
	}
	_ = logoutResp.Body.Close()
	if logoutResp.StatusCode != http.StatusSeeOther {
		t.Fatalf("logout on Replica B status=%d, want 303", logoutResp.StatusCode)
	}

	// 3. Replaying the old session cookie MUST be rejected on BOTH Replica A and Replica B!
	if codeA, _ := whoamiStatus(replicaA, authCookie); codeA != http.StatusUnauthorized {
		t.Fatalf("Replica A still accepted cookie after logout on Replica B: status=%d", codeA)
	}
	if codeB2, _ := whoamiStatus(replicaB, authCookie); codeB2 != http.StatusUnauthorized {
		t.Fatalf("Replica B still accepted cookie after logout: status=%d", codeB2)
	}

	// 4. Shared TTL enforcement across replicas (10m OIDC TTL even though FileStore TTL is 24h).
	authCookie2 := loginOn(replicaA)
	if code, _ := whoamiStatus(replicaB, authCookie2); code != http.StatusOK {
		t.Fatalf("Replica B expected 200 before TTL expiry, got %d", code)
	}
	advanceClock(11 * time.Minute)
	if code, _ := whoamiStatus(replicaB, authCookie2); code != http.StatusUnauthorized {
		t.Fatalf("Replica B expected 401 after OIDC SessionTTL expiry, got %d", code)
	}
	if code, _ := whoamiStatus(replicaA, authCookie2); code != http.StatusUnauthorized {
		t.Fatalf("Replica A expected 401 after OIDC SessionTTL expiry, got %d", code)
	}
}
