// Package sse implements Pulse's Server-Sent Events transport adapter
// (RFC-001 §7 & §10) for server-initiated streaming progress, live logs, and
// HTMX SSE updates without requiring WebSockets.
package sse

import (
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"
)

// Event represents a single W3C Server-Sent Event frame.
type Event struct {
	ID    string
	Name  string
	Data  string
	Retry time.Duration
}

// WriteEvent serializes e into W3C text/event-stream wire format, safely
// splitting multi-line data payloads into individual "data:" lines.
func WriteEvent(w io.Writer, e Event) error {
	if e.ID != "" {
		if _, err := fmt.Fprintf(w, "id: %s\n", sanitizeHeaderLine(e.ID)); err != nil {
			return err
		}
	}
	if e.Name != "" {
		if _, err := fmt.Fprintf(w, "event: %s\n", sanitizeHeaderLine(e.Name)); err != nil {
			return err
		}
	}
	if e.Retry > 0 {
		if _, err := fmt.Fprintf(w, "retry: %d\n", e.Retry.Milliseconds()); err != nil {
			return err
		}
	}
	lines := strings.Split(strings.ReplaceAll(e.Data, "\r\n", "\n"), "\n")
	for _, line := range lines {
		if _, err := fmt.Fprintf(w, "data: %s\n", line); err != nil {
			return err
		}
	}
	_, err := io.WriteString(w, "\n")
	return err
}

func sanitizeHeaderLine(s string) string {
	return strings.NewReplacer("\r", "", "\n", "").Replace(s)
}

// Broker fans out server-sent events to connected HTTP clients grouped by topic
// (for example, per session ID or per background job ID).
type Broker struct {
	mu                sync.RWMutex
	clients           map[string]map[chan Event]struct{}
	bufferSize        int
	heartbeatInterval time.Duration
}

// Option configures a Broker.
type Option func(*Broker)

// WithBufferSize sets the per-subscriber buffered channel capacity (default: 16).
func WithBufferSize(n int) Option {
	return func(b *Broker) {
		if n > 0 {
			b.bufferSize = n
		}
	}
}

// WithHeartbeat sets the keepalive comment interval (default: 15s).
func WithHeartbeat(d time.Duration) Option {
	return func(b *Broker) {
		if d > 0 {
			b.heartbeatInterval = d
		}
	}
}

// NewBroker constructs a ready-to-use SSE Broker.
func NewBroker(opts ...Option) *Broker {
	b := &Broker{
		clients:           make(map[string]map[chan Event]struct{}),
		bufferSize:        16,
		heartbeatInterval: 15 * time.Second,
	}
	for _, opt := range opts {
		opt(b)
	}
	return b
}

// Subscribe attaches a receiver channel to topic and returns an unsubscribe
// function that cleans up and closes the channel safely.
func (b *Broker) Subscribe(topic string) (<-chan Event, func()) {
	ch := make(chan Event, b.bufferSize)
	b.mu.Lock()
	if b.clients[topic] == nil {
		b.clients[topic] = make(map[chan Event]struct{})
	}
	b.clients[topic][ch] = struct{}{}
	b.mu.Unlock()

	var once sync.Once
	unsub := func() {
		once.Do(func() {
			b.mu.Lock()
			if set, ok := b.clients[topic]; ok {
				delete(set, ch)
				if len(set) == 0 {
					delete(b.clients, topic)
				}
			}
			b.mu.Unlock()
			close(ch)
		})
	}
	return ch, unsub
}

// Publish non-blockingly delivers e to all subscribers on topic. Slow clients
// with full buffers drop the frame rather than blocking server execution.
func (b *Broker) Publish(topic string, e Event) int {
	b.mu.RLock()
	set := b.clients[topic]
	sent := 0
	for ch := range set {
		select {
		case ch <- e:
			sent++
		default:
		}
	}
	b.mu.RUnlock()
	return sent
}

// SubscriberCount reports the number of active streams watching topic.
func (b *Broker) SubscriberCount(topic string) int {
	b.mu.RLock()
	defer b.mu.RUnlock()
	return len(b.clients[topic])
}

// ServeTopic streams SSE events for topic until the client disconnects. If
// initial is non-nil, it is written immediately after connecting.
func (b *Broker) ServeTopic(w http.ResponseWriter, r *http.Request, topic string, initial *Event) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "sse: streaming unsupported", http.StatusInternalServerError)
		return
	}

	w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache, no-transform")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")

	ch, unsub := b.Subscribe(topic)
	defer unsub()

	if initial != nil {
		_ = WriteEvent(w, *initial)
		flusher.Flush()
	} else {
		_, _ = io.WriteString(w, ": connected\n\n")
		flusher.Flush()
	}

	ticker := time.NewTicker(b.heartbeatInterval)
	defer ticker.Stop()

	for {
		select {
		case <-r.Context().Done():
			return
		case evt, open := <-ch:
			if !open {
				return
			}
			if err := WriteEvent(w, evt); err != nil {
				return
			}
			flusher.Flush()
		case <-ticker.C:
			if _, err := io.WriteString(w, ": keepalive\n\n"); err != nil {
				return
			}
			flusher.Flush()
		}
	}
}
