package charts_test

import (
	"strings"
	"testing"

	"github.com/MegacoderKim/pulse/charts"
)

func TestAllSixComplexSVGCharts(t *testing.T) {
	// 1. Candlestick + dual SMAs + volume
	candles := []charts.Candle{
		{Label: "D1", Open: 100, High: 106, Low: 98, Close: 104, Volume: 1200},
		{Label: "D2", Open: 104, High: 108, Low: 101, Close: 102, Volume: 980},
		{Label: "D3", Open: 102, High: 110, Low: 100, Close: 109, Volume: 1650},
		{Label: "D4", Open: 109, High: 112, Low: 105, Close: 107, Volume: 1400},
		{Label: "D5", Open: 107, High: 115, Low: 106, Close: 114, Volume: 2100},
	}
	cSVG := string(charts.Candlestick(candles, 2, 4))
	if !strings.Contains(cSVG, "<svg") || !strings.Contains(cSVG, "SMA(2)") || !strings.Contains(cSVG, "SMA(4)") || !strings.Contains(cSVG, "VOL") {
		t.Fatalf("unexpected Candlestick SVG:\n%s", cSVG)
	}
	if !strings.Contains(string(charts.Candlestick(nil, 2, 4)), "No candlestick data") {
		t.Fatalf("expected empty placeholder for Candlestick")
	}

	// 2. Forecast Fan Band
	fan := []charts.BandPoint{
		{Label: "Jan", Median: 100, P25: 100, P75: 100, P10: 100, P90: 100},
		{Label: "Feb", Median: 112, P25: 112, P75: 112, P10: 112, P90: 112},
		{Label: "Mar", IsForecast: true, Median: 125, P25: 118, P75: 132, P10: 110, P90: 142},
		{Label: "Apr", IsForecast: true, Median: 140, P25: 128, P75: 152, P10: 115, P90: 168},
	}
	fSVG := string(charts.FanBand(fan, "K"))
	if !strings.Contains(fSVG, "<polygon") || !strings.Contains(fSVG, "Forecast") || !strings.Contains(fSVG, "P10–P90") {
		t.Fatalf("unexpected FanBand SVG:\n%s", fSVG)
	}

	// 3. 2D Heatmap
	hmSVG := string(charts.Heatmap(
		[]string{"Mon", "Tue"},
		[]string{"00h", "06h", "12h", "18h"},
		[][]float64{{12, 45, 92, 60}, {18, 52, 88, 70}},
		"ms",
	))
	if !strings.Contains(hmSVG, "pulseHeatGrad") || !strings.Contains(hmSVG, "Mon 12h: 92.0ms") {
		t.Fatalf("unexpected Heatmap SVG:\n%s", hmSVG)
	}

	// 4. Bubble Scatter with OLS Trendline
	scSVG := string(charts.BubbleScatter([]charts.BubblePoint{
		{Label: "api-1", Cluster: "Core", X: 18, Y: 420, Weight: 80},
		{Label: "edge-1", Cluster: "Edge", X: 35, Y: 780, Weight: 120},
		{Label: "ml-1", Cluster: "ML", X: 62, Y: 1150, Weight: 200},
	}, "Latency (ms)", "Throughput (req/s)"))
	if !strings.Contains(scSVG, "OLS Trend") || !strings.Contains(scSVG, "R²") {
		t.Fatalf("unexpected BubbleScatter SVG:\n%s", scSVG)
	}

	// 5. Bridge Waterfall
	wfSVG := string(charts.Waterfall([]charts.WaterfallStep{
		{Label: "Start", Delta: 420, IsTotal: true},
		{Label: "New", Delta: 95},
		{Label: "Expand", Delta: 48},
		{Label: "Churn", Delta: -32},
		{Label: "End", IsTotal: true},
	}, "$"))
	if !strings.Contains(wfSVG, "$420K") || !strings.Contains(wfSVG, "-$32K") || !strings.Contains(wfSVG, "$531K") {
		t.Fatalf("unexpected Waterfall SVG:\n%s", wfSVG)
	}

	// 6. Donut Breakdown
	dSVG := string(charts.Donut([]charts.DonutSlice{
		{Label: "Cloud", Value: 54},
		{Label: "Analytics", Value: 28},
		{Label: "Security", Value: 18},
	}, "Total ARR", "$1.8M"))
	if !strings.Contains(dSVG, "$1.8M") || !strings.Contains(dSVG, "54.0%") {
		t.Fatalf("unexpected Donut SVG:\n%s", dSVG)
	}
}

func TestDonutColorValidationAndSafeFallback(t *testing.T) {
	// 1. Supported valid color syntaxes render in both ring stroke and legend fill.
	validSlices := []charts.DonutSlice{
		{Label: "Hex3", Value: 10, Color: "#0f8"},
		{Label: "Hex6", Value: 20, Color: "#123abc"},
		{Label: "RGBA", Value: 30, Color: "rgba(12, 34, 56, 0.8)"},
		{Label: "HSL", Value: 15, Color: "hsl(210, 80%, 50%)"},
		{Label: "Named", Value: 15, Color: "teal"},
		{Label: "Var", Value: 10, Color: "var(--pulse-accent)"},
	}
	validSVG := string(charts.Donut(validSlices, "Valid", "100"))
	for _, s := range validSlices {
		wantRing := `stroke="` + s.Color + `"`
		wantLegend := `fill="` + s.Color + `"`
		if !strings.Contains(validSVG, wantRing) {
			t.Fatalf("valid color %q missing from ring: %s", s.Color, validSVG)
		}
		if !strings.Contains(validSVG, wantLegend) {
			t.Fatalf("valid color %q missing from legend: %s", s.Color, validSVG)
		}
	}

	// 2. Unsupported or malicious palette values MUST fall back safely in both ring and legend.
	badSlices := []charts.DonutSlice{
		{Label: "Inject", Value: 40, Color: `red" onload="alert(1)`},
		{Label: "URL", Value: 30, Color: `url(javascript:alert(1))`},
		{Label: "BadHex", Value: 20, Color: `#12345`},
		{Label: "Tag", Value: 10, Color: `<script>alert(1)</script>`},
	}
	badSVG := string(charts.Donut(badSlices, "Safe", "100"))
	for _, forbidden := range []string{"onload=", "javascript:", "<script>", "#12345"} {
		if strings.Contains(badSVG, forbidden) {
			t.Fatalf("unsafe color payload %q leaked into trusted Donut SVG:\n%s", forbidden, badSVG)
		}
	}
	// Fallback palette defaults for indices 0..3 must appear in both ring and legend.
	for _, fallback := range []string{"#6366f1", "#0d9488", "#f59e0b", "#e11d48"} {
		if !strings.Contains(badSVG, `stroke="`+fallback+`"`) {
			t.Fatalf("ring missing fallback color %s:\n%s", fallback, badSVG)
		}
		if !strings.Contains(badSVG, `fill="`+fallback+`"`) {
			t.Fatalf("legend missing fallback color %s:\n%s", fallback, badSVG)
		}
	}
}
