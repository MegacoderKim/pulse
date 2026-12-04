package app_test

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"testing/fstest"

	"github.com/MegacoderKim/pulse/app"
	"github.com/MegacoderKim/pulse/reactive"
	"github.com/MegacoderKim/pulse/render"
)

type countingFakeDB struct {
	queries atomic.Int64
}

func (db *countingFakeDB) List(_ context.Context, severity string) []string {
	db.queries.Add(1)
	return []string{"INC-1:" + severity}
}

func TestManifestExecutesZeroDatabaseAndHTTPQueries(t *testing.T) {
	fakeDB := &countingFakeDB{}
	var upstreamHits atomic.Int64
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		upstreamHits.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":"ok"}`))
	}))
	defer upstream.Close()

	fsys := fstest.MapFS{
		"base.tmpl": &fstest.MapFile{
			Data: []byte(`{{define "base"}}<html><body>{{template "content" .}}</body></html>{{end}}`),
		},
		"partials/out.tmpl": &fstest.MapFile{
			Data: []byte(`{{define "tbl"}}{{.}}{{end}}{{define "net"}}{{.}}{{end}}`),
		},
		"pages/index.tmpl": &fstest.MapFile{
			Data: []byte(`{{define "content"}}<div id="incidents">{{template "tbl" .Outputs.incidents}}</div><div id="remote">{{template "net" .Outputs.remote}}</div>{{end}}`),
		},
	}
	renderer, err := render.NewTemplateRenderer(render.Config{FS: fsys})
	if err != nil {
		t.Fatal(err)
	}

	inSeverity := app.SelectInput("severity", "Severity", "all", []string{"all", "SEV-1"})
	inRegion := app.SelectInput("region", "Region", "us-east", []string{"us-east", "eu-west"})

	a := app.New(app.Config{
		Name:           "ConnectedConsole",
		Version:        "0.4.0",
		Renderer:       renderer,
		EnableManifest: true,
		Logger:         slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	defer a.Close()

	a.RegisterInputs(inSeverity, inRegion)
	a.OnSession(func(rt *app.Runtime) {
		sev := app.Bind(rt, inSeverity)
		reg := app.Bind(rt, inRegion)

		// Static dependency declaration on a DB-backed output.
		rt.Output("incidents", "tbl", func(r *reactive.ReadCtx) (any, error) {
			return fakeDB.List(r, sev.Get(r)), nil
		}, app.WithInputDeps(inSeverity))

		// Static dependency chain through an intermediate Computed node on an HTTP-backed output.
		remoteModel := reactive.NewComputed(rt.Graph, "remote_query", func(r *reactive.ReadCtx) (string, error) {
			req, err := http.NewRequestWithContext(r, http.MethodGet, upstream.URL+"?region="+reg.Get(r), nil)
			if err != nil {
				return "", err
			}
			resp, err := upstream.Client().Do(req)
			if err != nil {
				return "", err
			}
			_ = resp.Body.Close()
			return reg.Get(r) + ":ok", nil
		})
		rt.Graph.Link("region", "remote_query")
		rt.Output("remote", "net", func(r *reactive.ReadCtx) (any, error) {
			return remoteModel.Get(r)
		}, app.WithDeps("remote_query"))
	})

	// 1. Direct App.Manifest must not execute DB or HTTP calls.
	m := a.Manifest(context.Background())
	if got := fakeDB.queries.Load(); got != 0 {
		t.Fatalf("App.Manifest executed %d DB queries, want 0", got)
	}
	if got := upstreamHits.Load(); got != 0 {
		t.Fatalf("App.Manifest executed %d HTTP requests, want 0", got)
	}

	// Verify structural discovery still includes inputs, outputs, and static deps.
	if len(m.Inputs) != 2 || len(m.Outputs) != 2 {
		t.Fatalf("expected 2 inputs & 2 outputs, got %d inputs, %d outputs", len(m.Inputs), len(m.Outputs))
	}
	if !slices.Contains(m.Outputs[0].Deps, "severity") {
		t.Fatalf("expected incidents output deps to include severity, got %v", m.Outputs[0].Deps)
	}
	if !slices.Contains(m.Outputs[1].Deps, "remote_query") {
		t.Fatalf("expected remote output deps to include remote_query, got %v", m.Outputs[1].Deps)
	}
	if !strings.Contains(m.Mermaid, "n_severity --> n_out_incidents") || !strings.Contains(m.Mermaid, "n_region --> n_remote_query") {
		t.Fatalf("expected static dependency edges in mermaid:\n%s", m.Mermaid)
	}

	// 2. HTTP GET /_pulse/manifest must also execute 0 DB queries and 0 HTTP calls.
	rec := httptest.NewRecorder()
	a.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/_pulse/manifest", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /_pulse/manifest = %d", rec.Code)
	}
	var decoded app.AppManifest
	if err := json.Unmarshal(rec.Body.Bytes(), &decoded); err != nil {
		t.Fatalf("decode manifest: %v", err)
	}
	if fakeDB.queries.Load() != 0 || upstreamHits.Load() != 0 {
		t.Fatalf("GET /_pulse/manifest triggered I/O: db=%d http=%d", fakeDB.queries.Load(), upstreamHits.Load())
	}

	// 3. After a live user session warms up (1 DB query + 1 HTTP request),
	// inspecting /_pulse/manifest again must NOT trigger any additional I/O.
	pageRec := httptest.NewRecorder()
	a.Handler().ServeHTTP(pageRec, httptest.NewRequest(http.MethodGet, "/", nil))
	if pageRec.Code != http.StatusOK {
		t.Fatalf("GET / = %d", pageRec.Code)
	}
	dbAfterPage := fakeDB.queries.Load()
	httpAfterPage := upstreamHits.Load()
	if dbAfterPage == 0 || httpAfterPage == 0 {
		t.Fatalf("expected live page load to execute I/O, got db=%d http=%d", dbAfterPage, httpAfterPage)
	}

	rec2 := httptest.NewRecorder()
	a.Handler().ServeHTTP(rec2, httptest.NewRequest(http.MethodGet, "/_pulse/manifest", nil))
	if rec2.Code != http.StatusOK {
		t.Fatalf("second GET /_pulse/manifest = %d", rec2.Code)
	}
	if fakeDB.queries.Load() != dbAfterPage || upstreamHits.Load() != httpAfterPage {
		t.Fatalf("second /_pulse/manifest triggered extra I/O: db %d->%d, http %d->%d",
			dbAfterPage, fakeDB.queries.Load(), httpAfterPage, upstreamHits.Load())
	}
}

func TestManifestIsInspectingGuardWhenPureEvalOptedIn(t *testing.T) {
	var ioCalls atomic.Int64
	inFilter := app.SelectInput("filter", "Filter", "all", []string{"all", "open"})

	a := app.New(app.Config{
		Name:                    "PureOptInApp",
		EnableManifest:          true,
		ManifestEvaluateOutputs: true,
		Logger:                  slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	defer a.Close()

	a.RegisterInputs(inFilter)
	a.OnSession(func(rt *app.Runtime) {
		f := app.Bind(rt, inFilter)
		rt.Output("items", "items", func(r *reactive.ReadCtx) (any, error) {
			_ = f.Get(r)
			if app.IsInspecting(r) {
				return []string{}, nil
			}
			ioCalls.Add(1)
			return []string{"live"}, nil
		})
	})

	m := a.Manifest(context.Background())
	if ioCalls.Load() != 0 {
		t.Fatalf("expected 0 I/O calls when IsInspecting(r) guards connector, got %d", ioCalls.Load())
	}
	if len(m.Outputs) != 1 || !slices.Contains(m.Outputs[0].Deps, "filter") {
		t.Fatalf("expected dynamic dep filter discovered via IsInspecting dry-run, got %+v", m.Outputs)
	}
}

func TestColdManifestSkipsSessionHooksAndConnectorInit(t *testing.T) {
	var onSessionHookRuns atomic.Int64
	var onSessionInitRuns atomic.Int64

	fsys := fstest.MapFS{
		"base.tmpl":         &fstest.MapFile{Data: []byte(`{{define "base"}}{{template "content" .}}{{end}}`)},
		"partials/out.tmpl": &fstest.MapFile{Data: []byte(`{{define "tbl"}}{{.}}{{end}}`)},
		"pages/index.tmpl":  &fstest.MapFile{Data: []byte(`{{define "content"}}<div id="incidents">{{template "tbl" .Outputs.incidents}}</div>{{end}}`)},
	}
	renderer, err := render.NewTemplateRenderer(render.Config{FS: fsys})
	if err != nil {
		t.Fatal(err)
	}

	inSev := app.SelectInput("severity", "Severity", "all", []string{"all", "SEV-1"})
	a := app.New(app.Config{
		Name:           "ColdStructuralApp",
		Renderer:       renderer,
		EnableManifest: true,
		Logger:         slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	defer a.Close()

	// Structural registration separated cleanly from live session hooks.
	a.RegisterInputs(inSev)
	a.RegisterComputed("filtered_rows", "severity")
	a.RegisterOutputs(app.OutputDef{
		ID:       "incidents",
		Template: "tbl",
		Deps:     []string{"filtered_rows"},
	})

	a.OnSession(func(rt *app.Runtime) {
		onSessionHookRuns.Add(1)
		sev := app.Bind(rt, inSev)
		rt.Output("incidents", "tbl", func(r *reactive.ReadCtx) (any, error) {
			return sev.Get(r), nil
		})
	})
	a.OnSessionInit(func(rt *app.Runtime) {
		onSessionInitRuns.Add(1)
	})

	// Cold manifest via App.Manifest and HTTP GET /_pulse/manifest must NOT invoke either hook!
	m := a.Manifest(context.Background())
	if onSessionHookRuns.Load() != 0 {
		t.Fatalf("cold App.Manifest invoked OnSession %d times, want 0", onSessionHookRuns.Load())
	}
	if onSessionInitRuns.Load() != 0 {
		t.Fatalf("cold App.Manifest invoked OnSessionInit %d times, want 0", onSessionInitRuns.Load())
	}
	if len(m.Outputs) != 1 || !slices.Contains(m.Outputs[0].Deps, "filtered_rows") {
		t.Fatalf("expected structural output deps [filtered_rows], got %+v", m.Outputs)
	}
	if !strings.Contains(m.Mermaid, "n_severity --> n_filtered_rows") || !strings.Contains(m.Mermaid, "n_filtered_rows --> n_out_incidents") {
		t.Fatalf("expected complete cold mermaid lineage:\n%s", m.Mermaid)
	}

	rec := httptest.NewRecorder()
	a.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/_pulse/manifest", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /_pulse/manifest = %d", rec.Code)
	}
	if onSessionHookRuns.Load() != 0 || onSessionInitRuns.Load() != 0 {
		t.Fatalf("HTTP /_pulse/manifest invoked hooks: OnSession=%d OnSessionInit=%d", onSessionHookRuns.Load(), onSessionInitRuns.Load())
	}

	// Real user session GET / runs both OnSession and OnSessionInit once.
	liveRec := httptest.NewRecorder()
	a.Handler().ServeHTTP(liveRec, httptest.NewRequest(http.MethodGet, "/", nil))
	if liveRec.Code != http.StatusOK {
		t.Fatalf("GET / = %d", liveRec.Code)
	}
	if onSessionHookRuns.Load() != 1 || onSessionInitRuns.Load() != 1 {
		t.Fatalf("live GET / expected OnSession=1 OnSessionInit=1, got %d/%d", onSessionHookRuns.Load(), onSessionInitRuns.Load())
	}
}

func TestManifestResolvesForwardReferencedDeps(t *testing.T) {
	inRate := app.FloatInput("rate", "Rate", 2.0)
	a := app.New(app.Config{
		Name:           "ForwardRefApp",
		EnableManifest: true,
		Logger:         slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	defer a.Close()

	var onSessionInitRuns atomic.Int64
	a.RegisterInputs(inRate)
	a.OnSessionInit(func(rt *app.Runtime) {
		onSessionInitRuns.Add(1)
	})
	a.OnSession(func(rt *app.Runtime) {
		rate := app.Bind(rt, inRate)
		var lateModel *reactive.Computed[float64]

		// Register output referencing "late_model" BEFORE "late_model" exists in the graph!
		rt.Output("summary", "summary", func(r *reactive.ReadCtx) (any, error) {
			return lateModel.Get(r)
		}, app.WithDeps("late_model"))

		// Also queue a link targeting "late_model" before creating it.
		rt.Graph.Link("rate", "late_model")

		lateModel = reactive.NewComputed(rt.Graph, "late_model", func(r *reactive.ReadCtx) (float64, error) {
			return rate.Get(r) * 10, nil
		})
	})

	m := a.Manifest(context.Background())
	if onSessionInitRuns.Load() != 0 {
		t.Fatalf("Manifest must not invoke OnSessionInit, got %d", onSessionInitRuns.Load())
	}
	if len(m.Outputs) != 1 || !slices.Contains(m.Outputs[0].Deps, "late_model") {
		t.Fatalf("expected forward-referenced dep late_model on summary output, got %+v", m.Outputs)
	}
	if !strings.Contains(m.Mermaid, "n_rate --> n_late_model") || !strings.Contains(m.Mermaid, "n_late_model --> n_out_summary") {
		t.Fatalf("expected forward-referenced edges in mermaid:\n%s", m.Mermaid)
	}
}
