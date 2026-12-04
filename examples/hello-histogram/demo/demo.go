// Package demo implements the minimal "Hello Histogram" starter example.
// It is intentionally compact so newcomers can read the entire reactive flow
// (1 typed slider + 1 selector -> 1 memoized SVG histogram + summary KPIs)
// in under a minute.
package demo

import (
	"embed"
	"fmt"
	"html/template"
	"io/fs"
	"math"
	"sort"
	"strings"

	"github.com/MegacoderKim/pulse/app"
	"github.com/MegacoderKim/pulse/examples/internal/demokit"
	"github.com/MegacoderKim/pulse/reactive"
)

//go:embed templates/*
var embeddedTemplates embed.FS

// Demo returns the gallery metadata and constructor for Hello Histogram.
func Demo() demokit.Demo {
	return demokit.Demo{
		Slug:        "hello-histogram",
		Title:       "Hello Histogram",
		Category:    demokit.CategoryStartSimple,
		Tagline:     "Minimal 1-slider starter rendering a live server-side SVG histogram.",
		Description: "The shortest path to understanding Pulse: two typed inputs drive a memoized bucket computation and render a theme-aware SVG histogram plus summary statistics with zero client JavaScript charts.",
		DefaultPort: 8101,
		Badges:      []string{"IntInput", "SelectInput", "Computed", "Server SVG"},
		SourcePath:  "examples/hello-histogram",
		Build:       Build,
	}
}

var datasets = map[string]struct {
	Label string
	Unit  string
	Data  []float64
}{
	"latency_ms": {
		Label: "API Request Latency",
		Unit:  "ms",
		Data: []float64{
			18, 22, 24, 25, 26, 27, 29, 30, 31, 32, 33, 34, 35, 36, 36, 37, 38, 39, 40, 41,
			42, 43, 44, 45, 45, 46, 47, 48, 49, 51, 52, 53, 55, 56, 58, 60, 62, 65, 68, 71,
			74, 78, 82, 85, 89, 94, 98, 105, 112, 118, 126, 134, 145, 160, 178, 195, 210, 240,
			29, 33, 37, 41, 43, 47, 50, 54, 57, 61, 66, 72, 79, 86, 95, 108, 122, 139, 152, 168,
		},
	},
	"geyser_wait": {
		Label: "Eruption Wait Interval",
		Unit:  "min",
		Data: []float64{
			43, 45, 46, 47, 48, 49, 50, 51, 52, 52, 53, 53, 54, 54, 55, 56, 57, 58, 59, 60,
			62, 64, 66, 68, 70, 72, 73, 74, 75, 76, 76, 77, 77, 78, 78, 79, 79, 80, 80, 81,
			81, 82, 82, 83, 83, 84, 85, 86, 87, 88, 89, 90, 91, 93, 96,
			51, 53, 55, 76, 78, 79, 80, 81, 82, 83, 84, 85, 86, 88, 90,
		},
	},
	"order_totals": {
		Label: "Checkout Order Totals",
		Unit:  "USD",
		Data: []float64{
			12, 15, 18, 19, 21, 24, 25, 27, 29, 31, 34, 35, 38, 39, 42, 44, 45, 48, 49, 52,
			54, 55, 58, 60, 62, 65, 68, 72, 75, 79, 84, 88, 92, 95, 99, 105, 112, 118, 125,
			132, 140, 149, 158, 165, 175, 189, 198, 215, 230, 249,
			29, 34, 39, 44, 49, 54, 59, 64, 69, 74, 79, 89, 99, 115, 129, 145,
		},
	},
}

type histogramView struct {
	Label   string
	Unit    string
	Bins    int
	Count   int
	Mean    float64
	Median  float64
	P95     float64
	MaxFreq int
	SVG     template.HTML
}

// Build constructs the Hello Histogram Pulse application.
func Build(opts demokit.Options) (*demokit.Instance, error) {
	sub, err := fs.Sub(embeddedTemplates, "templates")
	if err != nil {
		return nil, err
	}
	renderer, err := demokit.NewStandaloneRenderer(sub, opts.DevMode, nil)
	if err != nil {
		return nil, err
	}

	basePath := demokit.NormalizeBasePath(opts.BasePath)
	a := app.New(app.Config{
		Name:           "Hello Histogram",
		Version:        "0.5.0",
		Description:    "Minimal reactive starter: slider + selector driving a server-rendered SVG histogram.",
		BasePath:       basePath,
		Renderer:       renderer,
		CookieCodec:    demokit.CookieCodec("hello-histogram", basePath),
		DevMode:        opts.DevMode,
		EnableManifest: true,
		BookmarkURL:    true,
	})

	binsIn := app.IntInput("bins", "Histogram Bins", 14, app.IntRange(4, 36))
	datasetIn := app.SelectInput("dataset", "Dataset", "latency_ms", []string{"latency_ms", "geyser_wait", "order_totals"})
	a.RegisterInputs(binsIn, datasetIn)
	a.RegisterComputed("histogram_model", "bins", "dataset")
	a.RegisterOutputs(
		app.OutputDef{ID: "stats", TargetID: "stats", Template: "stats", Deps: []string{"histogram_model"}},
		app.OutputDef{ID: "chart", TargetID: "chart", Template: "chart", Deps: []string{"histogram_model"}},
	)

	a.OnSession(func(rt *app.Runtime) {
		bins := app.Bind(rt, binsIn)
		ds := app.Bind(rt, datasetIn)

		model := reactive.NewComputed(rt.Graph, "histogram_model", func(r *reactive.ReadCtx) (histogramView, error) {
			return computeHistogram(ds.Get(r), bins.Get(r)), nil
		})

		rt.Output("stats", "stats", func(r *reactive.ReadCtx) (any, error) {
			return model.Get(r)
		}, app.WithDeps("histogram_model"))

		rt.Output("chart", "chart", func(r *reactive.ReadCtx) (any, error) {
			return model.Get(r)
		}, app.WithDeps("histogram_model"))
	})

	return &demokit.Instance{App: a}, nil
}

func computeHistogram(key string, numBins int) histogramView {
	d, ok := datasets[key]
	if !ok {
		d = datasets["latency_ms"]
	}
	if numBins < 4 {
		numBins = 4
	}

	sorted := append([]float64(nil), d.Data...)
	sort.Float64s(sorted)
	n := len(sorted)
	minV, maxV := sorted[0], sorted[n-1]
	sum := 0.0
	for _, v := range sorted {
		sum += v
	}
	mean := sum / float64(n)
	median := sorted[n/2]
	if n%2 == 0 {
		median = (sorted[n/2-1] + sorted[n/2]) / 2
	}
	p95Idx := int(math.Ceil(0.95*float64(n))) - 1
	if p95Idx >= n {
		p95Idx = n - 1
	}

	counts := make([]int, numBins)
	span := maxV - minV
	if span <= 0 {
		span = 1
	}
	for _, v := range sorted {
		idx := int(math.Floor(((v - minV) / span) * float64(numBins)))
		if idx >= numBins {
			idx = numBins - 1
		}
		if idx < 0 {
			idx = 0
		}
		counts[idx]++
	}
	maxFreq := 1
	for _, c := range counts {
		if c > maxFreq {
			maxFreq = c
		}
	}

	return histogramView{
		Label:   d.Label,
		Unit:    d.Unit,
		Bins:    numBins,
		Count:   n,
		Mean:    mean,
		Median:  median,
		P95:     sorted[p95Idx],
		MaxFreq: maxFreq,
		SVG:     renderHistogramSVG(counts, minV, maxV, maxFreq, d.Unit),
	}
}

func renderHistogramSVG(counts []int, minV, maxV float64, maxFreq int, unit string) template.HTML {
	const (
		w, h   = 680.0, 280.0
		padL   = 48.0
		padR   = 20.0
		padT   = 20.0
		padB   = 44.0
		plotW  = w - padL - padR
		plotH  = h - padT - padB
	)

	var sb strings.Builder
	fmt.Fprintf(&sb, `<svg viewBox="0 0 %.0f %.0f" class="pulse-chart-svg" role="img" aria-label="Distribution histogram">`, w, h)

	// Horizontal grid lines + y-axis ticks.
	for i := 0; i <= 4; i++ {
		frac := float64(i) / 4.0
		y := padT + plotH*(1-frac)
		val := int(math.Round(float64(maxFreq) * frac))
		fmt.Fprintf(&sb, `<line x1="%.1f" y1="%.1f" x2="%.1f" y2="%.1f" class="pulse-svg-grid" stroke-dasharray="3 3"/>`, padL, y, w-padR, y)
		fmt.Fprintf(&sb, `<text x="%.1f" y="%.1f" text-anchor="end" font-size="11" class="pulse-svg-axis">%d</text>`, padL-8, y+4, val)
	}

	// Bars.
	barW := plotW / float64(len(counts))
	gap := math.Min(4.0, barW*0.18)
	for i, c := range counts {
		bh := (float64(c) / float64(maxFreq)) * plotH
		x := padL + float64(i)*barW + gap/2
		y := padT + plotH - bh
		bw := math.Max(2.0, barW-gap)
		lo := minV + (maxV-minV)*float64(i)/float64(len(counts))
		hi := minV + (maxV-minV)*float64(i+1)/float64(len(counts))
		fmt.Fprintf(&sb,
			`<rect x="%.1f" y="%.1f" width="%.1f" height="%.1f" rx="3" fill="var(--pulse-accent)" opacity="0.88"><title>%.0f–%.0f %s: %d samples</title></rect>`,
			x, y, bw, bh, lo, hi, unit, c,
		)
	}

	// X-axis ticks (min, midpoint, max).
	for i := 0; i <= 4; i++ {
		frac := float64(i) / 4.0
		x := padL + plotW*frac
		v := minV + (maxV-minV)*frac
		fmt.Fprintf(&sb, `<text x="%.1f" y="%.1f" text-anchor="middle" font-size="11" class="pulse-svg-axis">%.0f %s</text>`, x, h-14, v, unit)
	}

	sb.WriteString(`</svg>`)
	// #nosec G203 -- SVG contains only numeric coordinates and static unit labels.
	return template.HTML(sb.String())
}
