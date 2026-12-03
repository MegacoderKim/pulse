// Package events implements Pulse's EventBus port (RFC-001 §5.4) and default
// in-process pub/sub adapter for decoupled module-to-module communication.
package events

import (
	"context"
	"errors"
	"sync"
	"time"
)

// Event is a structured domain or framework notification published on a Bus.
type Event struct {
	Topic     string    `json:"topic"`
	Payload   any       `json:"payload,omitempty"`
	Source    string    `json:"source,omitempty"`
	SessionID string    `json:"session_id,omitempty"`
	Timestamp time.Time `json:"timestamp"`
}

// Handler consumes an Event. Returning an error is aggregated by Publish.
type Handler func(ctx context.Context, e Event) error

// Bus is the messaging port decoupling modules and adapters from the backing
// transport (in-process memory by default, NATS/Redis/Kafka in scaled mode).
type Bus interface {
	Publish(ctx context.Context, e Event) error
	Subscribe(topic string, h Handler) (unsubscribe func())
	History(limit int) []Event
}

type subEntry struct {
	id uint64
	fn Handler
}

// MemoryBus is a goroutine-safe in-process Bus with exact-topic and wildcard
// ("*") subscriptions plus a bounded recent-event ring buffer.
type MemoryBus struct {
	mu         sync.RWMutex
	nextID     uint64
	subs       map[string][]subEntry
	history    []Event
	maxHistory int
}

// NewMemoryBus creates an in-process EventBus retaining up to maxHistory
// recent events for inspection and live feeds (default: 100).
func NewMemoryBus(maxHistory int) *MemoryBus {
	if maxHistory <= 0 {
		maxHistory = 100
	}
	return &MemoryBus{
		subs:       make(map[string][]subEntry),
		maxHistory: maxHistory,
	}
}

// Subscribe registers h for topic (or "*" to receive all events). The returned
// function unsubscribes safely and is idempotent.
func (b *MemoryBus) Subscribe(topic string, h Handler) func() {
	if h == nil || topic == "" {
		return func() {}
	}
	b.mu.Lock()
	b.nextID++
	id := b.nextID
	b.subs[topic] = append(b.subs[topic], subEntry{id: id, fn: h})
	b.mu.Unlock()

	var once sync.Once
	return func() {
		once.Do(func() {
			b.mu.Lock()
			defer b.mu.Unlock()
			list := b.subs[topic]
			for i, e := range list {
				if e.id == id {
					b.subs[topic] = append(list[:i], list[i+1:]...)
					break
				}
			}
			if len(b.subs[topic]) == 0 {
				delete(b.subs, topic)
			}
		})
	}
}

// Publish records e in history and dispatches it to all matching topic and "*"
// subscribers. Errors from handlers are joined via errors.Join.
func (b *MemoryBus) Publish(ctx context.Context, e Event) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if e.Timestamp.IsZero() {
		e.Timestamp = time.Now().UTC()
	}

	b.mu.Lock()
	b.history = append(b.history, e)
	if len(b.history) > b.maxHistory {
		b.history = b.history[len(b.history)-b.maxHistory:]
	}
	var targets []Handler
	for _, s := range b.subs[e.Topic] {
		targets = append(targets, s.fn)
	}
	if e.Topic != "*" {
		for _, s := range b.subs["*"] {
			targets = append(targets, s.fn)
		}
	}
	b.mu.Unlock()

	var errs []error
	for _, fn := range targets {
		if err := ctx.Err(); err != nil {
			errs = append(errs, err)
			break
		}
		if err := fn(ctx, e); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// History returns up to limit most recent events (newest last). If limit <= 0
// all retained events are returned.
func (b *MemoryBus) History(limit int) []Event {
	b.mu.RLock()
	defer b.mu.RUnlock()
	n := len(b.history)
	if n == 0 {
		return nil
	}
	start := 0
	if limit > 0 && limit < n {
		start = n - limit
	}
	out := make([]Event, n-start)
	copy(out, b.history[start:])
	return out
}
