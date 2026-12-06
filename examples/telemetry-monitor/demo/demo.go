// Package demo implements the Observability & Live Telemetry Monitor showcasing
// Pulse's telemetry.Collector, a custom telemetry.Observer decorator recording
// live span/flush timings, Prometheus text-format /metrics exposition, and
// real-time Go runtime stats pushed over sse.Broker.
package demo

import (
	"bytes"
	"context"
	"embed"
	"fmt"
	"io/fs"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/MegacoderKim/pulse/app"
	"github.com/MegacoderKim/pulse/examples/internal/demokit"
	"github.com/MegacoderKim/pulse/reactive"
	"github.com/MegacoderKim/pulse/sse"
	"github.com/MegacoderKim/pulse/telemetry"
)

//go:embed templates/*
var embeddedTemplates embed.FS

// Demo returns the gallery metadata and constructor for Telemetry Monitor.
func Demo() demokit.Demo {
	return demokit.Demo{
		Slug:        "telemetry-monitor",
		Title:       "Observability & Telemetry Monitor",
		Category:    demokit.CategoryExtensions,
		Tagline:     "Live telemetry.Collector, custom Observer spans, SSE runtime stream, and Prometheus /metrics.",
		Description: "Monitor Pulse's built-in telemetry in real time: inspect a custom telemetry.Observer capturing reactive flush durations and spans, stream live Go runtime metrics via sse.Broker, and view live Prometheus /metrics exposition.",
		DefaultPort: 8115,
		Badges:      []string{"telemetry.Collector", "Custom Observer", "Prometheus /metrics", "SSE Stream"},
		SourcePath:  "examples/telemetry-monitor",
		Build:       Build,
	}
}

type traceRow struct {
	Time   string
	Kind   string
	Detail string
	DurUS  int64
	Status string
}

// recordingObserver wraps telemetry.Collector to retain recent flush, action,
// and span events for live UI inspection while delegating metrics to Collector.
type recordingObserver struct {
	inner *telemetry.Collector
	mu    sync.RWMutex
	rows  []traceRow
}

func (o *recordingObserver) appendRow(kind, detail string, d time.Duration, err error) {
	status := "ok"
	if err != nil {
		status = "err: " + err.Error()
	}
	o.mu.Lock()
	o.rows = append([]traceRow{{
		Time:   time.Now().UTC().Format("15:04:05.000"),
		Kind:   kind,
		Detail: detail,
		DurUS:  d.Microseconds(),
		Status: status,
	}}, o.rows...)
	if len(o.rows) > 14 {
		o.rows = o.rows[:14]
	}
	o.mu.Unlock()
}

func (o *recordingObserver) RecordHTTPRequest(method, path string, status int, d time.Duration) {
	o.inner.RecordHTTPRequest(method, path, status, d)
	o.appendRow("http", fmt.Sprintf("%s %s (%d)", method, path, status), d, nil)
}

func (o *recordingObserver) RecordReactiveFlush(changed, invalidated int, d time.Duration, err error) {
	o.inner.RecordReactiveFlush(changed, invalidated, d, err)
	o.appendRow("flush", fmt.Sprintf("changed=%d invalidated=%d", changed, invalidated), d, err)
}

func (o *recordingObserver) RecordAction(name string, d time.Duration, err error) {
	o.inner.RecordAction(name, d, err)
	o.appendRow("action", name, d, err)
}

func (o *recordingObserver) StartSpan(ctx context.Context, name string, attrs ...slog.Attr) (context.Context, func(error)) {
	start := time.Now()
	nextCtx, end := o.inner.StartSpan(ctx, name, attrs...)
	return nextCtx, func(err error) {
		end(err)
		o.appendRow("span", name, time.Since(start), err)
	}
}

func (o *recordingObserver) MetricsHandler() http.Handler {
	return o.inner.MetricsHandler()
}

func (o *recordingObserver) recent() []traceRow {
	o.mu.RLock()
	defer o.mu.RUnlock()
	cp := make([]traceRow, len(o.rows))
	copy(cp, o.rows)
	return cp
}

// Build constructs the Observability & Live Telemetry Monitor Pulse application.
func Build(opts demokit.Options) (*demokit.Instance, error) {
	sub, err := fs.Sub(embeddedTemplates, "templates")
	if err != nil {
		return nil, err
	}
	renderer, err := demokit.NewRenderer(sub, opts.DevMode, nil)
	if err != nil {
		return nil, err
	}

	collector := telemetry.NewCollector(nil)
	observer := &recordingObserver{inner: collector}
	broker := sse.NewBroker(sse.WithHeartbeat(15 * time.Second))

	basePath := demokit.NormalizeBasePath(opts.BasePath)
	a := app.New(app.Config{
		Name:           "Observability & Telemetry Monitor",
		Version:        "0.6.0",
		Description:    "Live telemetry.Collector, custom Observer ring buffer, SSE runtime feed, and Prometheus /metrics.",
		BasePath:       basePath,
		Renderer:       renderer,
		Telemetry:      observer,
		CookieCodec:    demokit.CookieCodec("telemetry-monitor", basePath),
		DevMode:        opts.DevMode,
		EnableManifest: true,
	})

	loadIn := app.IntInput("work_units", "Synthetic Load Units", 12, app.IntRange(1, 200))
	a.RegisterInputs(loadIn)
	a.RegisterOutputs(
		app.OutputDef{ID: "runtime_kpis", TargetID: "runtime_kpis", Template: "runtime_kpis", Deps: []string{"work_units"}},
		app.OutputDef{ID: "trace_table", TargetID: "trace_table", Template: "trace_table", Deps: []string{"work_units"}},
		app.OutputDef{ID: "prom_preview", TargetID: "prom_preview", Template: "prom_preview", Deps: []string{"work_units"}},
	)

	buildRuntimeData := func(units int) map[string]any {
		var ms runtime.MemStats
		runtime.ReadMemStats(&ms)
		snap := collector.Snapshot()
		type kv struct {
			Key string
			Val uint64
		}
		var counters []kv
		for k, v := range snap {
			counters = append(counters, kv{Key: k, Val: v})
		}
		sort.Slice(counters, func(i, j int) bool { return counters[i].Key < counters[j].Key })
		return map[string]any{
			"Goroutines": runtime.NumGoroutine(),
			"AllocKB":    ms.Alloc / 1024,
			"NumGC":      ms.NumGC,
			"WorkUnits":  units,
			"Counters":   counters,
			"UpdatedAt":  time.Now().UTC().Format("15:04:05Z"),
		}
	}

	renderPromText := func() string {
		rec := httptest.NewRecorder()
		collector.MetricsHandler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/metrics", nil))
		return strings.TrimSpace(rec.Body.String())
	}

	a.OnSession(func(rt *app.Runtime) {
		units := app.Bind(rt, loadIn)

		rt.Output("runtime_kpis", "runtime_kpis", func(r *reactive.ReadCtx) (any, error) {
			return buildRuntimeData(units.Get(r)), nil
		}, app.WithInputDeps(loadIn))

		rt.Output("trace_table", "trace_table", func(r *reactive.ReadCtx) (any, error) {
			_ = units.Get(r)
			return map[string]any{"Rows": observer.recent()}, nil
		}, app.WithInputDeps(loadIn))

		rt.Output("prom_preview", "prom_preview", func(r *reactive.ReadCtx) (any, error) {
			_ = units.Get(r)
			return map[string]any{"MetricsText": renderPromText(), "BasePath": basePath}, nil
		}, app.WithInputDeps(loadIn))
	})

	a.RegisterAction(app.ActionDef{
		Name:        "emit_span",
		Description: "Record a custom telemetry span and refresh counters & Prometheus preview",
		Handler: func(ac *app.ActionContext) error {
			_, end := observer.StartSpan(ac, "demo.custom_workload", slog.String("source", "button"))
			time.Sleep(3 * time.Millisecond)
			end(nil)
			ac.RefreshAll()
			ac.Toast("is-success", "Recorded custom span demo.custom_workload and refreshed /metrics.")
			return nil
		},
	})

	// SSE live telemetry publisher (runs while app is alive, stops cleanly on Close).
	streamCtx, cancelStream := context.WithCancel(context.Background())
	go func() {
		ticker := time.NewTicker(1500 * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-streamCtx.Done():
				return
			case <-ticker.C:
				if broker.SubscriberCount("telemetry") == 0 {
					continue
				}
				frag, err := renderer.RenderFragment(streamCtx, "runtime_kpis", buildRuntimeData(0))
				if err != nil {
					continue
				}
				flat := string(bytes.ReplaceAll(frag, []byte("\n"), []byte(" ")))
				broker.Publish("telemetry", sse.Event{Name: "metrics", Data: flat})
			}
		}
	}()

	a.Handle("GET", "/events", "SSE stream pushing live Go runtime and telemetry counters", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		broker.ServeTopic(w, r, "telemetry", &sse.Event{Name: "status", Data: "SSE live"})
	}))

	return &demokit.Instance{
		App: a,
		Close: func() error {
			cancelStream()
			return a.Close()
		},
	}, nil
}
