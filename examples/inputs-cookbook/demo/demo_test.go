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

func TestInputsCookbookValidationBatchAndBookmark(t *testing.T) {
	inst, err := Build(demokit.Options{BasePath: "/demos/inputs-cookbook", DevMode: true})
	if err != nil {
		t.Fatalf("Build failed: %v", err)
	}
	defer func() { _ = inst.Shutdown() }()

	h := demokit.MountHandler("/demos/inputs-cookbook", inst.HTTPHandler())

	// 1. Bookmark query parameters hydrate initial state directly on GET.
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/demos/inputs-cookbook/?project_slug=acme-pay&team_size=40&region=eu-central", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET returned %d", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), "acme-pay") || !strings.Contains(rec.Body.String(), "eu-central") {
		t.Fatalf("expected URL bookmark values to hydrate page")
	}
	cookie := rec.Result().Cookies()[0]

	// 2. Invalid slug triggers HTTP 422 with inline error fragment.
	form := url.Values{"project_slug": {"INVALID SLUG!"}}
	badReq := httptest.NewRequest(http.MethodPost, "/demos/inputs-cookbook/_pulse/input/project_slug", strings.NewReader(form.Encode()))
	badReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	badReq.Header.Set("HX-Request", "true")
	badReq.AddCookie(cookie)
	badRec := httptest.NewRecorder()
	h.ServeHTTP(badRec, badReq)
	if badRec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("expected 422 for invalid slug, got %d", badRec.Code)
	}
	if !strings.Contains(badRec.Body.String(), "error-project_slug") {
		t.Fatalf("expected inline error fragment targeting error-project_slug, got:\n%s", badRec.Body.String())
	}

	// 3. Atomic batch update via TestSession.
	ts, err := inst.App.NewTestSession(context.Background())
	if err != nil {
		t.Fatalf("NewTestSession: %v", err)
	}
	res, err := ts.SetInputs(context.Background(), map[string]string{
		"project_slug": "edge-grid",
		"team_size":    "100",
		"budget_k":     "120",
		"region":       "ap-south",
		"soc2":         "false",
	})
	if err != nil {
		t.Fatalf("SetInputs: %v", err)
	}
	if !strings.Contains(res.Fragments["summary_panel"], "edge-grid") || !strings.Contains(res.Fragments["bookmark_panel"], "region=ap-south") {
		t.Fatalf("expected updated batch fragments, got %+v", res.Fragments)
	}
}
