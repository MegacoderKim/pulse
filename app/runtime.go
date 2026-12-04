package app

import (
	"context"
	"fmt"
	"sync"
	"time"

	"github.com/MegacoderKim/pulse/reactive"
)

// signalSetter is the type-erased mutator stored inside Runtime so HTTP input
// handlers can update typed Signal[T] cells without reflection.
type signalSetter interface {
	setAny(ctx context.Context, v any) (*reactive.ChangeSet, error)
	peekAny() any
}

type typedSignalHandle[T comparable] struct {
	sig *reactive.Signal[T]
}

func (h typedSignalHandle[T]) setAny(ctx context.Context, v any) (*reactive.ChangeSet, error) {
	tv, ok := v.(T)
	if !ok {
		return nil, fmt.Errorf("app: signal %q expects %T, got %T", h.sig.ID(), *new(T), v)
	}
	return h.sig.SetContext(ctx, tv)
}

func (h typedSignalHandle[T]) peekAny() any {
	return h.sig.Peek()
}

// OutputOption customizes an Output registration on a Runtime.
type OutputOption func(*outputBinding)

// WithTargetID overrides the DOM element ID targeted by HTMX OOB swaps
// (defaults to the output ID).
func WithTargetID(domID string) OutputOption {
	return func(o *outputBinding) {
		if domID != "" {
			o.TargetID = domID
		}
	}
}

// WithSwapStrategy sets the hx-swap-oob strategy (default: "innerHTML").
func WithSwapStrategy(strategy string) OutputOption {
	return func(o *outputBinding) {
		if strategy != "" {
			o.Swap = strategy
		}
	}
}

// WithDeps statically declares upstream reactive node IDs (input names or
// computed node IDs) that this output depends on. Static declarations let
// App.Manifest and `pulse inspect` expose dependency lineage without executing
// output callbacks or triggering database/network I/O.
func WithDeps(sourceIDs ...string) OutputOption {
	return func(o *outputBinding) {
		for _, id := range sourceIDs {
			if id != "" {
				o.staticDeps = append(o.staticDeps, id)
			}
		}
	}
}

// WithInputDeps statically declares typed InputSpec dependencies for this
// output so App.Manifest and `pulse inspect` report them without evaluating
// output callbacks.
func WithInputDeps(specs ...InputSpec) OutputOption {
	return func(o *outputBinding) {
		for _, spec := range specs {
			if spec != nil && spec.Name() != "" {
				o.staticDeps = append(o.staticDeps, spec.Name())
			}
		}
	}
}

// WithPureManifestEval marks an output callback as side-effect-free (no DB or
// network I/O) so App.Manifest may dry-run it to discover dynamic edges even
// when Config.ManifestEvaluateOutputs is false.
func WithPureManifestEval() OutputOption {
	return func(o *outputBinding) {
		o.evalOnManifest = true
	}
}

type outputBinding struct {
	ID             string
	TargetID       string
	Template       string
	Swap           string
	staticDeps     []string
	evalOnManifest bool
	computed       *reactive.Computed[any]
}

func (o *outputBinding) nodeID() string {
	return "out:" + o.ID
}

// Runtime holds a single isolated user session's reactive.Graph, bound typed
// input signals, and registered reactive outputs.
type Runtime struct {
	mu          sync.Mutex
	SessionID   string
	Graph       *reactive.Graph
	inspecting  bool
	version     uint64
	updatedAt   time.Time
	signals     map[string]any // name -> *reactive.Signal[T]
	setters     map[string]signalSetter
	outputs     map[string]*outputBinding
	outputOrder []string
}

// Inspecting reports whether this Runtime was constructed solely for manifest
// inspection rather than a live user session.
func (rt *Runtime) Inspecting() bool {
	return rt != nil && rt.inspecting
}

func newRuntimeInstance(sessionID string) *Runtime {
	return &Runtime{
		SessionID: sessionID,
		Graph:     reactive.NewGraph(),
		signals:   make(map[string]any),
		setters:   make(map[string]signalSetter),
		outputs:   make(map[string]*outputBinding),
	}
}

func ensureSignal[T comparable](rt *Runtime, name string, initial T) *reactive.Signal[T] {
	if existing, ok := rt.signals[name]; ok {
		if sig, ok := existing.(*reactive.Signal[T]); ok {
			return sig
		}
		panic(fmt.Sprintf("app: signal %q already registered with different type", name))
	}
	sig := reactive.NewSignal(rt.Graph, name, initial)
	rt.signals[name] = sig
	rt.setters[name] = typedSignalHandle[T]{sig: sig}
	return sig
}

// Bind returns the typed *reactive.Signal[T] bound to def inside this session's
// Runtime. Call Bind inside App.OnSession wiring functions.
func Bind[T comparable](rt *Runtime, def *InputDef[T]) *reactive.Signal[T] {
	return ensureSignal(rt, def.name, def.defaultVal)
}

// Output registers a reactive output region backed by a memoized Computed node.
// When any upstream dependency changes, Pulse detects that this output was
// invalidated and re-renders templateName with the returned view model.
func (rt *Runtime) Output(id, templateName string, fn func(r *reactive.ReadCtx) (any, error), opts ...OutputOption) {
	b := &outputBinding{
		ID:       id,
		TargetID: id,
		Template: templateName,
		Swap:     "innerHTML",
	}
	for _, opt := range opts {
		opt(b)
	}
	b.computed = reactive.NewComputed(rt.Graph, b.nodeID(), fn)
	for _, depID := range b.staticDeps {
		rt.Graph.Link(depID, b.nodeID())
	}
	if _, exists := rt.outputs[id]; !exists {
		rt.outputOrder = append(rt.outputOrder, id)
	}
	rt.outputs[id] = b
}

func (rt *Runtime) orderedOutputs() []*outputBinding {
	out := make([]*outputBinding, 0, len(rt.outputOrder))
	for _, id := range rt.outputOrder {
		if b, ok := rt.outputs[id]; ok {
			out = append(out, b)
		}
	}
	return out
}

// Values returns a serializable map of all current input signal values.
func (rt *Runtime) Values() map[string]any {
	out := make(map[string]any, len(rt.setters))
	for name, s := range rt.setters {
		out[name] = s.peekAny()
	}
	return out
}

// EvalOutputs evaluates all registered outputs and returns a map of output ID
// -> view model suitable for passing to a full-page template render.
func (rt *Runtime) EvalOutputs(ctx context.Context) (map[string]any, error) {
	results := make(map[string]any, len(rt.outputOrder))
	for _, b := range rt.orderedOutputs() {
		v, err := b.computed.GetContext(ctx)
		if err != nil {
			return nil, fmt.Errorf("output %q: %w", b.ID, err)
		}
		results[b.ID] = v
	}
	return results, nil
}
