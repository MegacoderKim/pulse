// Package demo implements an Interactive Statistical A/B Experiment &
// Sample-Size Simulator computing two-proportion Z-test sample sizes, required
// experiment duration, cumulative revenue lift uncertainty bands via
// charts.FanBand, and conversion share breakdown via charts.Donut.
package demo

import (
	"embed"
	"fmt"
	"html/template"
	"io/fs"
	"math"

	"github.com/MegacoderKim/pulse/app"
	"github.com/MegacoderKim/pulse/charts"
	"github.com/MegacoderKim/pulse/examples/internal/demokit"
	"github.com/MegacoderKim/pulse/reactive"
)

//go:embed templates/*
var embeddedTemplates embed.FS

// Demo returns the gallery metadata and constructor for A/B Experiment Simulator.
func Demo() demokit.Demo {
	return demokit.Demo{
		Slug:        "ab-test-simulator",
		Title:       "A/B Experiment & Power Simulator",
		Category:    demokit.CategoryAnalytics,
		Tagline:     "Statistical sample-size calculator with charts.FanBand lift forecast and charts.Donut breakdown.",
		Description: "Design statistically sound experiments entirely in Go: tune traffic, baseline conversion, minimum detectable lift, confidence level, and AOV to compute sample size, runtime days, and a 12-week cumulative revenue uncertainty fan.",
		DefaultPort: 8125,
		Badges:      []string{"Statistics", "charts.FanBand", "charts.Donut", "BookmarkURL"},
		SourcePath:  "examples/ab-test-simulator",
		Build:       Build,
	}
}

type abModel struct {
	SamplePerVariant int
	TotalSample      int
	DaysRequired     int
	BaselinePct      float64
	VariantPct       float64
	MonthlyLiftRev   float64
	AnnualLiftRev    float64
	Confidence       string
	FanSVG           template.HTML
	DonutSVG         template.HTML
}

// Build constructs the A/B Experiment & Power Simulator Pulse application.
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
	a := app.New(app.Config{
		Name:           "A/B Experiment & Power Simulator",
		Version:        "0.6.0",
		Description:    "Two-proportion sample-size calculator with FanBand revenue projection and Donut chart.",
		BasePath:       basePath,
		Renderer:       renderer,
		CookieCodec:    demokit.CookieCodec("ab-test-simulator", basePath),
		DevMode:        opts.DevMode,
		EnableManifest: true,
		BookmarkURL:    true,
	})

	visitorsIn := app.IntInput("daily_visitors", "Daily Eligible Visitors", 18000, app.IntRange(500, 250000))
	baseConvIn := app.FloatInput("baseline_conv", "Baseline Conversion (%)", 3.2, app.FloatRange(0.5, 30.0), app.FloatStep(0.1))
	mdeIn := app.FloatInput("mde_rel", "Min Detectable Relative Lift (%)", 10.0, app.FloatRange(2.0, 50.0), app.FloatStep(0.5))
	confIn := app.SelectInput("confidence", "Confidence Level", "95", []string{"90", "95", "99"})
	aovIn := app.FloatInput("avg_order", "Average Order Value ($)", 85.0, app.FloatRange(10, 1000), app.FloatStep(5))

	a.RegisterInputs(visitorsIn, baseConvIn, mdeIn, confIn, aovIn)
	a.RegisterComputed("ab_model", "daily_visitors", "baseline_conv", "mde_rel", "confidence", "avg_order")
	a.RegisterOutputs(
		app.OutputDef{ID: "ab_kpis", TargetID: "ab_kpis", Template: "ab_kpis", Deps: []string{"ab_model"}},
		app.OutputDef{ID: "ab_fan", TargetID: "ab_fan", Template: "ab_fan", Deps: []string{"ab_model"}},
		app.OutputDef{ID: "ab_donut", TargetID: "ab_donut", Template: "ab_donut", Deps: []string{"ab_model"}},
	)

	a.OnSession(func(rt *app.Runtime) {
		vis := app.Bind(rt, visitorsIn)
		base := app.Bind(rt, baseConvIn)
		mde := app.Bind(rt, mdeIn)
		conf := app.Bind(rt, confIn)
		aov := app.Bind(rt, aovIn)

		model := reactive.NewComputed(rt.Graph, "ab_model", func(r *reactive.ReadCtx) (abModel, error) {
			return simulateAB(vis.Get(r), base.Get(r), mde.Get(r), conf.Get(r), aov.Get(r)), nil
		})

		rt.Output("ab_kpis", "ab_kpis", func(r *reactive.ReadCtx) (any, error) {
			return model.Get(r)
		}, app.WithDeps("ab_model"))

		rt.Output("ab_fan", "ab_fan", func(r *reactive.ReadCtx) (any, error) {
			return model.Get(r)
		}, app.WithDeps("ab_model"))

		rt.Output("ab_donut", "ab_donut", func(r *reactive.ReadCtx) (any, error) {
			return model.Get(r)
		}, app.WithDeps("ab_model"))
	})

	return &demokit.Instance{App: a}, nil
}

func simulateAB(dailyVisitors int, baselinePct, mdeRelPct float64, confLevel string, aov float64) abModel {
	zAlpha := 1.959964 // 95% two-sided
	switch confLevel {
	case "90":
		zAlpha = 1.644854
	case "99":
		zAlpha = 2.575829
	}
	const zBeta = 0.841621 // 80% statistical power

	p1 := baselinePct / 100.0
	p2 := p1 * (1.0 + mdeRelPct/100.0)
	if p2 > 0.99 {
		p2 = 0.99
	}
	pBar := (p1 + p2) / 2.0
	delta := math.Max(p2-p1, 0.0001)

	num := zAlpha*math.Sqrt(2*pBar*(1-pBar)) + zBeta*math.Sqrt(p1*(1-p1)+p2*(1-p2))
	nPerVariant := int(math.Ceil((num * num) / (delta * delta)))
	totalSample := nPerVariant * 2
	days := int(math.Ceil(float64(totalSample) / math.Max(float64(dailyVisitors), 1)))
	if days < 1 {
		days = 1
	}

	monthlyVisitors := float64(dailyVisitors) * 30.0
	baseMonthlyConv := monthlyVisitors * p1
	incrMonthlyConv := monthlyVisitors * (p2 - p1)
	monthlyLiftRev := incrMonthlyConv * aov

	// 12-week cumulative incremental revenue ($k) fan chart with widening SE bands.
	weeklyRevK := (monthlyLiftRev / 4.33) / 1000.0
	points := make([]charts.BandPoint, 12)
	for w := 1; w <= 12; w++ {
		med := weeklyRevK * float64(w)
		spread := weeklyRevK * math.Sqrt(float64(w)) * 0.42
		points[w-1] = charts.BandPoint{
			Label:      fmt.Sprintf("W%d", w),
			IsForecast: w > 2,
			Median:     med,
			P25:        math.Max(0, med-spread*0.67),
			P75:        med + spread*0.67,
			P10:        math.Max(0, med-spread*1.28),
			P90:        med + spread*1.28,
		}
	}

	donutSlices := []charts.DonutSlice{
		{Label: "Baseline Conversions", Value: baseMonthlyConv, Color: "#4f46e5"},
		{Label: "Projected Lift", Value: incrMonthlyConv, Color: "#0d9488"},
	}

	return abModel{
		SamplePerVariant: nPerVariant,
		TotalSample:      totalSample,
		DaysRequired:     days,
		BaselinePct:      baselinePct,
		VariantPct:       p2 * 100.0,
		MonthlyLiftRev:   monthlyLiftRev,
		AnnualLiftRev:    monthlyLiftRev * 12.0,
		Confidence:       confLevel + "%",
		FanSVG:           charts.FanBand(points, "$k"),
		DonutSVG:         charts.Donut(donutSlices, "Monthly", fmt.Sprintf("%.0f conv", baseMonthlyConv+incrMonthlyConv)),
	}
}
