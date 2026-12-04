package demo

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/MegacoderKim/pulse/examples/internal/demokit"
)

func TestHTMXPatternsInlineEditModalAndCascading(t *testing.T) {
	inst, err := Build(demokit.Options{BasePath: "/demos/htmx-patterns", DevMode: true})
	if err != nil {
		t.Fatalf("Build failed: %v", err)
	}
	defer func() { _ = inst.Shutdown() }()

	// Cascading provider switch.
	ts, err := inst.App.NewTestSession(context.Background())
	if err != nil {
		t.Fatalf("NewTestSession: %v", err)
	}
	res, err := ts.SetInput(context.Background(), "provider", "aws")
	if err != nil {
		t.Fatalf("SetInput provider: %v", err)
	}
	if !strings.Contains(res.Fragments["cascading_panel"], "us-east-1") {
		t.Fatalf("expected AWS regions in cascading panel, got:\n%s", res.Fragments["cascading_panel"])
	}

	h := demokit.MountHandler("/demos/htmx-patterns", inst.HTTPHandler())

	// Inline row validation error returns HTTP 422.
	bad := url.Values{"owner": {"payments"}, "rollout": {"150"}}
	req := httptest.NewRequest(http.MethodPost, "/demos/htmx-patterns/flags/checkout-v2", strings.NewReader(bad.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("expected 422 for rollout=150, got %d", rec.Code)
	}

	// Valid save returns 200 + HX-Trigger JSON toast.
	good := url.Values{"owner": {"core-pay"}, "rollout": {"80"}, "enabled": {"true"}}
	req2 := httptest.NewRequest(http.MethodPost, "/demos/htmx-patterns/flags/checkout-v2", strings.NewReader(good.Encode()))
	req2.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec2 := httptest.NewRecorder()
	h.ServeHTTP(rec2, req2)
	if rec2.Code != http.StatusOK {
		t.Fatalf("expected 200 for valid save, got %d", rec2.Code)
	}
	if !strings.Contains(rec2.Header().Get("HX-Trigger"), "demo:toast") {
		t.Fatalf("expected HX-Trigger demo:toast header, got %q", rec2.Header().Get("HX-Trigger"))
	}
	if !strings.Contains(rec2.Body.String(), "core-pay") || !strings.Contains(rec2.Body.String(), "80%") {
		t.Fatalf("expected updated flag row, got:\n%s", rec2.Body.String())
	}

	// Modal open + close.
	mRec := httptest.NewRecorder()
	h.ServeHTTP(mRec, httptest.NewRequest(http.MethodGet, "/demos/htmx-patterns/modal/inspect", nil))
	if mRec.Code != http.StatusOK || !strings.Contains(mRec.Body.String(), "modal is-active") {
		t.Fatalf("expected active modal HTML, got %d", mRec.Code)
	}
}
