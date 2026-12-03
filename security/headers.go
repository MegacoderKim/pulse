// Package security provides zero-dependency HTTP hardening primitives for Pulse:
// cryptographic per-request CSP nonces, strict security headers, trusted-proxy
// client IP extraction, and a memory-bounded token-bucket rate limiter.
package security

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"fmt"
	"net/http"
	"strings"
)

type ctxKey string

const nonceKey ctxKey = "pulse_csp_nonce"

// HeadersConfig controls HTTP security headers applied by HeadersMiddleware.
type HeadersConfig struct {
	// EnableCSP emits a strict Content-Security-Policy header with a fresh
	// per-request nonce available via NonceFromContext(r.Context()).
	EnableCSP bool
	// CustomCSP optionally overrides the default policy. Any literal "{NONCE}"
	// placeholder is replaced with the request's generated nonce.
	CustomCSP string
	// FrameOptions sets X-Frame-Options (default: "DENY").
	FrameOptions string
	// PermissionsPolicy sets Permissions-Policy (default disables camera, mic,
	// geolocation, and payment APIs).
	PermissionsPolicy string
	// EnableHSTS emits Strict-Transport-Security on TLS / HTTPS requests.
	EnableHSTS bool
}

// DefaultHeadersConfig returns Pulse's secure-by-default header configuration.
func DefaultHeadersConfig() HeadersConfig {
	return HeadersConfig{
		EnableCSP:         true,
		FrameOptions:      "DENY",
		PermissionsPolicy: "camera=(), microphone=(), geolocation=(), payment=()",
		EnableHSTS:        true,
	}
}

// NewNonce generates a cryptographically random 128-bit base64url CSP nonce.
func NewNonce() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	return base64.RawURLEncoding.EncodeToString(b[:])
}

// NonceFromContext retrieves the per-request CSP nonce attached by
// HeadersMiddleware, or "" if none is present.
func NonceFromContext(ctx context.Context) string {
	if v, ok := ctx.Value(nonceKey).(string); ok {
		return v
	}
	return ""
}

// HeadersMiddleware attaches defense-in-depth HTTP headers and a cryptographic
// per-request CSP nonce to every response.
func HeadersMiddleware(cfg HeadersConfig, next http.Handler) http.Handler {
	frameOpts := cfg.FrameOptions
	if frameOpts == "" {
		frameOpts = "DENY"
	}
	permPolicy := cfg.PermissionsPolicy
	if permPolicy == "" {
		permPolicy = "camera=(), microphone=(), geolocation=(), payment=()"
	}

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		nonce := NewNonce()
		ctx := context.WithValue(r.Context(), nonceKey, nonce)
		r = r.WithContext(ctx)

		h := w.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("X-Frame-Options", frameOpts)
		h.Set("Referrer-Policy", "strict-origin-when-cross-origin")
		h.Set("Permissions-Policy", permPolicy)

		if cfg.EnableCSP {
			var csp string
			if cfg.CustomCSP != "" {
				csp = strings.ReplaceAll(cfg.CustomCSP, "{NONCE}", nonce)
			} else {
				csp = fmt.Sprintf(
					"default-src 'self'; script-src 'self' 'nonce-%s'; style-src 'self' 'unsafe-inline'; img-src 'self' data:; font-src 'self'; connect-src 'self'; object-src 'none'; base-uri 'self'; form-action 'self'; frame-ancestors 'none'",
					nonce,
				)
			}
			h.Set("Content-Security-Policy", csp)
		}

		if cfg.EnableHSTS && (r.TLS != nil || strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https")) {
			h.Set("Strict-Transport-Security", "max-age=31536000; includeSubDomains")
		}

		next.ServeHTTP(w, r)
	})
}
