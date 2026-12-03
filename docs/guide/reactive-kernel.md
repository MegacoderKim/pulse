# Reactive Kernel (`reactive/`)

The `reactive` package is Pulse's innermost layer. It has **zero dependencies** on `net/http`, `html/template`, sessions, or AI providers and can be used standalone in CLIs, simulations, or backend workers.

## Core Primitives

| Primitive | Purpose | Key Properties |
|---|---|---|
| `Graph` | Container owning all reactive nodes for one session/test | Monotonic `Epoch()`, `Batch`, `Link`, `Inspect()`, `Mermaid()` |
| `ReadCtx` | Embeds `context.Context` + active observer tracking | Goroutine-safe dependency recording, cycle stack, cancellation |
| `Signal[T]` | Mutable typed input cell | Equality check skips no-op writes; `Get(r)`, `Peek()`, `Set`, `SetContext`, `Update` |
| `Computed[T]` | Lazy, memoized derived value | Glitch-free diamond recomputation, cycle detection (`ErrCycleDetected`), dynamic dep cleanup |
| `Effect` | Side-effect subscribed to upstream dependencies | Runs deterministically on flush; disposable via `Destroy()` |
| `Task[T]` | Non-blocking background computation | Runs outside reactive flush; re-enters graph via `Signal[TaskState[T]]` with progress & cancellation |

## Glitch-Free Diamond Example

```go
g := reactive.NewGraph()
a := reactive.NewSignal(g, "a", 2)

b := reactive.NewComputed(g, "b", func(r *reactive.ReadCtx) (int, error) {
    return a.Get(r) * 10, nil
})
c := reactive.NewComputed(g, "c", func(r *reactive.ReadCtx) (int, error) {
    return a.Get(r) + 1, nil
})
d := reactive.NewComputed(g, "d", func(r *reactive.ReadCtx) (int, error) {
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

// Updating `a` marks b, c, d dirty; reading `d` evaluates each node strictly once.
cs := a.Set(5)
val, _ := d.GetContext(ctx) // val == 56, cs.HasInvalidated("d") == true
```

## Atomic Batches

Use `g.Batch(ctx, fn)` when mutating multiple signals together (such as a multi-field form submission):

```go
cs, err := g.Batch(ctx, func() error {
    rate.Set(2.5)
    horizon.Set(40)
    return nil
})
// Effects flush once when the outermost Batch exits; cs.Invalidated lists all affected nodes.
```

## Non-Blocking Extended Tasks (`Task[T]`)

Slow model scoring, external HTTP requests, or database queries should never block reactive updates. Use `reactive.NewTask[T]`:

```go
job := reactive.NewTask[string](g, "model_score")
job.Start(ctx, func(ctx context.Context, report func(float64)) (string, error) {
    report(0.5)
    return runSlowInference(ctx)
})

// Downstream Computed/Effects read job.State(r) reactively:
// TaskIdle -> TaskRunning (with Progress 0..1) -> TaskSucceeded | TaskFailed | TaskCancelled
```

## Performance

On Apple M3 (`go test -bench=. -benchmem ./reactive/...`):

```text
BenchmarkDiamondRecompute-8   508744   2604 ns/op   1376 B/op   20 allocs/op
```
