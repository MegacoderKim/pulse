package reactive

import (
	"context"
	"sort"
)

// Batch groups multiple Signal updates into a single atomic invalidation wave.
// Effects and downstream observers flush once at the end of the outermost
// Batch, preventing intermediate glitches when multiple inputs change together
// (such as an HTML form submission with several fields).
func (g *Graph) Batch(ctx context.Context, fn func() error) (*ChangeSet, error) {
	if ctx == nil {
		ctx = context.Background()
	}

	g.mu.Lock()
	if g.batchDepth == 0 {
		g.batchChanged = make(map[string]struct{})
		g.batchDirty = make(map[string]struct{})
	}
	g.batchDepth++
	g.mu.Unlock()

	var fnErr error
	func() {
		defer func() {
			// Ensure batchDepth always unwinds even if fn panics.
			if r := recover(); r != nil {
				g.mu.Lock()
				g.batchDepth--
				if g.batchDepth == 0 {
					g.batchChanged = nil
					g.batchDirty = nil
				}
				g.mu.Unlock()
				panic(r)
			}
		}()
		fnErr = fn()
	}()

	g.mu.Lock()
	g.batchDepth--
	if g.batchDepth > 0 {
		epoch := g.epoch
		g.mu.Unlock()
		return &ChangeSet{Epoch: epoch}, fnErr
	}

	changed := sortedKeys(g.batchChanged)
	invalidated := g.sortByOrderLocked(g.batchDirty)
	epoch := g.epoch
	g.batchChanged = nil
	g.batchDirty = nil
	g.mu.Unlock()

	if fnErr != nil {
		return &ChangeSet{
			Epoch:          epoch,
			ChangedSignals: changed,
			Invalidated:    invalidated,
		}, fnErr
	}

	effectsRun, flushErr := g.flushDirtyEffects(ctx, invalidated)
	return &ChangeSet{
		Epoch:          epoch,
		ChangedSignals: changed,
		Invalidated:    invalidated,
		EffectsRun:     effectsRun,
	}, flushErr
}

func (g *Graph) sortByOrderLocked(ids map[string]struct{}) []string {
	if len(ids) == 0 {
		return nil
	}
	list := make([]string, 0, len(ids))
	for id := range ids {
		list = append(list, id)
	}
	sort.Slice(list, func(i, j int) bool {
		ni, ok1 := g.nodes[list[i]]
		nj, ok2 := g.nodes[list[j]]
		if ok1 && ok2 {
			return ni.order < nj.order
		}
		return list[i] < list[j]
	})
	return list
}
