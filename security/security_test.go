package security_test

import (
	"crypto/tls"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/MegacoderKim/pulse/security"
)

func TestHeadersMiddlewareNonceCSPAndHSTS(t *testing.T) {
	var seenNonces []string
	inner := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seenNonces = append(seenNonces, security.NonceFromContext(r.Context()))
		w.WriteHeader(http.StatusOK)
	})

	h := security.HeadersMiddleware(security.DefaultHeadersConfig(), inner)

	// Plain HTTP request -> CSP + security headers, NO HSTS.
	req1 := httptest.NewRequest(http.MethodGet, "/", nil)
	rec1 := httptest.NewRecorder()
	h.ServeHTTP(rec1, req1)

	if rec1.Header().Get("X-Frame-Options") != "DENY" {
		t.Fatalf("expected X-Frame-Options: DENY, got %q", rec1.Header().Get("X-Frame-Options"))
	}
	if !strings.Contains(rec1.Header().Get("Permissions-Policy"), "camera=()") {
		t.Fatalf("missing Permissions-Policy")
	}
	csp1 := rec1.Header().Get("Content-Security-Policy")
	if !strings.Contains(csp1, "'nonce-"+seenNonces[0]+"'") || !strings.Contains(csp1, "frame-ancestors 'none'") {
		t.Fatalf("unexpected CSP: %q", csp1)
	}
	if rec1.Header().Get("Strict-Transport-Security") != "" {
		t.Fatalf("HSTS must not be emitted on plain HTTP")
	}

	// TLS request -> fresh unique nonce + HSTS emitted.
	req2 := httptest.NewRequest(http.MethodGet, "https://example.com/", nil)
	req2.TLS = &tls.ConnectionState{}
	rec2 := httptest.NewRecorder()
	h.ServeHTTP(rec2, req2)

	if seenNonces[0] == seenNonces[1] || seenNonces[1] == "" {
		t.Fatalf("expected unique cryptographic nonces per request: %v", seenNonces)
	}
	if !strings.Contains(rec2.Header().Get("Strict-Transport-Security"), "max-age=31536000") {
		t.Fatalf("expected HSTS on TLS request, got %q", rec2.Header().Get("Strict-Transport-Security"))
	}

	// Custom CSP template supports {NONCE}.
	cfg := security.DefaultHeadersConfig()
	cfg.CustomCSP = "default-src 'none'; script-src 'nonce-{NONCE}'"
	rec3 := httptest.NewRecorder()
	security.HeadersMiddleware(cfg, inner).ServeHTTP(rec3, httptest.NewRequest(http.MethodGet, "/", nil))
	if !strings.Contains(rec3.Header().Get("Content-Security-Policy"), "'nonce-"+seenNonces[2]+"'") {
		t.Fatalf("custom CSP nonce substitution failed: %q", rec3.Header().Get("Content-Security-Policy"))
	}
}

func TestRateLimiterBurstRefillEvictionAndTrustedProxies(t *testing.T) {
	now := time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC)
	var mu sync.Mutex
	clock := func() time.Time {
		mu.Lock()
		defer mu.Unlock()
		return now
	}

	rl := security.NewRateLimiter(security.RateLimitConfig{
		RequestsPerSecond: 2,
		Burst:             2,
		MaxClients:        3,
		IdleTTL:           1 * time.Minute,
		TrustedProxies:    []string{"10.0.0.0/8", "127.0.0.1"},
		Clock:             clock,
	})

	// Untrusted client cannot spoof X-Forwarded-For!
	spoofReq := httptest.NewRequest(http.MethodPost, "/", nil)
	spoofReq.RemoteAddr = "203.0.113.9:54321"
	spoofReq.Header.Set("X-Forwarded-For", "198.51.100.1")
	if got := rl.ClientIP(spoofReq); got != "203.0.113.9" {
		t.Fatalf("untrusted XFF should be ignored, got %q", got)
	}

	// Trusted proxy X-Forwarded-For is honored.
	proxyReq := httptest.NewRequest(http.MethodPost, "/", nil)
	proxyReq.RemoteAddr = "10.1.2.3:443"
	proxyReq.Header.Set("X-Forwarded-For", "198.51.100.7, 10.1.2.3")
	if got := rl.ClientIP(proxyReq); got != "198.51.100.7" {
		t.Fatalf("trusted proxy XFF expected 198.51.100.7, got %q", got)
	}

	// Burst of 2 passes, 3rd returns 429 with Retry-After.
	h := rl.Middleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	for i := 0; i < 2; i++ {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, spoofReq)
		if rec.Code != http.StatusOK {
			t.Fatalf("request %d expected 200, got %d", i, rec.Code)
		}
	}
	rec429 := httptest.NewRecorder()
	h.ServeHTTP(rec429, spoofReq)
	if rec429.Code != http.StatusTooManyRequests || rec429.Header().Get("Retry-After") == "" {
		t.Fatalf("expected 429 + Retry-After, got %d header=%q", rec429.Code, rec429.Header().Get("Retry-After"))
	}

	// Refill after 1 second allows next request.
	mu.Lock()
	now = now.Add(1 * time.Second)
	mu.Unlock()
	recOK := httptest.NewRecorder()
	h.ServeHTTP(recOK, spoofReq)
	if recOK.Code != http.StatusOK {
		t.Fatalf("expected 200 after token refill, got %d", recOK.Code)
	}

	// Bounded MaxClients=3 prevents unbounded memory growth under IP flood.
	for i := 0; i < 10; i++ {
		rl.Allow("flood-" + string(rune('a'+i)))
	}
	if rl.TrackedClients() > 3 {
		t.Fatalf("TrackedClients exceeded MaxClients=3: got %d", rl.TrackedClients())
	}
}
