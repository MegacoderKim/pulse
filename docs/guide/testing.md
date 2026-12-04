# Browserless Testing (`app.NewTestSession`)

Pulse makes deterministic testing first-class: you can verify reactive invalidation, computed values, validation rules, and rendered HTML fragments in milliseconds without launching an HTTP server or headless browser.

## Testing Reactive Flows Directly

```go
func TestGrowthRateInvalidation(t *testing.T) {
    a, err := buildApp(false)
    if err != nil {
        t.Fatal(err)
    }
    defer a.Close()

    ts, err := a.NewTestSession(context.Background())
    if err != nil {
        t.Fatal(err)
    }

    res, err := ts.SetInput(context.Background(), "growth_rate", "3.2")
    if err != nil {
        t.Fatalf("SetInput failed: %v", err)
    }

    // Assert exact selective invalidation
    if len(res.InvalidatedOutputs) != 5 || len(res.SkippedOutputs) != 3 {
        t.Fatalf("unexpected invalidation: updated=%v skipped=%v",
            res.InvalidatedOutputs, res.SkippedOutputs)
    }

    // Assert rendered HTML fragments directly
    if !strings.Contains(res.Fragments["projection_chart"], "<svg") {
        t.Fatalf("expected SVG chart fragment")
    }
}
```

## Running the Full Suite with Race Detection

```bash
go vet ./...
go test -race -timeout=60s -cover ./...
go test -bench=. -benchmem ./reactive/...
```

Pulse's core packages (`reactive`, `session`, `htmx`, `render`, `app`, `assets`, `examples/population`) maintain **90%–100%** statement coverage under Go's race detector (`-race`).
