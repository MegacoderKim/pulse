package demo

import (
	"context"
	"strings"
	"testing"

	"github.com/MegacoderKim/pulse/examples/internal/demokit"
)

func TestComposableModulesNamespaceIsolation(t *testing.T) {
	inst, err := Build(demokit.Options{BasePath: "/demos/composable-modules", DevMode: true})
	if err != nil {
		t.Fatalf("Build failed: %v", err)
	}
	defer func() { _ = inst.Shutdown() }()

	// Manifest must record all 3 mounted modules.
	m := inst.App.Manifest(context.Background())
	if len(m.Modules) != 3 {
		t.Fatalf("expected 3 mounted modules in manifest, got %v", m.Modules)
	}

	// Updating us_east__rps must ONLY invalidate us_east__card + global_rollup, skipping eu_west__card & ap_tokyo__card!
	ts, err := inst.App.NewTestSession(context.Background())
	if err != nil {
		t.Fatalf("NewTestSession: %v", err)
	}
	res, err := ts.SetInput(context.Background(), "us_east__rps", "12000")
	if err != nil {
		t.Fatalf("SetInput us_east__rps: %v", err)
	}
	if _, ok := res.Fragments["us_east__card"]; !ok {
		t.Fatalf("expected us_east__card to re-render")
	}
	if _, ok := res.Fragments["global_rollup"]; !ok {
		t.Fatalf("expected global_rollup to re-render")
	}
	if _, leaked := res.Fragments["eu_west__card"]; leaked {
		t.Fatalf("eu_west__card should have been SKIPPED when us_east__rps changed")
	}
	if _, leaked := res.Fragments["ap_tokyo__card"]; leaked {
		t.Fatalf("ap_tokyo__card should have been SKIPPED when us_east__rps changed")
	}
	if !strings.Contains(res.Fragments["us_east__card"], "12000 rps") {
		t.Fatalf("expected 12000 rps in us_east__card, got:\n%s", res.Fragments["us_east__card"])
	}
}
