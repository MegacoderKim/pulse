package demo

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/MegacoderKim/pulse/examples/internal/demokit"
)

func TestTelemetryMonitorMetricsAndCustomSpan(t *testing.T) {
	inst, err := Build(demokit.Options{BasePath: "/demos/telemetry-monitor", DevMode: true})
	if err != nil {
		t.Fatalf("Build failed: %v", err)
	}
	defer func() { _ = inst.Shutdown() }()

	h := demokit.MountHandler("/demos/telemetry-monitor", inst.HTTPHandler())

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/demos/telemetry-monitor/", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET / returned %d", rec.Code)
	}
	cookie := rec.Result().Cookies()[0]

	// Emit custom span via action.
	actReq := httptest.NewRequest(http.MethodPost, "/demos/telemetry-monitor/_pulse/action/emit_span", nil)
	actReq.Header.Set("HX-Request", "true")
	actReq.AddCookie(cookie)
	actRec := httptest.NewRecorder()
	h.ServeHTTP(actRec, actReq)
	if actRec.Code != http.StatusOK || !strings.Contains(actRec.Body.String(), "demo.custom_workload") {
		t.Fatalf("expected custom span in response, got %d:\n%s", actRec.Code, actRec.Body.String())
	}

	// Verify /metrics returns Prometheus exposition text.
	mRec := httptest.NewRecorder()
	h.ServeHTTP(mRec, httptest.NewRequest(http.MethodGet, "/demos/telemetry-monitor/metrics", nil))
	if mRec.Code != http.StatusOK || !strings.Contains(mRec.Body.String(), "pulse_") {
		t.Fatalf("expected Prometheus pulse_ metrics at /metrics, got %d:\n%s", mRec.Code, mRec.Body.String())
	}
}
