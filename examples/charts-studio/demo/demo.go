package demo

import (
	"embed"
	"fmt"
	"io/fs"

	"github.com/MegacoderKim/pulse/app"
	"github.com/MegacoderKim/pulse/charts"
	"github.com/MegacoderKim/pulse/examples/internal/demokit"
	"github.com/MegacoderKim/pulse/reactive"
	"github.com/MegacoderKim/pulse/render"
)

//go:embed templates/*
var embeddedTemplates embed.FS

var (
	InputTicker      = app.SelectInput("ticker", "Market Ticker", "PULSE", []string{"PULSE", "NEON", "ORBIT", "QUARTZ"})
	InputCandles     = app.IntInput("candles", "Trading Sessions", 36, app.IntRange(15, 60))
	InputSMAFast     = app.IntInput("sma_fast", "Fast SMA Window", 5, app.IntRange(2, 12))
	InputSMASlow     = app.IntInput("sma_slow", "Slow SMA Window", 14, app.IntRange(8, 30))
	InputGrowth      = app.FloatInput("growth", "Annualized Growth (%)", 14.0, app.FloatRange(-5, 30), app.FloatStep(1))
	InputUncertainty = app.FloatInput("uncertainty", "Forecast Uncertainty (%)", 18.0, app.FloatRange(5, 35), app.FloatStep(1))
	InputLoadProfile = app.SelectInput("load_profile", "Traffic Load Profile", "business_hours", []string{"business_hours", "global_24x7", "batch_night", "spike_incident"})
)

// Demo returns the gallery metadata and constructor for Charts Studio.
func Demo() demokit.Demo {
	return demokit.Demo{
		Slug:        "charts-studio",
		Title:       "Charts Studio (6 SVG Charts)",
		Category:    demokit.CategoryAnalytics,
		Tagline:     "All 6 zero-JS SVG charts across 3 disjoint reactive subgraphs with Light & Dark theming.",
		Description: "Explore every server-rendered chart in pulse/charts: OHLC Candlesticks + dual SMA + volume, probabilistic Fan Band, 7×24 latency Heatmap, OLS Bubble Scatter, MRR Waterfall bridge, and Donut ring with selective subgraph invalidation.",
		DefaultPort: 8085,
		Badges:      []string{"Candlestick", "FanBand", "Heatmap", "Scatter", "Waterfall", "Donut"},
		SourcePath:  "examples/charts-studio",
		Build:       Build,
	}
}

type ChartsStudioModule struct{}

func (m *ChartsStudioModule) Name() string { return "charts-studio" }

func (m *ChartsStudioModule) Mount(a *app.App) error {
	a.RegisterInputs(
		InputTicker, InputCandles, InputSMAFast, InputSMASlow,
		InputGrowth, InputUncertainty, InputLoadProfile,
	)

	a.OnSession(func(rt *app.Runtime) {
		ticker := app.Bind(rt, InputTicker)
		candlesIn := app.Bind(rt, InputCandles)
		smaFast := app.Bind(rt, InputSMAFast)
		smaSlow := app.Bind(rt, InputSMASlow)
		growth := app.Bind(rt, InputGrowth)
		uncert := app.Bind(rt, InputUncertainty)
		profile := app.Bind(rt, InputLoadProfile)

		marketModel := reactive.NewComputed(rt.Graph, "market_model", func(r *reactive.ReadCtx) (map[string]any, error) {
			t := ticker.Get(r)
			n := candlesIn.Get(r)
			bars, last, pct := generateCandles(t, n)
			return map[string]any{
				"Ticker": t, "Bars": bars, "Last": last, "Pct": pct, "Up": pct >= 0,
			}, nil
		})

		rt.Output("candlestick_panel", "candlestick_panel", func(r *reactive.ReadCtx) (any, error) {
			m, err := marketModel.Get(r)
			if err != nil {
				return nil, err
			}
			return map[string]any{
				"Ticker": m["Ticker"],
				"Last":   m["Last"],
				"Pct":    m["Pct"],
				"Up":     m["Up"],
				"SVG":    charts.Candlestick(m["Bars"].([]charts.Candle), smaFast.Get(r), smaSlow.Get(r)),
			}, nil
		})

		revenueModel := reactive.NewComputed(rt.Graph, "revenue_model", func(r *reactive.ReadCtx) (map[string]any, error) {
			g := growth.Get(r)
			u := uncert.Get(r)
			fan := generateForecastFan(g, u)
			wf, donut, endMRR := generateWaterfallAndDonut(g, u)
			return map[string]any{
				"FanSVG":       charts.FanBand(fan, "K"),
				"WaterfallSVG": charts.Waterfall(wf, "$"),
				"DonutSVG":     charts.Donut(donut, "Ending MRR", fmt.Sprintf("$%.0fK", endMRR)),
				"EndMRR":       endMRR,
			}, nil
		})

		rt.Output("fan_panel", "svg_panel", func(r *reactive.ReadCtx) (any, error) {
			m, err := revenueModel.Get(r)
			if err != nil {
				return nil, err
			}
			return map[string]any{
				"Title": "Probabilistic Revenue Forecast (P10–P90 Confidence Bands)",
				"Badge": fmt.Sprintf("End MRR $%.0fK", m["EndMRR"]),
				"SVG":   m["FanSVG"],
			}, nil
		})
		rt.Output("waterfall_panel", "svg_panel", func(r *reactive.ReadCtx) (any, error) {
			m, err := revenueModel.Get(r)
			if err != nil {
				return nil, err
			}
			return map[string]any{
				"Title": "Quarterly MRR Bridge Waterfall",
				"Badge": "Net Retention",
				"SVG":   m["WaterfallSVG"],
			}, nil
		})
		rt.Output("donut_panel", "svg_panel", func(r *reactive.ReadCtx) (any, error) {
			m, err := revenueModel.Get(r)
			if err != nil {
				return nil, err
			}
			return map[string]any{
				"Title": "Revenue Mix by Product Line",
				"Badge": "Donut Ring",
				"SVG":   m["DonutSVG"],
			}, nil
		})

		opsModel := reactive.NewComputed(rt.Graph, "ops_model", func(r *reactive.ReadCtx) (map[string]any, error) {
			p := profile.Get(r)
			days, hours, grid := generateLatencyHeatmap(p)
			scatter := generateScatter(p)
			return map[string]any{
				"Profile":    p,
				"HeatmapSVG": charts.Heatmap(days, hours, grid, "ms"),
				"ScatterSVG": charts.BubbleScatter(scatter, "P95 Latency (ms)", "Throughput (req/s)"),
			}, nil
		})

		rt.Output("heatmap_panel", "svg_panel", func(r *reactive.ReadCtx) (any, error) {
			m, err := opsModel.Get(r)
			if err != nil {
				return nil, err
			}
			return map[string]any{
				"Title": "7×24 Service Latency Matrix Heatmap",
				"Badge": m["Profile"],
				"SVG":   m["HeatmapSVG"],
			}, nil
		})
		rt.Output("scatter_panel", "svg_panel", func(r *reactive.ReadCtx) (any, error) {
			m, err := opsModel.Get(r)
			if err != nil {
				return nil, err
			}
			return map[string]any{
				"Title": "Service Latency vs. Throughput Bubble Scatter (OLS Trend)",
				"Badge": "28 services",
				"SVG":   m["ScatterSVG"],
			}, nil
		})

		rt.Output("val_candles", "val_badge", func(r *reactive.ReadCtx) (any, error) {
			return fmt.Sprintf("%d bars", candlesIn.Get(r)), nil
		})
		rt.Output("val_sma_fast", "val_badge", func(r *reactive.ReadCtx) (any, error) {
			return fmt.Sprintf("%d-bar", smaFast.Get(r)), nil
		})
		rt.Output("val_sma_slow", "val_badge", func(r *reactive.ReadCtx) (any, error) {
			return fmt.Sprintf("%d-bar", smaSlow.Get(r)), nil
		})
		rt.Output("val_growth", "val_badge", func(r *reactive.ReadCtx) (any, error) {
			return fmt.Sprintf("%.0f%%", growth.Get(r)), nil
		})
		rt.Output("val_uncertainty", "val_badge", func(r *reactive.ReadCtx) (any, error) {
			return fmt.Sprintf("±%.0f%%", uncert.Get(r)), nil
		})
	})
	return nil
}

// BuildApp constructs the Charts Studio Pulse application.
func BuildApp(opts demokit.Options) (*app.App, error) {
	sub, err := fs.Sub(embeddedTemplates, "templates")
	if err != nil {
		return nil, err
	}
	renderer, err := render.NewTemplateRenderer(render.Config{FS: sub, Reload: opts.DevMode})
	if err != nil {
		return nil, err
	}

	basePath := demokit.NormalizeBasePath(opts.BasePath)
	a := app.New(app.Config{
		Name:           "Pulse — Charts Studio",
		Version:        "0.7.0",
		Description:    "6 complex zero-JS server-rendered SVG charts (Candlestick+SMA+Volume, Forecast Fan Band, 7x24 Heatmap, OLS Bubble Scatter, Waterfall Bridge, Donut) with full Light/Dark theming and selective HTMX OOB invalidation.",
		BasePath:       basePath,
		Renderer:       renderer,
		CookieCodec:    demokit.CookieCodec("charts-studio", basePath),
		DevMode:        opts.DevMode,
		EnableManifest: true,
		BookmarkURL:    true,
	})
	if err := a.Mount(&ChartsStudioModule{}); err != nil {
		return nil, err
	}
	return a, nil
}

// Build returns a demokit.Instance for Gallery Hub mounting.
func Build(opts demokit.Options) (*demokit.Instance, error) {
	a, err := BuildApp(opts)
	if err != nil {
		return nil, err
	}
	return &demokit.Instance{App: a}, nil
}
