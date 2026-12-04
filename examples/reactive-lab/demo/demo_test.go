package demo

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/MegacoderKim/pulse/examples/internal/demokit"
)

func TestReactiveLabDiamondBatchAndQuantization(t *testing.T) {
	inst, err := Build(demokit.Options{BasePath: "/demos/reactive-lab", DevMode: true})
	if err != nil {
		t.Fatalf("Build failed: %v", err)
	}
	defer func() { _ = inst.Shutdown() }()

	h := demokit.MountHandler("/demos/reactive-lab", inst.HTTPHandler())

	// Initial GET establishes session.
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/demos/reactive-lab/", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET returned %d", rec.Code)
	}
	cookies := rec.Result().Cookies()
	if len(cookies) == 0 {
		t.Fatal("expected session cookie")
	}

	// Atomic batch action updates 3 signals in 1 epoch.
	actReq := httptest.NewRequest(http.MethodPost, "/demos/reactive-lab/_pulse/action/batch_spike", nil)
	actReq.Header.Set("HX-Request", "true")
	actReq.AddCookie(cookies[0])
	actRec := httptest.NewRecorder()
	h.ServeHTTP(actRec, actReq)
	if actRec.Code != http.StatusOK {
		t.Fatalf("batch_spike returned %d: %s", actRec.Code, actRec.Body.String())
	}
	if !strings.Contains(actRec.Body.String(), "Batch mutated 3 signals") {
		t.Fatalf("expected batch toast in response, got:\n%s", actRec.Body.String())
	}

	// Browserless test verifying diamond arithmetic (base=20, factor=3, offset=5 => 60 + 25 = 85).
	ts, err := inst.App.NewTestSession(context.Background())
	if err != nil {
		t.Fatalf("NewTestSession: %v", err)
	}
	res, err := ts.SetInput(context.Background(), "base", "20")
	if err != nil {
		t.Fatalf("SetInput base: %v", err)
	}
	if !strings.Contains(res.Fragments["diamond_card"], ">85<") {
		t.Fatalf("expected coherent diamond sum 85, got:\n%s", res.Fragments["diamond_card"])
	}
}
