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
type CookieCodec struct {
	Name     string
	Secret   []byte
	Path     string
	Secure   bool
	SameSite http.SameSite
	MaxAge   time.Duration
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

// Sign returns "<id>.<hmac_hex>".
func (c *CookieCodec) Sign(id string) string {
	mac := hmac.New(sha256.New, c.Secret)
	mac.Write([]byte(id))
	return id + "." + hex.EncodeToString(mac.Sum(nil))
}

// Verify checks the HMAC signature and returns the raw session ID.
func (c *CookieCodec) Verify(signed string) (string, error) {
	id, sigHex, ok := strings.Cut(signed, ".")
	if !ok || id == "" || sigHex == "" {
		return "", ErrInvalidSignature
	}
	gotMAC, err := hex.DecodeString(sigHex)
	if err != nil {
		return "", ErrInvalidSignature
	}
	mac := hmac.New(sha256.New, c.Secret)
	mac.Write([]byte(id))
	wantMAC := mac.Sum(nil)
	if !hmac.Equal(gotMAC, wantMAC) {
		return "", ErrInvalidSignature
	}
	return id, nil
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
	http.SetCookie(w, &http.Cookie{
		Name:     c.Name,
		Value:    c.Sign(id),
		Path:     c.Path,
		HttpOnly: true,
		Secure:   c.Secure,
		SameSite: c.SameSite,
		MaxAge:   int(c.MaxAge.Seconds()),
	})
}

// Clear expires the session cookie on the client.
func (c *CookieCodec) Clear(w http.ResponseWriter) {
	http.SetCookie(w, &http.Cookie{
		Name:     c.Name,
		Value:    "",
		Path:     c.Path,
		HttpOnly: true,
		Secure:   c.Secure,
		SameSite: c.SameSite,
		MaxAge:   -1,
	})
}
