package app

import (
	"strings"

	"github.com/harrisonkimani/pulse/reactive"
)

// Namespace scopes input names, computed IDs, and output target IDs with a
// stable prefix ("<ns>__<id>") so the same reusable Module can be mounted
// multiple times in one Pulse application without collisions (RFC-001 §13 Phase 3).
type Namespace struct {
	prefix string
}

// NewNamespace returns a Namespace for prefix.
func NewNamespace(prefix string) Namespace {
	return Namespace{prefix: strings.Trim(strings.TrimSpace(prefix), "_")}
}

// Prefix returns the raw namespace name.
func (n Namespace) Prefix() string { return n.prefix }

// Key qualifies local with the namespace prefix.
func (n Namespace) Key(local string) string {
	if n.prefix == "" {
		return local
	}
	return n.prefix + "__" + local
}

// FloatInput creates a namespaced FloatInput.
func (n Namespace) FloatInput(local, label string, def float64, opts ...FloatOption) *InputDef[float64] {
	return FloatInput(n.Key(local), label, def, opts...)
}

// IntInput creates a namespaced IntInput.
func (n Namespace) IntInput(local, label string, def int, opts ...IntOption) *InputDef[int] {
	return IntInput(n.Key(local), label, def, opts...)
}

// SelectInput creates a namespaced SelectInput.
func (n Namespace) SelectInput(local, label, def string, options []string) *InputDef[string] {
	return SelectInput(n.Key(local), label, def, options)
}

// StringInput creates a namespaced StringInput.
func (n Namespace) StringInput(local, label, def string, validate func(string) error) *InputDef[string] {
	return StringInput(n.Key(local), label, def, validate)
}

// Output registers a namespaced reactive output targeting #<prefix>__<local>.
func (n Namespace) Output(rt *Runtime, local, templateName string, fn func(r *reactive.ReadCtx) (any, error), opts ...OutputOption) {
	rt.Output(n.Key(local), templateName, fn, opts...)
}
