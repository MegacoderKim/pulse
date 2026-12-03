package reactive

import (
	"context"
	"sort"
)

// Effect represents a reactive side-effect that re-runs when any of its
// tracked dependencies change.
type Effect struct {
	graph     *Graph
	id        string
	fn        func(r *ReadCtx) error
	destroyed bool
}

// NewEffect registers a reactive Effect in g. Call Run once to perform the
// initial execution and capture its dependency set; subsequent upstream changes
// automatically re-run the effect on flush.
func NewEffect(g *Graph, id string, fn func(r *ReadCtx) error) *Effect {
	e := &Effect{
		graph: g,
		id:    id,
		fn:    fn,
	}

	g.mu.Lock()
	defer g.mu.Unlock()
	n := g.registerNodeLocked(id, KindEffect)
	n.runEffect = func(ctx context.Context) error {
		return e.Run(ctx)
	}

	return e
}

// ID returns the unique name of this effect inside its Graph.
func (e *Effect) ID() string { return e.id }

// Run executes the effect now, updating its tracked dependencies.
func (e *Effect) Run(ctx context.Context) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return err
	}

	e.graph.mu.Lock()
	if e.destroyed {
		e.graph.mu.Unlock()
		return nil
	}
	startEpoch := e.graph.epoch
	e.graph.mu.Unlock()

	childCtx := &ReadCtx{
		Context:      ctx,
		graph:        e.graph,
		observer:     e.id,
		evalStack:    []string{e.id},
		recordedDeps: make(map[string]struct{}),
	}

	err := e.fn(childCtx)

	e.graph.mu.Lock()
	defer e.graph.mu.Unlock()

	if !e.destroyed {
		e.graph.replaceDepsLocked(e.id, childCtx.recordedDeps)
		if n, ok := e.graph.nodes[e.id]; ok {
			n.evalCount++
			if err != nil {
				n.lastErr = err.Error()
			} else {
				n.lastErr = ""
			}
			if e.graph.epoch == startEpoch && ctx.Err() == nil {
				n.dirty = false
			}
		}
	}
	return err
}

// Destroy unsubscribes and removes this effect from the Graph so future
// mutations will no longer invoke it.
func (e *Effect) Destroy() {
	e.graph.mu.Lock()
	defer e.graph.mu.Unlock()
	if e.destroyed {
		return
	}
	e.destroyed = true
	e.graph.replaceDepsLocked(e.id, nil)
	delete(e.graph.nodes, e.id)
}

// flushDirtyEffects executes every dirty Effect present in candidateIDs in
// deterministic registration order.
func (g *Graph) flushDirtyEffects(ctx context.Context, candidateIDs []string) ([]string, error) {
	if len(candidateIDs) == 0 {
		return nil, nil
	}

	type effectTarget struct {
		id    string
		order int
		run   func(context.Context) error
	}

	g.mu.Lock()
	var targets []effectTarget
	for _, id := range candidateIDs {
		n, ok := g.nodes[id]
		if !ok || n.kind != KindEffect || !n.dirty || n.runEffect == nil {
			continue
		}
		targets = append(targets, effectTarget{
			id:    n.id,
			order: n.order,
			run:   n.runEffect,
		})
	}
	g.mu.Unlock()

	sort.Slice(targets, func(i, j int) bool {
		return targets[i].order < targets[j].order
	})

	var ran []string
	var firstErr error
	for _, t := range targets {
		if err := ctx.Err(); err != nil {
			return ran, err
		}
		ran = append(ran, t.id)
		if err := t.run(ctx); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return ran, firstErr
}
