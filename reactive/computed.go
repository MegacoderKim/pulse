package reactive

import (
	"context"
	"fmt"
)

// Computed is a lazy, memoized derived reactive value that recomputes only when
// one of its upstream dependencies has changed. Diamond dependencies evaluate
// each node at most once per mutation epoch (glitch-free).
type Computed[T any] struct {
	graph     *Graph
	id        string
	fn        func(r *ReadCtx) (T, error)
	value     T
	err       error
	evaluated bool
	dirty     bool
	epoch     uint64
}

// NewComputed registers a derived value in g. The callback fn receives a
// *ReadCtx that carries cancellation and tracks every Signal/Computed read via
// .Get(r).
func NewComputed[T any](g *Graph, id string, fn func(r *ReadCtx) (T, error)) *Computed[T] {
	c := &Computed[T]{
		graph: g,
		id:    id,
		fn:    fn,
		dirty: true,
	}

	g.mu.Lock()
	defer g.mu.Unlock()
	n := g.registerNodeLocked(id, KindComputed)
	n.markDirty = func() {
		c.dirty = true
	}

	return c
}

// ID returns the unique name of this computed node inside its Graph.
func (c *Computed[T]) ID() string { return c.id }

// Get evaluates (if dirty) or returns the cached value of this computed node.
// When called with a *ReadCtx from another Computed or Effect, it records a
// dependency edge and checks for cycles.
func (c *Computed[T]) Get(r *ReadCtx) (T, error) {
	var zero T
	if r == nil {
		r = NewReadCtx(context.Background())
	}
	if err := r.Err(); err != nil {
		return zero, err
	}
	if r.inStack(c.id) {
		return zero, fmt.Errorf("%w: %s", ErrCycleDetected, r.cyclePath(c.id))
	}

	// Record caller's dependency on c before inspecting cache so cached reads
	// still preserve the dependency edge.
	r.recordDep(c.id)

	c.graph.mu.Lock()
	startEpoch := c.graph.epoch
	if c.evaluated && !c.dirty {
		val, err := c.value, c.err
		c.graph.mu.Unlock()
		return val, err
	}
	c.graph.mu.Unlock()

	// Build a child ReadCtx to isolate dependency tracking and cycle stack.
	stack := make([]string, len(r.evalStack)+1)
	copy(stack, r.evalStack)
	stack[len(r.evalStack)] = c.id

	childCtx := &ReadCtx{
		Context:      r.Context,
		graph:        c.graph,
		observer:     c.id,
		evalStack:    stack,
		recordedDeps: make(map[string]struct{}),
	}

	val, err := c.fn(childCtx)

	c.graph.mu.Lock()
	defer c.graph.mu.Unlock()

	c.graph.replaceDepsLocked(c.id, childCtx.recordedDeps)
	if n, ok := c.graph.nodes[c.id]; ok {
		n.evalCount++
		if err != nil {
			n.lastErr = err.Error()
		} else {
			n.lastErr = ""
		}
	}

	// Only mark clean if no upstream mutation happened concurrently while fn ran
	// and the context was not cancelled.
	if c.graph.epoch == startEpoch && childCtx.Err() == nil {
		c.value = val
		c.err = err
		c.evaluated = true
		c.dirty = false
		c.epoch = startEpoch
		if n, ok := c.graph.nodes[c.id]; ok {
			n.dirty = false
		}
	}

	return val, err
}

// GetContext is a convenience wrapper around Get(NewReadCtx(ctx)) for
// top-level callers (HTTP handlers, tests, CLIs).
func (c *Computed[T]) GetContext(ctx context.Context) (T, error) {
	return c.Get(NewReadCtx(ctx))
}

// Dirty reports whether this computed value needs recomputation.
func (c *Computed[T]) Dirty() bool {
	c.graph.mu.Lock()
	defer c.graph.mu.Unlock()
	return c.dirty
}

// Invalidate marks this computed node (and its downstream dependents) dirty so
// the next Get re-evaluates fresh state (useful after external store mutations).
func (c *Computed[T]) Invalidate() {
	c.graph.mu.Lock()
	defer c.graph.mu.Unlock()
	c.dirty = true
	c.graph.epoch++
	if n, ok := c.graph.nodes[c.id]; ok {
		n.dirty = true
	}
	c.graph.markDownstreamLocked(c.id)
}
