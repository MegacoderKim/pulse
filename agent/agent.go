// Package agent implements Pulse's AI-native Agent Plane (RFC-001 §6):
// capability-scoped ToolRegistry, Policy enforcement, structured AuditLog,
// compact ContextCompiler, and a zero-dependency stdio MCP server.
package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/harrisonkimani/pulse/app"
)

var (
	// ErrToolNotFound is returned when invoking an unregistered tool name.
	ErrToolNotFound = errors.New("agent: tool not found")
	// ErrPolicyDenied is returned when Policy blocks a tool invocation.
	ErrPolicyDenied = errors.New("agent: tool blocked by policy")
)

// Permission names a coarse capability required by a tool.
type Permission string

const (
	PermReadManifest Permission = "read:manifest"
	PermReadGraph    Permission = "read:graph"
	PermReadRoutes   Permission = "read:routes"
	PermWriteApp     Permission = "write:app"
)

// ToolSpec defines one capability-scoped tool exposed to AI agents.
type ToolSpec struct {
	Name        string         `json:"name"`
	Description string         `json:"description"`
	InputSchema map[string]any `json:"inputSchema"`
	Permissions []Permission   `json:"permissions,omitempty"`
	ReadOnly    bool           `json:"read_only"`
	Handler     func(ctx context.Context, args map[string]any) (any, error) `json:"-"`
}

// Policy restricts which tools an agent may call (RFC-001 §6.4).
type Policy struct {
	ReadOnly     bool
	AllowedTools map[string]bool
	DeniedTools  map[string]bool
}

// ReadOnlyPolicy returns the safe default policy permitting only ReadOnly tools.
func ReadOnlyPolicy() Policy {
	return Policy{ReadOnly: true}
}

// Evaluate checks whether tool is permitted under p.
func (p Policy) Evaluate(tool ToolSpec) error {
	if p.DeniedTools[tool.Name] {
		return fmt.Errorf("%w: %s is explicitly denied", ErrPolicyDenied, tool.Name)
	}
	if p.ReadOnly && !tool.ReadOnly {
		return fmt.Errorf("%w: %s requires write access in read-only mode", ErrPolicyDenied, tool.Name)
	}
	if len(p.AllowedTools) > 0 && !p.AllowedTools[tool.Name] {
		return fmt.Errorf("%w: %s is not in allowed tool set", ErrPolicyDenied, tool.Name)
	}
	return nil
}

// AuditEntry records a structured, secret-free audit log line for every tool call.
type AuditEntry struct {
	Timestamp      time.Time `json:"timestamp"`
	Actor          string    `json:"actor"`
	Tool           string    `json:"tool"`
	ArgKeys        []string  `json:"arg_keys,omitempty"`
	Allowed        bool      `json:"allowed"`
	Error          string    `json:"error,omitempty"`
	DurationMicros int64     `json:"duration_us"`
}

// AuditLog stores recent tool invocation records safely across goroutines.
type AuditLog struct {
	mu      sync.RWMutex
	entries []AuditEntry
	max     int
}

// NewAuditLog creates a bounded AuditLog (default cap: 500 entries).
func NewAuditLog(max int) *AuditLog {
	if max <= 0 {
		max = 500
	}
	return &AuditLog{max: max}
}

// Record appends an audit entry.
func (l *AuditLog) Record(e AuditEntry) {
	if l == nil {
		return
	}
	l.mu.Lock()
	l.entries = append(l.entries, e)
	if len(l.entries) > l.max {
		l.entries = l.entries[len(l.entries)-l.max:]
	}
	l.mu.Unlock()
}

// Entries returns a copy of recorded audit entries.
func (l *AuditLog) Entries() []AuditEntry {
	if l == nil {
		return nil
	}
	l.mu.RLock()
	defer l.mu.RUnlock()
	out := make([]AuditEntry, len(l.entries))
	copy(out, l.entries)
	return out
}

// Registry manages registered agent tools, policy checks, and audit logging.
type Registry struct {
	mu     sync.RWMutex
	tools  map[string]ToolSpec
	policy Policy
	audit  *AuditLog
}

// NewRegistry creates a ToolRegistry enforcing policy and logging to audit.
func NewRegistry(policy Policy, audit *AuditLog) *Registry {
	if audit == nil {
		audit = NewAuditLog(500)
	}
	return &Registry{
		tools:  make(map[string]ToolSpec),
		policy: policy,
		audit:  audit,
	}
}

// Audit returns the registry's AuditLog.
func (r *Registry) Audit() *AuditLog { return r.audit }

// Register adds a ToolSpec to the registry.
func (r *Registry) Register(spec ToolSpec) error {
	if spec.Name == "" || spec.Handler == nil {
		return fmt.Errorf("agent: tool name and handler are required")
	}
	if spec.InputSchema == nil {
		spec.InputSchema = map[string]any{"type": "object", "properties": map[string]any{}}
	}
	r.mu.Lock()
	r.tools[spec.Name] = spec
	r.mu.Unlock()
	return nil
}

// List returns all registered tools permitted by Policy in sorted order.
func (r *Registry) List() []ToolSpec {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]ToolSpec, 0, len(r.tools))
	for _, t := range r.tools {
		if r.policy.Evaluate(t) == nil {
			out = append(out, t)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// Call evaluates Policy, executes the named tool, and records an AuditEntry.
func (r *Registry) Call(ctx context.Context, actor, name string, args map[string]any) (any, error) {
	start := time.Now()
	if actor == "" {
		actor = "anonymous-agent"
	}

	var argKeys []string
	for k := range args {
		argKeys = append(argKeys, k)
	}
	sort.Strings(argKeys)

	r.mu.RLock()
	spec, ok := r.tools[name]
	r.mu.RUnlock()
	if !ok {
		err := fmt.Errorf("%w: %s", ErrToolNotFound, name)
		r.audit.Record(AuditEntry{
			Timestamp: time.Now().UTC(), Actor: actor, Tool: name, ArgKeys: argKeys,
			Allowed: false, Error: err.Error(), DurationMicros: time.Since(start).Microseconds(),
		})
		return nil, err
	}

	if err := r.policy.Evaluate(spec); err != nil {
		r.audit.Record(AuditEntry{
			Timestamp: time.Now().UTC(), Actor: actor, Tool: name, ArgKeys: argKeys,
			Allowed: false, Error: err.Error(), DurationMicros: time.Since(start).Microseconds(),
		})
		return nil, err
	}

	res, err := spec.Handler(ctx, args)
	entry := AuditEntry{
		Timestamp: time.Now().UTC(), Actor: actor, Tool: name, ArgKeys: argKeys,
		Allowed: true, DurationMicros: time.Since(start).Microseconds(),
	}
	if err != nil {
		entry.Error = err.Error()
	}
	r.audit.Record(entry)
	return res, err
}

// RegisterPulseTools registers Pulse's standard read-only introspection tools
// backed by any Manifest provider (in-process App.Manifest or HTTP /_pulse/manifest).
func RegisterPulseTools(reg *Registry, fetchManifest func(context.Context) (app.AppManifest, error)) error {
	tools := []ToolSpec{
		{
			Name:        "pulse.inspect_app",
			Description: "Inspect a Pulse application's identity, modules, typed inputs, outputs, actions, and routes.",
			Permissions: []Permission{PermReadManifest},
			ReadOnly:    true,
			Handler: func(ctx context.Context, _ map[string]any) (any, error) {
				return fetchManifest(ctx)
			},
		},
		{
			Name:        "pulse.inspect_reactive_graph",
			Description: "Return the reactive dependency DAG (nodes, edges, and Mermaid flowchart) of a Pulse application.",
			Permissions: []Permission{PermReadGraph},
			ReadOnly:    true,
			Handler: func(ctx context.Context, _ map[string]any) (any, error) {
				m, err := fetchManifest(ctx)
				if err != nil {
					return nil, err
				}
				return map[string]any{
					"app":     m.Name,
					"graph":   m.Graph,
					"mermaid": m.Mermaid,
				}, nil
			},
		},
		{
			Name:        "pulse.list_routes",
			Description: "List all HTTP routes exposed by the Pulse application.",
			Permissions: []Permission{PermReadRoutes},
			ReadOnly:    true,
			Handler: func(ctx context.Context, _ map[string]any) (any, error) {
				m, err := fetchManifest(ctx)
				if err != nil {
					return nil, err
				}
				return m.Routes, nil
			},
		},
		{
			Name:        "pulse.list_actions",
			Description: "List all callable server actions (/_pulse/action/{name}) and their required roles.",
			Permissions: []Permission{PermReadManifest},
			ReadOnly:    true,
			Handler: func(ctx context.Context, _ map[string]any) (any, error) {
				m, err := fetchManifest(ctx)
				if err != nil {
					return nil, err
				}
				return m.Actions, nil
			},
		},
		{
			Name:        "pulse.explain_output",
			Description: "Trace the full upstream dependency chain (signals and computed nodes) that can invalidate a given output ID.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"output_id": map[string]any{
						"type":        "string",
						"description": "The output ID to trace (e.g. kpi_cards or projection_chart).",
					},
				},
				"required": []string{"output_id"},
			},
			Permissions: []Permission{PermReadGraph},
			ReadOnly:    true,
			Handler: func(ctx context.Context, args map[string]any) (any, error) {
				outputID, _ := args["output_id"].(string)
				outputID = strings.TrimSpace(outputID)
				if outputID == "" {
					return nil, fmt.Errorf("output_id is required")
				}
				m, err := fetchManifest(ctx)
				if err != nil {
					return nil, err
				}
				return explainOutput(m, outputID)
			},
		},
	}
	for _, t := range tools {
		if err := reg.Register(t); err != nil {
			return err
		}
	}
	return nil
}

func explainOutput(m app.AppManifest, outputID string) (map[string]any, error) {
	var target *app.OutputManifest
	for i := range m.Outputs {
		if m.Outputs[i].ID == outputID {
			target = &m.Outputs[i]
			break
		}
	}
	if target == nil {
		return nil, fmt.Errorf("output %q not found", outputID)
	}

	// Build reverse adjacency map (node -> upstream deps).
	depsByNode := make(map[string][]string, len(m.Graph.Nodes))
	kindByNode := make(map[string]string, len(m.Graph.Nodes))
	for _, n := range m.Graph.Nodes {
		depsByNode[n.ID] = n.Deps
		kindByNode[n.ID] = string(n.Kind)
	}

	visited := make(map[string]bool)
	var signals, computed []string
	queue := []string{"out:" + outputID}
	for len(queue) > 0 {
		curr := queue[0]
		queue = queue[1:]
		for _, dep := range depsByNode[curr] {
			if visited[dep] {
				continue
			}
			visited[dep] = true
			if kindByNode[dep] == "signal" {
				signals = append(signals, dep)
			} else {
				computed = append(computed, dep)
			}
			queue = append(queue, dep)
		}
	}
	sort.Strings(signals)
	sort.Strings(computed)

	return map[string]any{
		"output":              target,
		"triggering_signals":  signals,
		"intermediate_nodes":  computed,
		"direct_dependencies": target.Deps,
	}, nil
}

// CompactContext is a token-efficient context bundle compiled for AI agents
// (RFC-001 §6.3) so agents can understand and debug a Pulse app without reading
// the entire repository.
type CompactContext struct {
	AppName      string               `json:"app_name"`
	Version      string               `json:"version"`
	Modules      []string             `json:"modules"`
	Inputs       []app.InputManifest  `json:"inputs"`
	Outputs      []app.OutputManifest `json:"outputs"`
	Actions      []app.ActionManifest `json:"actions,omitempty"`
	MermaidGraph string               `json:"mermaid_graph"`
	RecentError  string               `json:"recent_error,omitempty"`
	UserGoal     string               `json:"user_goal,omitempty"`
}

// CompileContext builds a CompactContext from a manifest, optional user goal,
// and optional recent error.
func CompileContext(m app.AppManifest, userGoal, recentErr string) CompactContext {
	return CompactContext{
		AppName:      m.Name,
		Version:      m.Version,
		Modules:      m.Modules,
		Inputs:       m.Inputs,
		Outputs:      m.Outputs,
		Actions:      m.Actions,
		MermaidGraph: m.Mermaid,
		RecentError:  recentErr,
		UserGoal:     userGoal,
	}
}

// MarshalJSONString formats any value as indented JSON text for MCP tool responses.
func MarshalJSONString(v any) string {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return fmt.Sprintf(`{"error":%q}`, err.Error())
	}
	return string(b)
}
