// Package app implements Pulse's application plane: composable modules, typed
// input definitions, per-session reactive runtimes, HTMX OOB output dispatch,
// AI-legible manifests, operational middleware, and browserless test helpers.
package app

import (
	"fmt"
	"strconv"
	"strings"
)

// Module is the primary unit of composition in a Pulse application.
// Modules register inputs, session reactive wiring, outputs, and optional
// custom HTTP routes on an App.
type Module interface {
	Name() string
	Mount(a *App) error
}

// InputKind classifies an input for manifests, validation, and HTML binding.
type InputKind string

const (
	InputKindFloat  InputKind = "float"
	InputKindInt    InputKind = "int"
	InputKindString InputKind = "string"
	InputKindBool   InputKind = "bool"
	InputKindSelect InputKind = "select"
)

// InputSpec is the type-erased metadata & parser contract stored on App.
type InputSpec interface {
	Name() string
	Label() string
	Kind() InputKind
	DefaultAny() any
	Parse(raw string) (any, error)
	Coerce(v any) (any, error)
	Constraints() InputConstraints
	bindSignal(rt *Runtime, initial any)
}

// InputConstraints captures serializable validation bounds for manifests & UI.
type InputConstraints struct {
	Min     *float64 `json:"min,omitempty"`
	Max     *float64 `json:"max,omitempty"`
	Step    *float64 `json:"step,omitempty"`
	Options []string `json:"options,omitempty"`
}

// InputDef is a typed, immutable input definition registered on an App.
// Actual mutable state lives in a per-session reactive.Signal[T] created via Bind.
type InputDef[T comparable] struct {
	name        string
	label       string
	kind        InputKind
	defaultVal  T
	parseFn     func(string) (T, error)
	coerceFn    func(any) (T, error)
	validateFn  func(T) error
	constraints InputConstraints
}

func (d *InputDef[T]) Name() string                  { return d.name }
func (d *InputDef[T]) Label() string                 { return d.label }
func (d *InputDef[T]) Kind() InputKind               { return d.kind }
func (d *InputDef[T]) Default() T                    { return d.defaultVal }
func (d *InputDef[T]) DefaultAny() any               { return d.defaultVal }
func (d *InputDef[T]) Constraints() InputConstraints { return d.constraints }

func (d *InputDef[T]) Parse(raw string) (any, error) {
	v, err := d.parseFn(strings.TrimSpace(raw))
	if err != nil {
		return nil, err
	}
	if d.validateFn != nil {
		if err := d.validateFn(v); err != nil {
			return nil, err
		}
	}
	return v, nil
}

func (d *InputDef[T]) Coerce(v any) (any, error) {
	if v == nil {
		return d.defaultVal, nil
	}
	typed, err := d.coerceFn(v)
	if err != nil {
		return d.defaultVal, err
	}
	if d.validateFn != nil {
		if err := d.validateFn(typed); err != nil {
			return d.defaultVal, err
		}
	}
	return typed, nil
}

func (d *InputDef[T]) bindSignal(rt *Runtime, initial any) {
	val := d.defaultVal
	if coerced, err := d.Coerce(initial); err == nil {
		if tv, ok := coerced.(T); ok {
			val = tv
		}
	}
	ensureSignal(rt, d.name, val)
}

// FloatOption configures a FloatInput.
type FloatOption func(*InputDef[float64])

// FloatRange restricts a float input to [min, max].
func FloatRange(min, max float64) FloatOption {
	return func(d *InputDef[float64]) {
		d.constraints.Min = &min
		d.constraints.Max = &max
		prev := d.validateFn
		d.validateFn = func(v float64) error {
			if prev != nil {
				if err := prev(v); err != nil {
					return err
				}
			}
			if v < min || v > max {
				return fmt.Errorf("%s must be between %g and %g", d.label, min, max)
			}
			return nil
		}
	}
}

// FloatStep records a UI step hint in the input manifest.
func FloatStep(step float64) FloatOption {
	return func(d *InputDef[float64]) {
		d.constraints.Step = &step
	}
}

// FloatInput defines a typed float64 input.
func FloatInput(name, label string, def float64, opts ...FloatOption) *InputDef[float64] {
	d := &InputDef[float64]{
		name:       name,
		label:      label,
		kind:       InputKindFloat,
		defaultVal: def,
		parseFn: func(s string) (float64, error) {
			v, err := strconv.ParseFloat(s, 64)
			if err != nil {
				return 0, fmt.Errorf("%s must be a valid number", label)
			}
			return v, nil
		},
		coerceFn: func(v any) (float64, error) {
			switch x := v.(type) {
			case float64:
				return x, nil
			case float32:
				return float64(x), nil
			case int:
				return float64(x), nil
			case int64:
				return float64(x), nil
			case string:
				return strconv.ParseFloat(x, 64)
			default:
				return 0, fmt.Errorf("cannot coerce %T to float64", v)
			}
		},
	}
	for _, opt := range opts {
		opt(d)
	}
	return d
}

// IntOption configures an IntInput.
type IntOption func(*InputDef[int])

// IntRange restricts an int input to [min, max].
func IntRange(min, max int) IntOption {
	return func(d *InputDef[int]) {
		fmin, fmax := float64(min), float64(max)
		d.constraints.Min = &fmin
		d.constraints.Max = &fmax
		prev := d.validateFn
		d.validateFn = func(v int) error {
			if prev != nil {
				if err := prev(v); err != nil {
					return err
				}
			}
			if v < min || v > max {
				return fmt.Errorf("%s must be between %d and %d", d.label, min, max)
			}
			return nil
		}
	}
}

// IntInput defines a typed int input.
func IntInput(name, label string, def int, opts ...IntOption) *InputDef[int] {
	d := &InputDef[int]{
		name:       name,
		label:      label,
		kind:       InputKindInt,
		defaultVal: def,
		parseFn: func(s string) (int, error) {
			v, err := strconv.Atoi(s)
			if err != nil {
				return 0, fmt.Errorf("%s must be a whole number", label)
			}
			return v, nil
		},
		coerceFn: func(v any) (int, error) {
			switch x := v.(type) {
			case int:
				return x, nil
			case int64:
				return int(x), nil
			case float64:
				return int(x), nil
			case string:
				return strconv.Atoi(x)
			default:
				return 0, fmt.Errorf("cannot coerce %T to int", v)
			}
		},
	}
	for _, opt := range opts {
		opt(d)
	}
	return d
}

// SelectInput defines a constrained string enumeration input.
func SelectInput(name, label, def string, options []string) *InputDef[string] {
	allowed := make(map[string]struct{}, len(options))
	for _, o := range options {
		allowed[o] = struct{}{}
	}
	optsCopy := append([]string(nil), options...)
	return &InputDef[string]{
		name:       name,
		label:      label,
		kind:       InputKindSelect,
		defaultVal: def,
		constraints: InputConstraints{
			Options: optsCopy,
		},
		parseFn: func(s string) (string, error) {
			return s, nil
		},
		coerceFn: func(v any) (string, error) {
			s, ok := v.(string)
			if !ok {
				return "", fmt.Errorf("cannot coerce %T to string", v)
			}
			return s, nil
		},
		validateFn: func(v string) error {
			if _, ok := allowed[v]; !ok {
				return fmt.Errorf("%s must be one of: %s", label, strings.Join(optsCopy, ", "))
			}
			return nil
		},
	}
}

// BoolInput defines a typed boolean checkbox/toggle input.
func BoolInput(name, label string, def bool) *InputDef[bool] {
	return &InputDef[bool]{
		name:       name,
		label:      label,
		kind:       InputKindBool,
		defaultVal: def,
		parseFn: func(s string) (bool, error) {
			switch strings.ToLower(s) {
			case "true", "1", "on", "yes":
				return true, nil
			case "false", "0", "off", "no", "":
				return false, nil
			default:
				return false, fmt.Errorf("%s must be true or false", label)
			}
		},
		coerceFn: func(v any) (bool, error) {
			switch x := v.(type) {
			case bool:
				return x, nil
			case string:
				return strconv.ParseBool(x)
			default:
				return false, fmt.Errorf("cannot coerce %T to bool", v)
			}
		},
	}
}

// StringInput defines a free-form string input with an optional validator.
func StringInput(name, label, def string, validate func(string) error) *InputDef[string] {
	return &InputDef[string]{
		name:       name,
		label:      label,
		kind:       InputKindString,
		defaultVal: def,
		parseFn:    func(s string) (string, error) { return s, nil },
		coerceFn: func(v any) (string, error) {
			s, ok := v.(string)
			if !ok {
				return "", fmt.Errorf("cannot coerce %T to string", v)
			}
			return s, nil
		},
		validateFn: validate,
	}
}
