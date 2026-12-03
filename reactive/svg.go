package reactive

import (
	"fmt"
	"html"
	"strings"
)

// SVG renders a zero-JS, self-contained layered SVG diagram of the reactive
// dependency DAG so dashboards can display live reactive graphs completely
// offline without requiring Mermaid.js in the browser.
func (g *Graph) SVG() string {
	snap := g.Inspect()
	if len(snap.Nodes) == 0 {
		return `<svg class="pulse-chart-svg" viewBox="0 0 320 60" role="img" aria-label="Empty reactive graph"><text x="160" y="34" text-anchor="middle" fill="#64748b" font-size="12">Empty reactive graph</text></svg>`
	}

	// Assign each node to a left-to-right column layer:
	// 0 = Signals, 1 = Intermediate Computed, 2 = Output Computed / Effects.
	depsMap := make(map[string][]string, len(snap.Nodes))
	subsMap := make(map[string][]string, len(snap.Nodes))
	for _, n := range snap.Nodes {
		depsMap[n.ID] = n.Deps
		subsMap[n.ID] = n.Subs
	}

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

	// Compact empty middle layer when signals point straight to sinks.
	var activeCols [][]NodeInfo
	for _, col := range layers {
		if len(col) > 0 {
			activeCols = append(activeCols, col)
		}
	}

	const (
		boxW    = 148.0
		boxH    = 28.0
		colGap  = 64.0
		rowGap  = 12.0
		padX    = 16.0
		padY    = 18.0
	)

	maxRows := 1
	for _, col := range activeCols {
		if len(col) > maxRows {
			maxRows = len(col)
		}
	}

	width := padX*2 + float64(len(activeCols))*boxW + float64(len(activeCols)-1)*colGap
	height := padY*2 + float64(maxRows)*boxH + float64(maxRows-1)*rowGap

	type pos struct{ x, y float64 }
	coords := make(map[string]pos, len(snap.Nodes))

	for ci, col := range activeCols {
		colH := float64(len(col))*boxH + float64(len(col)-1)*rowGap
		startY := (height - colH) / 2.0
		x := padX + float64(ci)*(boxW+colGap)
		for ri, n := range col {
			y := startY + float64(ri)*(boxH+rowGap)
			coords[n.ID] = pos{x: x, y: y}
		}
	}

	var b strings.Builder
	fmt.Fprintf(&b, `<svg class="pulse-chart-svg" viewBox="0 0 %.0f %.0f" role="img" aria-label="Reactive dependency graph">`, width, height)
	b.WriteString(`<defs><marker id="pulseArrow" viewBox="0 0 10 10" refX="9" refY="5" markerWidth="6" markerHeight="6" orient="auto-start-reverse"><path d="M 0 1 L 10 5 L 0 9 z" fill="#94a3b8"/></marker></defs>`)

	// Draw smooth cubic Bezier dependency edges first (behind boxes).
	for _, e := range snap.Edges {
		from, ok1 := coords[e.From]
		to, ok2 := coords[e.To]
		if !ok1 || !ok2 {
			continue
		}
		x1, y1 := from.x+boxW, from.y+boxH/2.0
		x2, y2 := to.x-2, to.y+boxH/2.0
		cx := (x1 + x2) / 2.0
		fmt.Fprintf(&b, `<path d="M %.1f %.1f C %.1f %.1f, %.1f %.1f, %.1f %.1f" fill="none" stroke="#94a3b8" stroke-width="1.4" marker-end="url(#pulseArrow)"/>`,
			x1, y1, cx, y1, cx, y2, x2, y2)
	}

	// Draw nodes with clear visual encoding by kind.
	for _, col := range activeCols {
		for _, n := range col {
			p := coords[n.ID]
			fill, stroke, textCol, rx := "#f8fafc", "#cbd5e1", "#0f172a", 6.0
			switch {
			case n.Kind == KindSignal:
				fill, stroke, textCol, rx = "#eef2ff", "#6366f1", "#312e81", 14.0
			case n.Kind == KindEffect:
				fill, stroke, textCol, rx = "#fef3c7", "#d97706", "#78350f", 4.0
			case strings.HasPrefix(n.ID, "out:"):
				fill, stroke, textCol, rx = "#f0fdfa", "#0d9488", "#134e4a", 6.0
			default:
				fill, stroke, textCol, rx = "#ffffff", "#4f46e5", "#1e1b4b", 6.0
			}
			label := strings.TrimPrefix(n.ID, "out:")
			if len(label) > 19 {
				label = label[:18] + "…"
			}
			fmt.Fprintf(&b, `<rect x="%.1f" y="%.1f" width="%.1f" height="%.1f" rx="%.1f" fill="%s" stroke="%s" stroke-width="1.5"><title>%s (%s)</title></rect>`,
				p.x, p.y, boxW, boxH, rx, fill, stroke, html.EscapeString(n.ID), n.Kind)
			fmt.Fprintf(&b, `<text x="%.1f" y="%.1f" text-anchor="middle" fill="%s" font-size="10.5" font-weight="600" font-family="inherit">%s</text>`,
				p.x+boxW/2.0, p.y+boxH/2.0+3.5, textCol, html.EscapeString(label))
		}
	}

	b.WriteString(`</svg>`)
	return b.String()
}
