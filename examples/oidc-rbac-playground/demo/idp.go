package demo

import (
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"html"
	"math/big"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

type idpPersona struct {
	Key    string
	Sub    string
	Name   string
	Email  string
	Groups []string
	Label  string
}

var idpPersonas = map[string]idpPersona{
	"alice": {Key: "alice", Sub: "user-alice-101", Name: "Alice Chen", Email: "alice@example.test", Groups: []string{"pulse-viewers"}, Label: "Viewer"},
	"bob":   {Key: "bob", Sub: "user-bob-202", Name: "Bob Okafor", Email: "bob@example.test", Groups: []string{"pulse-ops"}, Label: "Operator"},
	"cara":  {Key: "cara", Sub: "user-cara-303", Name: "Cara Patel", Email: "cara@example.test", Groups: []string{"pulse-ops", "pulse-admins"}, Label: "Admin"},
	"dan":   {Key: "dan", Sub: "user-dan-404", Name: "Dan Guest", Email: "dan@example.test", Groups: []string{"external-contractors"}, Label: "Unmapped (0 roles)"},
}

type authCodeEntry struct {
	Persona     idpPersona
	ClientID    string
	RedirectURI string
	Nonce       string
	Challenge   string
	ExpiresAt   time.Time
}

// loopbackOIDCIdP is a self-contained, standard-library-only OIDC Identity
// Provider running its server-to-server discovery/token/JWKS endpoints on
// 127.0.0.1:0 with real RSA-2048 JWKS and PKCE S256 verification. When hosted
// behind a public origin, its browser-facing authorize endpoint can be mounted
// on the public app so visitors complete a genuine 3-legged OIDC flow over
// HTTPS with zero external infrastructure.
type loopbackOIDCIdP struct {
	issuer             string
	authorizeURL       string
	allowedRedirectURI string
	kid                string
	privKey            *rsa.PrivateKey
	listener           net.Listener
	server             *http.Server

	mu           sync.Mutex
	nextPersona  string
	codes        map[string]authCodeEntry
	tokensIssued int
	pkceVerified int
}

func startLoopbackOIDCIdP(authorizeURL, allowedRedirectURI string) (*loopbackOIDCIdP, error) {
	priv, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		return nil, fmt.Errorf("generate idp rsa key: %w", err)
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, fmt.Errorf("listen loopback idp: %w", err)
	}

	idp := &loopbackOIDCIdP{
		issuer:             "http://" + ln.Addr().String(),
		authorizeURL:       strings.TrimSpace(authorizeURL),
		allowedRedirectURI: strings.TrimSpace(allowedRedirectURI),
		kid:                "pulse-demo-rsa-1",
		privKey:            priv,
		listener:           ln,
		nextPersona:        "bob",
		codes:              make(map[string]authCodeEntry),
	}

	mux := http.NewServeMux()
	mux.HandleFunc("GET /.well-known/openid-configuration", idp.handleDiscovery)
	mux.HandleFunc("GET /jwks", idp.handleJWKS)
	mux.HandleFunc("GET /authorize", idp.handleAuthorize)
	mux.HandleFunc("POST /token", idp.handleToken)

	idp.server = &http.Server{
		Handler:           mux,
		ReadHeaderTimeout: 5 * time.Second,
	}
	go func() {
		_ = idp.server.Serve(ln)
	}()
	return idp, nil
}

func (idp *loopbackOIDCIdP) Close() error {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	return idp.server.Shutdown(ctx)
}

func (idp *loopbackOIDCIdP) SetPersona(key string) {
	if _, ok := idpPersonas[key]; !ok {
		return
	}
	idp.mu.Lock()
	idp.nextPersona = key
	idp.mu.Unlock()
}

func (idp *loopbackOIDCIdP) Stats() (issued, pkce int) {
	idp.mu.Lock()
	defer idp.mu.Unlock()
	return idp.tokensIssued, idp.pkceVerified
}

func (idp *loopbackOIDCIdP) handleDiscovery(w http.ResponseWriter, _ *http.Request) {
	authEndpoint := idp.issuer + "/authorize"
	if idp.authorizeURL != "" {
		authEndpoint = idp.authorizeURL
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"issuer":                                idp.issuer,
		"authorization_endpoint":                authEndpoint,
		"token_endpoint":                        idp.issuer + "/token",
		"jwks_uri":                              idp.issuer + "/jwks",
		"response_types_supported":              []string{"code"},
		"code_challenge_methods_supported":      []string{"S256"},
		"id_token_signing_alg_values_supported": []string{"RS256"},
	})
}

func (idp *loopbackOIDCIdP) handleJWKS(w http.ResponseWriter, _ *http.Request) {
	pub := &idp.privKey.PublicKey
	nBytes := pub.N.Bytes()
	eBytes := big.NewInt(int64(pub.E)).Bytes()
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"keys": []map[string]string{{
			"kty": "RSA",
			"alg": "RS256",
			"use": "sig",
			"kid": idp.kid,
			"n":   base64.RawURLEncoding.EncodeToString(nBytes),
			"e":   base64.RawURLEncoding.EncodeToString(eBytes),
		}},
	})
}

func (idp *loopbackOIDCIdP) handleAuthorize(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	redirectURI := q.Get("redirect_uri")
	state := q.Get("state")
	nonce := q.Get("nonce")
	challenge := q.Get("code_challenge")
	clientID := q.Get("client_id")
	if redirectURI == "" || state == "" || challenge == "" {
		http.Error(w, "missing required OIDC parameters", http.StatusBadRequest)
		return
	}
	if idp.allowedRedirectURI != "" && redirectURI != idp.allowedRedirectURI {
		http.Error(w, "unauthorized redirect_uri", http.StatusBadRequest)
		return
	}

	personaKey := q.Get("persona")
	idp.mu.Lock()
	if personaKey == "" {
		personaKey = idp.nextPersona
	}
	persona, ok := idpPersonas[personaKey]
	if !ok {
		persona = idpPersonas["bob"]
	}
	codeBytes := make([]byte, 24)
	_, _ = rand.Read(codeBytes)
	code := base64.RawURLEncoding.EncodeToString(codeBytes)
	idp.codes[code] = authCodeEntry{
		Persona:     persona,
		ClientID:    clientID,
		RedirectURI: redirectURI,
		Nonce:       nonce,
		Challenge:   challenge,
		ExpiresAt:   time.Now().Add(2 * time.Minute),
	}
	idp.mu.Unlock()

	cb, err := url.Parse(redirectURI)
	if err != nil {
		http.Error(w, "invalid redirect_uri: "+html.EscapeString(err.Error()), http.StatusBadRequest)
		return
	}
	cbq := cb.Query()
	cbq.Set("code", code)
	cbq.Set("state", state)
	cb.RawQuery = cbq.Encode()
	http.Redirect(w, r, cb.String(), http.StatusFound)
}

func (idp *loopbackOIDCIdP) handleToken(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad token form", http.StatusBadRequest)
		return
	}
	code := r.FormValue("code")
	verifier := r.FormValue("code_verifier")
	redirectURI := r.FormValue("redirect_uri")

	idp.mu.Lock()
	entry, ok := idp.codes[code]
	delete(idp.codes, code)
	idp.mu.Unlock()

	if !ok || time.Now().After(entry.ExpiresAt) {
		http.Error(w, `{"error":"invalid_grant"}`, http.StatusBadRequest)
		return
	}
	if entry.RedirectURI != redirectURI {
		http.Error(w, `{"error":"invalid_grant","error_description":"redirect_uri mismatch"}`, http.StatusBadRequest)
		return
	}

	// Verify real PKCE S256 challenge!
	sum := sha256.Sum256([]byte(verifier))
	gotChallenge := base64.RawURLEncoding.EncodeToString(sum[:])
	if gotChallenge != entry.Challenge {
		http.Error(w, `{"error":"invalid_grant","error_description":"pkce verifier mismatch"}`, http.StatusBadRequest)
		return
	}

	idToken, err := idp.signIDToken(entry)
	if err != nil {
		http.Error(w, "failed to sign id token", http.StatusInternalServerError)
		return
	}

	idp.mu.Lock()
	idp.tokensIssued++
	idp.pkceVerified++
	idp.mu.Unlock()

	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"access_token": "demo-access-" + entry.Persona.Key,
		"token_type":   "Bearer",
		"expires_in":   3600,
		"id_token":     idToken,
	})
}

func (idp *loopbackOIDCIdP) signIDToken(entry authCodeEntry) (string, error) {
	headerJSON, _ := json.Marshal(map[string]string{
		"alg": "RS256",
		"typ": "JWT",
		"kid": idp.kid,
	})
	now := time.Now()
	claimsJSON, _ := json.Marshal(map[string]any{
		"iss":    idp.issuer,
		"sub":    entry.Persona.Sub,
		"aud":    entry.ClientID,
		"nonce":  entry.Nonce,
		"iat":    now.Unix(),
		"exp":    now.Add(1 * time.Hour).Unix(),
		"name":   entry.Persona.Name,
		"email":  entry.Persona.Email,
		"groups": entry.Persona.Groups,
	})
	unsigned := base64.RawURLEncoding.EncodeToString(headerJSON) + "." +
		base64.RawURLEncoding.EncodeToString(claimsJSON)
	digest := sha256.Sum256([]byte(unsigned))
	sig, err := rsa.SignPKCS1v15(rand.Reader, idp.privKey, crypto.SHA256, digest[:])
	if err != nil {
		return "", err
	}
	return unsigned + "." + base64.RawURLEncoding.EncodeToString(sig), nil
}

func safeOriginForRequest(r *http.Request) string {
	host := strings.TrimSpace(r.Host)
	if host == "" || strings.ContainsAny(host, "/\\ \t\r\n") {
		host = "127.0.0.1:8113"
	}
	scheme := "http"
	if r.TLS != nil || strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https") {
		scheme = "https"
	}
	return scheme + "://" + host
}
