package agent_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/MegacoderKim/pulse/agent"
	"github.com/MegacoderKim/pulse/app"
	"github.com/MegacoderKim/pulse/reactive"
)

func sampleManifest() app.AppManifest {
	a := app.New(app.Config{Name: "DemoApp", Version: "0.2.0", EnableManifest: true})
	defer a.Close()

	rate := app.FloatInput("rate", "Rate", 2.0)
	years := app.IntInput("years", "Years", 10)
	a.RegisterInputs(rate, years)
	a.RegisterAction(app.ActionDef{
		Name:         "export_csv",
		Description:  "Export projection CSV",
		RequiredRole: "analyst",
		Handler:      func(ac *app.ActionContext) error { return nil },
	})
	a.OnSession(func(rt *app.Runtime) {
		rSig := app.Bind(rt, rate)
		ySig := app.Bind(rt, years)
		model := reactive.NewComputed(rt.Graph, "model", func(r *reactive.ReadCtx) (float64, error) {
			return rSig.Get(r) * float64(ySig.Get(r)), nil
		})
		rt.Graph.Link("rate", "model")
		rt.Graph.Link("years", "model")
		rt.Output("summary", "summary", func(r *reactive.ReadCtx) (any, error) {
			return model.Get(r)
		}, app.WithDeps("model"))
	})
	return a.Manifest(context.Background())
}

func TestRegistryPolicyAuditAndPulseTools(t *testing.T) {
	m := sampleManifest()
	reg := agent.NewRegistry(agent.ReadOnlyPolicy(), nil)

	if err := agent.RegisterPulseTools(reg, func(ctx context.Context) (app.AppManifest, error) {
		return m, nil
	}); err != nil {
		t.Fatalf("RegisterPulseTools: %v", err)
	}

	// Register a write tool and verify ReadOnlyPolicy hides & blocks it.
	_ = reg.Register(agent.ToolSpec{
		Name:        "pulse.apply_patch",
		Description: "Write patch",
		ReadOnly:    false,
		Permissions: []agent.Permission{agent.PermWriteApp},
		Handler:     func(ctx context.Context, args map[string]any) (any, error) { return "patched", nil },
	})

	listed := reg.List()
	if len(listed) != 5 {
		t.Fatalf("expected 5 read-only tools visible, got %d", len(listed))
	}

	// Calling write tool under ReadOnlyPolicy fails with ErrPolicyDenied and logs audit entry.
	if _, err := reg.Call(context.Background(), "agent-1", "pulse.apply_patch", nil); !errors.Is(err, agent.ErrPolicyDenied) {
		t.Fatalf("expected ErrPolicyDenied, got %v", err)
	}

	// Calling pulse.explain_output traces transitive signals (rate, years) and intermediate (model).
	res, err := reg.Call(context.Background(), "agent-1", "pulse.explain_output", map[string]any{"output_id": "summary"})
	if err != nil {
		t.Fatalf("explain_output failed: %v", err)
	}
	resJSON := agent.MarshalJSONString(res)
	if !strings.Contains(resJSON, `"rate"`) || !strings.Contains(resJSON, `"years"`) || !strings.Contains(resJSON, `"model"`) {
		t.Fatalf("expected full transitive lineage, got:\n%s", resJSON)
	}

	// CompactContext compiler.
	cc := agent.CompileContext(m, "Optimize summary", "")
	if cc.AppName != "DemoApp" || len(cc.Actions) != 1 || !strings.Contains(cc.MermaidGraph, "n_rate") {
		t.Fatalf("unexpected compact context: %+v", cc)
	}

	// AuditLog captured both blocked and allowed invocations.
	entries := reg.Audit().Entries()
	if len(entries) != 2 || entries[0].Allowed || !entries[1].Allowed {
		t.Fatalf("unexpected audit trail: %+v", entries)
	}
}

func TestMCPStdioServerRoundtrip(t *testing.T) {
	m := sampleManifest()
	reg := agent.NewRegistry(agent.ReadOnlyPolicy(), nil)
	_ = agent.RegisterPulseTools(reg, func(ctx context.Context) (app.AppManifest, error) { return m, nil })

	inputLines := strings.Join([]string{
		`{"jsonrpc":"2.0","id":1,"method":"initialize"}`,
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"pulse.list_actions","arguments":{}}}`,
		`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"pulse.explain_output","arguments":{"output_id":"missing"}}}`,
		`{"jsonrpc":"2.0","id":5,"method":"unknown/method"}`,
	}, "\n") + "\n"

	var out bytes.Buffer
	if err := agent.ServeStdio(context.Background(), strings.NewReader(inputLines), &out, reg, "mcp-test"); err != nil {
		t.Fatalf("ServeStdio: %v", err)
	}

	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(lines) != 5 {
		t.Fatalf("expected 5 JSON-RPC responses (notification skipped), got %d:\n%s", len(lines), out.String())
	}

	// Check initialize
	if !strings.Contains(lines[0], `"pulse-mcp"`) {
		t.Fatalf("unexpected initialize response: %s", lines[0])
	}
	// Check tools/list
	var listResp map[string]any
	if err := json.Unmarshal([]byte(lines[1]), &listResp); err != nil || !strings.Contains(lines[1], `"pulse.explain_output"`) {
		t.Fatalf("unexpected tools/list response: %s", lines[1])
	}
	// Check tools/call pulse.list_actions
	if !strings.Contains(lines[2], "export_csv") {
		t.Fatalf("expected export_csv action in tools/call: %s", lines[2])
	}
	// Check tools/call error payload
	if !strings.Contains(lines[3], `"isError":true`) {
		t.Fatalf("expected isError:true for missing output: %s", lines[3])
	}
	// Check unknown method -32601
	if !strings.Contains(lines[4], "-32601") {
		t.Fatalf("expected -32601 error: %s", lines[4])
	}
}
