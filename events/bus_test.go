package events_test

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/harrisonkimani/pulse/events"
)

func TestMemoryBusPubSubWildcardHistoryAndUnsubscribe(t *testing.T) {
	bus := events.NewMemoryBus(3)

	var incidentCount, allCount int
	unsubInc := bus.Subscribe("incident.created", func(ctx context.Context, e events.Event) error {
		incidentCount++
		return nil
	})
	unsubAll := bus.Subscribe("*", func(ctx context.Context, e events.Event) error {
		allCount++
		return nil
	})
	defer unsubAll()

	ctx := context.Background()
	for i := 0; i < 4; i++ {
		topic := "incident.created"
		if i == 3 {
			topic = "incident.resolved"
		}
		if err := bus.Publish(ctx, events.Event{Topic: topic, Payload: i, Source: "ops"}); err != nil {
			t.Fatalf("Publish: %v", err)
		}
	}

	if incidentCount != 3 || allCount != 4 {
		t.Fatalf("counts got incident=%d all=%d, want 3 and 4", incidentCount, allCount)
	}

	// Ring buffer capped at 3.
	hist := bus.History(0)
	if len(hist) != 3 || hist[0].Payload != 1 || hist[2].Payload != 3 {
		t.Fatalf("unexpected ring buffer history: %+v", hist)
	}
	if len(bus.History(2)) != 2 {
		t.Fatalf("expected History(2) to return 2 events")
	}

	// Unsubscribe stops delivery and is idempotent.
	unsubInc()
	unsubInc()
	_ = bus.Publish(ctx, events.Event{Topic: "incident.created", Payload: 99})
	if incidentCount != 3 || allCount != 5 {
		t.Fatalf("unsubscribe failed: incident=%d all=%d", incidentCount, allCount)
	}
}

func TestMemoryBusErrorsCancelAndConcurrency(t *testing.T) {
	bus := events.NewMemoryBus(20)
	boom := errors.New("handler failed")
	bus.Subscribe("fail", func(ctx context.Context, e events.Event) error {
		return boom
	})
	if err := bus.Publish(nil, events.Event{Topic: "fail"}); !errors.Is(err, boom) {
		t.Fatalf("expected boom, got %v", err)
	}

	cctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := bus.Publish(cctx, events.Event{Topic: "fail"}); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got %v", err)
	}

	// Concurrent publish/subscribe stress under -race.
	var received atomic.Int64
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			unsub := bus.Subscribe("ping", func(ctx context.Context, e events.Event) error {
				received.Add(1)
				return nil
			})
			defer unsub()
			for j := 0; j < 20; j++ {
				_ = bus.Publish(context.Background(), events.Event{Topic: "ping", Payload: j})
				_ = bus.History(5)
			}
		}()
	}
	wg.Wait()
	if received.Load() == 0 {
		t.Fatalf("expected concurrent deliveries")
	}
}
