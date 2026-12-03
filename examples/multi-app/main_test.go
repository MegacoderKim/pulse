package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestMultiAppMountingBookmarksFileStoreAndMetrics(t *testing.T) {
	dir := t.TempDir()
	h, cleanup, err := buildSuite(dir, false)
	if err != nil {
		t.Fatalf("buildSuite: %v", err)
	}
	defer cleanup()

	// 1. Portal page links both apps.
	recPortal := httptest.NewRecorder()
	h.ServeHTTP(recPortal, httptest.NewRequest(http.MethodGet, "/", nil))
	if recPortal.Code != http.StatusOK || !strings.Contains(recPortal.Body.String(), "/pricing/") {
		t.Fatalf("GET / failed: %d", recPortal.Code)
	}

	// 2. Pricing app hydrates from URL bookmark (?seats=100&tier=enterprise&annual=false -> $7900/mo).
	recPricing := httptest.NewRecorder()
	h.ServeHTTP(recPricing, httptest.NewRequest(http.MethodGet, "/pricing/?seats=100&tier=enterprise&annual=false", nil))
	if recPricing.Code != http.StatusOK || !strings.Contains(recPricing.Body.String(), "$7900") {
		t.Fatalf("pricing bookmark failed: %d %s", recPricing.Code, recPricing.Body.String())
	}
	cookie := recPricing.Result().Cookies()[0]

	// 3. HTMX input update syncs HX-Replace-Url with /pricing/?...
	postReq := httptest.NewRequest(http.MethodPost, "/pricing/_pulse/input/seats", strings.NewReader("seats=50"))
	postReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	postReq.Header.Set("HX-Request", "true")
	postReq.AddCookie(cookie)
	postRec := httptest.NewRecorder()
	h.ServeHTTP(postRec, postReq)
	if postRec.Code != http.StatusOK || !strings.Contains(postRec.Header().Get("HX-Replace-Url"), "/pricing/?") {
		t.Fatalf("pricing OOB/URL sync failed: %d url=%q", postRec.Code, postRec.Header().Get("HX-Replace-Url"))
	}

	// 4. Capacity app works independently at /capacity/.
	recCap := httptest.NewRecorder()
	h.ServeHTTP(recCap, httptest.NewRequest(http.MethodGet, "/capacity/?rps=6000&headroom=50", nil))
	if recCap.Code != http.StatusOK || !strings.Contains(recCap.Body.String(), "9000 req/s") {
		t.Fatalf("capacity bookmark failed: %d %s", recCap.Code, recCap.Body.String())
	}

	// 5. Shared /metrics reports requests and flushes.
	recMetrics := httptest.NewRecorder()
	h.ServeHTTP(recMetrics, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	if recMetrics.Code != http.StatusOK || !strings.Contains(recMetrics.Body.String(), "pulse_reactive_flushes_total 1") {
		t.Fatalf("metrics check failed: %d\n%s", recMetrics.Code, recMetrics.Body.String())
	}
}
