package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestChartsStudioSelectiveSubgraphInvalidation(t *testing.T) {
	a, err := buildApp(false)
	if err != nil {
		t.Fatalf("buildApp: %v", err)
	}
	defer a.Close()

	ts, err := a.NewTestSession(context.Background())
	if err != nil {
		t.Fatal(err)
	}

	// Updating sma_fast should invalidate ONLY candlestick_panel + val_sma_fast (2 outputs)
	// and skip all 9 other outputs across the revenue and ops subgraphs!
	res, err := ts.SetInput(context.Background(), "sma_fast", "9")
	if err != nil {
		t.Fatal(err)
	}
	if len(res.InvalidatedOutputs) != 2 || len(res.SkippedOutputs) != 9 {
		t.Fatalf("expected 2 invalidated / 9 skipped, got updated=%v skipped=%v", res.InvalidatedOutputs, res.SkippedOutputs)
	}
	if !strings.Contains(res.Fragments["candlestick_panel"], "SMA(9)") {
		t.Fatalf("expected SMA(9) in candlestick_panel")
	}

	// Updating load_profile invalidates ONLY heatmap_panel and scatter_panel.
	res2, err := ts.SetInput(context.Background(), "load_profile", "spike_incident")
	if err != nil {
		t.Fatal(err)
	}
	if len(res2.InvalidatedOutputs) != 2 || !strings.Contains(res2.Fragments["heatmap_panel"], "pulseHeatGrad") {
		t.Fatalf("expected only heatmap & scatter updated, got %v", res2.InvalidatedOutputs)
	}

	// Full page render includes all 6 charts and dark mode toggle.
	rec := httptest.NewRecorder()
	a.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	body := rec.Body.String()
	if rec.Code != http.StatusOK || !strings.Contains(body, "data-pulse-theme-toggle") || !strings.Contains(body, "OLS Trend") {
		t.Fatalf("unexpected GET / response: status=%d", rec.Code)
	}
}
