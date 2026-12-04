package app

import (
	"context"
	"sort"

	"github.com/MegacoderKim/pulse/reactive"
)

// AppManifest is a typed, JSON-serializable structural description of a Pulse
// application designed to be legible to both Go developers and AI agents
// (RFC-001 §6.1).
type AppManifest struct {
	Name        string                 `json:"name"`
	Version     string                 `json:"version"`
	Description string                 `json:"description,omitempty"`
	BasePath    string                 `json:"base_path,omitempty"`
	Modules     []string               `json:"modules"`
	Inputs      []InputManifest        `json:"inputs"`
	Outputs     []OutputManifest       `json:"outputs"`
	Actions     []ActionManifest       `json:"actions,omitempty"`
	Routes      []RouteManifest        `json:"routes"`
	Graph       reactive.GraphSnapshot `json:"graph"`
	Mermaid     string                 `json:"mermaid"`
}

// InputManifest describes one typed reactive input.
type InputManifest struct {
	Name        string           `json:"name"`
	Label       string           `json:"label"`
	Kind        InputKind        `json:"kind"`
	Default     any              `json:"default"`
	Constraints InputConstraints `json:"constraints,omitempty"`
}

// OutputManifest describes one server-rendered reactive output region.
type OutputManifest struct {
	ID       string   `json:"id"`
	TargetID string   `json:"target_id"`
	Template string   `json:"template"`
	Swap     string   `json:"swap"`
	Deps     []string `json:"deps,omitempty"`
}

// RouteManifest describes an HTTP route exposed by the application.
type RouteManifest struct {
	Method      string `json:"method"`
	Pattern     string `json:"pattern"`
	Description string `json:"description"`
}

const inspectingKey ctxKey = "pulse_inspecting"

func withInspecting(ctx context.Context) context.Context {
	return context.WithValue(ctx, inspectingKey, true)
}

// IsInspecting reports whether ctx belongs to a manifest inspection pass rather
// than a live user request. Connectors and computed helpers can check this to
// ensure database or network I/O never executes during manifest discovery even
// when Config.ManifestEvaluateOutputs is enabled.
func IsInspecting(ctx context.Context) bool {
	if ctx == nil {
		return false
	}
	v, _ := ctx.Value(inspectingKey).(bool)
	return v
}

// Manifest constructs a complete AppManifest from the app's registered inputs,
// outputs, actions, routes, static dependency links (RegisterOutputs /
// RegisterComputed / WithDeps / WithInputDeps / Graph.Link), and any
// already-observed edges from active session runtimes.
//
// When outputs or computed nodes are declared structurally via RegisterOutputs
// or RegisterComputed, Manifest builds the graph without invoking any OnSession
// or OnSessionInit hooks at all. Even when falling back to OnSession structural
// wiring, OnSessionInit hooks are never invoked and output callbacks are never
// evaluated by default (unless Config.ManifestEvaluateOutputs or
// WithPureManifestEval() is explicitly enabled).
func (a *App) Manifest(ctx context.Context) AppManifest {
	if ctx == nil {
		ctx = context.Background()
	}

	var (
		graph   *reactive.Graph
		outputs []OutputManifest
	)

	if len(a.declaredOutputs) > 0 || len(a.declaredComputeds) > 0 {
		// Pure structural manifest: never invokes OnSession or OnSessionInit hooks.
		graph = reactive.NewGraph()
		for _, name := range a.inputOrder {
			graph.DeclareNode(name, reactive.KindSignal)
		}
		for _, cd := range a.declaredComputeds {
			graph.DeclareNode(cd.id, reactive.KindComputed)
			for _, dep := range cd.deps {
				graph.Link(dep, cd.id)
			}
		}
		for _, id := range a.declaredOutputOrder {
			def := a.declaredOutputs[id]
			nodeID := "out:" + def.ID
			graph.DeclareNode(nodeID, reactive.KindComputed)
			for _, dep := range def.Deps {
				graph.Link(dep, nodeID)
			}
		}
		if liveSnap, ok := a.latestLiveGraphSnapshot(); ok {
			for _, n := range liveSnap.Nodes {
				graph.DeclareNode(n.ID, n.Kind)
			}
			for _, edge := range liveSnap.Edges {
				graph.Link(edge.From, edge.To)
			}
		}

		graphSnap := graph.Inspect()
		nodeDeps := make(map[string][]string, len(graphSnap.Nodes))
		for _, n := range graphSnap.Nodes {
			nodeDeps[n.ID] = n.Deps
		}
		outputs = make([]OutputManifest, 0, len(a.declaredOutputOrder))
		for _, id := range a.declaredOutputOrder {
			def := a.declaredOutputs[id]
			outputs = append(outputs, OutputManifest{
				ID:       def.ID,
				TargetID: def.TargetID,
				Template: def.Template,
				Swap:     def.Swap,
				Deps:     nodeDeps["out:"+def.ID],
			})
		}
	} else {
		rt := a.newManifestRuntime()
		graph = rt.Graph

		// Merge any dependency edges already observed on active live runtimes
		// (read-only snapshot — zero callback evaluations, zero DB or HTTP I/O).
		if liveSnap, ok := a.latestLiveGraphSnapshot(); ok {
			for _, n := range liveSnap.Nodes {
				graph.DeclareNode(n.ID, n.Kind)
			}
			for _, edge := range liveSnap.Edges {
				graph.Link(edge.From, edge.To)
			}
		}

		// Only evaluate outputs explicitly marked safe for dry-run inspection.
		inspectCtx := withInspecting(ctx)
		for _, out := range rt.orderedOutputs() {
			if a.cfg.ManifestEvaluateOutputs || out.evalOnManifest {
				_, _ = out.computed.GetContext(inspectCtx)
			}
		}

		graphSnap := graph.Inspect()
		nodeDeps := make(map[string][]string, len(graphSnap.Nodes))
		for _, n := range graphSnap.Nodes {
			nodeDeps[n.ID] = n.Deps
		}
		outputs = make([]OutputManifest, 0, len(rt.outputOrder))
		for _, out := range rt.orderedOutputs() {
			outputs = append(outputs, OutputManifest{
				ID:       out.ID,
				TargetID: out.TargetID,
				Template: out.Template,
				Swap:     out.Swap,
				Deps:     nodeDeps[out.nodeID()],
			})
		}
	}

	graphSnap := graph.Inspect()

	inputs := make([]InputManifest, 0, len(a.inputOrder))
	for _, name := range a.inputOrder {
		spec := a.inputs[name]
		inputs = append(inputs, InputManifest{
			Name:        spec.Name(),
			Label:       spec.Label(),
			Kind:        spec.Kind(),
			Default:     spec.DefaultAny(),
			Constraints: spec.Constraints(),
		})
	}

	routes := []RouteManifest{
		{Method: "GET", Pattern: a.pathFor("/"), Description: "Render main application page"},
		{Method: "POST", Pattern: a.pathFor("/_pulse/input/{name}"), Description: "Update one typed input and return invalidated HTMX OOB output fragments"},
		{Method: "POST", Pattern: a.pathFor("/_pulse/inputs"), Description: "Batch-update multiple inputs and return invalidated HTMX OOB output fragments"},
		{Method: "POST", Pattern: a.pathFor("/_pulse/action/{name}"), Description: "Invoke a named server action and refresh affected outputs"},
		{Method: "POST", Pattern: a.pathFor("/_pulse/reset"), Description: "Reset session inputs to defaults"},
		{Method: "GET", Pattern: a.pathFor("/healthz"), Description: "Health check and operational metrics"},
	}
	if a.cfg.EnableManifest {
		routes = append(routes, RouteManifest{
			Method:      "GET",
			Pattern:     a.pathFor("/_pulse/manifest"),
			Description: "Machine-readable AppManifest and reactive dependency graph",
		})
	}
	if a.cfg.Telemetry != nil {
		routes = append(routes, RouteManifest{
			Method:      "GET",
			Pattern:     a.pathFor("/metrics"),
			Description: "Prometheus exposition metrics for HTTP, reactive flushes, and actions",
		})
	}
	routes = append(routes, a.extraRoutes...)

	actions := make([]ActionManifest, 0, len(a.actionOrder))
	for _, name := range a.actionOrder {
		def := a.actions[name]
		actions = append(actions, ActionManifest{
			Name:         def.Name,
			Description:  def.Description,
			RequiredRole: def.RequiredRole,
			Endpoint:     a.pathFor("/_pulse/action/" + def.Name),
		})
	}

	mods := append([]string(nil), a.moduleNames...)
	sort.Strings(mods)

	return AppManifest{
		Name:        a.cfg.Name,
		Version:     a.cfg.Version,
		Description: a.cfg.Description,
		BasePath:    a.cfg.BasePath,
		Modules:     mods,
		Inputs:      inputs,
		Outputs:     outputs,
		Actions:     actions,
		Routes:      routes,
		Graph:       graphSnap,
		Mermaid:     graph.Mermaid(),
	}
}

// latestLiveGraphSnapshot returns a read-only GraphSnapshot from the most
// recently active cached session runtime that already has observed edges.
func (a *App) latestLiveGraphSnapshot() (reactive.GraphSnapshot, bool) {
	a.rtMu.RLock()
	var bestRT *Runtime
	for _, entry := range a.runtimes {
		if entry == nil || entry.rt == nil {
			continue
		}
		if bestRT == nil {
			bestRT = entry.rt
		}
	}
	// Prefer the most recently used cached runtime when multiple exist.
	if len(a.runtimes) > 1 {
		var bestEntry *cachedRuntime
		for _, entry := range a.runtimes {
			if entry == nil || entry.rt == nil {
				continue
			}
			if bestEntry == nil || entry.lastUsed.After(bestEntry.lastUsed) {
				bestEntry = entry
			}
		}
		if bestEntry != nil {
			bestRT = bestEntry.rt
		}
	}
	a.rtMu.RUnlock()

	if bestRT == nil {
		return reactive.GraphSnapshot{}, false
	}
	snap := bestRT.Graph.Inspect()
	if len(snap.Edges) == 0 {
		return reactive.GraphSnapshot{}, false
	}
	return snap, true
}
