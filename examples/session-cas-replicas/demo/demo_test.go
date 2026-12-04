package demo

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/MegacoderKim/pulse/examples/internal/demokit"
)

func TestSessionCASReplicasConflictAndMerge(t *testing.T) {
	inst, err := Build(demokit.Options{
		BasePath: "/demos/session-cas-replicas",
		DevMode:  true,
		DataDir:  t.TempDir(),
	})
	if err != nil {
		t.Fatalf("Build failed: %v", err)
	}
	defer func() { _ = inst.Shutdown() }()

	h := demokit.MountHandler("/demos/session-cas-replicas", inst.HTTPHandler())

	// Establish session on Replica A.
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/demos/session-cas-replicas/", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET returned %d", rec.Code)
	}
	cookie := rec.Result().Cookies()[0]

	// Trigger ErrVersionConflict + optimistic merge-and-retry action.
	req := httptest.NewRequest(http.MethodPost, "/demos/session-cas-replicas/_pulse/action/simulate_cas_conflict", nil)
	req.Header.Set("HX-Request", "true")
	req.AddCookie(cookie)
	actRec := httptest.NewRecorder()
	h.ServeHTTP(actRec, req)
	if actRec.Code != http.StatusOK {
		t.Fatalf("simulate_cas_conflict returned %d: %s", actRec.Code, actRec.Body.String())
	}
	body := actRec.Body.String()
	if !strings.Contains(body, "ErrVersionConflict") || !strings.Contains(body, "MERGED") {
		t.Fatalf("expected ErrVersionConflict and MERGED in CAS log, got:\n%s", body)
	}
}
