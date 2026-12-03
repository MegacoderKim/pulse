package reactive

import "context"

// Signal is a named, typed reactive input cell owned by a Graph.
type Signal[T any] struct {
	graph *Graph
	id    string
	value T
	equal func(a, b T) bool
}

// NewSignal registers a Signal for any comparable type T. Calling Set with an
// equal value is a no-op and produces zero invalidations.
func NewSignal[T comparable](g *Graph, id string, initial T) *Signal[T] {
	return NewSignalWithEqual(g, id, initial, func(a, b T) bool { return a == b })
}

// NewSignalWithEqual registers a Signal with a custom equality predicate.
// Passing nil for equal treats every Set call as a state change.
func NewSignalWithEqual[T any](g *Graph, id string, initial T, equal func(a, b T) bool) *Signal[T] {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.registerNodeLocked(id, KindSignal)

	return &Signal[T]{
		graph: g,
		id:    id,
		value: initial,
		equal: equal,
	}
}

// ID returns the unique name of this signal inside its Graph.
func (s *Signal[T]) ID() string { return s.id }

// Get reads the signal's current value and records a dependency when called
// with a ReadCtx from a Computed or Effect evaluation.
func (s *Signal[T]) Get(r *ReadCtx) T {
	s.graph.mu.Lock()
	val := s.value
	if n, ok := s.graph.nodes[s.id]; ok {
		n.evalCount++
	}
	s.graph.mu.Unlock()

	if r != nil {
		r.recordDep(s.id)
	}
	return val
}

// Peek returns the signal's current value without recording a dependency.
func (s *Signal[T]) Peek() T {
	s.graph.mu.Lock()
	defer s.graph.mu.Unlock()
	return s.value
}

// Set updates the signal's value. If the new value differs from the current
// value, downstream computed nodes and effects are marked dirty. Outside of a
// Batch, any dirty effects are flushed synchronously using context.Background().
// Use SetContext when effect execution should honor request cancellation.
func (s *Signal[T]) Set(val T) *ChangeSet {
	cs, _ := s.SetContext(context.Background(), val)
	return cs
}

// SetContext updates the signal's value and flushes dirty effects with ctx
// when not inside an active Batch.
func (s *Signal[T]) SetContext(ctx context.Context, val T) (*ChangeSet, error) {
	s.graph.mu.Lock()
	if s.equal != nil && s.equal(s.value, val) {
		epoch := s.graph.epoch
		s.graph.mu.Unlock()
		return &ChangeSet{Epoch: epoch}, nil
	}
	s.value = val
	s.graph.epoch++
	epoch := s.graph.epoch
	invalidated := s.graph.markDownstreamLocked(s.id)

	if s.graph.batchDepth > 0 {
		s.graph.batchChanged[s.id] = struct{}{}
		for _, id := range invalidated {
			s.graph.batchDirty[id] = struct{}{}
		}
		s.graph.mu.Unlock()
		return &ChangeSet{
			Epoch:          epoch,
			ChangedSignals: []string{s.id},
			Invalidated:    invalidated,
		}, nil
	}
	s.graph.mu.Unlock()

	effectsRun, err := s.graph.flushDirtyEffects(ctx, invalidated)
	return &ChangeSet{
		Epoch:          epoch,
		ChangedSignals: []string{s.id},
		Invalidated:    invalidated,
		EffectsRun:     effectsRun,
	}, err
}

// Update applies a read-modify-write transform to the signal.
func (s *Signal[T]) Update(ctx context.Context, fn func(T) T) (*ChangeSet, error) {
	cur := s.Peek()
	return s.SetContext(ctx, fn(cur))
}
