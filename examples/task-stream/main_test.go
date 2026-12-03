package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestTaskStreamSimulationAndSSE(t *testing.T) {
	a, mod, err := buildApp(false, 2*time.Millisecond)
	if err != nil {
		t.Fatalf("buildApp: %v", err)
	}
	defer a.Close()

	h := a.Handler()
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "SSE Background Task Runner") {
		t.Fatalf("GET / failed: %d", rec.Code)
	}
	cookie := rec.Result().Cookies()[0]

	// Extract session ID from SSE EventSource URL.
	sid := ""
	if idx := strings.Index(rec.Body.String(), `"/events/`); idx >= 0 {
		rest := rec.Body.String()[idx+len(`"/events/`):]
		if end := strings.Index(rest, `"`); end > 0 {
			sid = rest[:end]
		}
	}
	if sid == "" {
		t.Fatalf("failed to find session ID in rendered HTML")
	}

	// Subscribe to SSE topic before starting background task.
	ch, unsub := mod.broker.Subscribe(sid)
	defer unsub()

	startReq := httptest.NewRequest(http.MethodPost, "/_pulse/action/start_simulation", nil)
	startReq.Header.Set("HX-Request", "true")
	startReq.AddCookie(cookie)
	startRec := httptest.NewRecorder()
	h.ServeHTTP(startRec, startReq)
	if startRec.Code != http.StatusOK {
		t.Fatalf("start_simulation = %d body=%s", startRec.Code, startRec.Body.String())
	}

	gotProgress := false
	gotResult := false
	deadline := time.After(3 * time.Second)
	for !gotResult {
		select {
		case evt := <-ch:
			if evt.Name == "progress" {
				gotProgress = true
			}
			if evt.Name == "result" && strings.Contains(evt.Data, "<svg") {
				gotResult = true
			}
		case <-deadline:
			t.Fatalf("timed out waiting for SSE result (progress=%v result=%v)", gotProgress, gotResult)
		}
	}
	if !gotProgress {
		t.Fatalf("expected progress SSE frames before result")
	}

	// Verify Cancel action succeeds cleanly.
	cancelReq := httptest.NewRequest(http.MethodPost, "/_pulse/action/cancel_simulation", nil)
	cancelReq.Header.Set("HX-Request", "true")
	cancelReq.AddCookie(cookie)
	cancelRec := httptest.NewRecorder()
	h.ServeHTTP(cancelRec, cancelReq)
	if cancelRec.Code != http.StatusOK {
		t.Fatalf("cancel_simulation = %d", cancelRec.Code)
	}

	_ = context.Background()
}
