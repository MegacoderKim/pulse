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

// Manifest constructs a complete AppManifest by composing:
//  1. Structural declarations registered via RegisterInputs, RegisterComputed,
//     and RegisterOutputs.
//  2. Structural output bindings registered by legacy OnSession hooks (invoked
//     with rt.Inspecting() == true).
//  3. Read-only observed edges and output metadata from any already-active
//     live session runtime.
//
// I/O guarantees:
//   - Output callbacks (rt.Output) are NEVER evaluated by default unless
//     Config.ManifestEvaluateOutputs or WithPureManifestEval() is explicitly set.
//   - OnSessionInit hooks are NEVER invoked during Manifest or `pulse inspect`.
//     Connected modules should declare structure via RegisterOutputs /
//     RegisterComputed and perform live connector initialization and binding in
//     OnSessionInit.
//   - Legacy OnSession hooks DO execute during manifest discovery to preserve
//     backwards compatibility with existing modules; avoid running DB or
//     network I/O directly inside an OnSession hook body (move it to
//     OnSessionInit or guard with if !rt.Inspecting()).
func (a *App) Manifest(ctx context.Context) AppManifest {
	if ctx == nil {
		ctx = context.Background()
	}

	// Build manifest runtime: runs only legacy OnSession hooks (never OnSessionInit).
	// When an app places all live wiring in OnSessionInit + RegisterOutputs,
	// a.sessionWiring is empty and zero session hooks execute.
	rt := a.newManifestRuntime()
	graph := rt.Graph

	// Apply app-level structural declarations so modules using RegisterComputed /
	// RegisterOutputs + OnSessionInit compose seamlessly with legacy OnSession modules.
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

	// Merge any observed nodes, edges, and output metadata from an active live
	// session runtime (read-only snapshot — zero callback evaluations, zero I/O).
	liveSnap, liveOutputs, hasLive := a.latestLiveRuntimeSnapshot()
	if hasLive {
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

	// Compose outputs without dropping either declared or legacy/live outputs.
	seenOut := make(map[string]struct{})
	outputs := make([]OutputManifest, 0, len(a.declaredOutputOrder)+len(rt.outputOrder)+len(liveOutputs))
	for _, id := range a.declaredOutputOrder {
		def := a.declaredOutputs[id]
		seenOut[def.ID] = struct{}{}
		outputs = append(outputs, OutputManifest{
			ID:       def.ID,
			TargetID: def.TargetID,
			Template: def.Template,
			Swap:     def.Swap,
			Deps:     nodeDeps["out:"+def.ID],
		})
	}
	for _, out := range rt.orderedOutputs() {
		if _, dup := seenOut[out.ID]; dup {
			continue
		}
		seenOut[out.ID] = struct{}{}
		outputs = append(outputs, OutputManifest{
			ID:       out.ID,
			TargetID: out.TargetID,
			Template: out.Template,
			Swap:     out.Swap,
			Deps:     nodeDeps[out.nodeID()],
		})
	}
	for _, lo := range liveOutputs {
		if _, dup := seenOut[lo.ID]; dup {
			continue
		}
		seenOut[lo.ID] = struct{}{}
		lo.Deps = nodeDeps["out:"+lo.ID]
		outputs = append(outputs, lo)
	}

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

// latestLiveRuntimeSnapshot returns a read-only GraphSnapshot and output
// metadata list from the most recently active cached session runtime.
func (a *App) latestLiveRuntimeSnapshot() (reactive.GraphSnapshot, []OutputManifest, bool) {
	a.rtMu.RLock()
	var bestEntry *cachedRuntime
	for _, entry := range a.runtimes {
		if entry == nil || entry.rt == nil {
			continue
		}
		if bestEntry == nil || entry.lastUsed.After(bestEntry.lastUsed) {
			bestEntry = entry
		}
	}
	var bestRT *Runtime
	if bestEntry != nil {
		bestRT = bestEntry.rt
	}
	a.rtMu.RUnlock()

	if bestRT == nil {
		return reactive.GraphSnapshot{}, nil, false
	}

	bestRT.mu.Lock()
	snap := bestRT.Graph.Inspect()
	ordered := bestRT.orderedOutputs()
	liveOut := make([]OutputManifest, 0, len(ordered))
	for _, out := range ordered {
		liveOut = append(liveOut, OutputManifest{
			ID:       out.ID,
			TargetID: out.TargetID,
			Template: out.Template,
			Swap:     out.Swap,
		})
	}
	bestRT.mu.Unlock()

	if len(snap.Edges) == 0 && len(liveOut) == 0 {
		return reactive.GraphSnapshot{}, nil, false
	}
	return snap, liveOut, true
}
