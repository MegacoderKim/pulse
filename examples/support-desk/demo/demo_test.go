package demo

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/MegacoderKim/pulse/examples/internal/demokit"
)

func TestSupportDeskWorkflowRBACAndComments(t *testing.T) {
	inst, err := Build(demokit.Options{BasePath: "/demos/support-desk", DevMode: true})
	if err != nil {
		t.Fatalf("Build failed: %v", err)
	}
	defer func() { _ = inst.Shutdown() }()

	h := demokit.MountHandler("/demos/support-desk", inst.HTTPHandler())
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/demos/support-desk/", nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "TKT-401") {
		t.Fatalf("GET returned %d", rec.Code)
	}
	sid := rec.Result().Cookies()[0]

	// Customer cannot transition ticket status (403).
	trForm := url.Values{"id": {"TKT-402"}, "status": {"resolved"}}
	custReq := httptest.NewRequest(http.MethodPost, "/demos/support-desk/_pulse/action/transition_ticket", strings.NewReader(trForm.Encode()))
	custReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	custReq.Header.Set("HX-Request", "true")
	custReq.AddCookie(sid)
	custReq.AddCookie(&http.Cookie{Name: "pulse_desk_role", Value: "customer"})
	custRec := httptest.NewRecorder()
	h.ServeHTTP(custRec, custReq)
	if custRec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for customer transitioning ticket, got %d", custRec.Code)
	}

	// Agent transitions TKT-402 to resolved and appends a comment.
	agtReq := httptest.NewRequest(http.MethodPost, "/demos/support-desk/_pulse/action/transition_ticket", strings.NewReader(trForm.Encode()))
	agtReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	agtReq.Header.Set("HX-Request", "true")
	agtReq.AddCookie(sid)
	agtRec := httptest.NewRecorder()
	h.ServeHTTP(agtRec, agtReq)
	if agtRec.Code != http.StatusOK || !strings.Contains(agtRec.Body.String(), "TKT-402 moved to resolved") {
		t.Fatalf("agent transition failed: %d", agtRec.Code)
	}
}
