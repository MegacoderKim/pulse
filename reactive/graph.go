// Package reactive implements Pulse's deterministic, goroutine-safe reactive
// kernel. It has zero dependencies on HTTP, HTML, sessions, or AI providers.
//
// Because Go intentionally does not provide goroutine-local storage, dependency
// tracking is passed explicitly via *ReadCtx (which embeds context.Context).
// This eliminates global mutable observer stacks, supports request cancellation,
// and keeps dependency graphs race-free under concurrent access.
package reactive

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
)

var (
	// ErrCycleDetected is returned when evaluating a Computed node encounters
	// itself in the active evaluation chain.
	ErrCycleDetected = errors.New("reactive: dependency cycle detected")

	// ErrDuplicateNode is panicked/returned when registering two nodes with the
	// same ID in one Graph.
	ErrDuplicateNode = errors.New("reactive: duplicate node id")
)

// NodeKind identifies the role of a node inside a reactive Graph.
type NodeKind string

const (
	KindSignal   NodeKind = "signal"
	KindComputed NodeKind = "computed"
	KindEffect   NodeKind = "effect"
)

// node is the internal metadata record stored in Graph for every Signal,
// Computed, and Effect.
type node struct {
	id        string
	kind      NodeKind
	order     int
	deps      map[string]struct{}
	subs      map[string]struct{}
	dirty     bool
	evalCount uint64
	lastErr   string

	// markDirty is invoked during invalidation propagation for computed/effect nodes.
	markDirty func()
	// runEffect is set for KindEffect nodes to run during flush.
	runEffect func(ctx context.Context) error
}

// NodeInfo is an immutable, JSON-serializable description of a reactive node.
type NodeInfo struct {
	ID        string   `json:"id"`
	Kind      NodeKind `json:"kind"`
	Dirty     bool     `json:"dirty"`
	EvalCount uint64   `json:"eval_count"`
	Deps      []string `json:"deps,omitempty"`
	Subs      []string `json:"subs,omitempty"`
	LastError string   `json:"last_error,omitempty"`
}

// Edge represents a directed dependency from Source -> Target (Target depends on Source).
type Edge struct {
	From string `json:"from"`
	To   string `json:"to"`
}

// GraphSnapshot is a point-in-time structural view of the reactive graph.
type GraphSnapshot struct {
	Epoch uint64     `json:"epoch"`
	Nodes []NodeInfo `json:"nodes"`
	Edges []Edge     `json:"edges"`
}

// ChangeSet summarizes the exact effect of a Signal mutation or Batch transaction.
type ChangeSet struct {
	Epoch          uint64   `json:"epoch"`
	ChangedSignals []string `json:"changed_signals"`
	Invalidated    []string `json:"invalidated"`
	EffectsRun     []string `json:"effects_run,omitempty"`
}

// HasInvalidated reports whether the given node ID was invalidated in this change set.
func (c *ChangeSet) HasInvalidated(id string) bool {
	if c == nil {
		return false
	}
	for _, n := range c.Invalidated {
		if n == id {
			return true
		}
	}
	return false
}

// ReadCtx carries both a standard context.Context (for cancellation/deadlines)
// and dependency-recording state for the currently evaluating Computed or Effect.
type ReadCtx struct {
	context.Context
	graph        *Graph
	observer     string
	evalStack    []string
	recordedDeps map[string]struct{}
}

// NewReadCtx constructs a standalone ReadCtx for top-level reads outside a
// Computed or Effect callback.
func NewReadCtx(ctx context.Context) *ReadCtx {
	if ctx == nil {
		ctx = context.Background()
	}
	return &ReadCtx{Context: ctx}
}

func (r *ReadCtx) recordDep(id string) {
	if r == nil || r.observer == "" || r.observer == id {
		return
	}
	if r.recordedDeps == nil {
		r.recordedDeps = make(map[string]struct{})
	}
	r.recordedDeps[id] = struct{}{}
}

func (r *ReadCtx) inStack(id string) bool {
	if r == nil {
		return false
	}
	for _, s := range r.evalStack {
		if s == id {
			return true
		}
	}
	return false
}

func (r *ReadCtx) cyclePath(id string) string {
	chain := append(append([]string(nil), r.evalStack...), id)
	return strings.Join(chain, " -> ")
}

// Graph coordinates reactive signals, computed values, effects, dependency
// edges, and glitch-free invalidation for a single isolated runtime (such as
// one user session or unit test).
type Graph struct {
	mu           sync.Mutex
	epoch        uint64
	nextOrder    int
	nodes        map[string]*node
	pendingLinks [][2]string
	batchDepth   int
	batchChanged map[string]struct{}
	batchDirty   map[string]struct{}
}

// NewGraph creates an empty reactive Graph.
func NewGraph() *Graph {
	return &Graph{
		nodes: make(map[string]*node),
	}
}

// Epoch returns the current monotonic mutation version of the graph.
func (g *Graph) Epoch() uint64 {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.epoch
}

// InvalidateAll marks every Computed and Effect node in the graph dirty and
// increments the epoch. Use when an external data source (file upload, DB
// write) changed outside a Signal.
func (g *Graph) InvalidateAll() {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.epoch++
	for _, n := range g.nodes {
		if n.kind != KindSignal {
			n.dirty = true
			if n.markDirty != nil {
				n.markDirty()
			}
		}
	}
}

func (g *Graph) registerNodeLocked(id string, kind NodeKind) *node {
	if id == "" {
		panic("reactive: node id must not be empty")
	}
	if _, exists := g.nodes[id]; exists {
		panic(fmt.Sprintf("%v: %q", ErrDuplicateNode, id))
	}
	n := &node{
		id:    id,
		kind:  kind,
		order: g.nextOrder,
		deps:  make(map[string]struct{}),
		subs:  make(map[string]struct{}),
		dirty: kind != KindSignal,
	}
	g.nextOrder++
	g.nodes[id] = n
	g.resolvePendingLinksLocked()
	return n
}

// DeclareNode ensures a structural node exists in the graph for static
// inspection without registering any live evaluation closure. If id already
// exists, DeclareNode is a no-op.
func (g *Graph) DeclareNode(id string, kind NodeKind) {
	if id == "" {
		return
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if _, exists := g.nodes[id]; exists {
		return
	}
	g.registerNodeLocked(id, kind)
}

// replaceDepsLocked updates targetID's upstream dependencies to match newDeps
// while keeping reverse subscriber edges in sync.
func (g *Graph) replaceDepsLocked(targetID string, newDeps map[string]struct{}) {
	target, ok := g.nodes[targetID]
	if !ok {
		return
	}
	// Remove stale dependency edges.
	for oldDep := range target.deps {
		if _, keep := newDeps[oldDep]; !keep {
			delete(target.deps, oldDep)
			if depNode, exists := g.nodes[oldDep]; exists {
				delete(depNode.subs, targetID)
			}
		}
	}
	// Add new dependency edges.
	for depID := range newDeps {
		if depID == targetID {
			continue
		}
		depNode, exists := g.nodes[depID]
		if !exists {
			continue
		}
		target.deps[depID] = struct{}{}
		depNode.subs[targetID] = struct{}{}
	}
}

// Link explicitly registers a static dependency edge: target depends on source.
// This allows dependency graphs to be inspected before first evaluation. If
// either node has not been registered yet, the link is queued and resolved
// automatically once both nodes exist (supporting forward references).
func (g *Graph) Link(sourceID, targetID string) {
	if sourceID == "" || targetID == "" || sourceID == targetID {
		return
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	src, ok1 := g.nodes[sourceID]
	dst, ok2 := g.nodes[targetID]
	if !ok1 || !ok2 {
		g.pendingLinks = append(g.pendingLinks, [2]string{sourceID, targetID})
		return
	}
	dst.deps[sourceID] = struct{}{}
	src.subs[targetID] = struct{}{}
}

func (g *Graph) resolvePendingLinksLocked() {
	if len(g.pendingLinks) == 0 {
		return
	}
	remaining := g.pendingLinks[:0]
	for _, edge := range g.pendingLinks {
		src, ok1 := g.nodes[edge[0]]
		dst, ok2 := g.nodes[edge[1]]
		if ok1 && ok2 {
			dst.deps[edge[0]] = struct{}{}
			src.subs[edge[1]] = struct{}{}
		} else {
			remaining = append(remaining, edge)
		}
	}
	g.pendingLinks = remaining
}

// markDownstreamLocked performs a breadth-first traversal from startID,
// marking every transitive subscriber dirty and returning them in topological
// discovery order.
func (g *Graph) markDownstreamLocked(startID string) []string {
	start, ok := g.nodes[startID]
	if !ok {
		return nil
	}
	visited := make(map[string]struct{})
	queue := sortedKeys(start.subs)
	var invalidated []string

	for len(queue) > 0 {
		currID := queue[0]
		queue = queue[1:]
		if _, seen := visited[currID]; seen {
			continue
		}
		visited[currID] = struct{}{}

		curr, exists := g.nodes[currID]
		if !exists {
			continue
		}
		curr.dirty = true
		if curr.markDirty != nil {
			curr.markDirty()
		}
		invalidated = append(invalidated, currID)

		for _, subID := range sortedKeys(curr.subs) {
			if _, seen := visited[subID]; !seen {
				queue = append(queue, subID)
			}
		}
	}
	return invalidated
}

// Inspect returns a deterministic snapshot of all nodes and edges in the Graph.
func (g *Graph) Inspect() GraphSnapshot {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.resolvePendingLinksLocked()

	ordered := make([]*node, 0, len(g.nodes))
	for _, n := range g.nodes {
		ordered = append(ordered, n)
	}
	sort.Slice(ordered, func(i, j int) bool {
		return ordered[i].order < ordered[j].order
	})

	snap := GraphSnapshot{
		Epoch: g.epoch,
		Nodes: make([]NodeInfo, 0, len(ordered)),
	}
	for _, n := range ordered {
		deps := sortedKeys(n.deps)
		subs := sortedKeys(n.subs)
		snap.Nodes = append(snap.Nodes, NodeInfo{
			ID:        n.id,
			Kind:      n.kind,
			Dirty:     n.dirty,
			EvalCount: n.evalCount,
			Deps:      deps,
			Subs:      subs,
			LastError: n.lastErr,
		})
		for _, sub := range subs {
			snap.Edges = append(snap.Edges, Edge{From: n.id, To: sub})
		}
	}
	return snap
}

// Mermaid renders the reactive graph as a Mermaid flowchart string suitable
// for human inspection, documentation, and AI-agent diagnostics.
func (g *Graph) Mermaid() string {
	snap := g.Inspect()
	var b strings.Builder
	b.WriteString("flowchart LR\n")
	for _, n := range snap.Nodes {
		safe := sanitizeMermaidID(n.ID)
		switch n.Kind {
		case KindSignal:
			fmt.Fprintf(&b, "  %s([\"%s (signal)\"])\n", safe, n.ID)
		case KindComputed:
			fmt.Fprintf(&b, "  %s[\"%s (computed)\"]\n", safe, n.ID)
		case KindEffect:
			fmt.Fprintf(&b, "  %s{{\"%s (effect)\"}}\n", safe, n.ID)
		}
	}
	for _, e := range snap.Edges {
		fmt.Fprintf(&b, "  %s --> %s\n", sanitizeMermaidID(e.From), sanitizeMermaidID(e.To))
	}
	return b.String()
}

func sanitizeMermaidID(id string) string {
	r := strings.NewReplacer("-", "_", ".", "_", "/", "_", ":", "_", " ", "_")
	return "n_" + r.Replace(id)
}

func sortedKeys(m map[string]struct{}) []string {
	if len(m) == 0 {
		return nil
	}
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
