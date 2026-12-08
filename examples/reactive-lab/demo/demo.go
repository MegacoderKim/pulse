// Package demo implements the Reactive Kernel Lab showcasing glitch-free
// diamond dependency graphs, reactive.Batch atomic mutations,
// NewSignalWithEqual deduplication, reactive.Effect side-effects, and live
// Graph.SVG() / Graph.Mermaid() introspection.
package demo

import (
	"context"
	"embed"
	"fmt"
	"html/template"
	"io/fs"
	"sync"
	"sync/atomic"

	"github.com/MegacoderKim/pulse/app"
	"github.com/MegacoderKim/pulse/examples/internal/demokit"
	"github.com/MegacoderKim/pulse/reactive"
)

//go:embed templates/*
var embeddedTemplates embed.FS

// Demo returns the gallery metadata and constructor for Reactive Kernel Lab.
func Demo() demokit.Demo {
	return demokit.Demo{
		Slug:        "reactive-lab",
		Title:       "Reactive Kernel Lab",
		Category:    demokit.CategoryStartSimple,
		Tagline:     "Glitch-free diamond DAG, atomic Batch updates, custom equality, and Effects.",
		Description: "Inspect Pulse's deterministic reactive kernel live: watch a diamond graph evaluate once per epoch, compare atomic Batch vs single mutations, see NewSignalWithEqual skip redundant work, and trace Effect runs alongside live SVG & Mermaid DAG snapshots.",
		DefaultPort: 8102,
		Badges:      []string{"Diamond DAG", "reactive.Batch", "NewSignalWithEqual", "Effect", "Graph.SVG"},
		SourcePath:  "examples/reactive-lab",
		Build:       Build,
	}
}

type effectEntry struct {
	Run   int
	Epoch uint64
	Total int
	Note  string
}

type sessionState struct {
	mu           sync.Mutex
	entries      []effectEntry
	baseSig      *reactive.Signal[int]
	factorSig    *reactive.Signal[int]
	offsetSig    *reactive.Signal[int]
	rawTempSig   *reactive.Signal[int]
	bucketSig    *reactive.Signal[int]
	diamondEvals atomic.Int64
	bucketEvals  atomic.Int64
	bucketChecks atomic.Int64
}

func (s *sessionState) appendEffect(epoch uint64, total int, note string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.entries = append([]effectEntry{{
		Run:   len(s.entries) + 1,
		Epoch: epoch,
		Total: total,
		Note:  note,
	}}, s.entries...)
	if len(s.entries) > 12 {
		s.entries = s.entries[:12]
	}
}

func (s *sessionState) snapshotEffects() []effectEntry {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]effectEntry, len(s.entries))
	copy(out, s.entries)
	return out
}

// Build constructs the Reactive Kernel Lab Pulse application.
func Build(opts demokit.Options) (*demokit.Instance, error) {
	sub, err := fs.Sub(embeddedTemplates, "templates")
	if err != nil {
		return nil, err
	}
	renderer, err := demokit.NewRenderer(sub, opts.DevMode, nil)
	if err != nil {
		return nil, err
	}

	var sessions sync.Map // sessionID -> *sessionState

	basePath := demokit.NormalizeBasePath(opts.BasePath)
	a := app.New(app.Config{
		Name:           "Reactive Kernel Lab",
		Version:        "0.7.0",
		Description:    "Interactive diamond DAG, Batch, Effect, and NewSignalWithEqual lab.",
		BasePath:       basePath,
		Renderer:       renderer,
		CookieCodec:    demokit.CookieCodec("reactive-lab", basePath),
		DevMode:        opts.DevMode,
		EnableManifest: true,
		BookmarkURL:    true,
	})

	baseIn := app.IntInput("base", "Base Signal", 10, app.IntRange(1, 100))
	factorIn := app.IntInput("factor", "Left Factor", 3, app.IntRange(1, 10))
	offsetIn := app.IntInput("offset", "Right Offset", 5, app.IntRange(0, 50))
	tempIn := app.IntInput("raw_temp", "Sensor Reading (°C)", 22, app.IntRange(0, 100))
	a.RegisterInputs(baseIn, factorIn, offsetIn, tempIn)

	a.RegisterComputed("left_branch", "base", "factor")
	a.RegisterComputed("right_branch", "base", "offset")
	a.RegisterComputed("diamond_total", "left_branch", "right_branch")
	a.RegisterComputed("temp_bucket_band", "raw_temp")
	a.RegisterOutputs(
		app.OutputDef{ID: "diamond_card", TargetID: "diamond_card", Template: "diamond_card", Deps: []string{"diamond_total"}},
		app.OutputDef{ID: "quantized_card", TargetID: "quantized_card", Template: "quantized_card", Deps: []string{"temp_bucket_band"}},
		app.OutputDef{ID: "effect_log", TargetID: "effect_log", Template: "effect_log", Deps: []string{"diamond_total"}},
		app.OutputDef{ID: "live_dag", TargetID: "live_dag", Template: "live_dag", Deps: []string{"diamond_total", "temp_bucket_band"}},
	)

	a.OnSession(func(rt *app.Runtime) {
		st := &sessionState{}
		sessions.Store(rt.SessionID, st)

		st.baseSig = app.Bind(rt, baseIn)
		st.factorSig = app.Bind(rt, factorIn)
		st.offsetSig = app.Bind(rt, offsetIn)
		st.rawTempSig = app.Bind(rt, tempIn)

		// Custom equality signal: treats values in the same 5-degree bucket as equal!
		st.bucketSig = reactive.NewSignalWithEqual(rt.Graph, "quantized_temp", st.rawTempSig.Peek(), func(a, b int) bool {
			return a/5 == b/5
		})

		left := reactive.NewComputed(rt.Graph, "left_branch", func(r *reactive.ReadCtx) (int, error) {
			return st.baseSig.Get(r) * st.factorSig.Get(r), nil
		})
		right := reactive.NewComputed(rt.Graph, "right_branch", func(r *reactive.ReadCtx) (int, error) {
			return st.baseSig.Get(r) + st.offsetSig.Get(r), nil
		})
		diamond := reactive.NewComputed(rt.Graph, "diamond_total", func(r *reactive.ReadCtx) (int, error) {
			st.diamondEvals.Add(1)
			lv, err := left.Get(r)
			if err != nil {
				return 0, err
			}
			rv, err := right.Get(r)
			if err != nil {
				return 0, err
			}
			return lv + rv, nil
		})

		// Effect records every coherent diamond evaluation.
		eff := reactive.NewEffect(rt.Graph, "audit_effect", func(r *reactive.ReadCtx) error {
			tot, err := diamond.Get(r)
			if err != nil {
				return err
			}
			st.appendEffect(rt.Graph.Epoch(), tot, fmt.Sprintf("coherent flush (total=%d)", tot))
			return nil
		})
		_ = eff.Run(context.Background())

		// Sync raw_temp -> quantized_temp whenever raw_temp changes.
		syncEff := reactive.NewEffect(rt.Graph, "quantize_bridge", func(r *reactive.ReadCtx) error {
			v := st.rawTempSig.Get(r)
			st.bucketChecks.Add(1)
			st.bucketSig.Set(v)
			return nil
		})
		_ = syncEff.Run(context.Background())

		bucketBand := reactive.NewComputed(rt.Graph, "temp_bucket_band", func(r *reactive.ReadCtx) (string, error) {
			st.bucketEvals.Add(1)
			v := st.bucketSig.Get(r)
			lo := (v / 5) * 5
			return fmt.Sprintf("%d°C – %d°C", lo, lo+4), nil
		})

		rt.Output("diamond_card", "diamond_card", func(r *reactive.ReadCtx) (any, error) {
			lv, _ := left.Get(r)
			rv, _ := right.Get(r)
			tv, err := diamond.Get(r)
			if err != nil {
				return nil, err
			}
			return map[string]any{
				"Base":         st.baseSig.Get(r),
				"Factor":       st.factorSig.Get(r),
				"Offset":       st.offsetSig.Get(r),
				"Left":         lv,
				"Right":        rv,
				"Total":        tv,
				"Epoch":        rt.Graph.Epoch(),
				"DiamondEvals": st.diamondEvals.Load(),
			}, nil
		}, app.WithDeps("diamond_total"))

		rt.Output("quantized_card", "quantized_card", func(r *reactive.ReadCtx) (any, error) {
			band, err := bucketBand.Get(r)
			if err != nil {
				return nil, err
			}
			raw := st.rawTempSig.Get(r)
			checks := st.bucketChecks.Load()
			evals := st.bucketEvals.Load()
			skipped := checks - evals
			if skipped < 0 {
				skipped = 0
			}
			return map[string]any{
				"RawTemp": raw,
				"Band":    band,
				"Checks":  checks,
				"Evals":   evals,
				"Skipped": skipped,
			}, nil
		}, app.WithDeps("temp_bucket_band", "raw_temp"))

		rt.Output("effect_log", "effect_log", func(r *reactive.ReadCtx) (any, error) {
			_, _ = diamond.Get(r)
			return map[string]any{
				"Entries": st.snapshotEffects(),
			}, nil
		}, app.WithDeps("diamond_total"))

		rt.Output("live_dag", "live_dag", func(r *reactive.ReadCtx) (any, error) {
			_, _ = diamond.Get(r)
			_, _ = bucketBand.Get(r)
			snap := rt.Graph.Inspect()
			return map[string]any{
				"Snapshot": snap,
				// #nosec G203 -- SVG is generated internally by reactive.Graph.SVG().
				"GraphSVG": template.HTML(rt.Graph.SVG()),
				"Mermaid":  rt.Graph.Mermaid(),
			}, nil
		}, app.WithDeps("diamond_total", "temp_bucket_band"))
	})

	a.RegisterAction(app.ActionDef{
		Name:        "batch_spike",
		Description: "Atomically update base, factor, and offset inside one reactive.Batch call",
		Handler: func(ac *app.ActionContext) error {
			raw, ok := sessions.Load(ac.Runtime.SessionID)
			if !ok {
				return fmt.Errorf("session state not initialized")
			}
			st := raw.(*sessionState)
			beforeEvals := st.diamondEvals.Load()
			nextBase := (st.baseSig.Peek()%80 + 17)
			nextFactor := (st.factorSig.Peek()%8 + 2)
			nextOffset := (st.offsetSig.Peek()+11)%45 + 1
			_, err := ac.Runtime.Graph.Batch(ac, func() error {
				st.baseSig.Set(nextBase)
				st.factorSig.Set(nextFactor)
				st.offsetSig.Set(nextOffset)
				return nil
			})
			if err != nil {
				return err
			}
			ac.Refresh("diamond_card", "effect_log", "live_dag")
			ac.Toast("is-success", fmt.Sprintf(
				"Batch mutated 3 signals (base=%d, factor=%d, offset=%d) in 1 epoch — diamond_total evaluated %d time(s) after flush!",
				nextBase, nextFactor, nextOffset, st.diamondEvals.Load()-beforeEvals,
			))
			return nil
		},
	})

	a.RegisterAction(app.ActionDef{
		Name:        "nudge_temp",
		Description: "Increment sensor reading by +1°C to demonstrate NewSignalWithEqual skipping downstream work inside the same 5°C band",
		Handler: func(ac *app.ActionContext) error {
			raw, ok := sessions.Load(ac.Runtime.SessionID)
			if !ok {
				return fmt.Errorf("session state not initialized")
			}
			st := raw.(*sessionState)
			next := st.rawTempSig.Peek() + 1
			if next > 100 {
				next = 0
			}
			beforeBand := st.bucketEvals.Load()
			st.rawTempSig.Set(next)
			ac.Refresh("quantized_card", "live_dag")
			if st.bucketEvals.Load() == beforeBand {
				ac.Toast("is-info", fmt.Sprintf("Sensor nudged to %d°C — same 5°C bucket, downstream temp_bucket_band SKIPPED!", next))
			} else {
				ac.Toast("is-warning", fmt.Sprintf("Sensor crossed bucket boundary at %d°C — temp_bucket_band recomputed.", next))
			}
			return nil
		},
	})

	return &demokit.Instance{App: a}, nil
}
