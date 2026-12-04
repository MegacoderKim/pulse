package demo

import (
	"context"
	"strings"
	"testing"

	"github.com/MegacoderKim/pulse/examples/internal/demokit"
)

func TestABTestSimulatorSampleSizeAndCharts(t *testing.T) {
	inst, err := Build(demokit.Options{BasePath: "/demos/ab-test-simulator", DevMode: true})
	if err != nil {
		t.Fatalf("Build failed: %v", err)
	}
	defer func() { _ = inst.Shutdown() }()

	ts, err := inst.App.NewTestSession(context.Background())
	if err != nil {
		t.Fatalf("NewTestSession: %v", err)
	}
	res, err := ts.SetInputs(context.Background(), map[string]string{
		"daily_visitors": "40000",
		"baseline_conv":  "4.0",
		"mde_rel":        "15.0",
		"confidence":     "99",
		"avg_order":      "120",
	})
	if err != nil {
		t.Fatalf("SetInputs: %v", err)
	}
	if !strings.Contains(res.Fragments["ab_kpis"], "99% conf.") {
		t.Fatalf("expected 99%% conf in ab_kpis, got:\n%s", res.Fragments["ab_kpis"])
	}
	if !strings.Contains(res.Fragments["ab_fan"], "<svg") || !strings.Contains(res.Fragments["ab_donut"], "<svg") {
		t.Fatalf("expected FanBand and Donut SVGs")
	}
}
