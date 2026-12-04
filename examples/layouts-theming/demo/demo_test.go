package demo

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/MegacoderKim/pulse/examples/internal/demokit"
)

func TestLayoutsThemingSwitchShellPaletteAndFuncMap(t *testing.T) {
	inst, err := Build(demokit.Options{BasePath: "/demos/layouts-theming", DevMode: true})
	if err != nil {
		t.Fatalf("Build failed: %v", err)
	}
	defer func() { _ = inst.Shutdown() }()

	ts, err := inst.App.NewTestSession(context.Background())
	if err != nil {
		t.Fatalf("NewTestSession: %v", err)
	}
	res, err := ts.SetInputs(context.Background(), map[string]string{
		"layout":  "split",
		"palette": "emerald",
		"tab":     "sla",
	})
	if err != nil {
		t.Fatalf("SetInputs: %v", err)
	}
	frag := res.Fragments["workspace_shell"]
	if !strings.Contains(frag, "#059669") || !strings.Contains(frag, "Secondary Split Pane") || !strings.Contains(frag, "$1420") {
		t.Fatalf("expected emerald split-pane with fmtUSD output, got:\n%s", frag)
	}

	h := demokit.MountHandler("/demos/layouts-theming", inst.HTTPHandler())
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/demos/layouts-theming/", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET returned %d", rec.Code)
	}
}
