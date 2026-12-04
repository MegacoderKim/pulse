package demo

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/MegacoderKim/pulse/examples/internal/demokit"
)

func TestOnboardingWizardValidationAndFullFlow(t *testing.T) {
	inst, err := Build(demokit.Options{BasePath: "/demos/onboarding-wizard", DevMode: true})
	if err != nil {
		t.Fatalf("Build failed: %v", err)
	}
	defer func() { _ = inst.Shutdown() }()

	h := demokit.MountHandler("/demos/onboarding-wizard", inst.HTTPHandler())
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/demos/onboarding-wizard/", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET returned %d", rec.Code)
	}
	sid := rec.Result().Cookies()[0]

	postStep := func(vals url.Values) string {
		req := httptest.NewRequest(http.MethodPost, "/demos/onboarding-wizard/_pulse/action/wizard_step", strings.NewReader(vals.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Set("HX-Request", "true")
		req.AddCookie(sid)
		r := httptest.NewRecorder()
		h.ServeHTTP(r, req)
		if r.Code != http.StatusOK {
			t.Fatalf("wizard_step returned %d: %s", r.Code, r.Body.String())
		}
		return r.Body.String()
	}

	// Step 1 rejects invalid email.
	bad := postStep(url.Values{"direction": {"next"}, "full_name": {"Amina"}, "work_email": {"invalid-email"}})
	if !strings.Contains(bad, "valid work email") {
		t.Fatalf("expected email validation error, got:\n%s", bad)
	}

	// Valid Steps 1 -> 2 -> 3 -> 4 -> Provisioned receipt!
	s2 := postStep(url.Values{"direction": {"next"}, "full_name": {"Amina Osei"}, "work_email": {"amina@northstar.io"}})
	if !strings.Contains(s2, "Step 2 of 4") {
		t.Fatalf("expected Step 2 of 4")
	}
	s3 := postStep(url.Values{"direction": {"next"}, "org_name": {"Northstar"}, "team_band": {"25-100"}, "industry": {"Fintech"}})
	if !strings.Contains(s3, "Step 3 of 4") {
		t.Fatalf("expected Step 3 of 4")
	}
	s4 := postStep(url.Values{"direction": {"next"}, "plan": {"enterprise"}, "region": {"eu-central"}, "enable_sso": {"true"}})
	if !strings.Contains(s4, "Step 4 of 4") {
		t.Fatalf("expected Step 4 of 4")
	}
	done := postStep(url.Values{"direction": {"next"}})
	if !strings.Contains(done, "Workspace Provisioned") {
		t.Fatalf("expected provisioned receipt, got:\n%s", done)
	}
}
