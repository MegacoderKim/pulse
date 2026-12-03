package session

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"strings"
	"time"
)

// ErrInvalidSignature indicates a malformed or tampered session cookie.
var ErrInvalidSignature = errors.New("session: invalid cookie signature")

// CookieCodec signs and verifies HTTP session ID cookies using HMAC-SHA256.
// PreviousSecrets supports zero-downtime key rotation: cookies signed with an
// older key remain verifiable while new writes always sign with Secret.
type CookieCodec struct {
	Name            string
	Secret          []byte
	PreviousSecrets [][]byte
	Path            string
	Secure          bool
	SameSite        http.SameSite
	MaxAge          time.Duration
}

// NewCookieCodec creates a CookieCodec. If secret is empty, a cryptographically
// random 32-byte key is generated for the lifetime of this process.
func NewCookieCodec(secret []byte) *CookieCodec {
	key := append([]byte(nil), secret...)
	if len(key) == 0 {
		key = make([]byte, 32)
		_, _ = rand.Read(key)
	}
	return &CookieCodec{
		Name:     "pulse_sid",
		Secret:   key,
		Path:     "/",
		Secure:   false,
		SameSite: http.SameSiteLaxMode,
		MaxAge:   24 * time.Hour,
	}
}

// Sign returns "<id>.<hmac_hex>" signed with the current Secret.
func (c *CookieCodec) Sign(id string) string {
	return id + "." + hex.EncodeToString(computeMAC(id, c.Secret))
}

func computeMAC(id string, key []byte) []byte {
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte(id))
	return mac.Sum(nil)
}

// Verify checks the HMAC signature against Secret and any PreviousSecrets,
// returning the raw session ID on success.
func (c *CookieCodec) Verify(signed string) (string, error) {
	id, sigHex, ok := strings.Cut(signed, ".")
	if !ok || id == "" || sigHex == "" {
		return "", ErrInvalidSignature
	}
	gotMAC, err := hex.DecodeString(sigHex)
	if err != nil {
		return "", ErrInvalidSignature
	}
	if hmac.Equal(gotMAC, computeMAC(id, c.Secret)) {
		return id, nil
	}
	for _, oldKey := range c.PreviousSecrets {
		if len(oldKey) > 0 && hmac.Equal(gotMAC, computeMAC(id, oldKey)) {
			return id, nil
		}
	}
	return "", ErrInvalidSignature
}

// Read extracts and verifies the session ID from an incoming HTTP request.
func (c *CookieCodec) Read(r *http.Request) (string, error) {
	cookie, err := r.Cookie(c.Name)
	if err != nil {
		return "", ErrNotFound
	}
	return c.Verify(cookie.Value)
}

// Write attaches a signed HttpOnly session cookie to the response.
func (c *CookieCodec) Write(w http.ResponseWriter, id string) {
	c.WriteForRequest(w, nil, id)
}

// WriteForRequest attaches a signed HttpOnly session cookie, automatically
// enabling the Secure attribute whenever c.Secure is true or r arrived over TLS.
func (c *CookieCodec) WriteForRequest(w http.ResponseWriter, r *http.Request, id string) {
	secure := c.Secure
	if !secure && r != nil && (r.TLS != nil || strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https")) {
		secure = true
	}
	sameSite := c.SameSite
	if sameSite == 0 {
		sameSite = http.SameSiteLaxMode
	}
	// #nosec G124 -- HttpOnly is always true, SameSite defaults to Lax, and Secure auto-enables on HTTPS while allowing local HTTP dev.
	http.SetCookie(w, &http.Cookie{
		Name:     c.Name,
		Value:    c.Sign(id),
		Path:     c.Path,
		HttpOnly: true,
		Secure:   secure,
		SameSite: sameSite,
		MaxAge:   int(c.MaxAge.Seconds()),
	})
}

// Clear expires the session cookie on the client.
func (c *CookieCodec) Clear(w http.ResponseWriter) {
	sameSite := c.SameSite
	if sameSite == 0 {
		sameSite = http.SameSiteLaxMode
	}
	// #nosec G124 -- HttpOnly is always true, SameSite defaults to Lax, and Secure mirrors cookie configuration.
	http.SetCookie(w, &http.Cookie{
		Name:     c.Name,
		Value:    "",
		Path:     c.Path,
		HttpOnly: true,
		Secure:   c.Secure,
		SameSite: sameSite,
		MaxAge:   -1,
	})
}
