package reactive_test

import (
	"context"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/harrisonkimani/pulse/reactive"
)

func TestDiamondGlitchFree(t *testing.T) {
	g := reactive.NewGraph()

	a := reactive.NewSignal(g, "a", 2)

	var bCalls, cCalls, dCalls int
	b := reactive.NewComputed(g, "b", func(r *reactive.ReadCtx) (int, error) {
		bCalls++
		return a.Get(r) * 10, nil
	})
	c := reactive.NewComputed(g, "c", func(r *reactive.ReadCtx) (int, error) {
		cCalls++
		return a.Get(r) + 1, nil
	})
	d := reactive.NewComputed(g, "d", func(r *reactive.ReadCtx) (int, error) {
		dCalls++
		bv, err := b.Get(r)
		if err != nil {
			return 0, err
		}
		cv, err := c.Get(r)
		if err != nil {
			return 0, err
		}
		return bv + cv, nil
	})

	ctx := context.Background()
	got, err := d.GetContext(ctx)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got != 23 {
		t.Fatalf("got %d, want 23", got)
	}
	if bCalls != 1 || cCalls != 1 || dCalls != 1 {
		t.Fatalf("unexpected initial eval counts: b=%d c=%d d=%d", bCalls, cCalls, dCalls)
	}

	// Reading again while clean should hit memoized cache.
	got, err = d.GetContext(ctx)
	if err != nil || got != 23 || dCalls != 1 {
		t.Fatalf("expected cached hit, got val=%d err=%v dCalls=%d", got, err, dCalls)
	}

	// Setting same value is a no-op.
	cs := a.Set(2)
	if len(cs.Invalidated) != 0 {
		t.Fatalf("equal Set should not invalidate, got %v", cs.Invalidated)
	}

	// Updating a invalidates b, c, d, and recomputes d strictly once (glitch-free).
	cs = a.Set(5)
	if !cs.HasInvalidated("b") || !cs.HasInvalidated("c") || !cs.HasInvalidated("d") {
		t.Fatalf("expected b, c, d invalidated, got %v", cs.Invalidated)
	}
	got, err = d.GetContext(ctx)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got != 56 { // 5*10 + (5+1)
		t.Fatalf("got %d, want 56", got)
	}
	if bCalls != 2 || cCalls != 2 || dCalls != 2 {
		t.Fatalf("expected glitch-free single recompute, got b=%d c=%d d=%d", bCalls, cCalls, dCalls)
	}
}

func TestCycleDetection(t *testing.T) {
	g := reactive.NewGraph()

	var compA, compB *reactive.Computed[int]
	compA = reactive.NewComputed(g, "compA", func(r *reactive.ReadCtx) (int, error) {
		return compB.Get(r)
	})
	compB = reactive.NewComputed(g, "compB", func(r *reactive.ReadCtx) (int, error) {
		return compA.Get(r)
	})

	_, err := compA.GetContext(context.Background())
	if !errors.Is(err, reactive.ErrCycleDetected) {
		t.Fatalf("expected ErrCycleDetected, got %v", err)
	}
	if !strings.Contains(err.Error(), "compA -> compB -> compA") {
		t.Fatalf("expected cycle path in error, got %q", err.Error())
	}
}

func TestBatchCoalescesEffects(t *testing.T) {
	g := reactive.NewGraph()
	rate := reactive.NewSignal(g, "rate", 1.5)
	years := reactive.NewSignal(g, "years", 10)

	total := reactive.NewComputed(g, "total", func(r *reactive.ReadCtx) (float64, error) {
		return rate.Get(r) * float64(years.Get(r)), nil
	})

	var observed []float64
	eff := reactive.NewEffect(g, "log_total", func(r *reactive.ReadCtx) error {
		v, err := total.Get(r)
		if err != nil {
			return err
		}
		observed = append(observed, v)
		return nil
	})

	ctx := context.Background()
	if err := eff.Run(ctx); err != nil {
		t.Fatalf("initial effect run failed: %v", err)
	}
	if len(observed) != 1 || observed[0] != 15 {
		t.Fatalf("unexpected initial observation: %v", observed)
	}

	cs, err := g.Batch(ctx, func() error {
		rate.Set(2.0)
		years.Set(25)
		return nil
	})
	if err != nil {
		t.Fatalf("batch failed: %v", err)
	}
	if len(observed) != 2 || observed[1] != 50 {
		t.Fatalf("expected single coalesced effect flush to 50, got %v", observed)
	}
	if len(cs.ChangedSignals) != 2 || len(cs.EffectsRun) != 1 {
		t.Fatalf("unexpected changeset: %+v", cs)
	}

	eff.Destroy()
	rate.Set(9.0)
	if len(observed) != 2 {
		t.Fatalf("destroyed effect should not re-run, got %v", observed)
	}
}

func TestDynamicDependenciesCleanup(t *testing.T) {
	g := reactive.NewGraph()
	useA := reactive.NewSignal(g, "useA", true)
	sigA := reactive.NewSignal(g, "sigA", 10)
	sigB := reactive.NewSignal(g, "sigB", 20)

	selected := reactive.NewComputed(g, "selected", func(r *reactive.ReadCtx) (int, error) {
		if useA.Get(r) {
			return sigA.Get(r), nil
		}
		return sigB.Get(r), nil
	})

	ctx := context.Background()
	if v, _ := selected.GetContext(ctx); v != 10 {
		t.Fatalf("want 10, got %d", v)
	}

	// Switch branch to sigB.
	useA.Set(false)
	if v, _ := selected.GetContext(ctx); v != 20 {
		t.Fatalf("want 20, got %d", v)
	}

	// Mutating sigA should no longer invalidate selected.
	cs := sigA.Set(99)
	if cs.HasInvalidated("selected") {
		t.Fatalf("stale dependency sigA should no longer invalidate selected")
	}
}

func TestCancellationAndErrorPropagation(t *testing.T) {
	g := reactive.NewGraph()
	denom := reactive.NewSignal(g, "denom", 0)

	ratio := reactive.NewComputed(g, "ratio", func(r *reactive.ReadCtx) (float64, error) {
		d := denom.Get(r)
		if d == 0 {
			return 0, errors.New("division by zero")
		}
		return 100.0 / float64(d), nil
	})

	// Cancelled context fails fast without evaluating.
	cancelledCtx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := ratio.GetContext(cancelledCtx); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got %v", err)
	}

	// Error propagates cleanly and recovers when input fixes.
	if _, err := ratio.GetContext(context.Background()); err == nil {
		t.Fatalf("expected division by zero error")
	}
	denom.Set(4)
	v, err := ratio.GetContext(context.Background())
	if err != nil || v != 25 {
		t.Fatalf("expected recovery to 25, got v=%v err=%v", v, err)
	}
}

func TestExtendedTaskAsync(t *testing.T) {
	g := reactive.NewGraph()
	task := reactive.NewTask[string](g, "score_model")

	var progressSeen atomic.Int32
	eff := reactive.NewEffect(g, "watch_task", func(r *reactive.ReadCtx) error {
		st := task.State(r)
		if st.Status == reactive.TaskRunning && st.Progress > 0 {
			progressSeen.Add(1)
		}
		return nil
	})
	_ = eff.Run(context.Background())

	task.Start(context.Background(), func(ctx context.Context, report func(float64)) (string, error) {
		report(0.5)
		time.Sleep(10 * time.Millisecond)
		return "done-42", nil
	})

	waitCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := task.Wait(waitCtx); err != nil {
		t.Fatalf("task wait failed: %v", err)
	}

	st := task.State(reactive.NewReadCtx(context.Background()))
	if st.Status != reactive.TaskSucceeded || st.Result != "done-42" {
		t.Fatalf("unexpected task final state: %+v", st)
	}
	if progressSeen.Load() == 0 {
		t.Fatalf("expected reactive progress update")
	}
}

func TestInspectAndMermaid(t *testing.T) {
	g := reactive.NewGraph()
	rate := reactive.NewSignal(g, "rate", 2.5)
	out := reactive.NewComputed(g, "projection", func(r *reactive.ReadCtx) (float64, error) {
		return rate.Get(r) * 2, nil
	})
	_, _ = out.GetContext(context.Background())

	snap := g.Inspect()
	if len(snap.Nodes) != 2 || len(snap.Edges) != 1 {
		t.Fatalf("unexpected snapshot: %+v", snap)
	}
	if snap.Edges[0].From != "rate" || snap.Edges[0].To != "projection" {
		t.Fatalf("unexpected edge: %+v", snap.Edges[0])
	}

	mermaid := g.Mermaid()
	if !strings.Contains(mermaid, "n_rate --> n_projection") {
		t.Fatalf("unexpected mermaid:\n%s", mermaid)
	}
}

func TestConcurrentSafety(t *testing.T) {
	g := reactive.NewGraph()
	x := reactive.NewSignal(g, "x", 1)
	y := reactive.NewSignal(g, "y", 2)
	sum := reactive.NewComputed(g, "sum", func(r *reactive.ReadCtx) (int, error) {
		return x.Get(r) + y.Get(r), nil
	})

	var wg sync.WaitGroup
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			ctx := context.Background()
			for j := 0; j < 100; j++ {
				if id%2 == 0 {
					x.Set(j)
				} else {
					y.Set(j * 2)
				}
				_, _ = sum.GetContext(ctx)
				_ = g.Inspect()
			}
		}(i)
	}
	wg.Wait()
}

func BenchmarkDiamondRecompute(b *testing.B) {
	g := reactive.NewGraph()
	src := reactive.NewSignal(g, "src", 0)
	left := reactive.NewComputed(g, "left", func(r *reactive.ReadCtx) (int, error) {
		return src.Get(r) * 3, nil
	})
	right := reactive.NewComputed(g, "right", func(r *reactive.ReadCtx) (int, error) {
		return src.Get(r) + 7, nil
	})
	join := reactive.NewComputed(g, "join", func(r *reactive.ReadCtx) (int, error) {
		l, _ := left.Get(r)
		ri, _ := right.Get(r)
		return l + ri, nil
	})

	ctx := context.Background()
	_, _ = join.GetContext(ctx)

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		src.Set(i)
		_, _ = join.GetContext(ctx)
	}
}

func TestNestedBatchPanicAndErrorUnwind(t *testing.T) {
	g := reactive.NewGraph()
	a := reactive.NewSignal(g, "a", 1)
	b := reactive.NewSignal(g, "b", 10)
	sum := reactive.NewComputed(g, "sum", func(r *reactive.ReadCtx) (int, error) {
		return a.Get(r) + b.Get(r), nil
	})

	var flushes []int
	eff := reactive.NewEffect(g, "sum_effect", func(r *reactive.ReadCtx) error {
		v, err := sum.Get(r)
		if err != nil {
			return err
		}
		flushes = append(flushes, v)
		return nil
	})
	if err := eff.Run(nil); err != nil {
		t.Fatalf("initial run: %v", err)
	}
	if eff.ID() != "sum_effect" || a.ID() != "a" || sum.ID() != "sum" {
		t.Fatalf("unexpected IDs: %s %s %s", eff.ID(), a.ID(), sum.ID())
	}

	// Nested batches must flush effects only when the outermost batch exits.
	cs, err := g.Batch(nil, func() error {
		a.Set(2)
		_, err := g.Batch(context.Background(), func() error {
			b.Set(20)
			if len(flushes) != 1 {
				t.Fatalf("inner batch flushed prematurely: %v", flushes)
			}
			return nil
		})
		if err != nil {
			return err
		}
		if len(flushes) != 1 {
			t.Fatalf("nested batch exit flushed prematurely: %v", flushes)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("outer batch: %v", err)
	}
	if len(flushes) != 2 || flushes[1] != 22 {
		t.Fatalf("expected single flush to 22, got %v", flushes)
	}
	if g.Epoch() != cs.Epoch || g.Epoch() < 2 {
		t.Fatalf("unexpected epoch: graph=%d cs=%d", g.Epoch(), cs.Epoch)
	}

	// Batch returning error must not flush effects.
	boom := errors.New("abort batch")
	_, err = g.Batch(context.Background(), func() error {
		a.Set(3)
		return boom
	})
	if !errors.Is(err, boom) {
		t.Fatalf("expected boom, got %v", err)
	}
	if len(flushes) != 2 {
		t.Fatalf("failed batch should not flush effects, got %v", flushes)
	}

	// Batch panic must unwind batchDepth so subsequent Set flushes normally.
	func() {
		defer func() {
			if r := recover(); r == nil {
				t.Fatalf("expected panic to propagate")
			}
		}()
		_, _ = g.Batch(context.Background(), func() error {
			a.Set(4)
			panic("kaboom")
		})
	}()

	// After panic unwind, normal Update must flush effects again.
	if _, err := a.Update(context.Background(), func(v int) int { return v + 1 }); err != nil {
		t.Fatalf("Update after panic: %v", err)
	}
	if len(flushes) != 3 || flushes[2] != 25 {
		t.Fatalf("expected flush to 25 after panic recovery, got %v", flushes)
	}
}

func TestPeekLinkDirtyAndPanics(t *testing.T) {
	g := reactive.NewGraph()
	s1 := reactive.NewSignal(g, "s1", 10)
	s2 := reactive.NewSignal(g, "s2", 100)

	// Peek must NOT create a dependency edge.
	c := reactive.NewComputed(g, "c", func(r *reactive.ReadCtx) (int, error) {
		return s1.Get(r) + s2.Peek(), nil
	})
	if !c.Dirty() {
		t.Fatalf("new computed should start dirty")
	}
	v, err := c.Get(nil)
	if err != nil || v != 110 {
		t.Fatalf("expected 110, got v=%d err=%v", v, err)
	}
	if c.Dirty() {
		t.Fatalf("computed should be clean after evaluation")
	}

	// Mutating peeked signal s2 must NOT invalidate c.
	cs := s2.Set(200)
	if cs.HasInvalidated("c") || c.Dirty() {
		t.Fatalf("Peek should not register dependency")
	}

	// Static Link registers edge before evaluation.
	g.Link("s2", "c")
	cs = s2.Set(300)
	if !cs.HasInvalidated("c") || !c.Dirty() {
		t.Fatalf("Link should propagate invalidation from s2 -> c")
	}

	// Nil ChangeSet HasInvalidated returns false safely.
	var nilCS *reactive.ChangeSet
	if nilCS.HasInvalidated("c") {
		t.Fatalf("nil ChangeSet should return false")
	}

	// NewReadCtx(nil) works safely.
	if reactive.NewReadCtx(nil) == nil {
		t.Fatalf("NewReadCtx(nil) returned nil")
	}

	// Duplicate node ID panics.
	func() {
		defer func() {
			if r := recover(); r == nil {
				t.Fatalf("expected duplicate node panic")
			}
		}()
		reactive.NewSignal(g, "s1", 0)
	}()

	// Empty node ID panics.
	func() {
		defer func() {
			if r := recover(); r == nil {
				t.Fatalf("expected empty node id panic")
			}
		}()
		reactive.NewSignal(g, "", 0)
	}()
}

func TestEffectErrorCancelDestroyAndMermaid(t *testing.T) {
	g := reactive.NewGraph()
	s := reactive.NewSignal(g, "input", 1)

	effErr := errors.New("effect failure")
	eff := reactive.NewEffect(g, "failing_effect", func(r *reactive.ReadCtx) error {
		if s.Get(r) < 0 {
			return effErr
		}
		return nil
	})
	if err := eff.Run(context.Background()); err != nil {
		t.Fatalf("initial run failed: %v", err)
	}

	// Mermaid includes signal and effect shapes.
	m := g.Mermaid()
	if !strings.Contains(m, `n_failing_effect{{"failing_effect (effect)"}}`) {
		t.Fatalf("expected effect shape in mermaid:\n%s", m)
	}

	// Effect error propagates from SetContext and is recorded in Inspect().
	_, err := s.SetContext(context.Background(), -1)
	if !errors.Is(err, effErr) {
		t.Fatalf("expected effErr, got %v", err)
	}
	snap := g.Inspect()
	foundErr := false
	for _, n := range snap.Nodes {
		if n.ID == "failing_effect" && n.LastError == effErr.Error() {
			foundErr = true
		}
	}
	if !foundErr {
		t.Fatalf("expected LastError in graph snapshot: %+v", snap.Nodes)
	}

	// Cancelled context stops effect execution immediately.
	cctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := eff.Run(cctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got %v", err)
	}

	// Double Destroy is idempotent and Run after Destroy is a no-op.
	eff.Destroy()
	eff.Destroy()
	if err := eff.Run(context.Background()); err != nil {
		t.Fatalf("Run on destroyed effect should be nil, got %v", err)
	}
}

func TestExtendedTaskFailureCancelRestartAndTimeout(t *testing.T) {
	g := reactive.NewGraph()
	task := reactive.NewTask[int](g, "bg_job")
	if task.ID() != "bg_job" {
		t.Fatalf("unexpected task ID: %q", task.ID())
	}

	// Wait before Start returns immediately.
	if err := task.Wait(context.Background()); err != nil {
		t.Fatalf("Wait before Start: %v", err)
	}

	// Task failure state + progress clamping.
	boom := errors.New("upstream 503")
	task.Start(nil, func(ctx context.Context, report func(float64)) (int, error) {
		report(-0.5)
		report(1.5)
		return 0, boom
	})
	_ = task.Wait(context.Background())
	st := task.State(reactive.NewReadCtx(context.Background()))
	if st.Status != reactive.TaskFailed || !errors.Is(st.Err, boom) {
		t.Fatalf("expected TaskFailed, got %+v", st)
	}

	// Explicit Cancel transitions task to TaskCancelled.
	started := make(chan struct{})
	task.Start(context.Background(), func(ctx context.Context, report func(float64)) (int, error) {
		close(started)
		<-ctx.Done()
		return 0, ctx.Err()
	})
	<-started

	// Wait with short timeout returns DeadlineExceeded while task runs.
	shortCtx, shortCancel := context.WithTimeout(context.Background(), 5*time.Millisecond)
	defer shortCancel()
	if err := task.Wait(shortCtx); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected DeadlineExceeded, got %v", err)
	}

	task.Cancel()
	_ = task.Wait(context.Background())
	st = task.State(reactive.NewReadCtx(context.Background()))
	if st.Status != reactive.TaskCancelled {
		t.Fatalf("expected TaskCancelled, got %+v", st)
	}

	// Starting a second run cancels the first in-flight run cleanly.
	firstStarted := make(chan struct{})
	firstCanceled := make(chan struct{})
	task.Start(context.Background(), func(ctx context.Context, _ func(float64)) (int, error) {
		close(firstStarted)
		<-ctx.Done()
		close(firstCanceled)
		return 0, ctx.Err()
	})
	<-firstStarted

	task.Start(context.Background(), func(ctx context.Context, _ func(float64)) (int, error) {
		return 77, nil
	})
	select {
	case <-firstCanceled:
	case <-time.After(time.Second):
		t.Fatalf("expected first task to be cancelled when restarted")
	}
	_ = task.Wait(context.Background())
	st = task.State(reactive.NewReadCtx(context.Background()))
	if st.Status != reactive.TaskSucceeded || st.Result != 77 {
		t.Fatalf("expected second run result 77, got %+v", st)
	}
}

func TestGraphSVG(t *testing.T) {
	empty := reactive.NewGraph()
	if !strings.Contains(empty.SVG(), "Empty reactive graph") {
		t.Fatalf("expected empty graph placeholder SVG")
	}

	g := reactive.NewGraph()
	rate := reactive.NewSignal(g, "rate", 2.0)
	mid := reactive.NewComputed(g, "projection_model", func(r *reactive.ReadCtx) (float64, error) {
		return rate.Get(r) * 10, nil
	})
	out := reactive.NewComputed(g, "out:kpi_cards", func(r *reactive.ReadCtx) (float64, error) {
		return mid.Get(r)
	})
	_, _ = out.GetContext(context.Background())

	svg := g.SVG()
	if !strings.Contains(svg, "<svg") || !strings.Contains(svg, "kpi_cards") || !strings.Contains(svg, "projection_model") {
		t.Fatalf("unexpected Graph.SVG output:\n%s", svg)
	}
}
