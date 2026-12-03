package telemetry_test

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/harrisonkimani/pulse/telemetry"
)

func TestCollectorMetricsAndSpans(t *testing.T) {
	logger := slog.New(slog.NewTextHandler(io.Discard, &slog.HandlerOptions{Level: slog.LevelDebug}))
	col := telemetry.NewCollector(logger)

	col.RecordHTTPRequest("GET", "/", 200, 3*time.Millisecond)
	col.RecordHTTPRequest("POST", "/_pulse/input/rate", 200, 1*time.Millisecond)
	col.RecordReactiveFlush(1, 4, 800*time.Microsecond, nil)
	col.RecordReactiveFlush(1, 0, 200*time.Microsecond, errors.New("cycle"))
	col.RecordAction("ack_incident", 500*time.Microsecond, nil)
	col.RecordAction("ack_incident", 500*time.Microsecond, errors.New("forbidden"))

	_, end := col.StartSpan(context.Background(), "flush", slog.String("session", "abc"))
	end(nil)
	_, endErr := col.StartSpan(context.Background(), "action")
	endErr(errors.New("boom"))

	snap := col.Snapshot()
	if snap["flushes_total"] != 2 || snap["flush_errors"] != 1 || snap["outputs_rendered"] != 4 || snap["action_errors"] != 1 {
		t.Fatalf("unexpected snapshot: %+v", snap)
	}

	rec := httptest.NewRecorder()
	col.MetricsHandler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /metrics = %d", rec.Code)
	}
	body := rec.Body.String()
	for _, want := range []string{
		"pulse_reactive_flushes_total 2",
		"pulse_reactive_flush_errors_total 1",
		"pulse_reactive_outputs_rendered_total 4",
		`pulse_http_requests_total{method="GET",status="200"} 1`,
		`pulse_actions_total{action="ack_incident"} 2`,
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("expected %q in Prometheus output:\n%s", want, body)
		}
	}
}
