package demo

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/MegacoderKim/pulse/examples/internal/demokit"
)

func TestHelloHistogramReactiveAndMounted(t *testing.T) {
	inst, err := Build(demokit.Options{BasePath: "/demos/hello-histogram", DevMode: true})
	if err != nil {
		t.Fatalf("Build failed: %v", err)
	}
	defer func() { _ = inst.Shutdown() }()

	// Browserless reactive test.
	ts, err := inst.App.NewTestSession(context.Background())
	if err != nil {
		t.Fatalf("NewTestSession: %v", err)
	}
	res, err := ts.SetInput(context.Background(), "bins", "24")
	if err != nil {
		t.Fatalf("SetInput bins: %v", err)
	}
	if !strings.Contains(res.Fragments["chart"], "24 bins") {
		t.Fatalf("expected 24 bins in chart fragment, got:\n%s", res.Fragments["chart"])
	}
	if !strings.Contains(res.Fragments["chart"], "<svg") {
		t.Fatalf("expected SVG histogram in chart fragment")
	}

	// Mounted HTTP test via demokit.MountHandler.
	h := demokit.MountHandler("/demos/hello-histogram", inst.HTTPHandler())
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/demos/hello-histogram/", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /demos/hello-histogram/ returned %d", rec.Code)
	}
	body := rec.Body.String()
	if !strings.Contains(body, "← All Examples") || !strings.Contains(body, "/demos/hello-histogram/_pulse/input/bins") {
		t.Fatalf("expected BasePath links in rendered page")
	}

	// Zero-I/O manifest check.
	m := inst.App.Manifest(context.Background())
	if len(m.Inputs) != 2 || len(m.Outputs) != 2 {
		t.Fatalf("expected 2 inputs & 2 outputs in manifest, got %d / %d", len(m.Inputs), len(m.Outputs))
	}
}
