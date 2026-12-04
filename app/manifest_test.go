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
	var onSessionInitRuns atomic.Int64
	var connectorQueries atomic.Int64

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

	// Structural registration separated cleanly from live session wiring & connector init.
	a.RegisterInputs(inSev)
	a.RegisterComputed("filtered_rows", "severity")
	a.RegisterOutputs(app.OutputDef{
		ID:       "incidents",
		Template: "tbl",
		Deps:     []string{"filtered_rows"},
	})

	a.OnSessionInit(func(rt *app.Runtime) {
		onSessionInitRuns.Add(1)
		sev := app.Bind(rt, inSev)
		filtered := reactive.NewComputed(rt.Graph, "filtered_rows", func(r *reactive.ReadCtx) (string, error) {
			connectorQueries.Add(1)
			return "rows:" + sev.Get(r), nil
		})
		rt.Output("incidents", "tbl", func(r *reactive.ReadCtx) (any, error) {
			return filtered.Get(r)
		})
	})

	// Cold manifest via App.Manifest and HTTP GET /_pulse/manifest must NOT invoke OnSessionInit or connectors!
	m := a.Manifest(context.Background())
	if onSessionInitRuns.Load() != 0 {
		t.Fatalf("cold App.Manifest invoked OnSessionInit %d times, want 0", onSessionInitRuns.Load())
	}
	if connectorQueries.Load() != 0 {
		t.Fatalf("cold App.Manifest executed %d connector queries, want 0", connectorQueries.Load())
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
	if onSessionInitRuns.Load() != 0 || connectorQueries.Load() != 0 {
		t.Fatalf("HTTP /_pulse/manifest invoked live init/queries: OnSessionInit=%d queries=%d", onSessionInitRuns.Load(), connectorQueries.Load())
	}

	// Real user session GET / runs OnSessionInit and evaluates the output once.
	liveRec := httptest.NewRecorder()
	a.Handler().ServeHTTP(liveRec, httptest.NewRequest(http.MethodGet, "/", nil))
	if liveRec.Code != http.StatusOK {
		t.Fatalf("GET / = %d", liveRec.Code)
	}
	if onSessionInitRuns.Load() != 1 || connectorQueries.Load() != 1 {
		t.Fatalf("live GET / expected OnSessionInit=1 queries=1, got %d/%d", onSessionInitRuns.Load(), connectorQueries.Load())
	}

	// Post-warmup /_pulse/manifest triggers zero additional OnSessionInit or connector queries.
	rec2 := httptest.NewRecorder()
	a.Handler().ServeHTTP(rec2, httptest.NewRequest(http.MethodGet, "/_pulse/manifest", nil))
	if rec2.Code != http.StatusOK {
		t.Fatalf("second GET /_pulse/manifest = %d", rec2.Code)
	}
	if onSessionInitRuns.Load() != 1 || connectorQueries.Load() != 1 {
		t.Fatalf("post-warmup /_pulse/manifest triggered extra work: OnSessionInit=%d queries=%d", onSessionInitRuns.Load(), connectorQueries.Load())
	}
}

func TestManifestComposesDeclaredAndLegacyModules(t *testing.T) {
	var modAInitRuns atomic.Int64
	var modADBQueries atomic.Int64
	var modBDBQueries atomic.Int64

	fsys := fstest.MapFS{
		"base.tmpl":         &fstest.MapFile{Data: []byte(`{{define "base"}}{{template "content" .}}{{end}}`)},
		"partials/out.tmpl": &fstest.MapFile{Data: []byte(`{{define "tbl"}}{{.}}{{end}}{{define "net"}}{{.}}{{end}}`)},
		"pages/index.tmpl": &fstest.MapFile{
			Data: []byte(`{{define "content"}}<div id="incidents">{{template "tbl" .Outputs.incidents}}</div><div id="legacy_static">{{template "net" .Outputs.legacy_static}}</div><div id="legacy_dynamic">{{template "net" .Outputs.legacy_dynamic}}</div>{{end}}`),
		},
	}
	renderer, err := render.NewTemplateRenderer(render.Config{FS: fsys})
	if err != nil {
		t.Fatal(err)
	}

	inSev := app.SelectInput("severity", "Severity", "all", []string{"all", "SEV-1"})
	inRegion := app.SelectInput("region", "Region", "us-east", []string{"us-east", "eu-west"})

	a := app.New(app.Config{
		Name:           "MixedModulesApp",
		Renderer:       renderer,
		EnableManifest: true,
		Logger:         slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	defer a.Close()

	// Module A: structural declarations (RegisterComputed + RegisterOutputs) + live OnSessionInit.
	a.RegisterInputs(inSev)
	a.RegisterComputed("sev_model", "severity")
	a.RegisterOutputs(app.OutputDef{
		ID:       "incidents",
		Template: "tbl",
		Deps:     []string{"sev_model"},
	})
	a.OnSessionInit(func(rt *app.Runtime) {
		modAInitRuns.Add(1)
		sev := app.Bind(rt, inSev)
		model := reactive.NewComputed(rt.Graph, "sev_model", func(r *reactive.ReadCtx) (string, error) {
			modADBQueries.Add(1)
			return "inc:" + sev.Get(r), nil
		})
		rt.Output("incidents", "tbl", func(r *reactive.ReadCtx) (any, error) {
			return model.Get(r)
		})
	})

	// Module B: legacy OnSession + rt.Output without calling RegisterOutputs.
	a.RegisterInputs(inRegion)
	a.OnSession(func(rt *app.Runtime) {
		reg := app.Bind(rt, inRegion)
		rt.Output("legacy_static", "net", func(r *reactive.ReadCtx) (any, error) {
			modBDBQueries.Add(1)
			return "static:" + reg.Get(r), nil
		}, app.WithInputDeps(inRegion))
		rt.Output("legacy_dynamic", "net", func(r *reactive.ReadCtx) (any, error) {
			modBDBQueries.Add(1)
			return "dyn:" + reg.Get(r), nil
		})
	})

	outputByID := func(m app.AppManifest, id string) (app.OutputManifest, bool) {
		for _, o := range m.Outputs {
			if o.ID == id {
				return o, true
			}
		}
		return app.OutputManifest{}, false
	}

	// 1. Before any live session: ALL THREE outputs (Module A declared + Module B legacy) must appear,
	// with zero OnSessionInit executions and zero DB queries.
	cold := a.Manifest(context.Background())
	if modAInitRuns.Load() != 0 || modADBQueries.Load() != 0 || modBDBQueries.Load() != 0 {
		t.Fatalf("cold manifest triggered live work: init=%d modA=%d modB=%d",
			modAInitRuns.Load(), modADBQueries.Load(), modBDBQueries.Load())
	}
	if len(cold.Outputs) != 3 {
		t.Fatalf("cold manifest expected 3 composed outputs, got %d: %+v", len(cold.Outputs), cold.Outputs)
	}
	if out, ok := outputByID(cold, "incidents"); !ok || !slices.Contains(out.Deps, "sev_model") {
		t.Fatalf("cold manifest missing Module A declared output/deps: %+v", cold.Outputs)
	}
	if out, ok := outputByID(cold, "legacy_static"); !ok || !slices.Contains(out.Deps, "region") {
		t.Fatalf("cold manifest missing Module B legacy_static output/deps: %+v", cold.Outputs)
	}
	if _, ok := outputByID(cold, "legacy_dynamic"); !ok {
		t.Fatalf("cold manifest missing Module B legacy_dynamic output: %+v", cold.Outputs)
	}

	// 2. Run a live user session GET / so both modules execute and dynamic edges are recorded.
	liveRec := httptest.NewRecorder()
	a.Handler().ServeHTTP(liveRec, httptest.NewRequest(http.MethodGet, "/", nil))
	if liveRec.Code != http.StatusOK {
		t.Fatalf("GET / = %d", liveRec.Code)
	}
	if modAInitRuns.Load() != 1 || modADBQueries.Load() != 1 || modBDBQueries.Load() != 2 {
		t.Fatalf("live GET / unexpected counts: init=%d modA=%d modB=%d",
			modAInitRuns.Load(), modADBQueries.Load(), modBDBQueries.Load())
	}

	// 3. After the live session: GET /_pulse/manifest must STILL include BOTH modules' outputs,
	// now including legacy_dynamic's observed dependency on region, with ZERO additional I/O or init.
	rec := httptest.NewRecorder()
	a.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/_pulse/manifest", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /_pulse/manifest = %d", rec.Code)
	}
	var warm app.AppManifest
	if err := json.Unmarshal(rec.Body.Bytes(), &warm); err != nil {
		t.Fatalf("unmarshal warm manifest: %v", err)
	}
	if modAInitRuns.Load() != 1 || modADBQueries.Load() != 1 || modBDBQueries.Load() != 2 {
		t.Fatalf("warm /_pulse/manifest triggered extra work: init=%d modA=%d modB=%d",
			modAInitRuns.Load(), modADBQueries.Load(), modBDBQueries.Load())
	}
	if len(warm.Outputs) != 3 {
		t.Fatalf("warm manifest expected 3 composed outputs, got %d: %+v", len(warm.Outputs), warm.Outputs)
	}
	if out, ok := outputByID(warm, "incidents"); !ok || !slices.Contains(out.Deps, "sev_model") {
		t.Fatalf("warm manifest missing Module A output/deps: %+v", warm.Outputs)
	}
	if out, ok := outputByID(warm, "legacy_static"); !ok || !slices.Contains(out.Deps, "region") {
		t.Fatalf("warm manifest missing Module B legacy_static output/deps: %+v", warm.Outputs)
	}
	if out, ok := outputByID(warm, "legacy_dynamic"); !ok || !slices.Contains(out.Deps, "region") {
		t.Fatalf("warm manifest missing Module B legacy_dynamic observed dep region: %+v", warm.Outputs)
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
