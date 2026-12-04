package oidc

import (
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rsa"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"math/big"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
)

const maxOIDCResponseBytes = 1 << 20 // 1 MiB cap on discovery, JWKS, and token payloads

type discoveryDocument struct {
	Issuer                string `json:"issuer"`
	AuthorizationEndpoint string `json:"authorization_endpoint"`
	TokenEndpoint         string `json:"token_endpoint"`
	JWKSURI               string `json:"jwks_uri"`
	EndSessionEndpoint    string `json:"end_session_endpoint,omitempty"`
}

type jwksDocument struct {
	Keys []jwkKey `json:"keys"`
}

type jwkKey struct {
	Kty string `json:"kty"`
	Kid string `json:"kid"`
	Use string `json:"use"`
	Alg string `json:"alg"`
	// RSA fields
	N string `json:"n"`
	E string `json:"e"`
	// EC fields
	Crv string `json:"crv"`
	X   string `json:"x"`
	Y   string `json:"y"`
}

type parsedKey struct {
	kid string
	alg string
	pub crypto.PublicKey
}

func validateEndpointURL(raw string, allowInsecureHTTP bool) error {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return fmt.Errorf("oidc: invalid URL %q: %w", raw, err)
	}
	if u.Host == "" {
		return fmt.Errorf("oidc: URL %q missing host", raw)
	}
	switch strings.ToLower(u.Scheme) {
	case "https":
		return nil
	case "http":
		if allowInsecureHTTP || isLoopbackHost(u.Hostname()) {
			return nil
		}
		return fmt.Errorf("oidc: insecure http endpoint %q is not allowed (use https or loopback)", raw)
	default:
		return fmt.Errorf("oidc: unsupported URL scheme %q", u.Scheme)
	}
}

func isLoopbackHost(host string) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func (p *Provider) discover(ctx context.Context) (discoveryDocument, error) {
	p.mu.Lock()
	if p.discovery != nil && p.now().Before(p.discoveryExp) {
		doc := *p.discovery
		p.mu.Unlock()
		return doc, nil
	}
	p.mu.Unlock()

	wellKnown := strings.TrimRight(p.cfg.Issuer, "/") + "/.well-known/openid-configuration"
	if err := validateEndpointURL(wellKnown, p.cfg.AllowInsecureHTTP); err != nil {
		return discoveryDocument{}, err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, wellKnown, nil)
	if err != nil {
		return discoveryDocument{}, err
	}
	req.Header.Set("Accept", "application/json")

	// #nosec G704 -- wellKnown URL is constructed strictly from the configured, validated OIDC Issuer.
	resp, err := p.httpClient.Do(req)
	if err != nil {
		return discoveryDocument{}, fmt.Errorf("oidc: fetch discovery: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		return discoveryDocument{}, fmt.Errorf("oidc: discovery returned HTTP %d", resp.StatusCode)
	}

	var doc discoveryDocument
	if err := json.NewDecoder(io.LimitReader(resp.Body, maxOIDCResponseBytes)).Decode(&doc); err != nil {
		return discoveryDocument{}, fmt.Errorf("oidc: decode discovery: %w", err)
	}

	wantIss := strings.TrimRight(p.cfg.Issuer, "/")
	gotIss := strings.TrimRight(doc.Issuer, "/")
	if gotIss != wantIss {
		return discoveryDocument{}, fmt.Errorf("oidc: discovery issuer %q does not match configured issuer %q", doc.Issuer, p.cfg.Issuer)
	}
	for _, ep := range []string{doc.AuthorizationEndpoint, doc.TokenEndpoint, doc.JWKSURI} {
		if err := validateEndpointURL(ep, p.cfg.AllowInsecureHTTP); err != nil {
			return discoveryDocument{}, err
		}
	}
	if doc.EndSessionEndpoint != "" {
		if err := validateEndpointURL(doc.EndSessionEndpoint, p.cfg.AllowInsecureHTTP); err != nil {
			return discoveryDocument{}, err
		}
	}

	p.mu.Lock()
	p.discovery = &doc
	p.discoveryExp = p.now().Add(time.Hour)
	p.mu.Unlock()
	return doc, nil
}

func (p *Provider) getVerificationKeys(ctx context.Context, jwksURI, kid string, forceRefresh bool) ([]parsedKey, error) {
	p.mu.Lock()
	cached := p.jwks
	valid := len(cached) > 0 && p.now().Before(p.jwksExp) && !forceRefresh
	p.mu.Unlock()

	if valid {
		if matched := filterKeysByKid(cached, kid); len(matched) > 0 {
			return matched, nil
		}
	}

	if err := validateEndpointURL(jwksURI, p.cfg.AllowInsecureHTTP); err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, jwksURI, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")

	// #nosec G704 -- jwksURI comes from the validated OIDC discovery document.
	resp, err := p.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("oidc: fetch jwks: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("oidc: jwks returned HTTP %d", resp.StatusCode)
	}

	var doc jwksDocument
	if err := json.NewDecoder(io.LimitReader(resp.Body, maxOIDCResponseBytes)).Decode(&doc); err != nil {
		return nil, fmt.Errorf("oidc: decode jwks: %w", err)
	}

	keys := make([]parsedKey, 0, len(doc.Keys))
	for _, k := range doc.Keys {
		if k.Use != "" && k.Use != "sig" {
			continue
		}
		pub, err := parseJWKPublicKey(k)
		if err != nil {
			continue
		}
		keys = append(keys, parsedKey{kid: k.Kid, alg: k.Alg, pub: pub})
	}
	if len(keys) == 0 {
		return nil, errors.New("oidc: jwks contained no supported signing keys")
	}

	p.mu.Lock()
	p.jwks = keys
	p.jwksExp = p.now().Add(15 * time.Minute)
	p.mu.Unlock()

	matched := filterKeysByKid(keys, kid)
	if len(matched) == 0 {
		return nil, fmt.Errorf("oidc: no signing key matching kid %q", kid)
	}
	return matched, nil
}

func filterKeysByKid(keys []parsedKey, kid string) []parsedKey {
	if kid == "" {
		return keys
	}
	var out []parsedKey
	for _, k := range keys {
		if k.kid == kid {
			out = append(out, k)
		}
	}
	return out
}

func parseJWKPublicKey(k jwkKey) (crypto.PublicKey, error) {
	switch k.Kty {
	case "RSA":
		nBytes, err := base64.RawURLEncoding.DecodeString(k.N)
		if err != nil || len(nBytes) == 0 {
			return nil, errors.New("invalid RSA modulus")
		}
		eBytes, err := base64.RawURLEncoding.DecodeString(k.E)
		if err != nil || len(eBytes) == 0 || len(eBytes) > 8 {
			return nil, errors.New("invalid RSA exponent")
		}
		n := new(big.Int).SetBytes(nBytes)
		eBig := new(big.Int).SetBytes(eBytes)
		if !eBig.IsInt64() {
			return nil, errors.New("RSA exponent overflow")
		}
		e64 := eBig.Int64()
		if e64 < 3 || e64 > math.MaxInt {
			return nil, errors.New("invalid RSA exponent value")
		}
		return &rsa.PublicKey{N: n, E: int(e64)}, nil

	case "EC":
		var curve elliptic.Curve
		switch k.Crv {
		case "P-256":
			curve = elliptic.P256()
		case "P-384":
			curve = elliptic.P384()
		case "P-521":
			curve = elliptic.P521()
		default:
			return nil, fmt.Errorf("unsupported EC curve %q", k.Crv)
		}
		xBytes, err := base64.RawURLEncoding.DecodeString(k.X)
		if err != nil || len(xBytes) == 0 {
			return nil, errors.New("invalid EC x coordinate")
		}
		yBytes, err := base64.RawURLEncoding.DecodeString(k.Y)
		if err != nil || len(yBytes) == 0 {
			return nil, errors.New("invalid EC y coordinate")
		}
		x := new(big.Int).SetBytes(xBytes)
		y := new(big.Int).SetBytes(yBytes)
		if !curve.IsOnCurve(x, y) {
			return nil, errors.New("EC point is not on curve")
		}
		return &ecdsa.PublicKey{Curve: curve, X: x, Y: y}, nil

	default:
		return nil, fmt.Errorf("unsupported JWK key type %q", k.Kty)
	}
}
