// Package htmx provides HTTP request/response helpers implementing Pulse's
// HTMX transport boundary (following the server-rendered HTML-over-the-wire
// conventions from RFC-001 §7.1).
package htmx

import (
	"encoding/json"
	"fmt"
	"html"
	"net/http"
	"net/url"
	"strings"
)

// Request header inspection helpers.

// IsHTMX reports whether the request was initiated by HTMX (HX-Request: true).
func IsHTMX(r *http.Request) bool {
	return r.Header.Get("HX-Request") == "true"
}

// IsBoosted reports whether the request came from an hx-boost element.
func IsBoosted(r *http.Request) bool {
	return r.Header.Get("HX-Boosted") == "true"
}

// CurrentURL returns the browser's current URL from HX-Current-URL.
func CurrentURL(r *http.Request) string {
	return r.Header.Get("HX-Current-URL")
}

// Target returns the DOM ID of the HTMX target element (HX-Target).
func Target(r *http.Request) string {
	return r.Header.Get("HX-Target")
}

// TriggerID returns the ID of the element that triggered the request.
func TriggerID(r *http.Request) string {
	return r.Header.Get("HX-Trigger")
}

// TriggerName returns the name attribute of the element that triggered the request.
func TriggerName(r *http.Request) string {
	return r.Header.Get("HX-Trigger-Name")
}

// Response header helpers.

// Redirect performs an HTMX client-side redirect via HX-Redirect when the
// request came from HTMX, or falls back to a standard HTTP 3xx redirect
// otherwise.
func Redirect(w http.ResponseWriter, r *http.Request, url string, fallbackStatus int) {
	if fallbackStatus < 300 || fallbackStatus > 399 {
		fallbackStatus = http.StatusSeeOther
	}
	if IsHTMX(r) {
		w.Header().Set("HX-Redirect", url)
		w.WriteHeader(http.StatusNoContent)
		return
	}
	http.Redirect(w, r, url, fallbackStatus)
}

// IsSafeRedirectURL reports whether target is a safe same-origin relative path.
// It rejects protocol-relative URLs ("//evil.com"), backslash tricks ("/\evil.com"),
// explicit schemes ("https://...", "javascript:..."), and control characters.
func IsSafeRedirectURL(target string) bool {
	if target == "" || !strings.HasPrefix(target, "/") {
		return false
	}
	if strings.HasPrefix(target, "//") || strings.HasPrefix(target, `/\`) {
		return false
	}
	for i := 0; i < len(target); i++ {
		if target[i] < 0x20 || target[i] == 0x7f || target[i] == '\\' {
			return false
		}
	}
	u, err := url.Parse(target)
	if err != nil || u.Scheme != "" || u.Host != "" {
		return false
	}
	return true
}

// SafeRedirect validates target with IsSafeRedirectURL before issuing Redirect,
// falling back to fallback (or "/") to prevent open-redirect vulnerabilities.
func SafeRedirect(w http.ResponseWriter, r *http.Request, target, fallback string, fallbackStatus int) {
	if !IsSafeRedirectURL(target) {
		if IsSafeRedirectURL(fallback) {
			target = fallback
		} else {
			target = "/"
		}
	}
	Redirect(w, r, target, fallbackStatus)
}

// Refresh asks HTMX to perform a full-page refresh.
func Refresh(w http.ResponseWriter) {
	w.Header().Set("HX-Refresh", "true")
}

// PushURL pushes a new URL into browser history.
func PushURL(w http.ResponseWriter, url string) {
	w.Header().Set("HX-Push-Url", url)
}

// ReplaceURL replaces the current URL in browser history.
func ReplaceURL(w http.ResponseWriter, url string) {
	w.Header().Set("HX-Replace-Url", url)
}

// Retarget overrides the target CSS selector for the response swap.
func Retarget(w http.ResponseWriter, selector string) {
	w.Header().Set("HX-Retarget", selector)
}

// Reswap overrides how the response will be swapped into the target.
func Reswap(w http.ResponseWriter, strategy string) {
	w.Header().Set("HX-Reswap", strategy)
}

// Trigger emits a single custom DOM event via HX-Trigger.
func Trigger(w http.ResponseWriter, eventName string) {
	w.Header().Set("HX-Trigger", eventName)
}

// TriggerJSON emits one or more custom DOM events with structured payloads via
// HX-Trigger.
func TriggerJSON(w http.ResponseWriter, events map[string]any) error {
	b, err := json.Marshal(events)
	if err != nil {
		return err
	}
	w.Header().Set("HX-Trigger", string(b))
	return nil
}

// NoContent writes HTTP 204 No Content (useful when an HTMX action produces
// no DOM change).
func NoContent(w http.ResponseWriter) {
	w.WriteHeader(http.StatusNoContent)
}

// WriteHTML writes a buffered HTML response with the given HTTP status code.
func WriteHTML(w http.ResponseWriter, status int, body []byte) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	_, _ = w.Write(body)
}

// WriteValidationError writes an HTTP 422 Unprocessable Entity HTML fragment.
// Paired with Pulse's HTMX beforeSwap configuration, HTMX swaps 422 responses
// cleanly to render inline form/field validation feedback.
func WriteValidationError(w http.ResponseWriter, body []byte) {
	WriteHTML(w, http.StatusUnprocessableEntity, body)
}

func sanitizeOOBTag(tag string) string {
	if tag == "" {
		return "div"
	}
	for i := 0; i < len(tag); i++ {
		c := tag[i]
		isAlpha := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
		isDigit := c >= '0' && c <= '9'
		if i == 0 && !isAlpha {
			return "div"
		}
		if !isAlpha && !isDigit && c != '-' {
			return "div"
		}
	}
	return tag
}

// WrapOOB wraps an HTML fragment inside a container element annotated with
// hx-swap-oob so multiple invalidated reactive outputs can be delivered in a
// single HTTP response.
func WrapOOB(tag, targetID, swapStrategy, innerHTML string) string {
	tag = sanitizeOOBTag(tag)
	if swapStrategy == "" {
		swapStrategy = "innerHTML"
	}
	return fmt.Sprintf(`<%s id="%s" hx-swap-oob="%s">%s</%s>`,
		tag, html.EscapeString(targetID), html.EscapeString(swapStrategy), innerHTML, tag)
}
