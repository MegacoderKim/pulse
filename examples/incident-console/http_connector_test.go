package main

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/MegacoderKim/pulse/examples/incident-console/console"
	"github.com/MegacoderKim/pulse/examples/incident-console/store"
)

func TestIncidentConsoleHTTPJSONConnectorFilterPaginateCancelRetryRefreshAndZeroInspectIO(t *testing.T) {
	backing := store.NewMemoryStore()
	apiHandler := store.NewIncidentAPIHandler(backing)

	var hits atomic.Int64
	var failUpstream atomic.Bool
	var slowUpstream atomic.Bool

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		if r.Header.Get("X-Connector-Token") != "demo-ro-token" {
			http.Error(w, "missing token", http.StatusUnauthorized)
			return
		}
		if slowUpstream.Load() {
			select {
			case <-r.Context().Done():
				return
			case <-time.After(2 * time.Second):
			}
		}
		if failUpstream.Load() {
			http.Error(w, "upstream incident API unavailable", http.StatusServiceUnavailable)
			return
		}
		apiHandler.ServeHTTP(w, r)
	}))
	defer upstream.Close()

	headers := http.Header{"X-Connector-Token": {"demo-ro-token"}}
	httpRepo, err := store.NewHTTPStore(store.HTTPStoreConfig{
		BaseURL: upstream.URL,
		Client:  upstream.Client(),
		Headers: headers,
	})
	if err != nil {
		t.Fatalf("NewHTTPStore: %v", err)
	}

	a, err := console.BuildApp(console.Config{
		AllowDemoAuth: true,
		Store:         httpRepo,
		PageSize:      2,
	})
	if err != nil {
		t.Fatalf("BuildApp: %v", err)
	}
	defer a.Close()

	h := a.Handler()

	// 1. Cold App.Manifest and GET /_pulse/manifest execute ZERO upstream HTTP calls!
	_ = a.Manifest(context.Background())
	manRec := httptest.NewRecorder()
	h.ServeHTTP(manRec, httptest.NewRequest(http.MethodGet, "/_pulse/manifest", nil))
	if manRec.Code != http.StatusOK {
		t.Fatalf("GET /_pulse/manifest = %d", manRec.Code)
	}
	if got := hits.Load(); got != 0 {
		t.Fatalf("cold manifest executed %d upstream HTTP requests, want 0", got)
	}

	// 2. Dashboard loads paginated page 1 (2 of 6) from the HTTP/JSON API.
	initRec := httptest.NewRecorder()
	h.ServeHTTP(initRec, httptest.NewRequest(http.MethodGet, "/", nil))
	if initRec.Code != http.StatusOK ||
		!strings.Contains(initRec.Body.String(), "INC-101") ||
		!strings.Contains(initRec.Body.String(), "Page 1 of 3") {
		t.Fatalf("initial HTTP-backed GET / failed: %d", initRec.Code)
	}
	cookie := initRec.Result().Cookies()[0]

	// Navigate to page 3 -> INC-106.
	pageReq := httptest.NewRequest(http.MethodPost, "/_pulse/input/page", strings.NewReader("page=3"))
	pageReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	pageReq.Header.Set("HX-Request", "true")
	pageReq.AddCookie(cookie)
	pageRec := httptest.NewRecorder()
	h.ServeHTTP(pageRec, pageReq)
	if pageRec.Code != http.StatusOK || !strings.Contains(pageRec.Body.String(), "INC-106") || !strings.Contains(pageRec.Body.String(), "Page 3 of 3") {
		t.Fatalf("HTTP-backed page 3 failed: %d %s", pageRec.Code, pageRec.Body.String())
	}

	// Filter to SEV-1 -> INC-101 & INC-105 only.
	sevReq := httptest.NewRequest(http.MethodPost, "/_pulse/input/severity", strings.NewReader("severity=SEV-1"))
	sevReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	sevReq.Header.Set("HX-Request", "true")
	sevReq.AddCookie(cookie)
	sevRec := httptest.NewRecorder()
	h.ServeHTTP(sevRec, sevReq)
	if sevRec.Code != http.StatusOK || !strings.Contains(sevRec.Body.String(), "INC-101") || strings.Contains(sevRec.Body.String(), "INC-102") {
		t.Fatalf("HTTP-backed SEV-1 filter failed: %d %s", sevRec.Code, sevRec.Body.String())
	}

	// 3. Upstream failure -> inline error reporting + Retry button while keeping SEV-1 filter!
	failUpstream.Store(true)
	failRef := httptest.NewRequest(http.MethodPost, "/_pulse/action/refresh_incidents", nil)
	failRef.Header.Set("HX-Request", "true")
	failRef.AddCookie(cookie)
	failRec := httptest.NewRecorder()
	h.ServeHTTP(failRec, failRef)
	if failRec.Code != http.StatusOK ||
		!strings.Contains(failRec.Body.String(), "HTTP 503") ||
		!strings.Contains(failRec.Body.String(), "Retry") {
		t.Fatalf("expected HTTP 503 error + Retry button, got %d %s", failRec.Code, failRec.Body.String())
	}

	// 4. Upstream recovers & has new committed state -> Retry/Refresh loads updated data!
	_, _, _ = backing.UpdateStatusWithAudit(context.Background(), "INC-101", "acked", "upstream-bot", "incident.acked", "upstream-bot acknowledged INC-101")
	failUpstream.Store(false)

	retryRef := httptest.NewRequest(http.MethodPost, "/_pulse/action/refresh_incidents", nil)
	retryRef.Header.Set("HX-Request", "true")
	retryRef.AddCookie(cookie)
	retryRec := httptest.NewRecorder()
	h.ServeHTTP(retryRec, retryRef)
	if retryRec.Code != http.StatusOK ||
		!strings.Contains(retryRec.Body.String(), "upstream-bot") ||
		!strings.Contains(retryRec.Body.String(), "incident.acked") ||
		strings.Contains(retryRec.Body.String(), "INC-102") {
		t.Fatalf("Retry/Refresh failed to fetch updated upstream state: %d %s", retryRec.Code, retryRec.Body.String())
	}

	// 5. Request context cancellation aborts in-flight HTTP read cleanly.
	slowUpstream.Store(true)
	cancelCtx, cancel := context.WithTimeout(context.Background(), 80*time.Millisecond)
	defer cancel()
	if _, err := httpRepo.List(cancelCtx, store.ListFilter{Severity: "SEV-1"}); err == nil {
		t.Fatalf("expected deadline/cancellation error on slow upstream")
	}
	slowUpstream.Store(false)

	// 6. Read-only write protection returns store.ErrReadOnly cleanly.
	if _, _, err := httpRepo.UpdateStatusWithAudit(context.Background(), "INC-101", "acked", "op", "t", "p"); !errors.Is(err, store.ErrReadOnly) {
		t.Fatalf("expected ErrReadOnly on mutation, got %v", err)
	}
	ackReq := httptest.NewRequest(http.MethodPost, "/_pulse/action/ack_incident", strings.NewReader("id=INC-101"))
	ackReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	ackReq.Header.Set("HX-Request", "true")
	ackReq.Header.Set("X-Pulse-Role", "operator")
	ackReq.AddCookie(cookie)
	ackRec := httptest.NewRecorder()
	h.ServeHTTP(ackRec, ackReq)
	if ackRec.Code != http.StatusUnprocessableEntity || !strings.Contains(ackRec.Body.String(), "read-only") {
		t.Fatalf("expected 422 read-only toast on ack against HTTPStore, got %d %s", ackRec.Code, ackRec.Body.String())
	}
}
