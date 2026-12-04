package demo

import (
	"context"
	"fmt"
	"html/template"
	"math"
	"math/rand"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/MegacoderKim/pulse/app"
	"github.com/MegacoderKim/pulse/reactive"
	"github.com/MegacoderKim/pulse/sse"
)

var (
	InputTrials     = app.IntInput("trials", "Simulation Trials", 5000, app.IntRange(500, 50000))
	InputVolatility = app.FloatInput("volatility", "Annual Volatility (%)", 18.0, app.FloatRange(2.0, 60.0), app.FloatStep(1.0))
	InputDrift      = app.FloatInput("drift", "Expected Return (%)", 8.0, app.FloatRange(-10.0, 25.0), app.FloatStep(0.5))
)

type SimSummary struct {
	Trials   int
	Median   float64
	P10      float64
	P90      float64
	Mean     float64
	HistSVG  template.HTML
	Duration time.Duration
}

type TaskStreamModule struct {
	broker *sse.Broker
	mu     sync.Mutex
	tasks  map[string]*reactive.Task[SimSummary]
	stepMs time.Duration
}

func (m *TaskStreamModule) Name() string { return "task-stream" }

func (m *TaskStreamModule) taskFor(rt *app.Runtime) *reactive.Task[SimSummary] {
	m.mu.Lock()
	defer m.mu.Unlock()
	if t, ok := m.tasks[rt.SessionID]; ok {
		return t
	}
	t := reactive.NewTask[SimSummary](rt.Graph, "monte_carlo")
	m.tasks[rt.SessionID] = t
	return t
}

func (m *TaskStreamModule) Mount(a *app.App) error {
	a.RegisterInputs(InputTrials, InputVolatility, InputDrift)

	a.OnSession(func(rt *app.Runtime) {
		trials := app.Bind(rt, InputTrials)
		vol := app.Bind(rt, InputVolatility)
		drift := app.Bind(rt, InputDrift)
		task := m.taskFor(rt)

		rt.Output("val_trials", "val_badge", func(r *reactive.ReadCtx) (any, error) {
			return fmt.Sprintf("%d runs", trials.Get(r)), nil
		})
		rt.Output("val_volatility", "val_badge", func(r *reactive.ReadCtx) (any, error) {
			return fmt.Sprintf("%.1f%%", vol.Get(r)), nil
		})
		rt.Output("val_drift", "val_badge", func(r *reactive.ReadCtx) (any, error) {
			return fmt.Sprintf("%.1f%%", drift.Get(r)), nil
		})
		rt.Output("task_panel", "task_panel", func(r *reactive.ReadCtx) (any, error) {
			return task.State(r), nil
		})
	})

	a.RegisterAction(app.ActionDef{
		Name:        "start_simulation",
		Description: "Launch non-blocking Monte Carlo background Task with live SSE progress updates",
		Handler: func(ac *app.ActionContext) error {
			trials := app.Bind(ac.Runtime, InputTrials).Peek()
			vol := app.Bind(ac.Runtime, InputVolatility).Peek()
			drift := app.Bind(ac.Runtime, InputDrift).Peek()
			task := m.taskFor(ac.Runtime)
			sid := ac.Runtime.SessionID
			stepDelay := m.stepMs
			if stepDelay <= 0 {
				stepDelay = 120 * time.Millisecond
			}

			task.Start(context.Background(), func(ctx context.Context, report func(float64)) (SimSummary, error) {
				start := time.Now()
				const chunks = 10
				perChunk := trials / chunks
				if perChunk < 1 {
					perChunk = 1
				}
				outcomes := make([]float64, 0, trials)
				rng := rand.New(rand.NewSource(time.Now().UnixNano()))

				for step := 1; step <= chunks; step++ {
					if err := ctx.Err(); err != nil {
						m.broker.Publish(sid, sse.Event{Name: "status", Data: `<span class="tag is-warning">Cancelled</span>`})
						return SimSummary{}, err
					}
					for i := 0; i < perChunk; i++ {
						z := rng.NormFloat64()
						ret := (drift/100.0 - 0.5*math.Pow(vol/100.0, 2)) + (vol/100.0)*z
						outcomes = append(outcomes, 100.0*math.Exp(ret))
					}
					pct := float64(step) / float64(chunks)
					report(pct)
					progressHTML := fmt.Sprintf(
						`<progress class="progress is-primary mb-2" value="%d" max="100">%d%%</progress><p class="is-size-7 has-text-grey">Step %d/%d · Simulated %d paths…</p>`,
						int(pct*100), int(pct*100), step, chunks, len(outcomes),
					)
					m.broker.Publish(sid, sse.Event{Name: "progress", Data: progressHTML})
					select {
					case <-ctx.Done():
						m.broker.Publish(sid, sse.Event{Name: "status", Data: `<span class="tag is-warning">Cancelled</span>`})
						return SimSummary{}, ctx.Err()
					case <-time.After(stepDelay):
					}
				}

				sort.Float64s(outcomes)
				sum := 0.0
				for _, v := range outcomes {
					sum += v
				}
				res := SimSummary{
					Trials:   len(outcomes),
					Mean:     sum / float64(len(outcomes)),
					P10:      outcomes[int(float64(len(outcomes))*0.10)],
					Median:   outcomes[len(outcomes)/2],
					P90:      outcomes[int(float64(len(outcomes))*0.90)],
					HistSVG:  template.HTML(buildHistogramSVG(outcomes)),
					Duration: time.Since(start),
				}
				doneHTML := fmt.Sprintf(
					`<div class="pulse-kpi-grid mb-4">`+
						`<div class="pulse-kpi"><div class="pulse-kpi-label">P10 Downside</div><div class="pulse-kpi-value pulse-kpi-warning">$%.2f</div></div>`+
						`<div class="pulse-kpi"><div class="pulse-kpi-label">Median (P50)</div><div class="pulse-kpi-value pulse-kpi-accent">$%.2f</div></div>`+
						`<div class="pulse-kpi"><div class="pulse-kpi-label">P90 Upside</div><div class="pulse-kpi-value pulse-kpi-positive">$%.2f</div></div>`+
						`<div class="pulse-kpi"><div class="pulse-kpi-label">Mean (%d runs)</div><div class="pulse-kpi-value">$%.2f</div></div>`+
						`</div><div class="pulse-chart-wrap">%s</div>`,
					res.P10, res.Median, res.P90, res.Trials, res.Mean, res.HistSVG,
				)
				m.broker.Publish(sid, sse.Event{Name: "result", Data: doneHTML})
				m.broker.Publish(sid, sse.Event{Name: "status", Data: fmt.Sprintf(`<span class="tag is-success is-light">Completed in %dms</span>`, res.Duration.Milliseconds())})
				return res, nil
			})

			ac.Toast("is-info", fmt.Sprintf("Started %d-trial Monte Carlo simulation via SSE", trials))
			return nil
		},
	})

	a.RegisterAction(app.ActionDef{
		Name:        "cancel_simulation",
		Description: "Cancel the currently running background simulation",
		Handler: func(ac *app.ActionContext) error {
			m.taskFor(ac.Runtime).Cancel()
			ac.Toast("is-warning", "Cancellation requested")
			return nil
		},
	})

	a.Handle("GET", "/events/{sid}", "Server-Sent Events progress stream for background simulation tasks",
		http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			sid := r.PathValue("sid")
			callerSID, err := a.VerifySession(r)
			if err != nil || callerSID == "" || callerSID != sid {
				http.Error(w, "Forbidden: SSE stream belongs to another session", http.StatusForbidden)
				return
			}
			m.broker.ServeTopic(w, r, sid, &sse.Event{
				Name: "status",
				Data: `<span class="tag is-light">Connected · Ready</span>`,
			})
		}),
	)
	return nil
}

func buildHistogramSVG(sorted []float64) string {
	if len(sorted) == 0 {
		return ""
	}
	const bins = 20
	minV, maxV := sorted[0], sorted[len(sorted)-1]
	if maxV <= minV {
		maxV = minV + 1
	}
	counts := make([]int, bins)
	maxCount := 1
	for _, v := range sorted {
		idx := int(((v - minV) / (maxV - minV)) * float64(bins))
		if idx >= bins {
			idx = bins - 1
		}
		if idx < 0 {
			idx = 0
		}
		counts[idx]++
		if counts[idx] > maxCount {
			maxCount = counts[idx]
		}
	}

	var b strings.Builder
	b.WriteString(`<svg class="pulse-chart-svg" viewBox="0 0 640 200" role="img" aria-label="Simulation distribution histogram">`)
	barW := 560.0 / float64(bins)
	for i, c := range counts {
		h := (float64(c) / float64(maxCount)) * 145.0
		x := 40.0 + float64(i)*barW
		y := 165.0 - h
		fmt.Fprintf(&b, `<rect x="%.1f" y="%.1f" width="%.1f" height="%.1f" rx="3" fill="#4f46e5" fill-opacity="0.82"/>`, x+2, y, barW-4, h)
	}
	fmt.Fprintf(&b, `<text x="40" y="188" fill="#64748b" font-size="11">$%.0f</text>`, minV)
	fmt.Fprintf(&b, `<text x="320" y="188" text-anchor="middle" fill="#64748b" font-size="11">Ending Portfolio Value ($100 initial)</text>`)
	fmt.Fprintf(&b, `<text x="600" y="188" text-anchor="end" fill="#64748b" font-size="11">$%.0f</text>`, maxV)
	b.WriteString(`</svg>`)
	return b.String()
}
