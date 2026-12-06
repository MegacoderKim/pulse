// Package demo implements an Interactive Regional Revenue & Growth Map
// showcasing Pulse's JS-Island OOB bridge pattern: vendored Leaflet 1.9.4 +
// OpenStreetMap / CARTO Dark tiles paired with a server-side reactive Go DAG,
// scenario sliders, selective drill-down invalidation, and strict nonce CSP.
package demo

import (
	"embed"
	"encoding/json"
	"fmt"
	"html/template"
	"io/fs"
	"math"
	"net/http"
	"sort"
	"strings"

	"github.com/MegacoderKim/pulse/app"
	"github.com/MegacoderKim/pulse/charts"
	"github.com/MegacoderKim/pulse/examples/internal/demokit"
	"github.com/MegacoderKim/pulse/reactive"
	"github.com/MegacoderKim/pulse/security"
)

//go:embed templates/*
var embeddedTemplates embed.FS

//go:embed assets/*
var embeddedAssets embed.FS

// Demo returns the gallery metadata and constructor for Regional Revenue & Growth Map.
func Demo() demokit.Demo {
	return demokit.Demo{
		Slug:        "regional-revenue-map",
		Title:       "Regional Revenue & Growth Map",
		Category:    demokit.CategoryAnalytics,
		Tagline:     "Interactive vendored Leaflet + OpenStreetMap pan/zoom map bridged to a reactive Go scenario model.",
		Description: "Explore 14 global revenue markets on a live OpenStreetMap pan/zoom map with Light/Dark theming: drag growth and pricing scenario sliders to resize bubbles in place without recreating the map, switch regions to smoothly flyTo bounds, and click any bubble for selective OOB drill-down KPIs.",
		DefaultPort: 8126,
		Badges:      []string{"Leaflet 1.9.4", "OpenStreetMap", "Island OOB Bridge", "charts.Donut", "BookmarkURL"},
		SourcePath:  "examples/regional-revenue-map",
		Build:       Build,
	}
}

type marketSeed struct {
	ID              string
	City            string
	Country         string
	Region          string
	Lat             float64
	Lng             float64
	BaseARRM        float64 // Current ARR in $M
	BaseGrowthPct   float64 // Baseline YoY growth %
	Customers       int
	BaseNRRPct      float64 // Baseline Net Revenue Retention %
	EnterpriseShare int     // % Enterprise mix
	SalesReps       int
}

var globalMarkets = []marketSeed{
	{ID: "sf", City: "San Francisco", Country: "United States", Region: "Americas", Lat: 37.7749, Lng: -122.4194, BaseARRM: 14.8, BaseGrowthPct: 24.0, Customers: 182, BaseNRRPct: 118.0, EnterpriseShare: 68, SalesReps: 19},
	{ID: "nyc", City: "New York", Country: "United States", Region: "Americas", Lat: 40.7128, Lng: -74.0060, BaseARRM: 12.6, BaseGrowthPct: 21.0, Customers: 164, BaseNRRPct: 116.0, EnterpriseShare: 72, SalesReps: 17},
	{ID: "toronto", City: "Toronto", Country: "Canada", Region: "Americas", Lat: 43.6532, Lng: -79.3832, BaseARRM: 4.9, BaseGrowthPct: 19.5, Customers: 78, BaseNRRPct: 112.0, EnterpriseShare: 54, SalesReps: 8},
	{ID: "saopaulo", City: "São Paulo", Country: "Brazil", Region: "Americas", Lat: -23.5505, Lng: -46.6333, BaseARRM: 3.8, BaseGrowthPct: 33.0, Customers: 94, BaseNRRPct: 114.0, EnterpriseShare: 41, SalesReps: 9},

	{ID: "london", City: "London", Country: "United Kingdom", Region: "EMEA", Lat: 51.5072, Lng: -0.1276, BaseARRM: 11.4, BaseGrowthPct: 22.5, Customers: 149, BaseNRRPct: 117.0, EnterpriseShare: 66, SalesReps: 15},
	{ID: "berlin", City: "Berlin", Country: "Germany", Region: "EMEA", Lat: 52.5200, Lng: 13.4050, BaseARRM: 7.2, BaseGrowthPct: 26.0, Customers: 108, BaseNRRPct: 115.0, EnterpriseShare: 58, SalesReps: 11},
	{ID: "paris", City: "Paris", Country: "France", Region: "EMEA", Lat: 48.8566, Lng: 2.3522, BaseARRM: 5.6, BaseGrowthPct: 18.0, Customers: 85, BaseNRRPct: 111.0, EnterpriseShare: 55, SalesReps: 9},
	{ID: "stockholm", City: "Stockholm", Country: "Sweden", Region: "EMEA", Lat: 59.3293, Lng: 18.0686, BaseARRM: 3.4, BaseGrowthPct: 29.0, Customers: 62, BaseNRRPct: 119.0, EnterpriseShare: 61, SalesReps: 6},

	{ID: "nairobi", City: "Nairobi", Country: "Kenya", Region: "Africa", Lat: -1.2921, Lng: 36.8219, BaseARRM: 2.9, BaseGrowthPct: 44.0, Customers: 74, BaseNRRPct: 121.0, EnterpriseShare: 46, SalesReps: 7},
	{ID: "lagos", City: "Lagos", Country: "Nigeria", Region: "Africa", Lat: 6.5244, Lng: 3.3792, BaseARRM: 3.5, BaseGrowthPct: 41.0, Customers: 88, BaseNRRPct: 119.0, EnterpriseShare: 44, SalesReps: 8},
	{ID: "capetown", City: "Cape Town", Country: "South Africa", Region: "Africa", Lat: -33.9249, Lng: 18.4241, BaseARRM: 2.6, BaseGrowthPct: 31.0, Customers: 58, BaseNRRPct: 115.0, EnterpriseShare: 52, SalesReps: 6},

	{ID: "singapore", City: "Singapore", Country: "Singapore", Region: "APAC", Lat: 1.3521, Lng: 103.8198, BaseARRM: 8.1, BaseGrowthPct: 32.0, Customers: 116, BaseNRRPct: 120.0, EnterpriseShare: 64, SalesReps: 12},
	{ID: "tokyo", City: "Tokyo", Country: "Japan", Region: "APAC", Lat: 35.6762, Lng: 139.6503, BaseARRM: 6.8, BaseGrowthPct: 23.0, Customers: 91, BaseNRRPct: 116.0, EnterpriseShare: 70, SalesReps: 10},
	{ID: "sydney", City: "Sydney", Country: "Australia", Region: "APAC", Lat: -33.8688, Lng: 151.2093, BaseARRM: 4.5, BaseGrowthPct: 25.5, Customers: 73, BaseNRRPct: 114.0, EnterpriseShare: 56, SalesReps: 7},
}

var regionColors = map[string]string{
	"Americas": "#4f46e5",
	"EMEA":     "#0d9488",
	"Africa":   "#d97706",
	"APAC":     "#e11d48",
}

type marketProjection struct {
	ID              string  `json:"id"`
	City            string  `json:"city"`
	Country         string  `json:"country"`
	Region          string  `json:"region"`
	Lat             float64 `json:"lat"`
	Lng             float64 `json:"lng"`
	BaseARRM        float64 `json:"base_arr_m"`
	ProjectedARRM   float64 `json:"projected_arr_m"`
	NetNewARRM      float64 `json:"net_new_arr_m"`
	YoYGrowthPct    float64 `json:"yoy_growth_pct"`
	NRRPct          float64 `json:"nrr_pct"`
	Customers       int     `json:"customers"`
	EnterpriseShare int     `json:"enterprise_share"`
	SalesReps       int     `json:"sales_reps"`
	ARRPerRepK      float64 `json:"arr_per_rep_k"`
	Radius          float64 `json:"radius"`
	Color           string  `json:"color"`
}

type quarterBar struct {
	Label  string
	ARRM   float64
	PctBar int
}

type scenarioModel struct {
	Region          string
	Metric          string
	MetricLabel     string
	GrowthBoost     float64
	PriceLift       float64
	MinARR          float64
	Markets         []marketProjection
	TotalBaseARRM   float64
	TotalProjARRM   float64
	TotalNetNewARRM float64
	WeightedGrowth  float64
	WeightedNRR     float64
	TotalCustomers  int
	ActiveCount     int
	TotalMarkets    int
	DonutSVG        template.HTML
	BasePath        string
}

type mapPayloadInputs struct {
	Region      string  `json:"region"`
	Metric      string  `json:"metric"`
	GrowthBoost float64 `json:"growth_boost"`
	PriceLift   float64 `json:"price_lift"`
	MinARR      float64 `json:"min_arr"`
}

type mapBridgePayload struct {
	Region         string             `json:"region"`
	Metric         string             `json:"metric"`
	MetricLabel    string             `json:"metric_label"`
	SelectedMarket string             `json:"selected_market"`
	Inputs         mapPayloadInputs   `json:"inputs"`
	Markers        []marketProjection `json:"markers"`
}

type mapPayloadView struct {
	PayloadJSON string
}

type drilldownView struct {
	HasSelection bool
	Selected     marketProjection
	Quarters     []quarterBar
	TopMarket    marketProjection
	HasTop       bool
	ActiveCount  int
	Region       string
	TotalProjM   float64
	TotalNetNewM float64
	BasePath     string
}

// Build constructs the Regional Revenue & Growth Map Pulse application.
func Build(opts demokit.Options) (*demokit.Instance, error) {
	sub, err := fs.Sub(embeddedTemplates, "templates")
	if err != nil {
		return nil, err
	}
	renderer, err := demokit.NewRenderer(sub, opts.DevMode, nil)
	if err != nil {
		return nil, err
	}

	basePath := demokit.NormalizeBasePath(opts.BasePath)

	// Keep strict nonce-based script-src while explicitly allowing OpenStreetMap
	// raster map tiles in img-src (Dark Mode styles .leaflet-tile-pane via CSS).
	headersCfg := security.DefaultHeadersConfig()
	headersCfg.CustomCSP = "default-src 'self'; script-src 'self' 'nonce-{NONCE}'; style-src 'self' 'unsafe-inline'; img-src 'self' data: https://tile.openstreetmap.org; font-src 'self'; connect-src 'self'; object-src 'none'; base-uri 'self'; form-action 'self'; frame-ancestors 'none'"

	a := app.New(app.Config{
		Name:            "Regional Revenue & Growth Map",
		Version:         "0.6.0",
		Description:     "Interactive vendored Leaflet + OpenStreetMap revenue map wired to Pulse's reactive DAG and selective OOB drill-down.",
		BasePath:        basePath,
		Renderer:        renderer,
		CookieCodec:     demokit.CookieCodec("regional-revenue-map", basePath),
		SecurityHeaders: &headersCfg,
		DevMode:         opts.DevMode,
		EnableManifest:  true,
		BookmarkURL:     true,
	})

	// Serve vendored Leaflet 1.9.4 JS & CSS directly from the embedded binary
	// using a strict filename allowlist (zero external JS/CSS CDNs).
	a.HandlePublic("GET", "/assets/{file}", "Serve vendored Leaflet 1.9.4 static assets", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var embedPath, contentType string
		switch r.PathValue("file") {
		case "leaflet.js":
			embedPath = "assets/leaflet.js"
			contentType = "application/javascript; charset=utf-8"
		case "leaflet.css":
			embedPath = "assets/leaflet.css"
			contentType = "text/css; charset=utf-8"
		default:
			http.NotFound(w, r)
			return
		}
		data, readErr := embeddedAssets.ReadFile(embedPath)
		if readErr != nil {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", contentType)
		w.Header().Set("Cache-Control", "public, max-age=86400")
		_, _ = w.Write(data)
	}))

	marketIDs := make([]string, 0, len(globalMarkets)+1)
	marketIDs = append(marketIDs, "all")
	for _, m := range globalMarkets {
		marketIDs = append(marketIDs, m.ID)
	}

	regionIn := app.SelectInput("region", "Region Focus", "all", []string{"all", "Americas", "EMEA", "Africa", "APAC"})
	metricIn := app.SelectInput("metric", "Bubble Sizing Metric", "projected_arr", []string{"projected_arr", "yoy_growth", "net_new_arr"})
	growthIn := app.FloatInput("growth_boost", "Scenario Growth Boost (%)", 8.0, app.FloatRange(-15, 40), app.FloatStep(1))
	priceIn := app.FloatInput("price_lift", "Pricing & NRR Lift (%)", 5.0, app.FloatRange(-10, 25), app.FloatStep(1))
	minARRIn := app.FloatInput("min_arr", "Min Projected ARR ($M)", 0.0, app.FloatRange(0, 15), app.FloatStep(0.5))
	selectedIn := app.SelectInput("selected_market", "Selected Market", "all", marketIDs)

	a.RegisterInputs(regionIn, metricIn, growthIn, priceIn, minARRIn, selectedIn)
	a.RegisterComputed("scenario_model", "region", "metric", "growth_boost", "price_lift", "min_arr")
	a.RegisterComputed("drilldown_model", "scenario_model", "selected_market")
	a.RegisterOutputs(
		app.OutputDef{ID: "map_kpis", TargetID: "map_kpis", Template: "map_kpis", Deps: []string{"scenario_model"}},
		app.OutputDef{ID: "map_payload", TargetID: "map_payload", Template: "map_payload", Deps: []string{"scenario_model", "selected_market"}},
		app.OutputDef{ID: "market_drilldown", TargetID: "market_drilldown", Template: "market_drilldown", Deps: []string{"drilldown_model"}},
		app.OutputDef{ID: "regional_mix", TargetID: "regional_mix", Template: "regional_mix", Deps: []string{"scenario_model"}},
	)

	a.OnSession(func(rt *app.Runtime) {
		regionSig := app.Bind(rt, regionIn)
		metricSig := app.Bind(rt, metricIn)
		growthSig := app.Bind(rt, growthIn)
		priceSig := app.Bind(rt, priceIn)
		minARRSig := app.Bind(rt, minARRIn)
		selectedSig := app.Bind(rt, selectedIn)

		scenario := reactive.NewComputed(rt.Graph, "scenario_model", func(r *reactive.ReadCtx) (scenarioModel, error) {
			return computeScenario(
				regionSig.Get(r),
				metricSig.Get(r),
				growthSig.Get(r),
				priceSig.Get(r),
				minARRSig.Get(r),
				basePath,
			), nil
		})

		drilldown := reactive.NewComputed(rt.Graph, "drilldown_model", func(r *reactive.ReadCtx) (drilldownView, error) {
			sc, err := scenario.Get(r)
			if err != nil {
				return drilldownView{}, err
			}
			return buildDrilldown(sc, selectedSig.Get(r)), nil
		})

		rt.Output("map_kpis", "map_kpis", func(r *reactive.ReadCtx) (any, error) {
			return scenario.Get(r)
		}, app.WithDeps("scenario_model"))

		rt.Output("map_payload", "map_payload", func(r *reactive.ReadCtx) (any, error) {
			sc, err := scenario.Get(r)
			if err != nil {
				return nil, err
			}
			sel := selectedSig.Get(r)
			payload := mapBridgePayload{
				Region:         sc.Region,
				Metric:         sc.Metric,
				MetricLabel:    sc.MetricLabel,
				SelectedMarket: sel,
				Inputs: mapPayloadInputs{
					Region:      sc.Region,
					Metric:      sc.Metric,
					GrowthBoost: sc.GrowthBoost,
					PriceLift:   sc.PriceLift,
					MinARR:      sc.MinARR,
				},
				Markers: sc.Markets,
			}
			raw, err := json.Marshal(payload)
			if err != nil {
				return nil, err
			}
			return mapPayloadView{PayloadJSON: string(raw)}, nil
		}, app.WithDeps("scenario_model"), app.WithInputDeps(selectedIn))

		rt.Output("market_drilldown", "market_drilldown", func(r *reactive.ReadCtx) (any, error) {
			return drilldown.Get(r)
		}, app.WithDeps("drilldown_model"))

		rt.Output("regional_mix", "regional_mix", func(r *reactive.ReadCtx) (any, error) {
			return scenario.Get(r)
		}, app.WithDeps("scenario_model"))
	})

	a.RegisterAction(app.ActionDef{
		Name:        "apply_preset",
		Description: "Apply a predefined executive revenue growth scenario preset",
		Handler: func(ac *app.ActionContext) error {
			preset := strings.ToLower(strings.TrimSpace(ac.Params.Get("preset")))
			var growth, price, minARR float64
			var label string
			switch preset {
			case "conservative":
				growth, price, minARR = -5.0, 0.0, 0.0
				label = "Conservative Plan (-5% growth, 0% pricing lift)"
			case "base":
				growth, price, minARR = 8.0, 5.0, 0.0
				label = "Base Operating Plan (+8% growth, +5% pricing lift)"
			case "hypergrowth":
				growth, price, minARR = 24.0, 12.0, 0.0
				label = "Hypergrowth Expansion (+24% growth, +12% pricing lift)"
			default:
				return fmt.Errorf("unknown scenario preset %q", preset)
			}
			app.Bind(ac.Runtime, growthIn).Set(growth)
			app.Bind(ac.Runtime, priceIn).Set(price)
			app.Bind(ac.Runtime, minARRIn).Set(minARR)
			ac.Refresh("map_kpis", "map_payload", "market_drilldown", "regional_mix")
			ac.Toast("is-info", "Applied "+label)
			return nil
		},
	})

	return &demokit.Instance{App: a}, nil
}

func metricDisplayLabel(metric string) string {
	switch metric {
	case "yoy_growth":
		return "YoY Growth (%)"
	case "net_new_arr":
		return "Net-New ARR ($M)"
	default:
		return "Projected ARR ($M)"
	}
}

func computeScenario(region, metric string, growthBoost, priceLift, minARR float64, basePath string) scenarioModel {
	regionTotals := map[string]float64{
		"Americas": 0,
		"EMEA":     0,
		"Africa":   0,
		"APAC":     0,
	}

	var projected []marketProjection
	var totalBase, totalProj, totalNetNew, weightedNRRSum float64
	var totalCustomers int

	for _, m := range globalMarkets {
		if region != "all" && m.Region != region {
			continue
		}
		effGrowth := math.Max(-20.0, m.BaseGrowthPct+growthBoost)
		effNRR := math.Max(85.0, m.BaseNRRPct+priceLift*0.8)
		projARR := m.BaseARRM * (1.0 + effGrowth/100.0) * (1.0 + priceLift/100.0)
		projARR = math.Round(projARR*100) / 100
		if projARR < minARR {
			continue
		}
		netNew := math.Round((projARR-m.BaseARRM)*100) / 100
		arrPerRepK := math.Round((projARR*1000.0/float64(m.SalesReps))*10) / 10

		mp := marketProjection{
			ID:              m.ID,
			City:            m.City,
			Country:         m.Country,
			Region:          m.Region,
			Lat:             m.Lat,
			Lng:             m.Lng,
			BaseARRM:        m.BaseARRM,
			ProjectedARRM:   projARR,
			NetNewARRM:      netNew,
			YoYGrowthPct:    math.Round(effGrowth*10) / 10,
			NRRPct:          math.Round(effNRR*10) / 10,
			Customers:       m.Customers,
			EnterpriseShare: m.EnterpriseShare,
			SalesReps:       m.SalesReps,
			ARRPerRepK:      arrPerRepK,
			Radius:          computeBubbleRadius(metric, projARR, effGrowth, netNew),
			Color:           regionColors[m.Region],
		}
		projected = append(projected, mp)
		regionTotals[m.Region] += projARR
		totalBase += m.BaseARRM
		totalProj += projARR
		totalNetNew += netNew
		weightedNRRSum += effNRR * m.BaseARRM
		totalCustomers += m.Customers
	}

	sort.Slice(projected, func(i, j int) bool {
		switch metric {
		case "yoy_growth":
			return projected[i].YoYGrowthPct > projected[j].YoYGrowthPct
		case "net_new_arr":
			return projected[i].NetNewARRM > projected[j].NetNewARRM
		default:
			return projected[i].ProjectedARRM > projected[j].ProjectedARRM
		}
	})

	var weightedGrowth, weightedNRR float64
	if totalBase > 0 {
		weightedGrowth = ((totalProj - totalBase) / totalBase) * 100.0
		weightedNRR = weightedNRRSum / totalBase
	}

	var donutSlices []charts.DonutSlice
	for _, rName := range []string{"Americas", "EMEA", "APAC", "Africa"} {
		if regionTotals[rName] > 0 {
			donutSlices = append(donutSlices, charts.DonutSlice{
				Label: rName,
				Value: math.Round(regionTotals[rName]*100) / 100,
				Color: regionColors[rName],
			})
		}
	}
	donutSVG := charts.Donut(donutSlices, "Projected ARR", fmt.Sprintf("$%.1fM", totalProj))

	return scenarioModel{
		Region:          region,
		Metric:          metric,
		MetricLabel:     metricDisplayLabel(metric),
		GrowthBoost:     growthBoost,
		PriceLift:       priceLift,
		MinARR:          minARR,
		Markets:         projected,
		TotalBaseARRM:   math.Round(totalBase*100) / 100,
		TotalProjARRM:   math.Round(totalProj*100) / 100,
		TotalNetNewARRM: math.Round(totalNetNew*100) / 100,
		WeightedGrowth:  math.Round(weightedGrowth*10) / 10,
		WeightedNRR:     math.Round(weightedNRR*10) / 10,
		TotalCustomers:  totalCustomers,
		ActiveCount:     len(projected),
		TotalMarkets:    len(globalMarkets),
		DonutSVG:        donutSVG,
		BasePath:        basePath,
	}
}

func computeBubbleRadius(metric string, projARR, yoyGrowth, netNew float64) float64 {
	var r float64
	switch metric {
	case "yoy_growth":
		r = 8.0 + math.Max(0, yoyGrowth)*0.45
	case "net_new_arr":
		r = 8.0 + math.Sqrt(math.Max(0, netNew))*9.0
	default:
		r = 7.0 + math.Sqrt(math.Max(0, projARR))*5.2
	}
	if r < 8 {
		r = 8
	}
	if r > 32 {
		r = 32
	}
	return math.Round(r*10) / 10
}

func buildDrilldown(sc scenarioModel, selectedID string) drilldownView {
	dv := drilldownView{
		ActiveCount:  sc.ActiveCount,
		Region:       sc.Region,
		TotalProjM:   sc.TotalProjARRM,
		TotalNetNewM: sc.TotalNetNewARRM,
		BasePath:     sc.BasePath,
	}
	if len(sc.Markets) > 0 {
		dv.TopMarket = sc.Markets[0]
		dv.HasTop = true
	}
	if selectedID == "" || selectedID == "all" {
		return dv
	}
	for _, m := range sc.Markets {
		if m.ID == selectedID {
			dv.HasSelection = true
			dv.Selected = m
			// Build a 4-quarter linear ramp from BaseARRM -> ProjectedARRM.
			qVals := make([]float64, 4)
			maxVal := 0.01
			for i := 0; i < 4; i++ {
				frac := float64(i+1) / 4.0
				v := m.BaseARRM + (m.ProjectedARRM-m.BaseARRM)*frac
				if v < 0 {
					v = 0
				}
				v = math.Round(v*100) / 100
				qVals[i] = v
				if v > maxVal {
					maxVal = v
				}
			}
			labels := []string{"Q1", "Q2", "Q3", "Q4"}
			dv.Quarters = make([]quarterBar, 4)
			for i := 0; i < 4; i++ {
				pct := int(math.Round((qVals[i] / maxVal) * 100))
				if pct < 8 {
					pct = 8
				}
				dv.Quarters[i] = quarterBar{
					Label:  labels[i],
					ARRM:   qVals[i],
					PctBar: pct,
				}
			}
			break
		}
	}
	return dv
}
