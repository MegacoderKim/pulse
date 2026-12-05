package demo

import (
	"context"
	"encoding/json"
	"html"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/MegacoderKim/pulse/examples/internal/demokit"
)

func TestRegionalRevenueMapAssetsAndStrictCSP(t *testing.T) {
	inst, err := Build(demokit.Options{BasePath: "/demos/regional-revenue-map"})
	if err != nil {
		t.Fatalf("Build failed: %v", err)
	}
	defer func() { _ = inst.Shutdown() }()
	h := demokit.MountHandler("/demos/regional-revenue-map", inst.HTTPHandler())

	// 1. Initial GET renders page, vendored Leaflet links, map canvas, and strict CSP.
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/demos/regional-revenue-map/", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET / expected 200, got %d: %s", rec.Code, rec.Body.String())
	}
	body := rec.Body.String()
	for _, want := range []string{
		`/demos/regional-revenue-map/assets/leaflet.css`,
		`/demos/regional-revenue-map/assets/leaflet.js`,
		`id="revenue-map-canvas"`,
		`id="map_payload"`,
		`San Francisco`,
		`Nairobi`,
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("initial page missing %q", want)
		}
	}
	if strings.Contains(body, "onclick=") || strings.Contains(body, "oninput=") || strings.Contains(body, "onchange=") {
		t.Fatalf("rendered HTML must not contain inline JS event handlers")
	}

	csp := rec.Header().Get("Content-Security-Policy")
	for _, want := range []string{
		"script-src 'self' 'nonce-",
		"https://tile.openstreetmap.org",
	} {
		if !strings.Contains(csp, want) {
			t.Fatalf("CSP missing %q; got %q", want, csp)
		}
	}
	if strings.Contains(csp, "unsafe-eval") {
		t.Fatalf("CSP must not allow unsafe-eval: %q", csp)
	}

	// 2. Vendored Leaflet JS & CSS are served cleanly from the binary.
	for _, tc := range []struct {
		file     string
		wantType string
	}{
		{"leaflet.js", "application/javascript"},
		{"leaflet.css", "text/css"},
	} {
		assetRec := httptest.NewRecorder()
		h.ServeHTTP(assetRec, httptest.NewRequest(http.MethodGet, "/demos/regional-revenue-map/assets/"+tc.file, nil))
		if assetRec.Code != http.StatusOK {
			t.Fatalf("GET %s expected 200, got %d", tc.file, assetRec.Code)
		}
		if !strings.Contains(assetRec.Header().Get("Content-Type"), tc.wantType) {
			t.Fatalf("GET %s expected Content-Type containing %q, got %q", tc.file, tc.wantType, assetRec.Header().Get("Content-Type"))
		}
		if assetRec.Body.Len() < 1024 {
			t.Fatalf("GET %s unexpectedly small (%d bytes)", tc.file, assetRec.Body.Len())
		}
	}

	// 3. Unknown or non-allowlisted asset paths return 404.
	for _, bad := range []string{"LICENSE.leaflet", "unknown.js", "..%2Fdemo.go"} {
		badRec := httptest.NewRecorder()
		h.ServeHTTP(badRec, httptest.NewRequest(http.MethodGet, "/demos/regional-revenue-map/assets/"+bad, nil))
		if badRec.Code != http.StatusNotFound {
			t.Fatalf("GET %s expected 404, got %d", bad, badRec.Code)
		}
	}
}

func TestRegionalRevenueMapReactiveScenariosAndSelectiveDrilldown(t *testing.T) {
	inst, err := Build(demokit.Options{BasePath: "/demos/regional-revenue-map"})
	if err != nil {
		t.Fatalf("Build failed: %v", err)
	}
	defer func() { _ = inst.Shutdown() }()

	ts, err := inst.App.NewTestSession(context.Background())
	if err != nil {
		t.Fatalf("NewTestSession failed: %v", err)
	}

	// 1. Filter to Africa: 3 markets (Nairobi, Lagos, Cape Town) in map_payload JSON.
	resRegion, err := ts.SetInput(context.Background(), "region", "Africa")
	if err != nil {
		t.Fatalf("SetInput region failed: %v", err)
	}
	payload := extractMapPayload(t, resRegion.Fragments["map_payload"])
	if payload.Region != "Africa" {
		t.Fatalf("expected payload region Africa, got %q", payload.Region)
	}
	if len(payload.Markers) != 3 {
		t.Fatalf("expected 3 Africa markets, got %d", len(payload.Markers))
	}
	if !strings.Contains(resRegion.Fragments["map_kpis"], "3 / 14") {
		t.Fatalf("expected KPIs to show 3 / 14 active markets, got:\n%s", resRegion.Fragments["map_kpis"])
	}

	// 2. Selecting Nairobi must ONLY invalidate map_payload & market_drilldown
	//    (skipping map_kpis & regional_mix — demonstrating selective DAG updates).
	resSel, err := ts.SetInput(context.Background(), "selected_market", "nairobi")
	if err != nil {
		t.Fatalf("SetInput selected_market failed: %v", err)
	}
	if !containsString(resSel.InvalidatedOutputs, "market_drilldown") || !containsString(resSel.InvalidatedOutputs, "map_payload") {
		t.Fatalf("expected market_drilldown and map_payload invalidated, got %v", resSel.InvalidatedOutputs)
	}
	if !containsString(resSel.SkippedOutputs, "map_kpis") || !containsString(resSel.SkippedOutputs, "regional_mix") {
		t.Fatalf("expected map_kpis and regional_mix skipped on drill-down, got skipped=%v", resSel.SkippedOutputs)
	}
	if !strings.Contains(resSel.Fragments["market_drilldown"], "Nairobi, Kenya") || !strings.Contains(resSel.Fragments["market_drilldown"], "Q4") {
		t.Fatalf("expected Nairobi drill-down with quarterly ramp, got:\n%s", resSel.Fragments["market_drilldown"])
	}
	selPayload := extractMapPayload(t, resSel.Fragments["map_payload"])
	if selPayload.SelectedMarket != "nairobi" {
		t.Fatalf("expected selected_market=nairobi in map_payload, got %q", selPayload.SelectedMarket)
	}

	// 3. Raising growth_boost increases projected ARR across visible markets.
	beforeARR := selPayload.Markers[0].ProjectedARRM
	resBoost, err := ts.SetInput(context.Background(), "growth_boost", "30")
	if err != nil {
		t.Fatalf("SetInput growth_boost failed: %v", err)
	}
	boostPayload := extractMapPayload(t, resBoost.Fragments["map_payload"])
	if boostPayload.Markers[0].ProjectedARRM <= beforeARR {
		t.Fatalf("expected higher projected ARR after +30%% growth boost: before=%.2f after=%.2f", beforeARR, boostPayload.Markers[0].ProjectedARRM)
	}
}

func TestRegionalRevenueMapPresetAction(t *testing.T) {
	inst, err := Build(demokit.Options{BasePath: ""})
	if err != nil {
		t.Fatalf("Build failed: %v", err)
	}
	defer func() { _ = inst.Shutdown() }()

	h := inst.HTTPHandler()
	initRec := httptest.NewRecorder()
	h.ServeHTTP(initRec, httptest.NewRequest(http.MethodGet, "/", nil))
	cookies := initRec.Result().Cookies()

	form := url.Values{"preset": {"hypergrowth"}}
	req := httptest.NewRequest(http.MethodPost, "/_pulse/action/apply_preset", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("HX-Request", "true")
	for _, c := range cookies {
		req.AddCookie(c)
	}
	actRec := httptest.NewRecorder()
	h.ServeHTTP(actRec, req)
	if actRec.Code != http.StatusOK {
		t.Fatalf("apply_preset expected 200, got %d: %s", actRec.Code, actRec.Body.String())
	}
	body := actRec.Body.String()
	if !strings.Contains(body, "Hypergrowth Expansion") || !strings.Contains(body, `id="map_payload"`) {
		t.Fatalf("expected toast and updated map_payload after hypergrowth preset, got:\n%s", body)
	}

	// Unknown preset returns 422 toast error.
	badForm := url.Values{"preset": {"bogus"}}
	badReq := httptest.NewRequest(http.MethodPost, "/_pulse/action/apply_preset", strings.NewReader(badForm.Encode()))
	badReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	badReq.Header.Set("HX-Request", "true")
	for _, c := range cookies {
		badReq.AddCookie(c)
	}
	badRec := httptest.NewRecorder()
	h.ServeHTTP(badRec, badReq)
	if badRec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("invalid preset expected 422, got %d", badRec.Code)
	}
}

func extractMapPayload(t *testing.T, fragment string) mapBridgePayload {
	t.Helper()
	const prefix = `data-map="`
	start := strings.Index(fragment, prefix)
	if start < 0 {
		t.Fatalf("map_payload fragment missing data-map attribute:\n%s", fragment)
	}
	rest := fragment[start+len(prefix):]
	end := strings.Index(rest, `"`)
	if end < 0 {
		t.Fatalf("unterminated data-map attribute:\n%s", fragment)
	}
	rawJSON := html.UnescapeString(rest[:end])
	var payload mapBridgePayload
	if err := json.Unmarshal([]byte(rawJSON), &payload); err != nil {
		t.Fatalf("invalid map_payload JSON: %v\nraw=%s", err, rawJSON)
	}
	return payload
}

func containsString(list []string, target string) bool {
	for _, item := range list {
		if item == target {
			return true
		}
	}
	return false
}
