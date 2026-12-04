package demo

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/MegacoderKim/pulse/examples/internal/demokit"
)

func TestSecurityHardeningCSPAndRateLimit429(t *testing.T) {
	inst, err := Build(demokit.Options{BasePath: "/demos/security-hardening", DevMode: true})
	if err != nil {
		t.Fatalf("Build failed: %v", err)
	}
	defer func() { _ = inst.Shutdown() }()

	h := demokit.MountHandler("/demos/security-hardening", inst.HTTPHandler())

	// 1. Verify strict security headers and rotating CSP nonce.
	rec1 := httptest.NewRecorder()
	h.ServeHTTP(rec1, httptest.NewRequest(http.MethodGet, "/demos/security-hardening/", nil))
	if rec1.Code != http.StatusOK {
		t.Fatalf("GET returned %d", rec1.Code)
	}
	csp1 := rec1.Header().Get("Content-Security-Policy")
	if !strings.Contains(csp1, "nonce-") || rec1.Header().Get("X-Frame-Options") != "DENY" {
		t.Fatalf("missing strict CSP or X-Frame-Options: csp=%q xfo=%q", csp1, rec1.Header().Get("X-Frame-Options"))
	}

	// 2. Exhaust burst=4 on /probe; 5th request must return HTTP 429 + Retry-After.
	for i := 1; i <= 5; i++ {
		req := httptest.NewRequest(http.MethodPost, "/demos/security-hardening/probe", nil)
		req.RemoteAddr = "198.51.100.10:54321"
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if i <= 4 && rec.Code != http.StatusOK {
			t.Fatalf("probe %d expected 200, got %d", i, rec.Code)
		}
		if i == 5 {
			if rec.Code != http.StatusTooManyRequests {
				t.Fatalf("probe 5 expected 429 Too Many Requests, got %d", rec.Code)
			}
			if rec.Header().Get("Retry-After") == "" {
				t.Fatalf("expected Retry-After header on 429")
			}
		}
	}
}
