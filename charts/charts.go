// Package charts provides zero-dependency, theme-aware (Light & Dark mode)
// server-rendered SVG charts for Pulse dashboards: OHLC Candlesticks with dual
// moving averages & volume, Forecast Confidence Fan Bands, 2D Matrix Heatmaps,
// Bubble Scatter with linear regression & quadrants, Bridge Waterfalls, and
// Donut charts.
package charts

import (
	"fmt"
	"html"
	"html/template"
	"math"
	"regexp"
	"strings"
)

var (
	svgHexColorRe  = regexp.MustCompile(`^#(?:[0-9a-fA-F]{3}|[0-9a-fA-F]{4}|[0-9a-fA-F]{6}|[0-9a-fA-F]{8})$`)
	svgFuncColorRe = regexp.MustCompile(`^(?i)(?:rgb|rgba|hsl|hsla)\(\s*[0-9.]+%?(?:\s*[,\s]\s*[0-9.]+%?){2}(?:\s*[,/]\s*[0-9.]+%?)?\s*\)$`)
	svgNameColorRe = regexp.MustCompile(`^[a-zA-Z]{3,24}$`)
	svgVarColorRe  = regexp.MustCompile(`^var\(--[a-zA-Z0-9_-]{1,64}\)$`)
)

func sanitizeSVGColor(raw, fallback string) string {
	c := strings.TrimSpace(raw)
	if c == "" {
		return fallback
	}
	if svgHexColorRe.MatchString(c) || svgFuncColorRe.MatchString(c) || svgNameColorRe.MatchString(c) || svgVarColorRe.MatchString(c) {
		return c
	}
	return fallback
}

// Candle represents one OHLCV bar for Candlestick charts.
type Candle struct {
	Label  string
	Open   float64
	High   float64
	Low    float64
	Close  float64
	Volume float64
}

// Candlestick renders a dual-pane financial OHLC candlestick chart with fast
// and slow Simple Moving Average overlays plus a synchronized volume sub-chart.
func Candlestick(candles []Candle, smaFast, smaSlow int) template.HTML {
	if len(candles) == 0 {
		return emptySVG("No candlestick data")
	}
	const (
		w        = 760.0
		h        = 340.0
		padL     = 56.0
		padR     = 18.0
		padTop   = 28.0
		priceH   = 196.0
		gapH     = 18.0
		volH     = 64.0
		plotW    = w - padL - padR
		volTop   = padTop + priceH + gapH
	)

	minP, maxP := math.MaxFloat64, -math.MaxFloat64
	maxVol := 1.0
	closes := make([]float64, len(candles))
	for i, c := range candles {
		closes[i] = c.Close
		if c.Low < minP {
			minP = c.Low
		}
		if c.High > maxP {
			maxP = c.High
		}
		if c.Volume > maxVol {
			maxVol = c.Volume
		}
	}
	padRange := (maxP - minP) * 0.08
	if padRange == 0 {
		padRange = 1
	}
	minP -= padRange
	maxP += padRange

	slotW := plotW / float64(len(candles))
	bodyW := math.Max(3.0, math.Min(12.0, slotW*0.62))
	xOf := func(i int) float64 { return padL + (float64(i)+0.5)*slotW }
	yOf := func(p float64) float64 { return padTop + priceH - ((p-minP)/(maxP-minP))*priceH }

	var b strings.Builder
	fmt.Fprintf(&b, `<svg class="pulse-chart-svg" viewBox="0 0 %.0f %.0f" role="img" aria-label="OHLC candlestick chart">`, w, h)

	// Price horizontal gridlines.
	for i := 0; i <= 4; i++ {
		val := minP + (maxP-minP)*float64(i)/4.0
		y := yOf(val)
		fmt.Fprintf(&b, `<line class="pulse-svg-grid" x1="%.1f" y1="%.1f" x2="%.1f" y2="%.1f" stroke-width="1"/>`, padL, y, w-padR, y)
		fmt.Fprintf(&b, `<text class="pulse-svg-axis" x="%.1f" y="%.1f" text-anchor="end" font-size="10.5">$%.1f</text>`, padL-8, y+3.5, val)
	}

	// Volume pane separator & label.
	fmt.Fprintf(&b, `<line class="pulse-svg-grid" x1="%.1f" y1="%.1f" x2="%.1f" y2="%.1f" stroke-width="1" stroke-dasharray="3,3"/>`, padL, volTop, w-padR, volTop)
	fmt.Fprintf(&b, `<text class="pulse-svg-axis" x="%.1f" y="%.1f" text-anchor="end" font-size="9.5">VOL</text>`, padL-8, volTop+12)

	// Draw candlesticks and volume bars.
	for i, c := range candles {
		x := xOf(i)
		bull := c.Close >= c.Open
		col := "#e11d48"
		if bull {
			col = "#0d9488"
		}
		// Wick
		fmt.Fprintf(&b, `<line x1="%.1f" y1="%.1f" x2="%.1f" y2="%.1f" stroke="%s" stroke-width="1.4"/>`, x, yOf(c.High), x, yOf(c.Low), col)
		// Body
		top := yOf(math.Max(c.Open, c.Close))
		bot := yOf(math.Min(c.Open, c.Close))
		bh := math.Max(1.8, bot-top)
		fmt.Fprintf(&b, `<rect x="%.1f" y="%.1f" width="%.1f" height="%.1f" rx="1.5" fill="%s"><title>%s | O:$%.2f H:$%.2f L:$%.2f C:$%.2f | Vol:%.0f</title></rect>`,
			x-bodyW/2, top, bodyW, bh, col, html.EscapeString(c.Label), c.Open, c.High, c.Low, c.Close, c.Volume)

		// Volume bar
		vh := (c.Volume / maxVol) * (volH - 6)
		vy := volTop + volH - vh
		fmt.Fprintf(&b, `<rect x="%.1f" y="%.1f" width="%.1f" height="%.1f" rx="1" fill="%s" fill-opacity="0.38"/>`, x-bodyW/2, vy, bodyW, vh, col)
	}

	// Fast & slow SMA overlays.
	writeSMA := func(period int, color string) {
		if period < 2 || period > len(closes) {
			return
		}
		var pts strings.Builder
		sum := 0.0
		for i, v := range closes {
			sum += v
			if i >= period {
				sum -= closes[i-period]
			}
			if i >= period-1 {
				fmt.Fprintf(&pts, "%.1f,%.1f ", xOf(i), yOf(sum/float64(period)))
			}
		}
		fmt.Fprintf(&b, `<polyline fill="none" stroke="%s" stroke-width="2" stroke-linecap="round" points="%s"/>`, color, strings.TrimSpace(pts.String()))
	}
	writeSMA(smaFast, "#f59e0b")
	writeSMA(smaSlow, "#6366f1")

	// Sparse X-axis labels.
	step := len(candles) / 6
	if step < 1 {
		step = 1
	}
	for i := 0; i < len(candles); i += step {
		fmt.Fprintf(&b, `<text class="pulse-svg-axis" x="%.1f" y="%.1f" text-anchor="middle" font-size="10">%s</text>`,
			xOf(i), h-10, html.EscapeString(candles[i].Label))
	}

	// Top legend.
	fmt.Fprintf(&b, `<g transform="translate(%.0f, 8)">`, padL+4)
	b.WriteString(`<rect x="0" y="2" width="10" height="10" rx="2" fill="#0d9488"/>`)
	b.WriteString(`<text class="pulse-svg-axis" x="15" y="11" font-size="10.5">Bull</text>`)
	b.WriteString(`<rect x="52" y="2" width="10" height="10" rx="2" fill="#e11d48"/>`)
	b.WriteString(`<text class="pulse-svg-axis" x="67" y="11" font-size="10.5">Bear</text>`)
	fmt.Fprintf(&b, `<line x1="112" y1="7" x2="128" y2="7" stroke="#f59e0b" stroke-width="2.2"/><text class="pulse-svg-axis" x="133" y="11" font-size="10.5">SMA(%d)</text>`, smaFast)
	fmt.Fprintf(&b, `<line x1="200" y1="7" x2="216" y2="7" stroke="#6366f1" stroke-width="2.2"/><text class="pulse-svg-axis" x="221" y="11" font-size="10.5">SMA(%d)</text>`, smaSlow)
	b.WriteString(`</g></svg>`)

	return trustedSVG(b.String())
}

// BandPoint represents one timestamp in a probabilistic forecast fan chart.
type BandPoint struct {
	Label      string
	IsForecast bool
	Median     float64
	P25        float64
	P75        float64
	P10        float64
	P90        float64
}

// FanBand renders historical actuals transitioning into nested P10-P90 and
// P25-P75 shaded confidence ribbons with a vertical forecast split line.
func FanBand(points []BandPoint, unit string) template.HTML {
	if len(points) < 2 {
		return emptySVG("Insufficient forecast series")
	}
	const (
		w, h   = 760.0, 275.0
		padL   = 56.0
		padR   = 22.0
		padTop = 28.0
		padBot = 36.0
		plotW  = w - padL - padR
		plotH  = h - padTop - padBot
	)

	minV, maxV := math.MaxFloat64, -math.MaxFloat64
	splitIdx := -1
	for i, p := range points {
		if p.IsForecast && splitIdx == -1 {
			splitIdx = i
		}
		for _, v := range []float64{p.Median, p.P10, p.P90} {
			if v < minV {
				minV = v
			}
			if v > maxV {
				maxV = v
			}
		}
	}
	span := maxV - minV
	if span <= 0 {
		span = 1
	}
	minV = math.Max(0, minV-span*0.08)
	maxV += span * 0.1

	xOf := func(i int) float64 { return padL + (float64(i)/float64(len(points)-1))*plotW }
	yOf := func(v float64) float64 { return padTop + plotH - ((v-minV)/(maxV-minV))*plotH }

	var b strings.Builder
	fmt.Fprintf(&b, `<svg class="pulse-chart-svg" viewBox="0 0 %.0f %.0f" role="img" aria-label="Probabilistic forecast confidence band chart">`, w, h)

	for i := 0; i <= 4; i++ {
		val := minV + (maxV-minV)*float64(i)/4.0
		y := yOf(val)
		fmt.Fprintf(&b, `<line class="pulse-svg-grid" x1="%.1f" y1="%.1f" x2="%.1f" y2="%.1f" stroke-width="1"/>`, padL, y, w-padR, y)
		fmt.Fprintf(&b, `<text class="pulse-svg-axis" x="%.1f" y="%.1f" text-anchor="end" font-size="10.5">%.0f%s</text>`, padL-8, y+3.5, val, html.EscapeString(unit))
	}

	buildRibbon := func(lo func(BandPoint) float64, hi func(BandPoint) float64, opacity float64) {
		var poly strings.Builder
		for i, p := range points {
			fmt.Fprintf(&poly, "%.1f,%.1f ", xOf(i), yOf(hi(p)))
		}
		for i := len(points) - 1; i >= 0; i-- {
			fmt.Fprintf(&poly, "%.1f,%.1f ", xOf(i), yOf(lo(points[i])))
		}
		fmt.Fprintf(&b, `<polygon points="%s" fill="#6366f1" fill-opacity="%.2f"/>`, strings.TrimSpace(poly.String()), opacity)
	}
	buildRibbon(func(p BandPoint) float64 { return p.P10 }, func(p BandPoint) float64 { return p.P90 }, 0.14)
	buildRibbon(func(p BandPoint) float64 { return p.P25 }, func(p BandPoint) float64 { return p.P75 }, 0.24)

	if splitIdx > 0 {
		sx := xOf(splitIdx)
		fmt.Fprintf(&b, `<line x1="%.1f" y1="%.1f" x2="%.1f" y2="%.1f" stroke="#94a3b8" stroke-width="1.3" stroke-dasharray="4,4"/>`, sx, padTop, sx, padTop+plotH)
		fmt.Fprintf(&b, `<text class="pulse-svg-axis" x="%.1f" y="%.1f" font-size="10" font-weight="600">Forecast →</text>`, sx+6, padTop+12)
	}

	// Solid historical + dashed median forecast.
	var histPts, fcPts strings.Builder
	for i, p := range points {
		coord := fmt.Sprintf("%.1f,%.1f ", xOf(i), yOf(p.Median))
		if !p.IsForecast {
			histPts.WriteString(coord)
		}
		if p.IsForecast || (splitIdx > 0 && i == splitIdx-1) {
			fcPts.WriteString(coord)
		}
	}
	if histPts.Len() > 0 {
		fmt.Fprintf(&b, `<polyline fill="none" stroke="#0d9488" stroke-width="2.8" stroke-linecap="round" points="%s"/>`, strings.TrimSpace(histPts.String()))
	}
	if fcPts.Len() > 0 {
		fmt.Fprintf(&b, `<polyline fill="none" stroke="#6366f1" stroke-width="2.6" stroke-dasharray="6,4" stroke-linecap="round" points="%s"/>`, strings.TrimSpace(fcPts.String()))
	}

	step := len(points) / 6
	if step < 1 {
		step = 1
	}
	for i, p := range points {
		if i%step == 0 || i == len(points)-1 {
			fmt.Fprintf(&b, `<circle cx="%.1f" cy="%.1f" r="3.5" fill="#6366f1"><title>%s | P50: %.1f%s (P10: %.1f – P90: %.1f)</title></circle>`,
				xOf(i), yOf(p.Median), html.EscapeString(p.Label), p.Median, html.EscapeString(unit), p.P10, p.P90)
			fmt.Fprintf(&b, `<text class="pulse-svg-axis" x="%.1f" y="%.1f" text-anchor="middle" font-size="10">%s</text>`, xOf(i), h-12, html.EscapeString(p.Label))
		}
	}

	// Legend
	fmt.Fprintf(&b, `<g transform="translate(%.0f, 8)">`, padL+4)
	b.WriteString(`<line x1="0" y1="6" x2="16" y2="6" stroke="#0d9488" stroke-width="2.8"/><text class="pulse-svg-axis" x="22" y="10" font-size="10.5">Actuals</text>`)
	b.WriteString(`<line x1="80" y1="6" x2="96" y2="6" stroke="#6366f1" stroke-width="2.4" stroke-dasharray="5,3"/><text class="pulse-svg-axis" x="102" y="10" font-size="10.5">Median (P50)</text>`)
	b.WriteString(`<rect x="196" y="1" width="12" height="10" rx="2" fill="#6366f1" fill-opacity="0.30"/><text class="pulse-svg-axis" x="213" y="10" font-size="10.5">P25–P75</text>`)
	b.WriteString(`<rect x="276" y="1" width="12" height="10" rx="2" fill="#6366f1" fill-opacity="0.14"/><text class="pulse-svg-axis" x="293" y="10" font-size="10.5">P10–P90</text>`)
	b.WriteString(`</g></svg>`)

	return trustedSVG(b.String())
}

// Heatmap renders a 2D matrix intensity grid (e.g., 7 days x 24 hours) with
// perceptual color interpolation and hover tooltips.
func Heatmap(rows, cols []string, values [][]float64, unit string) template.HTML {
	if len(rows) == 0 || len(cols) == 0 {
		return emptySVG("Empty heatmap")
	}
	const (
		padL   = 44.0
		padTop = 26.0
		padR   = 18.0
		padBot = 36.0
		cellW  = 25.0
		cellH  = 24.0
		gap    = 3.0
	)
	w := padL + float64(len(cols))*(cellW+gap) + padR
	h := padTop + float64(len(rows))*(cellH+gap) + padBot

	minV, maxV := math.MaxFloat64, -math.MaxFloat64
	for r := range rows {
		for c := range cols {
			if r < len(values) && c < len(values[r]) {
				v := values[r][c]
				if v < minV {
					minV = v
				}
				if v > maxV {
					maxV = v
				}
			}
		}
	}
	if maxV <= minV {
		maxV = minV + 1
	}

	var b strings.Builder
	fmt.Fprintf(&b, `<svg class="pulse-chart-svg" viewBox="0 0 %.0f %.0f" role="img" aria-label="2D intensity heatmap">`, w, h)

	// Column headers (every 2nd or 3rd when dense).
	colStride := 1
	if len(cols) > 12 {
		colStride = 3
	}
	for c, label := range cols {
		if c%colStride == 0 {
			x := padL + float64(c)*(cellW+gap) + cellW/2
			fmt.Fprintf(&b, `<text class="pulse-svg-axis" x="%.1f" y="16" text-anchor="middle" font-size="10">%s</text>`, x, html.EscapeString(label))
		}
	}

	// Rows & cells.
	for r, rLabel := range rows {
		y := padTop + float64(r)*(cellH+gap)
		fmt.Fprintf(&b, `<text class="pulse-svg-axis" x="%.1f" y="%.1f" text-anchor="end" font-size="10.5" font-weight="600">%s</text>`, padL-8, y+cellH/2+3.5, html.EscapeString(rLabel))
		for c, cLabel := range cols {
			v := 0.0
			if r < len(values) && c < len(values[r]) {
				v = values[r][c]
			}
			t := (v - minV) / (maxV - minV)
			x := padL + float64(c)*(cellW+gap)
			fill := heatColor(t)
			fmt.Fprintf(&b, `<rect x="%.1f" y="%.1f" width="%.1f" height="%.1f" rx="4" fill="%s"><title>%s %s: %.1f%s</title></rect>`,
				x, y, cellW, cellH, fill, html.EscapeString(rLabel), html.EscapeString(cLabel), v, html.EscapeString(unit))
		}
	}

	// Continuous gradient legend along bottom.
	ly := h - 18
	b.WriteString(`<defs><linearGradient id="pulseHeatGrad" x1="0" y1="0" x2="1" y2="0"><stop offset="0%" stop-color="#312e81"/><stop offset="45%" stop-color="#0d9488"/><stop offset="80%" stop-color="#f59e0b"/><stop offset="100%" stop-color="#e11d48"/></linearGradient></defs>`)
	fmt.Fprintf(&b, `<text class="pulse-svg-axis" x="%.1f" y="%.1f" font-size="10">%.0f%s</text>`, padL, ly+9, minV, html.EscapeString(unit))
	fmt.Fprintf(&b, `<rect x="%.1f" y="%.1f" width="140" height="10" rx="5" fill="url(#pulseHeatGrad)"/>`, padL+42, ly)
	fmt.Fprintf(&b, `<text class="pulse-svg-axis" x="%.1f" y="%.1f" font-size="10">%.0f%s</text>`, padL+190, ly+9, maxV, html.EscapeString(unit))
	b.WriteString(`</svg>`)

	return trustedSVG(b.String())
}

func heatColor(t float64) string {
	if t < 0 {
		t = 0
	}
	if t > 1 {
		t = 1
	}
	// Interpolate across 4 vibrant stops: indigo -> teal -> amber -> rose.
	type rgb struct{ r, g, b float64 }
	stops := []rgb{
		{49, 46, 129},  // #312e81
		{13, 148, 136}, // #0d9488
		{245, 158, 11}, // #f59e0b
		{225, 29, 72},  // #e11d48
	}
	scaled := t * float64(len(stops)-1)
	idx := int(math.Floor(scaled))
	if idx >= len(stops)-1 {
		idx = len(stops) - 2
	}
	frac := scaled - float64(idx)
	a, c := stops[idx], stops[idx+1]
	r := int(math.Round(a.r + (c.r-a.r)*frac))
	g := int(math.Round(a.g + (c.g-a.g)*frac))
	bl := int(math.Round(a.b + (c.b-a.b)*frac))
	return fmt.Sprintf("rgb(%d,%d,%d)", r, g, bl)
}

// BubblePoint is one datum for BubbleScatter.
type BubblePoint struct {
	Label   string
	Cluster string
	X       float64
	Y       float64
	Weight  float64
}

// BubbleScatter renders a multi-cluster bubble scatter plot with dashed median
// quadrant crosshairs and an OLS linear regression trendline + R² badge.
func BubbleScatter(points []BubblePoint, xLabel, yLabel string) template.HTML {
	if len(points) < 2 {
		return emptySVG("Need at least 2 points")
	}
	const (
		w, h   = 700.0, 295.0
		padL   = 56.0
		padR   = 24.0
		padTop = 28.0
		padBot = 44.0
		plotW  = w - padL - padR
		plotH  = h - padTop - padBot
	)

	minX, maxX := math.MaxFloat64, -math.MaxFloat64
	minY, maxY := math.MaxFloat64, -math.MaxFloat64
	maxW := 1.0
	var sumX, sumY, sumXY, sumXX float64
	for _, p := range points {
		if p.X < minX {
			minX = p.X
		}
		if p.X > maxX {
			maxX = p.X
		}
		if p.Y < minY {
			minY = p.Y
		}
		if p.Y > maxY {
			maxY = p.Y
		}
		if p.Weight > maxW {
			maxW = p.Weight
		}
		sumX += p.X
		sumY += p.Y
		sumXY += p.X * p.Y
		sumXX += p.X * p.X
	}
	padX := math.Max(1, (maxX-minX)*0.12)
	padY := math.Max(1, (maxY-minY)*0.12)
	minX -= padX
	maxX += padX
	minY -= padY
	maxY += padY

	xOf := func(v float64) float64 { return padL + ((v-minX)/(maxX-minX))*plotW }
	yOf := func(v float64) float64 { return padTop + plotH - ((v-minY)/(maxY-minY))*plotH }

	// OLS regression: y = slope*x + intercept, plus R².
	n := float64(len(points))
	meanX := sumX / n
	meanY := sumY / n
	denom := sumXX - n*meanX*meanX
	slope := 0.0
	if denom != 0 {
		slope = (sumXY - n*meanX*meanY) / denom
	}
	intercept := meanY - slope*meanX
	var ssTot, ssRes float64
	for _, p := range points {
		pred := slope*p.X + intercept
		ssRes += (p.Y - pred) * (p.Y - pred)
		ssTot += (p.Y - meanY) * (p.Y - meanY)
	}
	r2 := 0.0
	if ssTot > 0 {
		r2 = math.Max(0, 1.0-ssRes/ssTot)
	}

	palette := map[string]string{
		"Core":       "#6366f1",
		"Edge":       "#0d9488",
		"ML":         "#f59e0b",
		"Batch":      "#e11d48",
	}

	var b strings.Builder
	fmt.Fprintf(&b, `<svg class="pulse-chart-svg" viewBox="0 0 %.0f %.0f" role="img" aria-label="Bubble scatter plot with trendline">`, w, h)

	// Gridlines.
	for i := 0; i <= 4; i++ {
		yv := minY + (maxY-minY)*float64(i)/4.0
		y := yOf(yv)
		fmt.Fprintf(&b, `<line class="pulse-svg-grid" x1="%.1f" y1="%.1f" x2="%.1f" y2="%.1f" stroke-width="1"/>`, padL, y, w-padR, y)
		fmt.Fprintf(&b, `<text class="pulse-svg-axis" x="%.1f" y="%.1f" text-anchor="end" font-size="10">%.0f</text>`, padL-8, y+3.5, yv)

		xv := minX + (maxX-minX)*float64(i)/4.0
		x := xOf(xv)
		fmt.Fprintf(&b, `<line class="pulse-svg-grid" x1="%.1f" y1="%.1f" x2="%.1f" y2="%.1f" stroke-width="1"/>`, x, padTop, x, padTop+plotH)
		fmt.Fprintf(&b, `<text class="pulse-svg-axis" x="%.1f" y="%.1f" text-anchor="middle" font-size="10">%.0f</text>`, x, padTop+plotH+16, xv)
	}

	// Mean quadrant crosshairs.
	fmt.Fprintf(&b, `<line x1="%.1f" y1="%.1f" x2="%.1f" y2="%.1f" stroke="#94a3b8" stroke-width="1" stroke-dasharray="3,4"/>`, xOf(meanX), padTop, xOf(meanX), padTop+plotH)
	fmt.Fprintf(&b, `<line x1="%.1f" y1="%.1f" x2="%.1f" y2="%.1f" stroke="#94a3b8" stroke-width="1" stroke-dasharray="3,4"/>`, padL, yOf(meanY), w-padR, yOf(meanY))

	// Linear regression trendline.
	y1 := math.Max(minY, math.Min(maxY, slope*(minX+padX*0.3)+intercept))
	y2 := math.Max(minY, math.Min(maxY, slope*(maxX-padX*0.3)+intercept))
	fmt.Fprintf(&b, `<line x1="%.1f" y1="%.1f" x2="%.1f" y2="%.1f" stroke="#6366f1" stroke-width="2" stroke-dasharray="6,4"/>`,
		xOf(minX+padX*0.3), yOf(y1), xOf(maxX-padX*0.3), yOf(y2))

	// Bubbles.
	for _, p := range points {
		col := palette[p.Cluster]
		if col == "" {
			col = "#6366f1"
		}
		rad := 5.5 + 14.5*math.Sqrt(math.Max(0, p.Weight)/maxW)
		fmt.Fprintf(&b, `<circle cx="%.1f" cy="%.1f" r="%.1f" fill="%s" fill-opacity="0.58" stroke="%s" stroke-width="1.6"><title>%s (%s) | %s: %.1f · %s: %.1f · Weight: %.0f</title></circle>`,
			xOf(p.X), yOf(p.Y), rad, col, col, html.EscapeString(p.Label), html.EscapeString(p.Cluster), html.EscapeString(xLabel), p.X, html.EscapeString(yLabel), p.Y, p.Weight)
	}

	// Axis titles & R² badge.
	fmt.Fprintf(&b, `<text class="pulse-svg-axis" x="%.1f" y="%.1f" text-anchor="middle" font-size="11" font-weight="600">%s</text>`, padL+plotW/2, h-6, html.EscapeString(xLabel))
	fmt.Fprintf(&b, `<text class="pulse-svg-axis" x="%.1f" y="16" font-size="10.5" font-weight="600">%s</text>`, padL, html.EscapeString(yLabel))
	fmt.Fprintf(&b, `<text class="pulse-svg-axis" x="%.1f" y="16" text-anchor="end" font-size="10.5" font-weight="600">OLS Trend · R² = %.2f</text>`, w-padR, r2)
	b.WriteString(`</svg>`)

	return trustedSVG(b.String())
}

// WaterfallStep represents one bar in a financial or operational bridge waterfall.
type WaterfallStep struct {
	Label   string
	Delta   float64
	IsTotal bool
}

// Waterfall renders an executive bridge chart (e.g. Starting MRR -> +New ->
// +Expansion -> -Churn -> Ending MRR) with dashed connector lines.
func Waterfall(steps []WaterfallStep, prefix string) template.HTML {
	if len(steps) == 0 {
		return emptySVG("Empty waterfall")
	}
	const (
		w, h   = 700.0, 275.0
		padL   = 56.0
		padR   = 20.0
		padTop = 26.0
		padBot = 42.0
		plotW  = w - padL - padR
		plotH  = h - padTop - padBot
	)

	type bar struct {
		step   WaterfallStep
		start  float64
		end    float64
		height float64
	}
	bars := make([]bar, 0, len(steps))
	running := 0.0
	minV, maxV := 0.0, 0.0
	for _, s := range steps {
		var st, en float64
		if s.IsTotal {
			st = 0
			if s.Delta != 0 {
				running = s.Delta
			}
			en = running
		} else {
			st = running
			en = running + s.Delta
			running = en
		}
		if st < minV {
			minV = st
		}
		if en < minV {
			minV = en
		}
		if st > maxV {
			maxV = st
		}
		if en > maxV {
			maxV = en
		}
		bars = append(bars, bar{step: s, start: st, end: en})
	}
	if maxV <= minV {
		maxV = minV + 10
	}
	maxV *= 1.15

	yOf := func(v float64) float64 { return padTop + plotH - ((v-minV)/(maxV-minV))*plotH }
	slotW := plotW / float64(len(bars))
	barW := math.Min(64.0, slotW*0.58)

	var b strings.Builder
	fmt.Fprintf(&b, `<svg class="pulse-chart-svg" viewBox="0 0 %.0f %.0f" role="img" aria-label="Waterfall bridge chart">`, w, h)

	for i := 0; i <= 4; i++ {
		val := minV + (maxV-minV)*float64(i)/4.0
		y := yOf(val)
		fmt.Fprintf(&b, `<line class="pulse-svg-grid" x1="%.1f" y1="%.1f" x2="%.1f" y2="%.1f" stroke-width="1"/>`, padL, y, w-padR, y)
		fmt.Fprintf(&b, `<text class="pulse-svg-axis" x="%.1f" y="%.1f" text-anchor="end" font-size="10">%s%.0fK</text>`, padL-8, y+3.5, html.EscapeString(prefix), val)
	}

	for i, br := range bars {
		cx := padL + (float64(i)+0.5)*slotW
		x := cx - barW/2
		top := yOf(math.Max(br.start, br.end))
		bot := yOf(math.Min(br.start, br.end))
		bh := math.Max(3.0, bot-top)

		fill := "#0d9488"
		valText := fmt.Sprintf("+%s%.0fK", prefix, br.step.Delta)
		if br.step.IsTotal {
			fill = "#6366f1"
			valText = fmt.Sprintf("%s%.0fK", prefix, br.end)
		} else if br.step.Delta < 0 {
			fill = "#e11d48"
			valText = fmt.Sprintf("-%s%.0fK", prefix, math.Abs(br.step.Delta))
		}

		// Connector bridge from previous bar's end to current start.
		if i > 0 {
			prevRight := padL + (float64(i)-0.5)*slotW + barW/2
			connY := yOf(bars[i-1].end)
			fmt.Fprintf(&b, `<line class="pulse-svg-edge" x1="%.1f" y1="%.1f" x2="%.1f" y2="%.1f" stroke-width="1.2" stroke-dasharray="3,3"/>`, prevRight, connY, x, connY)
		}

		fmt.Fprintf(&b, `<rect x="%.1f" y="%.1f" width="%.1f" height="%.1f" rx="5" fill="%s"><title>%s: %s</title></rect>`,
			x, top, barW, bh, fill, html.EscapeString(br.step.Label), html.EscapeString(valText))
		fmt.Fprintf(&b, `<text class="pulse-svg-label" x="%.1f" y="%.1f" text-anchor="middle" font-size="10.5" font-weight="700">%s</text>`, cx, top-7, html.EscapeString(valText))
		fmt.Fprintf(&b, `<text class="pulse-svg-axis" x="%.1f" y="%.1f" text-anchor="middle" font-size="10.5">%s</text>`, cx, h-14, html.EscapeString(br.step.Label))
	}

	b.WriteString(`</svg>`)
	return trustedSVG(b.String())
}

// DonutSlice defines one segment of a Donut chart.
type DonutSlice struct {
	Label string
	Value float64
	Color string
}

// Donut renders a crisp SVG ring chart with center KPI readout and side legend.
func Donut(slices []DonutSlice, centerLabel, centerValue string) template.HTML {
	total := 0.0
	for _, s := range slices {
		if s.Value > 0 {
			total += s.Value
		}
	}
	if total <= 0 {
		return emptySVG("No breakdown data")
	}

	const (
		w, h   = 440.0, 220.0
		cx, cy = 115.0, 110.0
		r      = 72.0
		stroke = 24.0
	)
	circ := 2.0 * math.Pi * r
	defaultCols := []string{"#6366f1", "#0d9488", "#f59e0b", "#e11d48", "#8b5cf6", "#06b6d4"}

	var b strings.Builder
	fmt.Fprintf(&b, `<svg class="pulse-chart-svg" viewBox="0 0 %.0f %.0f" role="img" aria-label="Donut breakdown chart">`, w, h)

	// Background track.
	fmt.Fprintf(&b, `<circle class="pulse-svg-grid" cx="%.1f" cy="%.1f" r="%.1f" fill="none" stroke-width="%.1f"/>`, cx, cy, r, stroke)

	offset := 0.0
	for i, s := range slices {
		if s.Value <= 0 {
			continue
		}
		col := sanitizeSVGColor(s.Color, defaultCols[i%len(defaultCols)])
		frac := s.Value / total
		segLen := frac * circ
		fmt.Fprintf(&b, `<circle cx="%.1f" cy="%.1f" r="%.1f" fill="none" stroke="%s" stroke-width="%.1f" stroke-dasharray="%.2f %.2f" stroke-dashoffset="%.2f" transform="rotate(-90 %.1f %.1f)"><title>%s: %.1f%%</title></circle>`,
			cx, cy, r, html.EscapeString(col), stroke, segLen, circ-segLen, -offset, cx, cy, html.EscapeString(s.Label), frac*100)
		offset += segLen
	}

	// Center KPI text.
	fmt.Fprintf(&b, `<text class="pulse-svg-label" x="%.1f" y="%.1f" text-anchor="middle" font-size="20" font-weight="700">%s</text>`, cx, cy+4, html.EscapeString(centerValue))
	fmt.Fprintf(&b, `<text class="pulse-svg-axis" x="%.1f" y="%.1f" text-anchor="middle" font-size="10.5">%s</text>`, cx, cy+22, html.EscapeString(centerLabel))

	// Right-side aligned legend.
	for i, s := range slices {
		if s.Value <= 0 {
			continue
		}
		col := sanitizeSVGColor(s.Color, defaultCols[i%len(defaultCols)])
		ly := 46.0 + float64(i)*30.0
		pct := (s.Value / total) * 100.0
		fmt.Fprintf(&b, `<rect x="225" y="%.1f" width="12" height="12" rx="3" fill="%s"/>`, ly-10, html.EscapeString(col))
		fmt.Fprintf(&b, `<text class="pulse-svg-label" x="245" y="%.1f" font-size="12" font-weight="600">%s</text>`, ly, html.EscapeString(s.Label))
		fmt.Fprintf(&b, `<text class="pulse-svg-axis" x="424" y="%.1f" text-anchor="end" font-size="11.5">%.1f%%</text>`, ly, pct)
	}

	b.WriteString(`</svg>`)
	return trustedSVG(b.String())
}

func emptySVG(msg string) template.HTML {
	return trustedSVG(fmt.Sprintf(`<svg class="pulse-chart-svg" viewBox="0 0 400 80"><text class="pulse-svg-axis" x="200" y="44" text-anchor="middle" font-size="12">%s</text></svg>`, html.EscapeString(msg)))
}

// trustedSVG converts internally constructed SVG markup (with html.EscapeString
// applied to all user-supplied text labels) into template.HTML for embedding.
func trustedSVG(s string) template.HTML {
	// #nosec G203 -- SVG markup is generated server-side with html.EscapeString on all dynamic text.
	return template.HTML(s)
}
