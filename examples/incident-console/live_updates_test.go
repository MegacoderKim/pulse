package main

import (
	"bufio"
	"context"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/MegacoderKim/pulse/app"
	"github.com/MegacoderKim/pulse/examples/incident-console/console"
	"github.com/MegacoderKim/pulse/examples/incident-console/store"
	"github.com/MegacoderKim/pulse/session"
)

func readSSEFrame(r *bufio.Reader) (string, error) {
	var b strings.Builder
	for {
		line, err := r.ReadString('\n')
		b.WriteString(line)
		if err != nil {
			return b.String(), err
		}
		if line == "\n" {
			return b.String(), nil
		}
	}
}

func TestLiveIncidentUpdatesDeliverToOtherOpenSessionAndCatchUpOnReconnect(t *testing.T) {
	secret := []byte("0123456789abcdef0123456789abcdef")
	auth := func(r *http.Request) (*app.Principal, error) {
		u := strings.TrimSpace(r.Header.Get("X-Test-User"))
		if u == "" {
			return nil, nil
		}
		role := strings.TrimSpace(r.Header.Get("X-Test-Role"))
		if role == "" {
			role = "viewer"
		}
		return &app.Principal{ID: u, Name: u, Roles: []string{role}}, nil
	}

	a, err := console.BuildApp(console.Config{
		AllowDemoAuth: false,
		Store:         store.NewMemoryStore(),
		PageSize:      5,
		CookieCodec:   session.NewCookieCodec(secret),
		Authenticator: auth,
	})
	if err != nil {
		t.Fatalf("BuildApp: %v", err)
	}
	defer a.Close()

	srv := httptest.NewServer(a.Handler())
	defer srv.Close()

	newSessionClient := func(user, role string) (*http.Client, func(method, path string, form url.Values, extraHeaders map[string]string) *http.Request) {
		jar, _ := cookiejar.New(nil)
		c := &http.Client{Jar: jar}
		mkReq := func(method, path string, form url.Values, extraHeaders map[string]string) *http.Request {
			var body io.Reader
			if form != nil {
				body = strings.NewReader(form.Encode())
			}
			req, _ := http.NewRequest(method, srv.URL+path, body)
			req.Header.Set("X-Test-User", user)
			req.Header.Set("X-Test-Role", role)
			if form != nil {
				req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
			}
			for k, v := range extraHeaders {
				req.Header.Set(k, v)
			}
			return req
		}
		return c, mkReq
	}

	clientA, reqA := newSessionClient("alice@corp.example", "operator")
	clientB, reqB := newSessionClient("bob@corp.example", "viewer")

	// Warm both sessions.
	respA, err := clientA.Do(reqA(http.MethodGet, "/", nil, nil))
	if err != nil || respA.StatusCode != http.StatusOK {
		t.Fatalf("Operator A GET /: err=%v", err)
	}
	_ = respA.Body.Close()

	respB, err := clientB.Do(reqB(http.MethodGet, "/", nil, nil))
	if err != nil || respB.StatusCode != http.StatusOK {
		t.Fatalf("Operator B GET /: err=%v", err)
	}
	pageB, _ := io.ReadAll(respB.Body)
	_ = respB.Body.Close()
	if !strings.Contains(string(pageB), `new EventSource("/events")`) {
		t.Fatalf("expected live SSE EventSource script in rendered page")
	}

	// Operator B filters to SEV-1 (must stay preserved on live updates!).
	filtResp, err := clientB.Do(reqB(http.MethodPost, "/_pulse/input/severity", url.Values{"severity": {"SEV-1"}}, map[string]string{"HX-Request": "true"}))
	if err != nil || filtResp.StatusCode != http.StatusOK {
		t.Fatalf("Operator B filter failed: err=%v", err)
	}
	_ = filtResp.Body.Close()

	// 1. Live Delivery: Operator B opens SSE stream BEFORE Operator A acknowledges INC-101.
	sseCtx, cancelSSE := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancelSSE()
	streamReq := reqB(http.MethodGet, "/events", nil, nil).WithContext(sseCtx)
	streamResp, err := clientB.Do(streamReq)
	if err != nil || streamResp.StatusCode != http.StatusOK {
		t.Fatalf("Operator B GET /events failed: err=%v resp=%v", err, streamResp)
	}
	readerB := bufio.NewReader(streamResp.Body)
	initFrame, err := readSSEFrame(readerB)
	if err != nil || !strings.Contains(initFrame, "event: connected") || !strings.Contains(initFrame, "id: 0") {
		_ = streamResp.Body.Close()
		t.Fatalf("unexpected initial SSE frame: %q err=%v", initFrame, err)
	}

	// Operator A acknowledges INC-101 -> triggers live SSE broadcast!
	ackResp, err := clientA.Do(reqA(http.MethodPost, "/_pulse/action/ack_incident", url.Values{"id": {"INC-101"}}, map[string]string{"HX-Request": "true"}))
	if err != nil || ackResp.StatusCode != http.StatusOK {
		_ = streamResp.Body.Close()
		t.Fatalf("Operator A ack failed: err=%v", err)
	}
	_ = ackResp.Body.Close()

	// Operator B's open SSE stream IMMEDIATELY receives incident_changed (id: 1)!
	liveFrame, err := readSSEFrame(readerB)
	_ = streamResp.Body.Close()
	if err != nil || !strings.Contains(liveFrame, "event: incident_changed") || !strings.Contains(liveFrame, "id: 1") {
		t.Fatalf("Operator B open stream missed live incident_changed event: %q err=%v", liveFrame, err)
	}

	// Operator B's browser listener reacts by invoking POST /_pulse/action/refresh_incidents:
	// table & audit feed update with alice's ack while preserving Operator B's SEV-1 filter & viewer RBAC scope!
	refResp, err := clientB.Do(reqB(http.MethodPost, "/_pulse/action/refresh_incidents", nil, map[string]string{"HX-Request": "true"}))
	if err != nil || refResp.StatusCode != http.StatusOK {
		t.Fatalf("Operator B auto-refresh failed: err=%v", err)
	}
	refBodyBytes, _ := io.ReadAll(refResp.Body)
	_ = refResp.Body.Close()
	refBody := string(refBodyBytes)
	if !strings.Contains(refBody, "acked") ||
		!strings.Contains(refBody, "alice@corp.example") ||
		!strings.Contains(refBody, "incident.acked") ||
		strings.Contains(refBody, "INC-102") {
		t.Fatalf("Operator B live update missed committed state or lost SEV-1 filter:\n%s", refBody)
	}

	// Operator B's viewer access scope remains strictly enforced (ack still 403).
	deniedResp, err := clientB.Do(reqB(http.MethodPost, "/_pulse/action/ack_incident", url.Values{"id": {"INC-101"}}, map[string]string{"HX-Request": "true"}))
	if err != nil {
		t.Fatal(err)
	}
	_ = deniedResp.Body.Close()
	if deniedResp.StatusCode != http.StatusForbidden {
		t.Fatalf("viewer Operator B ack expected 403, got %d", deniedResp.StatusCode)
	}

	// 2. Disconnect & Reconnect Catch-Up:
	// Operator B is now disconnected (last received event ID was "1").
	// While B is disconnected, an admin resolves INC-101 (revision advances to 2).
	clientAdmin, reqAdmin := newSessionClient("grace@corp.example", "admin")
	adminInit, _ := clientAdmin.Do(reqAdmin(http.MethodGet, "/", nil, nil))
	_ = adminInit.Body.Close()
	resResp, err := clientAdmin.Do(reqAdmin(http.MethodPost, "/_pulse/action/resolve_incident", url.Values{"id": {"INC-101"}}, map[string]string{"HX-Request": "true"}))
	if err != nil || resResp.StatusCode != http.StatusOK {
		t.Fatalf("Admin resolve failed: err=%v", err)
	}
	_ = resResp.Body.Close()

	// Operator B reconnects sending standard browser EventSource Last-Event-ID: 1 ->
	// Server IMMEDIATELY pushes catch-up incident_changed (id: 2)!
	reconnCtx, cancelReconn := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancelReconn()
	reconnReq := reqB(http.MethodGet, "/events", nil, map[string]string{"Last-Event-ID": "1"}).WithContext(reconnCtx)
	reconnResp, err := clientB.Do(reconnReq)
	if err != nil || reconnResp.StatusCode != http.StatusOK {
		t.Fatalf("Operator B reconnect /events failed: err=%v", err)
	}
	catchUpFrame, err := readSSEFrame(bufio.NewReader(reconnResp.Body))
	_ = reconnResp.Body.Close()
	if err != nil || !strings.Contains(catchUpFrame, "event: incident_changed") || !strings.Contains(catchUpFrame, "id: 2") {
		t.Fatalf("Operator B reconnect missed catch-up incident_changed event: %q err=%v", catchUpFrame, err)
	}

	// Refresh delivers the resolved state + audit entry while still preserving SEV-1 filter!
	refResp2, err := clientB.Do(reqB(http.MethodPost, "/_pulse/action/refresh_incidents", nil, map[string]string{"HX-Request": "true"}))
	if err != nil || refResp2.StatusCode != http.StatusOK {
		t.Fatalf("Operator B post-reconnect refresh failed: err=%v", err)
	}
	refBody2, _ := io.ReadAll(refResp2.Body)
	_ = refResp2.Body.Close()
	if !strings.Contains(string(refBody2), "resolved") ||
		!strings.Contains(string(refBody2), "grace@corp.example") ||
		!strings.Contains(string(refBody2), "incident.resolved") ||
		strings.Contains(string(refBody2), "INC-102") {
		t.Fatalf("Operator B post-reconnect refresh missed resolved state or lost filter:\n%s", string(refBody2))
	}
}
