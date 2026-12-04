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

func TestEventsWorkspaceDecoupledPipeline(t *testing.T) {
	inst, err := Build(demokit.Options{BasePath: "/demos/events-workspace", DevMode: true})
	if err != nil {
		t.Fatalf("Build failed: %v", err)
	}
	defer func() { _ = inst.Shutdown() }()

	// Manifest must show all 3 decoupled modules.
	m := inst.App.Manifest(context.Background())
	if len(m.Modules) != 3 {
		t.Fatalf("expected 3 mounted modules, got %v", m.Modules)
	}

	h := demokit.MountHandler("/demos/events-workspace", inst.HTTPHandler())
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/demos/events-workspace/", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET returned %d", rec.Code)
	}
	cookie := rec.Result().Cookies()[0]

	// Submitting a high-risk order triggers order.created -> risk.flagged -> ledger-audit.
	form := url.Values{"customer": {"Zephyr Labs"}, "amount": {"9000"}, "corridor": {"high-risk"}}
	actReq := httptest.NewRequest(http.MethodPost, "/demos/events-workspace/_pulse/action/submit_order", strings.NewReader(form.Encode()))
	actReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	actReq.Header.Set("HX-Request", "true")
	actReq.AddCookie(cookie)
	actRec := httptest.NewRecorder()
	h.ServeHTTP(actRec, actReq)
	if actRec.Code != http.StatusOK {
		t.Fatalf("submit_order returned %d: %s", actRec.Code, actRec.Body.String())
	}
	body := actRec.Body.String()
	if !strings.Contains(body, "Zephyr Labs") || !strings.Contains(body, "risk.flagged") {
		t.Fatalf("expected Zephyr Labs order and risk.flagged event in OOB response, got:\n%s", body)
	}
}
