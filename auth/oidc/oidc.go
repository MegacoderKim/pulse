// Package oidc provides a zero-dependency Go standard library OpenID Connect
// (Authorization Code + PKCE S256 + JWKS RS256/ES256 ID Token verification)
// login, callback, and logout integration for Pulse apps.
package oidc

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/MegacoderKim/pulse/app"
	"github.com/MegacoderKim/pulse/session"
)

const (
	minCookieSecretBytes = 32
	txCookieTTL          = 10 * time.Minute
	defaultSessionTTL    = 8 * time.Hour
	authSessionKeyPrefix = "oidc_"
	authSessionValueKey  = "oidc_session"
)

// Config configures an OIDC login provider for a Pulse application.
type Config struct {
	Issuer             string
	ClientID           string
	ClientSecret       string
	RedirectURL        string
	Scopes             []string
	GroupsClaim        string            // Defaults to "groups"; supports dot-paths such as "realm_access.roles".
	GroupRoleMap       map[string]string // Explicit IdP group -> application role allowlist.
	DefaultRoles       []string          // Optional fallback roles if user has no mapped groups.
	CookieSecret       []byte            // Required >= 32 bytes for HMAC signing auth & PKCE cookies.
	CookieName         string            // Defaults to "pulse_auth".
	SessionTTL         time.Duration     // Defaults to 8h.
	SessionStore       session.Store     // Optional shared store for auth sessions and cross-replica logout revocation. Nil stores sessions in process memory (single-replica topology only).
	LoginPath          string            // Defaults to "/auth/login".
	CallbackPath       string            // Defaults to "/auth/callback".
	LogoutPath         string            // Defaults to "/auth/logout".
	PostLoginRedirect  string            // Defaults to "/".
	PostLogoutRedirect string            // Defaults to LoginPath.
	RPInitiatedLogout  bool              // When true and provider advertises end_session_endpoint, redirect on logout.
	HTTPClient         *http.Client      // Optional custom HTTP client (defaults to 10s timeout).
	Clock              func() time.Time  // Optional clock override for deterministic tests.
	AllowInsecureHTTP  bool              // Allow non-HTTPS non-loopback issuers (testing only).
}

type txState struct {
	State    string `json:"s"`
	Nonce    string `json:"n"`
	Verifier string `json:"v"`
	Next     string `json:"next,omitempty"`
	Exp      int64  `json:"exp"`
}

type authSession struct {
	Principal app.Principal `json:"principal"`
	IDToken   string        `json:"id_token,omitempty"`
	ExpiresAt time.Time     `json:"expires_at"`
}

// Provider manages OIDC discovery, JWKS signature verification, PKCE login,
// callback exchange, revocable auth sessions, and logout.
type Provider struct {
	cfg        Config
	httpClient *http.Client
	txCookie   string

	mu           sync.Mutex
	discovery    *discoveryDocument
	discoveryExp time.Time
	jwks         []parsedKey
	jwksExp      time.Time
	sessions     map[string]*authSession
}

// New validates cfg and constructs an OIDC Provider.
func New(cfg Config) (*Provider, error) {
	cfg.Issuer = strings.TrimRight(strings.TrimSpace(cfg.Issuer), "/")
	cfg.ClientID = strings.TrimSpace(cfg.ClientID)
	cfg.RedirectURL = strings.TrimSpace(cfg.RedirectURL)

	if cfg.Issuer == "" {
		return nil, errors.New("oidc: Issuer is required")
	}
	if err := validateEndpointURL(cfg.Issuer, cfg.AllowInsecureHTTP); err != nil {
		return nil, err
	}
	if cfg.ClientID == "" {
		return nil, errors.New("oidc: ClientID is required")
	}
	if cfg.RedirectURL == "" {
		return nil, errors.New("oidc: RedirectURL is required")
	}
	if err := validateEndpointURL(cfg.RedirectURL, cfg.AllowInsecureHTTP); err != nil {
		return nil, err
	}
	if len(cfg.CookieSecret) < minCookieSecretBytes {
		return nil, fmt.Errorf("oidc: CookieSecret must be at least %d bytes", minCookieSecretBytes)
	}
	if len(cfg.GroupRoleMap) == 0 && len(cfg.DefaultRoles) == 0 {
		return nil, errors.New("oidc: GroupRoleMap (or DefaultRoles) is required to assign application roles")
	}

	if len(cfg.Scopes) == 0 {
		cfg.Scopes = []string{"openid", "profile", "email", "groups"}
	}
	if cfg.GroupsClaim == "" {
		cfg.GroupsClaim = "groups"
	}
	if cfg.CookieName == "" {
		cfg.CookieName = "pulse_auth"
	}
	if cfg.SessionTTL <= 0 {
		cfg.SessionTTL = defaultSessionTTL
	}
	if cfg.LoginPath == "" {
		cfg.LoginPath = "/auth/login"
	}
	if cfg.CallbackPath == "" {
		cfg.CallbackPath = "/auth/callback"
	}
	if cfg.LogoutPath == "" {
		cfg.LogoutPath = "/auth/logout"
	}
	if cfg.PostLoginRedirect == "" {
		cfg.PostLoginRedirect = "/"
	}
	if cfg.PostLogoutRedirect == "" {
		cfg.PostLogoutRedirect = cfg.LoginPath
	}

	// Defensive copies of secret & maps.
	cfg.CookieSecret = append([]byte(nil), cfg.CookieSecret...)
	roleMap := make(map[string]string, len(cfg.GroupRoleMap))
	for k, v := range cfg.GroupRoleMap {
		roleMap[k] = v
	}
	cfg.GroupRoleMap = roleMap
	cfg.DefaultRoles = append([]string(nil), cfg.DefaultRoles...)

	client := cfg.HTTPClient
	if client == nil {
		client = &http.Client{Timeout: 10 * time.Second}
	}

	return &Provider{
		cfg:        cfg,
		httpClient: client,
		txCookie:   cfg.CookieName + "_tx",
		sessions:   make(map[string]*authSession),
	}, nil
}

// LoginPath returns the configured login route path.
func (p *Provider) LoginPath() string { return p.cfg.LoginPath }

// CallbackPath returns the configured OAuth2/OIDC callback route path.
func (p *Provider) CallbackPath() string { return p.cfg.CallbackPath }

// LogoutPath returns the configured POST logout route path.
func (p *Provider) LogoutPath() string { return p.cfg.LogoutPath }

func (p *Provider) now() time.Time {
	if p.cfg.Clock != nil {
		return p.cfg.Clock()
	}
	return time.Now()
}

// Authenticator returns an app.Authenticator that verifies the signed auth
// session cookie against the provider's revocable session store (shared across
// replicas when Config.SessionStore is configured). Missing, expired, tampered,
// or logged-out cookies return (nil, nil).
func (p *Provider) Authenticator() app.Authenticator {
	return func(r *http.Request) (*app.Principal, error) {
		c, err := r.Cookie(p.cfg.CookieName)
		if err != nil || c.Value == "" {
			return nil, nil
		}
		sid, ok := p.verifyToken(c.Value)
		if !ok {
			return nil, nil
		}

		sess, err := p.loadAuthSession(r.Context(), sid)
		if err != nil {
			return nil, err
		}
		if sess == nil {
			return nil, nil
		}
		cp := sess.Principal
		cp.Roles = append([]string(nil), sess.Principal.Roles...)
		return &cp, nil
	}
}

// Mount registers public OIDC login, callback, and logout routes on a.
func (p *Provider) Mount(a *app.App) {
	a.HandlePublic("GET", p.cfg.LoginPath, "Initiate OIDC Authorization Code + PKCE sign-in", http.HandlerFunc(p.HandleLogin))
	a.HandlePublic("GET", p.cfg.CallbackPath, "Complete OIDC callback and establish authenticated session", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p.handleCallback(w, r, a)
	}))
	a.HandlePublic("POST", p.cfg.LogoutPath, "Revoke OIDC session and clear cookies", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p.handleLogout(w, r, a)
	}))
}

// HandleLogin starts the Authorization Code + PKCE (S256) flow by writing a
// signed, short-lived transaction cookie and redirecting to the provider.
func (p *Provider) HandleLogin(w http.ResponseWriter, r *http.Request) {
	doc, err := p.discover(r.Context())
	if err != nil {
		http.Error(w, "OIDC provider unavailable", http.StatusBadGateway)
		return
	}

	state, err := randomURLToken(32)
	if err != nil {
		http.Error(w, "failed to generate OIDC state", http.StatusInternalServerError)
		return
	}
	nonce, err := randomURLToken(32)
	if err != nil {
		http.Error(w, "failed to generate OIDC nonce", http.StatusInternalServerError)
		return
	}
	verifier, err := randomURLToken(32)
	if err != nil {
		http.Error(w, "failed to generate PKCE verifier", http.StatusInternalServerError)
		return
	}

	nextPath := sanitizeNextPath(r.URL.Query().Get("next"), p.cfg.PostLoginRedirect)
	tx := txState{
		State:    state,
		Nonce:    nonce,
		Verifier: verifier,
		Next:     nextPath,
		Exp:      p.now().Add(txCookieTTL).Unix(),
	}
	txRaw, err := json.Marshal(tx)
	if err != nil {
		http.Error(w, "failed to encode OIDC transaction", http.StatusInternalServerError)
		return
	}
	txPayload := base64.RawURLEncoding.EncodeToString(txRaw)
	p.setCookie(w, r, p.txCookie, p.signToken(txPayload), int(txCookieTTL.Seconds()))

	sum := sha256.Sum256([]byte(verifier))
	challenge := base64.RawURLEncoding.EncodeToString(sum[:])

	authURL, err := url.Parse(doc.AuthorizationEndpoint)
	if err != nil {
		http.Error(w, "invalid OIDC authorization endpoint", http.StatusBadGateway)
		return
	}
	q := authURL.Query()
	q.Set("response_type", "code")
	q.Set("client_id", p.cfg.ClientID)
	q.Set("redirect_uri", p.cfg.RedirectURL)
	q.Set("scope", strings.Join(p.cfg.Scopes, " "))
	q.Set("state", state)
	q.Set("nonce", nonce)
	q.Set("code_challenge", challenge)
	q.Set("code_challenge_method", "S256")
	authURL.RawQuery = q.Encode()

	http.Redirect(w, r, authURL.String(), http.StatusFound)
}

func (p *Provider) handleCallback(w http.ResponseWriter, r *http.Request, a *app.App) {
	// Always clear the one-time transaction cookie immediately.
	p.clearCookie(w, r, p.txCookie)

	if errParam := r.URL.Query().Get("error"); errParam != "" {
		http.Error(w, "OIDC authentication denied", http.StatusUnauthorized)
		return
	}

	code := strings.TrimSpace(r.URL.Query().Get("code"))
	gotState := strings.TrimSpace(r.URL.Query().Get("state"))
	if code == "" || gotState == "" {
		http.Error(w, "missing OIDC code or state", http.StatusBadRequest)
		return
	}

	txCookie, err := r.Cookie(p.txCookie)
	if err != nil || txCookie.Value == "" {
		http.Error(w, "missing OIDC state cookie", http.StatusBadRequest)
		return
	}
	txPayload, ok := p.verifyToken(txCookie.Value)
	if !ok {
		http.Error(w, "invalid OIDC state signature", http.StatusBadRequest)
		return
	}
	txBytes, err := base64.RawURLEncoding.DecodeString(txPayload)
	if err != nil {
		http.Error(w, "corrupt OIDC state cookie", http.StatusBadRequest)
		return
	}
	var tx txState
	if err := json.Unmarshal(txBytes, &tx); err != nil {
		http.Error(w, "corrupt OIDC state payload", http.StatusBadRequest)
		return
	}
	if p.now().Unix() > tx.Exp {
		http.Error(w, "OIDC login transaction expired", http.StatusBadRequest)
		return
	}
	if subtle.ConstantTimeCompare([]byte(gotState), []byte(tx.State)) != 1 {
		http.Error(w, "OIDC state mismatch", http.StatusBadRequest)
		return
	}

	doc, err := p.discover(r.Context())
	if err != nil {
		http.Error(w, "OIDC discovery failed", http.StatusBadGateway)
		return
	}

	idToken, err := p.exchangeCode(r.Context(), doc.TokenEndpoint, code, tx.Verifier)
	if err != nil {
		http.Error(w, "OIDC token exchange failed", http.StatusUnauthorized)
		return
	}

	principal, err := p.verifyIDToken(r.Context(), idToken, tx.Nonce, doc.JWKSURI)
	if err != nil {
		if strings.Contains(err.Error(), "no mapped application roles") {
			http.Error(w, "Forbidden: account has no mapped application roles", http.StatusForbidden)
			return
		}
		http.Error(w, "OIDC ID token verification failed", http.StatusUnauthorized)
		return
	}

	authSID, err := randomURLToken(32)
	if err != nil {
		http.Error(w, "failed to create auth session", http.StatusInternalServerError)
		return
	}

	// Revoke any previous auth session cookie presented by this browser before issuing a new one.
	if prevCookie, err := r.Cookie(p.cfg.CookieName); err == nil && prevCookie.Value != "" {
		if oldSID, ok := p.verifyToken(prevCookie.Value); ok {
			_ = p.deleteAuthSession(r.Context(), oldSID)
		}
	}

	now := p.now()
	if err := p.saveAuthSession(r.Context(), authSID, &authSession{
		Principal: *principal,
		IDToken:   idToken,
		ExpiresAt: now.Add(p.cfg.SessionTTL),
	}); err != nil {
		http.Error(w, "failed to persist auth session", http.StatusInternalServerError)
		return
	}

	p.setCookie(w, r, p.cfg.CookieName, p.signToken(authSID), int(p.cfg.SessionTTL.Seconds()))

	// Rotate the Pulse reactive session cookie bound to the newly verified Principal.
	if a != nil {
		_, _ = a.RotateSession(w, r.WithContext(app.WithPrincipal(r.Context(), principal)))
	}

	http.Redirect(w, r, sanitizeNextPath(tx.Next, p.cfg.PostLoginRedirect), http.StatusSeeOther)
}

func (p *Provider) handleLogout(w http.ResponseWriter, r *http.Request, a *app.App) {
	var idTokenHint string
	if c, err := r.Cookie(p.cfg.CookieName); err == nil && c.Value != "" {
		if sid, ok := p.verifyToken(c.Value); ok {
			if sess, err := p.loadAuthSession(r.Context(), sid); err == nil && sess != nil {
				idTokenHint = sess.IDToken
			}
			_ = p.deleteAuthSession(r.Context(), sid)
		}
	}

	p.clearCookie(w, r, p.cfg.CookieName)
	p.clearCookie(w, r, p.txCookie)
	if a != nil {
		a.ClearSession(w, r)
	}

	if p.cfg.RPInitiatedLogout {
		if doc, err := p.discover(r.Context()); err == nil && doc.EndSessionEndpoint != "" {
			if endURL, err := url.Parse(doc.EndSessionEndpoint); err == nil {
				q := endURL.Query()
				if idTokenHint != "" {
					q.Set("id_token_hint", idTokenHint)
				}
				if p.cfg.PostLogoutRedirect != "" {
					q.Set("post_logout_redirect_uri", p.cfg.PostLogoutRedirect)
				}
				endURL.RawQuery = q.Encode()
				http.Redirect(w, r, endURL.String(), http.StatusSeeOther)
				return
			}
		}
	}

	http.Redirect(w, r, p.cfg.PostLogoutRedirect, http.StatusSeeOther)
}

func (p *Provider) exchangeCode(ctx context.Context, tokenEndpoint, code, verifier string) (string, error) {
	if err := validateEndpointURL(tokenEndpoint, p.cfg.AllowInsecureHTTP); err != nil {
		return "", err
	}
	form := url.Values{
		"grant_type":    {"authorization_code"},
		"code":          {code},
		"redirect_uri":  {p.cfg.RedirectURL},
		"client_id":     {p.cfg.ClientID},
		"code_verifier": {verifier},
	}
	if p.cfg.ClientSecret != "" {
		form.Set("client_secret", p.cfg.ClientSecret)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, tokenEndpoint, strings.NewReader(form.Encode()))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")

	// #nosec G704 -- tokenEndpoint comes from the validated OIDC discovery document.
	resp, err := p.httpClient.Do(req)
	if err != nil {
		return "", err
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("token endpoint returned HTTP %d", resp.StatusCode)
	}
	var tokenResp struct {
		IDToken string `json:"id_token"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, maxOIDCResponseBytes)).Decode(&tokenResp); err != nil {
		return "", err
	}
	if strings.TrimSpace(tokenResp.IDToken) == "" {
		return "", errors.New("token response missing id_token")
	}
	return tokenResp.IDToken, nil
}

func authSessionKey(sid string) string {
	return authSessionKeyPrefix + sid
}

func (p *Provider) saveAuthSession(ctx context.Context, sid string, sess *authSession) error {
	if p.cfg.SessionStore == nil {
		now := p.now()
		p.mu.Lock()
		p.reapExpiredLocked(now)
		cp := *sess
		cp.Principal.Roles = append([]string(nil), sess.Principal.Roles...)
		p.sessions[sid] = &cp
		p.mu.Unlock()
		return nil
	}
	raw, err := json.Marshal(sess)
	if err != nil {
		return err
	}
	snap := &session.Snapshot{
		ID:          authSessionKey(sid),
		PrincipalID: sess.Principal.ID,
		Values: map[string]any{
			authSessionValueKey: string(raw),
		},
		ExpiresAt: sess.ExpiresAt,
	}
	return p.cfg.SessionStore.Save(ctx, snap)
}

func (p *Provider) loadAuthSession(ctx context.Context, sid string) (*authSession, error) {
	now := p.now()
	if p.cfg.SessionStore == nil {
		p.mu.Lock()
		sess, exists := p.sessions[sid]
		if !exists || now.After(sess.ExpiresAt) {
			delete(p.sessions, sid)
			p.mu.Unlock()
			return nil, nil
		}
		cp := *sess
		cp.Principal.Roles = append([]string(nil), sess.Principal.Roles...)
		p.mu.Unlock()
		return &cp, nil
	}

	snap, err := p.cfg.SessionStore.Load(ctx, authSessionKey(sid))
	if err != nil {
		if errors.Is(err, session.ErrNotFound) {
			return nil, nil
		}
		return nil, err
	}
	if snap == nil {
		return nil, nil
	}
	rawStr, ok := snap.Values[authSessionValueKey].(string)
	if !ok || rawStr == "" {
		_ = p.cfg.SessionStore.Delete(ctx, authSessionKey(sid))
		return nil, nil
	}
	var sess authSession
	if err := json.Unmarshal([]byte(rawStr), &sess); err != nil {
		_ = p.cfg.SessionStore.Delete(ctx, authSessionKey(sid))
		return nil, nil
	}
	if now.After(sess.ExpiresAt) {
		_ = p.cfg.SessionStore.Delete(ctx, authSessionKey(sid))
		return nil, nil
	}
	return &sess, nil
}

func (p *Provider) deleteAuthSession(ctx context.Context, sid string) error {
	if p.cfg.SessionStore == nil {
		p.mu.Lock()
		delete(p.sessions, sid)
		p.mu.Unlock()
		return nil
	}
	return p.cfg.SessionStore.Delete(ctx, authSessionKey(sid))
}

func (p *Provider) reapExpiredLocked(now time.Time) {
	for sid, sess := range p.sessions {
		if now.After(sess.ExpiresAt) {
			delete(p.sessions, sid)
		}
	}
}

func (p *Provider) signToken(payload string) string {
	mac := hmac.New(sha256.New, p.cfg.CookieSecret)
	mac.Write([]byte(payload))
	return payload + "." + hex.EncodeToString(mac.Sum(nil))
}

func (p *Provider) verifyToken(signed string) (string, bool) {
	payload, sigHex, ok := strings.Cut(signed, ".")
	if !ok || payload == "" || sigHex == "" {
		return "", false
	}
	got, err := hex.DecodeString(sigHex)
	if err != nil {
		return "", false
	}
	mac := hmac.New(sha256.New, p.cfg.CookieSecret)
	mac.Write([]byte(payload))
	if !hmac.Equal(got, mac.Sum(nil)) {
		return "", false
	}
	return payload, true
}

func (p *Provider) setCookie(w http.ResponseWriter, r *http.Request, name, val string, maxAge int) {
	secure := r != nil && (r.TLS != nil || strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https"))
	// #nosec G124 -- HttpOnly is always true, SameSite is Lax (required for OIDC redirect callback), and Secure auto-enables on HTTPS.
	http.SetCookie(w, &http.Cookie{
		Name:     name,
		Value:    val,
		Path:     "/",
		HttpOnly: true,
		Secure:   secure,
		SameSite: http.SameSiteLaxMode,
		MaxAge:   maxAge,
	})
}

func (p *Provider) clearCookie(w http.ResponseWriter, r *http.Request, name string) {
	p.setCookie(w, r, name, "", -1)
}

func randomURLToken(nBytes int) (string, error) {
	b := make([]byte, nBytes)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

func sanitizeNextPath(next, fallback string) string {
	next = strings.TrimSpace(next)
	if next == "" || !strings.HasPrefix(next, "/") || strings.HasPrefix(next, "//") || strings.ContainsAny(next, "\r\n\\") {
		return fallback
	}
	return next
}
