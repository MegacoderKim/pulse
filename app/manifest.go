package app

import (
	"context"
	"sort"

	"github.com/harrisonkimani/pulse/reactive"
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

// Manifest constructs a complete AppManifest by priming a fresh dry-run
// Runtime with default values so every reactive dependency edge is discovered.
func (a *App) Manifest(ctx context.Context) AppManifest {
	if ctx == nil {
		ctx = context.Background()
	}

	rt := a.newRuntime(nil)
	// Evaluate every output once so dynamic ReadCtx edges are recorded.
	for _, out := range rt.orderedOutputs() {
		_, _ = out.computed.GetContext(ctx)
	}

	graphSnap := rt.Graph.Inspect()
	nodeDeps := make(map[string][]string, len(graphSnap.Nodes))
	for _, n := range graphSnap.Nodes {
		nodeDeps[n.ID] = n.Deps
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

	outputs := make([]OutputManifest, 0, len(rt.outputOrder))
	for _, out := range rt.orderedOutputs() {
		outputs = append(outputs, OutputManifest{
			ID:       out.ID,
			TargetID: out.TargetID,
			Template: out.Template,
			Swap:     out.Swap,
			Deps:     nodeDeps[out.nodeID()],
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
		Mermaid:     rt.Graph.Mermaid(),
	}
}
