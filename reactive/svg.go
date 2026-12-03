package reactive

import (
	"fmt"
	"html"
	"strings"
)

// SVG renders a zero-JS, self-contained layered SVG diagram of the reactive
// dependency DAG so every Pulse example and dashboard displays a crisp,
// interactive-tooltip reactive graph completely offline.
func (g *Graph) SVG() string {
	snap := g.Inspect()
	if len(snap.Nodes) == 0 {
		return `<svg class="pulse-chart-svg" viewBox="0 0 360 64" role="img" aria-label="Empty reactive graph"><text x="180" y="36" text-anchor="middle" fill="#64748b" font-size="12">Empty reactive graph</text></svg>`
	}

	// Assign each node to a left-to-right column layer:
	// 0 = Signals, 1 = Intermediate Computed, 2 = Output Computed / Effects.
	layers := [3][]NodeInfo{}
	for _, n := range snap.Nodes {
		switch {
		case n.Kind == KindSignal:
			layers[0] = append(layers[0], n)
		case n.Kind == KindEffect || len(n.Subs) == 0:
			layers[2] = append(layers[2], n)
		default:
			layers[1] = append(layers[1], n)
		}
	}

	var activeCols [][]NodeInfo
	for _, col := range layers {
		if len(col) > 0 {
			activeCols = append(activeCols, col)
		}
	}

	const (
		boxW    = 176.0
		boxH    = 32.0
		colGap  = 86.0
		rowGap  = 12.0
		padX    = 20.0
		padTop  = 40.0
		padBot  = 18.0
	)

	maxRows := 1
	for _, col := range activeCols {
		if len(col) > maxRows {
			maxRows = len(col)
		}
	}

	width := padX*2 + float64(len(activeCols))*boxW + float64(len(activeCols)-1)*colGap
	if width < 520 {
		width = 520
	}
	contentH := float64(maxRows)*boxH + float64(maxRows-1)*rowGap
	height := padTop + contentH + padBot

	type pos struct{ x, y float64 }
	coords := make(map[string]pos, len(snap.Nodes))

	totalColsW := float64(len(activeCols))*boxW + float64(len(activeCols)-1)*colGap
	startX := (width - totalColsW) / 2.0

	for ci, col := range activeCols {
		colH := float64(len(col))*boxH + float64(len(col)-1)*rowGap
		startY := padTop + (contentH-colH)/2.0
		x := startX + float64(ci)*(boxW+colGap)
		for ri, n := range col {
			y := startY + float64(ri)*(boxH+rowGap)
			coords[n.ID] = pos{x: x, y: y}
		}
	}

	var b strings.Builder
	fmt.Fprintf(&b, `<svg class="pulse-chart-svg" viewBox="0 0 %.0f %.0f" role="img" aria-label="Reactive dependency graph">`, width, height)
	b.WriteString(`<defs><marker id="pulseArrow" viewBox="0 0 10 10" refX="9" refY="5" markerWidth="6" markerHeight="6" orient="auto-start-reverse"><path d="M 0 1 L 10 5 L 0 9 z" fill="#94a3b8"/></marker></defs>`)

	// Compact top legend.
	b.WriteString(`<g transform="translate(20, 12)">`)
	b.WriteString(`<rect x="0" y="0" width="12" height="12" rx="6" fill="#eef2ff" stroke="#6366f1" stroke-width="1.4"/>`)
	b.WriteString(`<text x="18" y="10" fill="#475569" font-size="11" font-weight="600" font-family="inherit">Signal (input)</text>`)
	b.WriteString(`<rect x="122" y="0" width="12" height="12" rx="3" fill="#ffffff" stroke="#4f46e5" stroke-width="1.4"/>`)
	b.WriteString(`<text x="140" y="10" fill="#475569" font-size="11" font-weight="600" font-family="inherit">Computed (memoized)</text>`)
	b.WriteString(`<rect x="292" y="0" width="12" height="12" rx="3" fill="#f0fdfa" stroke="#0d9488" stroke-width="1.4"/>`)
	b.WriteString(`<text x="310" y="10" fill="#475569" font-size="11" font-weight="600" font-family="inherit">Output (HTMX OOB)</text>`)
	b.WriteString(`</g>`)

	// Smooth cubic Bezier edges behind nodes.
	for _, e := range snap.Edges {
		from, ok1 := coords[e.From]
		to, ok2 := coords[e.To]
		if !ok1 || !ok2 {
			continue
		}
		x1, y1 := from.x+boxW, from.y+boxH/2.0
		x2, y2 := to.x-2, to.y+boxH/2.0
		cx := (x1 + x2) / 2.0
		fmt.Fprintf(&b, `<path d="M %.1f %.1f C %.1f %.1f, %.1f %.1f, %.1f %.1f" fill="none" stroke="#94a3b8" stroke-width="1.6" marker-end="url(#pulseArrow)"/>`,
			x1, y1, cx, y1, cx, y2, x2, y2)
	}

	// Draw nodes.
	for _, col := range activeCols {
		for _, n := range col {
			p := coords[n.ID]
			fill, stroke, textCol, rx := "#f8fafc", "#cbd5e1", "#0f172a", 6.0
			switch {
			case n.Kind == KindSignal:
				fill, stroke, textCol, rx = "#eef2ff", "#6366f1", "#312e81", 16.0
			case n.Kind == KindEffect:
				fill, stroke, textCol, rx = "#fef3c7", "#d97706", "#78350f", 4.0
			case strings.HasPrefix(n.ID, "out:"):
				fill, stroke, textCol, rx = "#f0fdfa", "#0d9488", "#134e4a", 6.0
			default:
				fill, stroke, textCol, rx = "#ffffff", "#4f46e5", "#1e1b4b", 6.0
			}
			label := strings.TrimPrefix(n.ID, "out:")
			if len(label) > 22 {
				label = label[:21] + "…"
			}
			fmt.Fprintf(&b, `<rect x="%.1f" y="%.1f" width="%.1f" height="%.1f" rx="%.1f" fill="%s" stroke="%s" stroke-width="1.6"><title>%s (%s)</title></rect>`,
				p.x, p.y, boxW, boxH, rx, fill, stroke, html.EscapeString(n.ID), n.Kind)
			fmt.Fprintf(&b, `<text x="%.1f" y="%.1f" text-anchor="middle" fill="%s" font-size="11.5" font-weight="600" font-family="inherit">%s</text>`,
				p.x+boxW/2.0, p.y+boxH/2.0+4.0, textCol, html.EscapeString(label))
		}
	}

	b.WriteString(`</svg>`)
	return b.String()
}
