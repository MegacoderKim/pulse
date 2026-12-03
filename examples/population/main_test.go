package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

func TestPopulationBrowserlessReactiveFlow(t *testing.T) {
	a, err := buildApp(false)
	if err != nil {
		t.Fatalf("buildApp: %v", err)
	}
	defer a.Close()

	ts, err := a.NewTestSession(context.Background())
	if err != nil {
		t.Fatalf("NewTestSession: %v", err)
	}

	// Updating growth_rate should update val_growth_rate + the 4 projection outputs,
	// while skipping val_base_pop, val_net_migration, and val_horizon!
	res, err := ts.SetInput(context.Background(), "growth_rate", "3.2")
	if err != nil {
		t.Fatalf("SetInput growth_rate: %v", err)
	}
	if len(res.InvalidatedOutputs) != 5 {
		t.Fatalf("expected 5 invalidated outputs, got %v", res.InvalidatedOutputs)
	}
	if len(res.SkippedOutputs) != 3 {
		t.Fatalf("expected 3 skipped slider readouts, got %v", res.SkippedOutputs)
	}
	if !strings.Contains(res.Fragments["projection_chart"], "<svg") {
		t.Fatalf("expected server-rendered SVG in projection_chart fragment")
	}
	if !strings.Contains(res.Fragments["val_growth_rate"], "3.2%") {
		t.Fatalf("expected updated rate readout 3.2%%, got %q", res.Fragments["val_growth_rate"])
	}
}

func TestPopulationHTTPFullPageAndOOBUpdate(t *testing.T) {
	a, err := buildApp(false)
	if err != nil {
		t.Fatalf("buildApp: %v", err)
	}
	defer a.Close()

	h := a.Handler()

	// Initial full page render.
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET / = %d", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), "Pulse — Population Projection") || !strings.Contains(rec.Body.String(), "<svg") {
		t.Fatalf("expected rendered dashboard with SVG")
	}
	cookie := rec.Result().Cookies()[0]

	// Scenario change via HTMX POST -> returns OOB fragments + HX-Trigger trace.
	form := url.Values{"scenario": {"urban_acceleration"}}
	req := httptest.NewRequest(http.MethodPost, "/_pulse/input/scenario", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("HX-Request", "true")
	req.AddCookie(cookie)

	postRec := httptest.NewRecorder()
	h.ServeHTTP(postRec, req)
	if postRec.Code != http.StatusOK {
		t.Fatalf("POST scenario = %d", postRec.Code)
	}
	if !strings.Contains(postRec.Body.String(), "Urban Acceleration") {
		t.Fatalf("expected Urban Acceleration in OOB response")
	}
	if !strings.Contains(postRec.Header().Get("HX-Trigger"), "pulse:updated") {
		t.Fatalf("expected pulse:updated HX-Trigger header, got %q", postRec.Header().Get("HX-Trigger"))
	}
}

func TestCalculateProjectionScenariosAndEdgeCases(t *testing.T) {
	cases := []struct {
		name           string
		basePop        float64
		rate           float64
		migration      float64
		horizon        int
		scenario       string
		wantDoubling   string
		wantGrowing    bool
		wantHigherBase bool
	}{
		{
			name:         "baseline growth",
			basePop:      50,
			rate:         2.0,
			migration:    10,
			horizon:      30,
			scenario:     "baseline",
			wantDoubling: "yrs",
			wantGrowing:  true,
		},
		{
			name:           "urban acceleration exceeds baseline",
			basePop:        50,
			rate:           2.0,
			migration:      50,
			horizon:        30,
			scenario:       "urban_acceleration",
			wantDoubling:   "yrs",
			wantGrowing:    true,
			wantHigherBase: true,
		},
		{
			name:         "aging transition long horizon 10yr stride",
			basePop:      60,
			rate:         0.5,
			migration:    -100,
			horizon:      60,
			scenario:     "aging_transition",
			wantDoubling: "Contracting",
			wantGrowing:  false,
		},
		{
			name:         "stabilizing near zero growth",
			basePop:      40,
			rate:         0.05,
			migration:    0,
			horizon:      20,
			scenario:     "baseline",
			wantDoubling: "Stabilizing",
			wantGrowing:  true,
		},
		{
			name:         "unknown scenario falls back to baseline",
			basePop:      10,
			rate:         1.5,
			migration:    0,
			horizon:      10,
			scenario:     "unknown_scenario",
			wantDoubling: "yrs",
			wantGrowing:  true,
		},
		{
			name:         "extreme contraction clamps cleanly above 0.1M floor",
			basePop:      1.0,
			rate:         -3.0,
			migration:    -500,
			horizon:      50,
			scenario:     "aging_transition",
			wantDoubling: "Contracting",
			wantGrowing:  false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			res := CalculateProjection(tc.basePop, tc.rate, tc.migration, tc.horizon, tc.scenario)
			if len(res.Series) != tc.horizon+1 {
				t.Fatalf("len(Series) = %d, want %d", len(res.Series), tc.horizon+1)
			}
			if !strings.Contains(res.KPIs.DoublingLabel, tc.wantDoubling) {
				t.Fatalf("DoublingLabel = %q, want substring %q", res.KPIs.DoublingLabel, tc.wantDoubling)
			}
			if res.KPIs.IsGrowing != tc.wantGrowing {
				t.Fatalf("IsGrowing = %v, want %v", res.KPIs.IsGrowing, tc.wantGrowing)
			}
			if tc.wantHigherBase && res.Insight.DeltaVsBaseM <= 0 {
				t.Fatalf("expected positive delta vs baseline, got %v", res.Insight.DeltaVsBaseM)
			}
			if !strings.Contains(string(res.Chart.SVG), "<svg") || !strings.Contains(string(res.Chart.SVG), "polyline") {
				t.Fatalf("expected valid SVG polyline chart")
			}
			// Verify no population value drops below 0.1M floor.
			for _, pt := range res.Series {
				if pt.PopulationM < 0.1 {
					t.Fatalf("population dropped below floor: %v", pt.PopulationM)
				}
			}
		})
	}
}

func TestBuildAppDevMode(t *testing.T) {
	a, err := buildApp(true)
	if err != nil {
		t.Fatalf("buildApp(true): %v", err)
	}
	defer a.Close()

	rec := httptest.NewRecorder()
	a.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "/_pulse/dev/reload") {
		t.Fatalf("expected dev reload script in dev mode HTML: status=%d", rec.Code)
	}
}
