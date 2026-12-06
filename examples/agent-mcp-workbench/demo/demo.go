// Package demo implements the AI Agent & MCP Workbench showcasing Pulse's
// agent package: App.Manifest introspection, agent.CompileContext token-budgeted
// prompt compilation, agent.Registry with ReadOnlyPolicy vs read-write Policy
// enforcement, and live secret-free agent.AuditLog inspection.
package demo

import (
	"context"
	"embed"
	"encoding/json"
	"fmt"
	"io/fs"
	"sync"
	"sync/atomic"

	"github.com/MegacoderKim/pulse/agent"
	"github.com/MegacoderKim/pulse/app"
	"github.com/MegacoderKim/pulse/examples/internal/demokit"
	"github.com/MegacoderKim/pulse/reactive"
)

//go:embed templates/*
var embeddedTemplates embed.FS

// Demo returns the gallery metadata and constructor for AI Agent & MCP Workbench.
func Demo() demokit.Demo {
	return demokit.Demo{
		Slug:        "agent-mcp-workbench",
		Title:       "AI Agent & MCP Workbench",
		Category:    demokit.CategoryExtensions,
		Tagline:     "Live App.Manifest, agent.CompileContext, Policy gating (ReadOnly vs Write), and AuditLog.",
		Description: "Inspect Pulse's AI-native Agent Plane interactively: explore the live App.Manifest, compile token-budgeted agent.CompileContext payloads, invoke MCP tools under ReadOnlyPolicy vs Write Policy, and trace every allowed and denied call in agent.AuditLog.",
		DefaultPort: 8116,
		Badges:      []string{"agent.Registry", "CompileContext", "ReadOnlyPolicy", "AuditLog", "MCP"},
		SourcePath:  "examples/agent-mcp-workbench",
		Build:       Build,
	}
}

// Build constructs the AI Agent & MCP Workbench Pulse application.
func Build(opts demokit.Options) (*demokit.Instance, error) {
	sub, err := fs.Sub(embeddedTemplates, "templates")
	if err != nil {
		return nil, err
	}
	renderer, err := demokit.NewRenderer(sub, opts.DevMode, nil)
	if err != nil {
		return nil, err
	}

	var workers atomic.Int64
	workers.Store(4)

	var lastResultMu sync.Mutex
	lastResult := "Invoke any registered MCP tool on the left to inspect its structured JSON output."

	audit := agent.NewAuditLog(50)
	readOnlyReg := agent.NewRegistry(agent.ReadOnlyPolicy(), audit)
	readWriteReg := agent.NewRegistry(agent.Policy{ReadOnly: false}, audit)

	basePath := demokit.NormalizeBasePath(opts.BasePath)
	var a *app.App
	a = app.New(app.Config{
		Name:           "AI Agent & MCP Workbench",
		Version:        "0.6.0",
		Description:    "Interactive App.Manifest, CompileContext, Policy-gated MCP ToolRegistry, and AuditLog.",
		BasePath:       basePath,
		Renderer:       renderer,
		CookieCodec:    demokit.CookieCodec("agent-mcp-workbench", basePath),
		DevMode:        opts.DevMode,
		EnableManifest: true,
	})

	fetchManifest := func(ctx context.Context) (app.AppManifest, error) {
		return a.Manifest(ctx), nil
	}

	customTools := []agent.ToolSpec{
		{
			Name:        "cluster_status",
			Description: "Read current worker pool count and cluster health (read-only)",
			InputSchema: map[string]any{"type": "object", "properties": map[string]any{}},
			Permissions: []agent.Permission{agent.PermReadRoutes},
			ReadOnly:    true,
			Handler: func(_ context.Context, _ map[string]any) (any, error) {
				return map[string]any{
					"workers": workers.Load(),
					"status":  "healthy",
					"region":  "eu-central",
				}, nil
			},
		},
		{
			Name:        "scale_workers",
			Description: "Scale background worker replicas (WRITE tool — blocked by ReadOnlyPolicy)",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"delta": map[string]any{"type": "integer"},
				},
			},
			Permissions: []agent.Permission{agent.PermWriteApp},
			ReadOnly:    false,
			Handler: func(_ context.Context, args map[string]any) (any, error) {
				delta := int64(1)
				if d, ok := args["delta"].(int); ok {
					delta = int64(d)
				}
				next := workers.Add(delta)
				if next < 1 {
					workers.Store(1)
					next = 1
				}
				return map[string]any{"workers": next, "applied_delta": delta}, nil
			},
		},
	}

	for _, reg := range []*agent.Registry{readOnlyReg, readWriteReg} {
		if err := agent.RegisterPulseTools(reg, fetchManifest); err != nil {
			return nil, err
		}
		for _, spec := range customTools {
			if err := reg.Register(spec); err != nil {
				return nil, err
			}
		}
	}

	policyIn := app.SelectInput("policy", "Active Agent Policy", "readonly", []string{"readonly", "readwrite"})
	goalIn := app.StringInput("user_goal", "Agent Goal (for CompileContext)", "Diagnose why checkout latency spiked and list available actions", nil)
	errIn := app.StringInput("recent_err", "Optional Recent Error", "timeout contacting payment-gateway", nil)
	a.RegisterInputs(policyIn, goalIn, errIn)
	a.RegisterOutputs(
		app.OutputDef{ID: "tool_runner", TargetID: "tool_runner", Template: "tool_runner", Deps: []string{"policy"}},
		app.OutputDef{ID: "context_preview", TargetID: "context_preview", Template: "context_preview", Deps: []string{"user_goal", "recent_err"}},
		app.OutputDef{ID: "audit_panel", TargetID: "audit_panel", Template: "audit_panel"},
	)

	a.OnSession(func(rt *app.Runtime) {
		pol := app.Bind(rt, policyIn)
		goal := app.Bind(rt, goalIn)
		recErr := app.Bind(rt, errIn)

		rt.Output("tool_runner", "tool_runner", func(r *reactive.ReadCtx) (any, error) {
			activePol := pol.Get(r)
			lastResultMu.Lock()
			resText := lastResult
			lastResultMu.Unlock()
			return map[string]any{
				"BasePath":   basePath,
				"Policy":     activePol,
				"Workers":    workers.Load(),
				"Tools":      readOnlyReg.List(),
				"LastResult": resText,
			}, nil
		}, app.WithInputDeps(policyIn))

		rt.Output("context_preview", "context_preview", func(r *reactive.ReadCtx) (any, error) {
			compiled := agent.CompileContext(a.Manifest(context.Background()), goal.Get(r), recErr.Get(r))
			raw, _ := json.MarshalIndent(compiled, "", "  ")
			return map[string]any{
				"JSON":  string(raw),
				"Bytes": len(raw),
			}, nil
		}, app.WithInputDeps(goalIn, errIn))

		rt.Output("audit_panel", "audit_panel", func(_ *reactive.ReadCtx) (any, error) {
			entries := audit.Entries()
			// Reverse chronological order.
			rev := make([]agent.AuditEntry, len(entries))
			for i := range entries {
				rev[i] = entries[len(entries)-1-i]
			}
			return map[string]any{"Entries": rev}, nil
		})
	})

	a.RegisterAction(app.ActionDef{
		Name:        "invoke_tool",
		Description: "Execute a registered MCP tool through the active Policy and record it in agent.AuditLog",
		Handler: func(ac *app.ActionContext) error {
			toolName := ac.Params.Get("tool")
			polVal, _ := ac.Runtime.Values()["policy"].(string)
			reg := readOnlyReg
			actor := "copilot-readonly"
			if polVal == "readwrite" {
				reg = readWriteReg
				actor = "copilot-operator"
			}

			args := map[string]any{}
			if toolName == "scale_workers" {
				args["delta"] = 1
			}
			out, callErr := reg.Call(ac, actor, toolName, args)
			if callErr != nil {
				lastResultMu.Lock()
				lastResult = fmt.Sprintf("DENIED (%s under %s): %v", toolName, polVal, callErr)
				lastResultMu.Unlock()
				ac.Refresh("tool_runner", "audit_panel")
				ac.Toast("is-danger", fmt.Sprintf("Policy blocked %s: %v", toolName, callErr))
				return nil
			}
			pretty, _ := json.MarshalIndent(out, "", "  ")
			lastResultMu.Lock()
			lastResult = string(pretty)
			lastResultMu.Unlock()
			ac.Refresh("tool_runner", "audit_panel")
			ac.Toast("is-success", fmt.Sprintf("Executed tool %s under %s policy (audited).", toolName, polVal))
			return nil
		},
	})

	return &demokit.Instance{App: a}, nil
}
