package app

import (
	"context"
	"fmt"

	"github.com/harrisonkimani/pulse/reactive"
)

// TestUpdateResult summarizes a browserless reactive input mutation, including
// exact invalidated output IDs, typed output view models, and rendered HTML
// fragments (when a Renderer is configured on App).
type TestUpdateResult struct {
	ChangeSet          *reactive.ChangeSet
	InvalidatedOutputs []string
	SkippedOutputs     []string
	OutputValues       map[string]any
	Fragments          map[string]string
}

// TestSession lets Go developers test reactive state transitions and rendered
// HTML fragments deterministically without starting an HTTP server or browser.
type TestSession struct {
	app *App
	rt  *Runtime
}

// NewTestSession builds an isolated, primed TestSession with default input
// values for fast unit tests.
func (a *App) NewTestSession(ctx context.Context) (*TestSession, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	rt := a.newRuntime(nil)
	if _, err := rt.EvalOutputs(ctx); err != nil {
		return nil, err
	}
	return &TestSession{app: a, rt: rt}, nil
}

// Runtime exposes the underlying session Runtime for graph inspection.
func (ts *TestSession) Runtime() *Runtime { return ts.rt }

// SetInput parses and validates rawVal via the registered InputSpec, applies
// it to the session graph, evaluates only invalidated outputs, and renders
// their HTML fragments.
func (ts *TestSession) SetInput(ctx context.Context, name, rawVal string) (*TestUpdateResult, error) {
	return ts.SetInputs(ctx, map[string]string{name: rawVal})
}

// SetInputs validates and applies multiple inputs in one atomic reactive Batch.
func (ts *TestSession) SetInputs(ctx context.Context, raw map[string]string) (*TestUpdateResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	parsed := make(map[string]any, len(raw))
	for name, strVal := range raw {
		spec, ok := ts.app.inputs[name]
		if !ok {
			return nil, fmt.Errorf("testkit: unknown input %q", name)
		}
		v, err := spec.Parse(strVal)
		if err != nil {
			return nil, err
		}
		parsed[name] = v
	}

	cs, err := ts.rt.Graph.Batch(ctx, func() error {
		for name, val := range parsed {
			setter, ok := ts.rt.setters[name]
			if !ok {
				return fmt.Errorf("testkit: signal %q not bound", name)
			}
			if _, err := setter.setAny(ctx, val); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}

	res := &TestUpdateResult{
		ChangeSet:    cs,
		OutputValues: make(map[string]any),
		Fragments:    make(map[string]string),
	}

	for _, out := range ts.rt.orderedOutputs() {
		if !cs.HasInvalidated(out.nodeID()) {
			res.SkippedOutputs = append(res.SkippedOutputs, out.ID)
			continue
		}
		res.InvalidatedOutputs = append(res.InvalidatedOutputs, out.ID)
		val, err := out.computed.GetContext(ctx)
		if err != nil {
			return nil, fmt.Errorf("testkit: output %q: %w", out.ID, err)
		}
		res.OutputValues[out.ID] = val
		if ts.app.cfg.Renderer != nil {
			frag, err := ts.app.cfg.Renderer.RenderFragment(ctx, out.Template, val)
			if err != nil {
				return nil, fmt.Errorf("testkit: render %q: %w", out.ID, err)
			}
			res.Fragments[out.ID] = string(frag)
		}
	}
	return res, nil
}
