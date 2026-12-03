// Package telemetry provides Pulse's observability port (RFC-001 §5.5 & §10):
// structured span hooks, reactive flush & HTTP metrics, and a zero-dependency
// Prometheus text-format /metrics handler ready to pair with OpenTelemetry.
package telemetry

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// Observer is the telemetry port plugged into app.Config.
type Observer interface {
	RecordHTTPRequest(method, path string, status int, d time.Duration)
	RecordReactiveFlush(changedSignals, invalidatedOutputs int, d time.Duration, err error)
	RecordAction(name string, d time.Duration, err error)
	StartSpan(ctx context.Context, name string, attrs ...slog.Attr) (context.Context, func(error))
	MetricsHandler() http.Handler
}

type routeKey struct {
	method string
	status int
}

// Collector is a goroutine-safe in-process Observer exposing Prometheus-format
// metrics and structured slog span events with zero external dependencies.
type Collector struct {
	logger *slog.Logger

	mu           sync.RWMutex
	httpCounts   map[routeKey]uint64
	actionCounts map[string]uint64

	flushesTotal     atomic.Uint64
	flushErrorsTotal atomic.Uint64
	flushDurMicros   atomic.Uint64
	outputsRendered  atomic.Uint64
	actionsErrors    atomic.Uint64
}

// NewCollector creates an in-process telemetry Collector. If logger is nil,
// spans are tracked silently without emitting log lines.
func NewCollector(logger *slog.Logger) *Collector {
	return &Collector{
		logger:       logger,
		httpCounts:   make(map[routeKey]uint64),
		actionCounts: make(map[string]uint64),
	}
}

// RecordHTTPRequest increments HTTP request counters by method and status code.
func (c *Collector) RecordHTTPRequest(method, _ string, status int, _ time.Duration) {
	c.mu.Lock()
	c.httpCounts[routeKey{method: method, status: status}]++
	c.mu.Unlock()
}

// RecordReactiveFlush records a reactive graph update and OOB render cycle.
func (c *Collector) RecordReactiveFlush(_ int, invalidatedOutputs int, d time.Duration, err error) {
	c.flushesTotal.Add(1)
	if invalidatedOutputs > 0 {
		c.outputsRendered.Add(uint64(invalidatedOutputs))
	}
	if us := d.Microseconds(); us > 0 {
		c.flushDurMicros.Add(uint64(us))
	}
	if err != nil {
		c.flushErrorsTotal.Add(1)
	}
}

// RecordAction tracks execution counts and errors for named server Actions.
func (c *Collector) RecordAction(name string, _ time.Duration, err error) {
	c.mu.Lock()
	c.actionCounts[name]++
	c.mu.Unlock()
	if err != nil {
		c.actionsErrors.Add(1)
	}
}

// StartSpan starts a lightweight timed span compatible with OpenTelemetry hook
// injection and logs completion when a logger is configured.
func (c *Collector) StartSpan(ctx context.Context, name string, attrs ...slog.Attr) (context.Context, func(error)) {
	start := time.Now()
	return ctx, func(err error) {
		if c.logger == nil {
			return
		}
		args := make([]any, 0, len(attrs)*2+4)
		args = append(args, "span", name, "duration_us", time.Since(start).Microseconds())
		for _, a := range attrs {
			args = append(args, a.Key, a.Value.Any())
		}
		if err != nil {
			args = append(args, "err", err)
			c.logger.WarnContext(ctx, "pulse span finished with error", args...)
			return
		}
		c.logger.DebugContext(ctx, "pulse span finished", args...)
	}
}

// Snapshot returns a plain map summary useful for health checks and tests.
func (c *Collector) Snapshot() map[string]uint64 {
	return map[string]uint64{
		"flushes_total":     c.flushesTotal.Load(),
		"flush_errors":      c.flushErrorsTotal.Load(),
		"flush_duration_us": c.flushDurMicros.Load(),
		"outputs_rendered":  c.outputsRendered.Load(),
		"action_errors":     c.actionsErrors.Load(),
	}
}

// MetricsHandler serves Prometheus text exposition format (0.0.4) at /metrics.
func (c *Collector) MetricsHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var b strings.Builder
		b.WriteString("# HELP pulse_reactive_flushes_total Total reactive graph update flushes.\n")
		b.WriteString("# TYPE pulse_reactive_flushes_total counter\n")
		fmt.Fprintf(&b, "pulse_reactive_flushes_total %d\n", c.flushesTotal.Load())

		b.WriteString("# HELP pulse_reactive_flush_errors_total Total failed reactive flushes.\n")
		b.WriteString("# TYPE pulse_reactive_flush_errors_total counter\n")
		fmt.Fprintf(&b, "pulse_reactive_flush_errors_total %d\n", c.flushErrorsTotal.Load())

		b.WriteString("# HELP pulse_reactive_flush_duration_microseconds_sum Cumulative reactive flush latency in microseconds.\n")
		b.WriteString("# TYPE pulse_reactive_flush_duration_microseconds_sum counter\n")
		fmt.Fprintf(&b, "pulse_reactive_flush_duration_microseconds_sum %d\n", c.flushDurMicros.Load())

		b.WriteString("# HELP pulse_reactive_outputs_rendered_total Total HTMX OOB output fragments rendered.\n")
		b.WriteString("# TYPE pulse_reactive_outputs_rendered_total counter\n")
		fmt.Fprintf(&b, "pulse_reactive_outputs_rendered_total %d\n", c.outputsRendered.Load())

		b.WriteString("# HELP pulse_http_requests_total Total HTTP requests handled by Pulse.\n")
		b.WriteString("# TYPE pulse_http_requests_total counter\n")
		c.mu.RLock()
		keys := make([]routeKey, 0, len(c.httpCounts))
		for k := range c.httpCounts {
			keys = append(keys, k)
		}
		sort.Slice(keys, func(i, j int) bool {
			if keys[i].method != keys[j].method {
				return keys[i].method < keys[j].method
			}
			return keys[i].status < keys[j].status
		})
		for _, k := range keys {
			fmt.Fprintf(&b, "pulse_http_requests_total{method=%q,status=\"%d\"} %d\n", k.method, k.status, c.httpCounts[k])
		}

		if len(c.actionCounts) > 0 {
			b.WriteString("# HELP pulse_actions_total Total server Action invocations.\n")
			b.WriteString("# TYPE pulse_actions_total counter\n")
			names := make([]string, 0, len(c.actionCounts))
			for name := range c.actionCounts {
				names = append(names, name)
			}
			sort.Strings(names)
			for _, name := range names {
				fmt.Fprintf(&b, "pulse_actions_total{action=%q} %d\n", name, c.actionCounts[name])
			}
		}
		c.mu.RUnlock()

		w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
		_, _ = w.Write([]byte(b.String()))
	})
}
