package main

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/MegacoderKim/pulse/examples/incident-console/console"
	"github.com/MegacoderKim/pulse/examples/incident-console/store"
)

func TestIncidentConsoleRBACActionsEventBusAndNamespaces(t *testing.T) {
	repo := store.NewMemoryStore()
	a, err := console.BuildApp(console.Config{DevMode: false, Store: repo, PageSize: 5})
	if err != nil {
		t.Fatalf("BuildApp: %v", err)
	}
	defer a.Close()

	h := a.Handler()
	initRec := httptest.NewRecorder()
	h.ServeHTTP(initRec, httptest.NewRequest(http.MethodGet, "/", nil))
	if initRec.Code != http.StatusOK || !strings.Contains(initRec.Body.String(), "INC-101") {
		t.Fatalf("GET / failed: %d", initRec.Code)
	}
	if !strings.Contains(initRec.Body.String(), "Page 1 of 2") {
		t.Fatalf("expected bounded pagination indicator 'Page 1 of 2'")
	}
	cookie := initRec.Result().Cookies()[0]

	// 1. Viewer role cannot ack (403).
	form := url.Values{"id": {"INC-101"}}
	req403 := httptest.NewRequest(http.MethodPost, "/_pulse/action/ack_incident", strings.NewReader(form.Encode()))
	req403.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req403.Header.Set("HX-Request", "true")
	req403.Header.Set("X-Pulse-Role", "viewer")
	req403.AddCookie(cookie)
	rec403 := httptest.NewRecorder()
	h.ServeHTTP(rec403, req403)
	if rec403.Code != http.StatusForbidden {
		t.Fatalf("viewer ack expected 403, got %d", rec403.Code)
	}

	// 2. Operator role can ack -> updates incident table + commits durable audit log.
	reqAck := httptest.NewRequest(http.MethodPost, "/_pulse/action/ack_incident", strings.NewReader(form.Encode()))
	reqAck.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	reqAck.Header.Set("HX-Request", "true")
	reqAck.Header.Set("X-Pulse-Role", "operator")
	reqAck.AddCookie(cookie)
	recAck := httptest.NewRecorder()
	h.ServeHTTP(recAck, reqAck)
	if recAck.Code != http.StatusOK ||
		!strings.Contains(recAck.Body.String(), "Acknowledged INC-101") ||
		!strings.Contains(recAck.Body.String(), "incident.acked") {
		t.Fatalf("operator ack failed: %d %s", recAck.Code, recAck.Body.String())
	}

	// 3. Operator cannot resolve (requires admin -> 403); admin succeeds (200).
	reqResOp := httptest.NewRequest(http.MethodPost, "/_pulse/action/resolve_incident", strings.NewReader(form.Encode()))
	reqResOp.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	reqResOp.Header.Set("HX-Request", "true")
	reqResOp.Header.Set("X-Pulse-Role", "operator")
	reqResOp.AddCookie(cookie)
	recResOp := httptest.NewRecorder()
	h.ServeHTTP(recResOp, reqResOp)
	if recResOp.Code != http.StatusForbidden {
		t.Fatalf("operator resolve expected 403, got %d", recResOp.Code)
	}

	reqResAdm := httptest.NewRequest(http.MethodPost, "/_pulse/action/resolve_incident", strings.NewReader(form.Encode()))
	reqResAdm.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	reqResAdm.Header.Set("HX-Request", "true")
	reqResAdm.Header.Set("X-Pulse-Role", "admin")
	reqResAdm.AddCookie(cookie)
	recResAdm := httptest.NewRecorder()
	h.ServeHTTP(recResAdm, reqResAdm)
	if recResAdm.Code != http.StatusOK || !strings.Contains(recResAdm.Body.String(), "Resolved INC-101") {
		t.Fatalf("admin resolve failed: %d %s", recResAdm.Code, recResAdm.Body.String())
	}

	// 4. Bounded pagination navigates cleanly to page 2 (INC-106).
	pageReq := httptest.NewRequest(http.MethodPost, "/_pulse/input/page", strings.NewReader("page=2"))
	pageReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	pageReq.Header.Set("HX-Request", "true")
	pageReq.AddCookie(cookie)
	pageRec := httptest.NewRecorder()
	h.ServeHTTP(pageRec, pageReq)
	if pageRec.Code != http.StatusOK || !strings.Contains(pageRec.Body.String(), "INC-106") || !strings.Contains(pageRec.Body.String(), "Page 2 of 2") {
		t.Fatalf("pagination to page 2 failed: %d %s", pageRec.Code, pageRec.Body.String())
	}

	// 5. Updating us_east__target updates ONLY us_east__budget, NOT eu_west__budget!
	nsReq := httptest.NewRequest(http.MethodPost, "/_pulse/input/us_east__target", strings.NewReader("us_east__target=99.0"))
	nsReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	nsReq.Header.Set("HX-Request", "true")
	nsReq.AddCookie(cookie)
	nsRec := httptest.NewRecorder()
	h.ServeHTTP(nsRec, nsReq)
	if nsRec.Code != http.StatusOK ||
		!strings.Contains(nsRec.Body.String(), `id="us_east__budget"`) ||
		strings.Contains(nsRec.Body.String(), `id="eu_west__budget"`) {
		t.Fatalf("namespace isolation failed: %d %s", nsRec.Code, nsRec.Body.String())
	}

	// 6. Restart survival: a fresh App instance using the same repository still renders committed incident & audit history.
	a2, err := console.BuildApp(console.Config{DevMode: false, Store: repo, PageSize: 5})
	if err != nil {
		t.Fatalf("BuildApp restart: %v", err)
	}
	defer a2.Close()

	restartRec := httptest.NewRecorder()
	a2.Handler().ServeHTTP(restartRec, httptest.NewRequest(http.MethodGet, "/", nil))
	if restartRec.Code != http.StatusOK ||
		!strings.Contains(restartRec.Body.String(), "resolved") ||
		!strings.Contains(restartRec.Body.String(), "incident.resolved") {
		t.Fatalf("committed state did not survive app restart: %d", restartRec.Code)
	}
}
