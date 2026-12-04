package oidc

import (
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/sha512"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"hash"
	"math/big"
	"sort"
	"strings"
	"time"

	"github.com/MegacoderKim/pulse/app"
)

const clockSkewLeeway = 30 * time.Second

type jwtHeader struct {
	Alg string `json:"alg"`
	Kid string `json:"kid"`
	Typ string `json:"typ"`
}

// CanonicalSubject returns a collision-free identity string combining the
// verified OIDC issuer and subject claim ("<issuer>|<sub>").
func CanonicalSubject(issuer, subject string) string {
	return strings.TrimRight(strings.TrimSpace(issuer), "/") + "|" + strings.TrimSpace(subject)
}

// ParseGroupRoleMap parses a comma-separated list of "provider-group=app-role"
// entries into an explicit group-to-role map.
func ParseGroupRoleMap(spec string) (map[string]string, error) {
	out := make(map[string]string)
	for _, raw := range strings.Split(spec, ",") {
		entry := strings.TrimSpace(raw)
		if entry == "" {
			continue
		}
		grp, role, ok := strings.Cut(entry, "=")
		grp = strings.TrimSpace(grp)
		role = strings.TrimSpace(role)
		if !ok || grp == "" || role == "" {
			return nil, fmt.Errorf("oidc: invalid group role mapping %q (expected group=role)", entry)
		}
		out[grp] = role
	}
	return out, nil
}

// MapGroupsToRoles maps verified IdP group claims through an explicit allowlist
// mapping. Unmapped groups are strictly ignored.
func MapGroupsToRoles(groups []string, mapping map[string]string, defaultRoles []string) []string {
	seen := make(map[string]struct{})
	var roles []string
	for _, g := range groups {
		role, ok := mapping[g]
		if !ok || role == "" {
			continue
		}
		if _, dup := seen[role]; !dup {
			seen[role] = struct{}{}
			roles = append(roles, role)
		}
	}
	if len(roles) == 0 && len(defaultRoles) > 0 {
		for _, r := range defaultRoles {
			r = strings.TrimSpace(r)
			if r == "" {
				continue
			}
			if _, dup := seen[r]; !dup {
				seen[r] = struct{}{}
				roles = append(roles, r)
			}
		}
	}
	sort.Strings(roles)
	return roles
}

func (p *Provider) verifyIDToken(ctx context.Context, rawToken, expectedNonce, jwksURI string) (*app.Principal, error) {
	parts := strings.Split(rawToken, ".")
	if len(parts) != 3 {
		return nil, errors.New("oidc: malformed ID token")
	}

	hdrBytes, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return nil, fmt.Errorf("oidc: decode jwt header: %w", err)
	}
	var hdr jwtHeader
	if err := json.Unmarshal(hdrBytes, &hdr); err != nil {
		return nil, fmt.Errorf("oidc: parse jwt header: %w", err)
	}
	if !isAllowedAlg(hdr.Alg) {
		return nil, fmt.Errorf("oidc: unsupported ID token alg %q", hdr.Alg)
	}

	payloadBytes, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return nil, fmt.Errorf("oidc: decode jwt payload: %w", err)
	}
	sigBytes, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil {
		return nil, fmt.Errorf("oidc: decode jwt signature: %w", err)
	}

	signingInput := []byte(parts[0] + "." + parts[1])

	// Verify cryptographic signature via cached JWKS; retry once with a fresh
	// JWKS fetch to handle provider key rotation cleanly.
	keys, err := p.getVerificationKeys(ctx, jwksURI, hdr.Kid, false)
	if err != nil {
		return nil, err
	}
	if err := verifySignatureWithAnyKey(hdr.Alg, signingInput, sigBytes, keys); err != nil {
		freshKeys, refreshErr := p.getVerificationKeys(ctx, jwksURI, hdr.Kid, true)
		if refreshErr != nil {
			return nil, fmt.Errorf("oidc: invalid ID token signature: %w", err)
		}
		if err2 := verifySignatureWithAnyKey(hdr.Alg, signingInput, sigBytes, freshKeys); err2 != nil {
			return nil, fmt.Errorf("oidc: invalid ID token signature: %w", err2)
		}
	}

	var claims map[string]any
	if err := json.Unmarshal(payloadBytes, &claims); err != nil {
		return nil, fmt.Errorf("oidc: parse jwt claims: %w", err)
	}

	// Validate standard OIDC claims (iss, sub, aud/azp, exp, nbf, nonce).
	iss, _ := claims["iss"].(string)
	if strings.TrimRight(iss, "/") != strings.TrimRight(p.cfg.Issuer, "/") {
		return nil, fmt.Errorf("oidc: token issuer %q does not match %q", iss, p.cfg.Issuer)
	}
	sub, _ := claims["sub"].(string)
	if strings.TrimSpace(sub) == "" {
		return nil, errors.New("oidc: token missing subject (sub)")
	}
	if err := verifyAudience(claims, p.cfg.ClientID); err != nil {
		return nil, err
	}

	now := p.now()
	expSec, ok := numericClaim(claims["exp"])
	if !ok {
		return nil, errors.New("oidc: token missing exp claim")
	}
	if now.After(time.Unix(expSec, 0).Add(clockSkewLeeway)) {
		return nil, errors.New("oidc: ID token expired")
	}
	if nbfSec, hasNBF := numericClaim(claims["nbf"]); hasNBF {
		if now.Add(clockSkewLeeway).Before(time.Unix(nbfSec, 0)) {
			return nil, errors.New("oidc: ID token not yet valid")
		}
	}

	gotNonce, _ := claims["nonce"].(string)
	if expectedNonce == "" || subtle.ConstantTimeCompare([]byte(gotNonce), []byte(expectedNonce)) != 1 {
		return nil, errors.New("oidc: ID token nonce mismatch")
	}

	groups := extractStringSliceClaim(claims, p.cfg.GroupsClaim)
	roles := MapGroupsToRoles(groups, p.cfg.GroupRoleMap, p.cfg.DefaultRoles)
	if len(roles) == 0 {
		return nil, errors.New("oidc: authenticated user has no mapped application roles")
	}

	name := firstNonEmpty(
		stringClaim(claims, "name"),
		stringClaim(claims, "preferred_username"),
		stringClaim(claims, "email"),
		sub,
	)
	email := stringClaim(claims, "email")

	return &app.Principal{
		ID:    CanonicalSubject(iss, sub),
		Name:  name,
		Email: email,
		Roles: roles,
	}, nil
}

func isAllowedAlg(alg string) bool {
	switch alg {
	case "RS256", "RS384", "RS512", "ES256", "ES384", "ES512":
		return true
	default:
		return false
	}
}

func verifySignatureWithAnyKey(alg string, signingInput, sig []byte, keys []parsedKey) error {
	var lastErr error
	for _, k := range keys {
		if k.alg != "" && k.alg != alg {
			continue
		}
		if err := verifySignature(alg, signingInput, sig, k.pub); err == nil {
			return nil
		} else {
			lastErr = err
		}
	}
	if lastErr == nil {
		lastErr = errors.New("no compatible verification key")
	}
	return lastErr
}

func verifySignature(alg string, signingInput, sig []byte, pub crypto.PublicKey) error {
	var h crypto.Hash
	var hasher func() hash.Hash
	switch alg {
	case "RS256", "ES256":
		h, hasher = crypto.SHA256, sha256.New
	case "RS384", "ES384":
		h, hasher = crypto.SHA384, sha512.New384
	case "RS512", "ES512":
		h, hasher = crypto.SHA512, sha512.New
	default:
		return fmt.Errorf("unsupported alg %q", alg)
	}

	digest := hasher()
	digest.Write(signingInput)
	sum := digest.Sum(nil)

	switch alg[0] {
	case 'R':
		rsaPub, ok := pub.(*rsa.PublicKey)
		if !ok {
			return errors.New("key type mismatch (want RSA)")
		}
		return rsa.VerifyPKCS1v15(rsaPub, h, sum, sig)

	case 'E':
		ecPub, ok := pub.(*ecdsa.PublicKey)
		if !ok {
			return errors.New("key type mismatch (want ECDSA)")
		}
		keySize := (ecPub.Curve.Params().BitSize + 7) / 8
		if len(sig) != 2*keySize {
			return errors.New("invalid ECDSA signature length")
		}
		r := new(big.Int).SetBytes(sig[:keySize])
		s := new(big.Int).SetBytes(sig[keySize:])
		if !ecdsa.Verify(ecPub, sum, r, s) {
			return errors.New("ECDSA signature verification failed")
		}
		return nil

	default:
		return fmt.Errorf("unsupported alg %q", alg)
	}
}

func verifyAudience(claims map[string]any, clientID string) error {
	rawAud, ok := claims["aud"]
	if !ok {
		return errors.New("oidc: token missing aud claim")
	}
	switch v := rawAud.(type) {
	case string:
		if v != clientID {
			return fmt.Errorf("oidc: token aud %q does not match client_id %q", v, clientID)
		}
		return nil
	case []any:
		found := false
		for _, item := range v {
			if s, ok := item.(string); ok && s == clientID {
				found = true
				break
			}
		}
		if !found {
			return fmt.Errorf("oidc: token aud does not include client_id %q", clientID)
		}
		if len(v) > 1 {
			azp, _ := claims["azp"].(string)
			if azp != "" && azp != clientID {
				return fmt.Errorf("oidc: token azp %q does not match client_id %q", azp, clientID)
			}
		}
		return nil
	default:
		return errors.New("oidc: invalid aud claim type")
	}
}

func numericClaim(v any) (int64, bool) {
	switch n := v.(type) {
	case float64:
		return int64(n), true
	case int64:
		return n, true
	case json.Number:
		parsed, err := n.Int64()
		return parsed, err == nil
	default:
		return 0, false
	}
}

func stringClaim(claims map[string]any, key string) string {
	v, _ := claims[key].(string)
	return strings.TrimSpace(v)
}

// extractStringSliceClaim reads either a top-level claim (e.g. "groups") or a
// dot-delimited nested claim (e.g. "realm_access.roles" in Keycloak).
func extractStringSliceClaim(claims map[string]any, path string) []string {
	if path == "" {
		return nil
	}
	var cur any = claims
	for _, seg := range strings.Split(path, ".") {
		m, ok := cur.(map[string]any)
		if !ok {
			return nil
		}
		cur = m[seg]
	}
	switch v := cur.(type) {
	case string:
		if s := strings.TrimSpace(v); s != "" {
			return []string{s}
		}
		return nil
	case []any:
		out := make([]string, 0, len(v))
		for _, item := range v {
			if s, ok := item.(string); ok && strings.TrimSpace(s) != "" {
				out = append(out, strings.TrimSpace(s))
			}
		}
		return out
	case []string:
		return append([]string(nil), v...)
	default:
		return nil
	}
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}
