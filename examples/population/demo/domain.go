package demo

import (
	"fmt"
	"html/template"
	"math"
	"strings"
)

// ScenarioMeta describes a demographic trajectory scenario.
type ScenarioMeta struct {
	ID          string
	Label       string
	Summary     string
	RateDrift   float64 // annual percentage-point drift applied to growth rate
	MigrationX  float64 // multiplier on net migration
	ToneClass   string  // Bulma notification modifier
}

var scenarioCatalog = map[string]ScenarioMeta{
	"baseline": {
		ID:         "baseline",
		Label:      "Steady Baseline",
		Summary:    "Constant annual growth rate with steady net migration across the projection horizon.",
		RateDrift:  0.0,
		MigrationX: 1.0,
		ToneClass:  "is-info is-light",
	},
	"demographic_dividend": {
		ID:         "demographic_dividend",
		Label:      "Demographic Dividend",
		Summary:    "Gradual fertility moderation (-0.03 pp/yr) yields steadier, more sustainable long-run population growth.",
		RateDrift:  -0.03,
		MigrationX: 1.1,
		ToneClass:  "is-success is-light",
	},
	"urban_acceleration": {
		ID:         "urban_acceleration",
		Label:      "Urban Acceleration",
		Summary:    "Higher urban momentum (+0.025 pp/yr) and stronger net inflows accelerate metropolitan demand.",
		RateDrift:  0.025,
		MigrationX: 1.5,
		ToneClass:  "is-warning is-light",
	},
	"aging_transition": {
		ID:         "aging_transition",
		Label:      "Rapid Aging Transition",
		Summary:    "Steeper growth deceleration (-0.06 pp/yr) bends the curve toward stabilization or gradual decline.",
		RateDrift:  -0.06,
		MigrationX: 0.75,
		ToneClass:  "is-link is-light",
	},
}

// YearPoint is a single simulated year in the projection.
type YearPoint struct {
	Year            int
	Offset          int
	PopulationM     float64 // in millions
	BaselineM       float64 // baseline comparison in millions
	AnnualDeltaM    float64
	EffectiveRate   float64
	CumulativePct   float64
}

// KPIView holds the summary metrics displayed in the top KPI grid.
type KPIView struct {
	FinalPopM       float64
	FinalYear       int
	NetChangeM      float64
	NetChangePct    float64
	EffectiveCAGR   float64
	DoublingLabel   string
	DoublingSub     string
	IsGrowing       bool
}

// ChartView wraps the server-rendered SVG markup and chart metadata.
type ChartView struct {
	SVG           template.HTML
	StartYear     int
	EndYear       int
	ScenarioLabel string
	PeakPopM      float64
	PeakYear      int
}

// InsightView holds the contextual demographic interpretation banner.
type InsightView struct {
	ScenarioLabel string
	ToneClass     string
	Headline      string
	Narrative     string
	DeltaVsBaseM  float64
}

// ProjectionResult is the shared memoized domain output computed once per
// session state change.
type ProjectionResult struct {
	StartYear  int
	EndYear    int
	Series     []YearPoint
	Milestones []YearPoint
	KPIs       KPIView
	Chart      ChartView
	Insight    InsightView
}

// CalculateProjection runs a pure, deterministic demographic simulation.
// Because it has zero HTTP or template dependencies, it can be reused directly
// in CLIs, batch jobs, and unit tests.
func CalculateProjection(basePopM, growthRatePct, netMigrationK float64, horizonYears int, scenarioID string) ProjectionResult {
	const startYear = 2026
	meta, ok := scenarioCatalog[scenarioID]
	if !ok {
		meta = scenarioCatalog["baseline"]
	}

	series := make([]YearPoint, 0, horizonYears+1)
	pop := basePopM
	baseLine := basePopM
	peakPop := pop
	peakYear := startYear

	series = append(series, YearPoint{
		Year:          startYear,
		Offset:        0,
		PopulationM:   pop,
		BaselineM:     baseLine,
		AnnualDeltaM:  0,
		EffectiveRate: growthRatePct,
		CumulativePct: 0,
	})

	for y := 1; y <= horizonYears; y++ {
		effRate := growthRatePct + meta.RateDrift*float64(y-1)
		// Clamp effective annual growth rate to realistic bounds [-5%, 10%].
		if effRate < -5.0 {
			effRate = -5.0
		}
		if effRate > 10.0 {
			effRate = 10.0
		}

		migM := (netMigrationK * meta.MigrationX) / 1000.0
		nextPop := pop*(1.0+effRate/100.0) + migM
		if nextPop < 0.1 {
			nextPop = 0.1
		}
		delta := nextPop - pop
		pop = nextPop

		nextBase := baseLine*(1.0+growthRatePct/100.0) + (netMigrationK / 1000.0)
		if nextBase < 0.1 {
			nextBase = 0.1
		}
		baseLine = nextBase

		if pop > peakPop {
			peakPop = pop
			peakYear = startYear + y
		}

		cumPct := 0.0
		if basePopM > 0 {
			cumPct = ((pop - basePopM) / basePopM) * 100.0
		}

		series = append(series, YearPoint{
			Year:          startYear + y,
			Offset:        y,
			PopulationM:   pop,
			BaselineM:     baseLine,
			AnnualDeltaM:  delta,
			EffectiveRate: effRate,
			CumulativePct: cumPct,
		})
	}

	// Pick evenly spaced milestones (every 5 years, or every 10 years for long horizons).
	step := 5
	if horizonYears > 45 {
		step = 10
	}
	var milestones []YearPoint
	for i, pt := range series {
		if i == 0 || i == len(series)-1 || pt.Offset%step == 0 {
			milestones = append(milestones, pt)
		}
	}

	finalPt := series[len(series)-1]
	netChangeM := finalPt.PopulationM - basePopM
	cagr := 0.0
	if basePopM > 0 && horizonYears > 0 && finalPt.PopulationM > 0 {
		cagr = (math.Pow(finalPt.PopulationM/basePopM, 1.0/float64(horizonYears)) - 1.0) * 100.0
	}

	doublingLabel := "Stabilizing"
	doublingSub := fmt.Sprintf("Peaks at %.1fM in %d", peakPop, peakYear)
	if cagr > 0.15 {
		yearsToDouble := 70.0 / cagr
		doublingLabel = fmt.Sprintf("%.1f yrs", yearsToDouble)
		doublingSub = fmt.Sprintf("At %.2f%% effective CAGR", cagr)
	} else if cagr < -0.15 {
		doublingLabel = "Contracting"
		doublingSub = fmt.Sprintf("%.2f%% annual decline", cagr)
	}

	deltaVsBase := finalPt.PopulationM - finalPt.BaselineM
	headline := fmt.Sprintf("Projected to reach %.2fM by %d (%+.1f%%)", finalPt.PopulationM, finalPt.Year, finalPt.CumulativePct)
	narrative := meta.Summary
	if math.Abs(deltaVsBase) >= 0.05 {
		narrative = fmt.Sprintf("%s Compared to the steady baseline, this scenario finishes %+.2fM (%s) by %d.",
			meta.Summary,
			deltaVsBase,
			directionWord(deltaVsBase),
			finalPt.Year,
		)
	}

	svg := buildProjectionSVG(series, meta.Label)

	return ProjectionResult{
		StartYear:  startYear,
		EndYear:    finalPt.Year,
		Series:     series,
		Milestones: milestones,
		KPIs: KPIView{
			FinalPopM:     finalPt.PopulationM,
			FinalYear:     finalPt.Year,
			NetChangeM:    netChangeM,
			NetChangePct:  finalPt.CumulativePct,
			EffectiveCAGR: cagr,
			DoublingLabel: doublingLabel,
			DoublingSub:   doublingSub,
			IsGrowing:     netChangeM >= 0,
		},
		Chart: ChartView{
			SVG:           template.HTML(svg),
			StartYear:     startYear,
			EndYear:       finalPt.Year,
			ScenarioLabel: meta.Label,
			PeakPopM:      peakPop,
			PeakYear:      peakYear,
		},
		Insight: InsightView{
			ScenarioLabel: meta.Label,
			ToneClass:     meta.ToneClass,
			Headline:      headline,
			Narrative:     narrative,
			DeltaVsBaseM:  deltaVsBase,
		},
	}
}

func directionWord(v float64) string {
	if v > 0 {
		return "higher"
	}
	return "lower"
}

// buildProjectionSVG generates a crisp, responsive SVG line+area chart directly
// on the server — zero JavaScript charting libraries required.
func buildProjectionSVG(series []YearPoint, scenarioLabel string) string {
	const (
		width    = 720.0
		height   = 290.0
		padLeft  = 58.0
		padRight = 24.0
		padTop   = 24.0
		padBot   = 42.0
	)
	plotW := width - padLeft - padRight
	plotH := height - padTop - padBot

	minVal := math.MaxFloat64
	maxVal := 0.0
	for _, pt := range series {
		if pt.PopulationM < minVal {
			minVal = pt.PopulationM
		}
		if pt.BaselineM < minVal {
			minVal = pt.BaselineM
		}
		if pt.PopulationM > maxVal {
			maxVal = pt.PopulationM
		}
		if pt.BaselineM > maxVal {
			maxVal = pt.BaselineM
		}
	}
	if maxVal <= 0 {
		maxVal = 10
	}
	yMin := math.Max(0, math.Floor(minVal*0.85))
	yMax := math.Ceil(maxVal * 1.12)
	if yMax-yMin < 1 {
		yMax = yMin + 1
	}

	xOf := func(idx int) float64 {
		if len(series) <= 1 {
			return padLeft
		}
		return padLeft + (float64(idx)/float64(len(series)-1))*plotW
	}
	yOf := func(val float64) float64 {
		ratio := (val - yMin) / (yMax - yMin)
		return padTop + plotH - ratio*plotH
	}

	var b strings.Builder
	fmt.Fprintf(&b, `<svg class="pulse-chart-svg" viewBox="0 0 %.0f %.0f" role="img" aria-label="Population projection chart">`, width, height)
	b.WriteString(`<defs><linearGradient id="pulseAreaGrad" x1="0" y1="0" x2="0" y2="1"><stop offset="0%" stop-color="#4f46e5" stop-opacity="0.22"/><stop offset="100%" stop-color="#4f46e5" stop-opacity="0.01"/></linearGradient></defs>`)

	// Horizontal gridlines & Y-axis labels (5 ticks).
	const ticks = 4
	for i := 0; i <= ticks; i++ {
		val := yMin + (yMax-yMin)*float64(i)/float64(ticks)
		y := yOf(val)
		fmt.Fprintf(&b, `<line class="pulse-svg-grid" x1="%.1f" y1="%.1f" x2="%.1f" y2="%.1f" stroke-width="1"/>`, padLeft, y, width-padRight, y)
		fmt.Fprintf(&b, `<text class="pulse-svg-axis" x="%.1f" y="%.1f" text-anchor="end" font-size="11" font-family="inherit">%.1fM</text>`, padLeft-8, y+4, val)
	}

	// Build polyline paths for baseline and scenario.
	var scenPts, basePts, areaPts strings.Builder
	fmt.Fprintf(&areaPts, "%.1f,%.1f ", xOf(0), padTop+plotH)
	for i, pt := range series {
		x := xOf(i)
		yS := yOf(pt.PopulationM)
		yB := yOf(pt.BaselineM)
		fmt.Fprintf(&scenPts, "%.1f,%.1f ", x, yS)
		fmt.Fprintf(&basePts, "%.1f,%.1f ", x, yB)
		fmt.Fprintf(&areaPts, "%.1f,%.1f ", x, yS)
	}
	fmt.Fprintf(&areaPts, "%.1f,%.1f", xOf(len(series)-1), padTop+plotH)

	// Area fill under scenario curve.
	fmt.Fprintf(&b, `<polygon points="%s" fill="url(#pulseAreaGrad)"/>`, areaPts.String())

	// Dashed baseline comparison line.
	fmt.Fprintf(&b, `<polyline fill="none" stroke="#94a3b8" stroke-width="2" stroke-dasharray="5,5" points="%s"/>`, strings.TrimSpace(basePts.String()))

	// Primary scenario trajectory curve.
	fmt.Fprintf(&b, `<polyline fill="none" stroke="#4f46e5" stroke-width="3" stroke-linecap="round" stroke-linejoin="round" points="%s"/>`, strings.TrimSpace(scenPts.String()))

	// X-axis labels & milestone markers.
	labelCount := 5
	if len(series)-1 < labelCount {
		labelCount = len(series) - 1
	}
	for i := 0; i <= labelCount; i++ {
		idx := int(math.Round(float64(i) * float64(len(series)-1) / float64(labelCount)))
		pt := series[idx]
		x := xOf(idx)
		y := yOf(pt.PopulationM)
		fmt.Fprintf(&b, `<circle cx="%.1f" cy="%.1f" r="4" fill="var(--pulse-surface)" stroke="#6366f1" stroke-width="2.5"><title>%d: %.2fM</title></circle>`, x, y, pt.Year, pt.PopulationM)
		fmt.Fprintf(&b, `<text class="pulse-svg-axis" x="%.1f" y="%.1f" text-anchor="middle" font-size="11" font-family="inherit">%d</text>`, x, height-14, pt.Year)
	}

	// Endpoint value callout.
	last := series[len(series)-1]
	lx := xOf(len(series) - 1)
	ly := yOf(last.PopulationM)
	labelY := ly - 12
	if labelY < padTop+12 {
		labelY = ly + 18
	}
	fmt.Fprintf(&b, `<text class="pulse-svg-label" x="%.1f" y="%.1f" text-anchor="end" font-size="12" font-weight="700" font-family="inherit">%.2fM</text>`, lx, labelY, last.PopulationM)

	// Legend top-left inside plot area.
	fmt.Fprintf(&b, `<g transform="translate(%.1f, %.1f)">`, padLeft+8, padTop+4)
	b.WriteString(`<line x1="0" y1="6" x2="18" y2="6" stroke="#6366f1" stroke-width="3"/>`)
	fmt.Fprintf(&b, `<text class="pulse-svg-label" x="24" y="10" font-size="11" font-weight="600">%s</text>`, template.HTMLEscapeString(scenarioLabel))
	b.WriteString(`<line x1="175" y1="6" x2="193" y2="6" stroke="#94a3b8" stroke-width="2" stroke-dasharray="4,4"/>`)
	b.WriteString(`<text class="pulse-svg-axis" x="199" y="10" font-size="11">Steady Baseline</text>`)
	b.WriteString(`</g>`)

	b.WriteString(`</svg>`)
	return b.String()
}
