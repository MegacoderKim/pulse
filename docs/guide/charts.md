# Complex Server-Rendered SVG Charts & Dark Mode (`charts/`)

Pulse ships a reusable, zero-dependency **`charts/`** package rendering publication-grade SVG visualizations entirely on the server in Go—with automatic **Light & Dark mode** theming via CSS custom properties (`var(--pulse-...)`) and zero JavaScript charting libraries.

## Built-In Dark Mode Toggler (`pulse.js` + `pulse.css`)

Include `/_pulse/assets/pulse.js` in `<head>` and add any button with `data-pulse-theme-toggle`:

```html
<link rel="stylesheet" href="/_pulse/assets/bulma.min.css">
<link rel="stylesheet" href="/_pulse/assets/pulse.css">
<script src="/_pulse/assets/pulse.js"></script>

<button type="button" class="button is-small is-light pulse-theme-btn" data-pulse-theme-toggle>
  ☾ Dark
</button>
```

`pulse.js` reads `localStorage` (falling back to OS `prefers-color-scheme`), sets `<html data-theme="light|dark">` before first paint, and syncs all Bulma surfaces, Pulse cards, reactive DAGs, and server-rendered SVG charts automatically.

## 6 Complex Charts in `charts/`

| Function | Visualization | Highlights |
|---|---|---|
| `charts.Candlestick(candles, smaFast, smaSlow)` | OHLC Financial Candlestick | Bull/bear bodies & wicks, dual Simple Moving Average overlays, synchronized volume histogram sub-chart, OHLCV tooltips |
| `charts.FanBand(points, unit)` | Probabilistic Forecast Fan | Historical actuals + forecast median + nested P10–P90 and P25–P75 confidence ribbons + split line |
| `charts.Heatmap(rows, cols, values, unit)` | 2D Intensity Matrix | 7×24 grid with 4-stop perceptual color ramp, rounded cells, hover tooltips, continuous gradient legend |
| `charts.BubbleScatter(points, xLabel, yLabel)` | Multi-Cluster Bubble Scatter | Proportional radii, mean quadrant crosshairs, OLS linear regression trendline with $R^2$ annotation |
| `charts.Waterfall(steps, prefix)` | Financial Bridge Waterfall | Floating positive/negative deltas, dashed bridge connectors, total pillars, value labels |
| `charts.Donut(slices, centerLabel, centerValue)` | Ring / Donut Breakdown | Precision SVG stroke-dasharray arcs, center KPI callout, aligned percentage legend |

!!! info "Safe SVG Color Validation (`charts.Donut`)"
    Caller-supplied `DonutSlice.Color` values are validated against safe CSS/SVG syntaxes (hex, `rgb`/`rgba`, `hsl`/`hsla`, ASCII named colors, and `var(--...)`) and HTML-escaped on both ring `stroke` and legend `fill` attributes. Unsupported or malformed values fall back automatically to Pulse's built-in palette.

## Try Charts Studio Locally

```bash
go run ./examples/charts-studio --dev
# open http://localhost:8085 and click "☾ Dark" in the navbar!
```
