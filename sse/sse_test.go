package sse_test

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/MegacoderKim/pulse/sse"
)

func TestWriteEventMultiLineAndSanitization(t *testing.T) {
	var buf bytes.Buffer
	err := sse.WriteEvent(&buf, sse.Event{
		ID:    "42\ninjected",
		Name:  "progress",
		Data:  "<div>line1</div>\n<div>line2</div>",
		Retry: 3 * time.Second,
	})
	if err != nil {
		t.Fatalf("WriteEvent: %v", err)
	}
	got := buf.String()
	want := "id: 42injected\nevent: progress\nretry: 3000\ndata: <div>line1</div>\ndata: <div>line2</div>\n\n"
	if got != want {
		t.Fatalf("WriteEvent =\n%q\nwant:\n%q", got, want)
	}
}

func TestBrokerPublishServeTopicAndHeartbeat(t *testing.T) {
	broker := sse.NewBroker(sse.WithBufferSize(4), sse.WithHeartbeat(20*time.Millisecond))

	ctx, cancel := context.WithCancel(context.Background())
	req := httptest.NewRequest(http.MethodGet, "/events", nil).WithContext(ctx)
	rec := httptest.NewRecorder()

	done := make(chan struct{})
	go func() {
		defer close(done)
		broker.ServeTopic(rec, req, "job-1", &sse.Event{Name: "init", Data: "ready"})
	}()

	// Wait for subscriber to register.
	deadline := time.Now().Add(time.Second)
	for broker.SubscriberCount("job-1") == 0 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if broker.SubscriberCount("job-1") != 1 {
		t.Fatalf("expected 1 subscriber, got %d", broker.SubscriberCount("job-1"))
	}

	sent := broker.Publish("job-1", sse.Event{ID: "1", Name: "step", Data: "50%"})
	if sent != 1 {
		t.Fatalf("expected sent=1, got %d", sent)
	}

	time.Sleep(35 * time.Millisecond) // allow at least one keepalive
	cancel()
	<-done

	if broker.SubscriberCount("job-1") != 0 {
		t.Fatalf("expected cleanup on disconnect, got %d", broker.SubscriberCount("job-1"))
	}
	body := rec.Body.String()
	if !strings.Contains(body, "event: init\ndata: ready") ||
		!strings.Contains(body, "id: 1\nevent: step\ndata: 50%") ||
		!strings.Contains(body, ": keepalive") {
		t.Fatalf("unexpected SSE stream body:\n%s", body)
	}
	if ct := rec.Header().Get("Content-Type"); !strings.Contains(ct, "text/event-stream") {
		t.Fatalf("unexpected Content-Type: %q", ct)
	}
}

func TestBrokerConnectionCapsRejectFlood(t *testing.T) {
	broker := sse.NewBroker(sse.WithMaxClients(2), sse.WithMaxPerTopic(1))

	_, unsub1, err := broker.TrySubscribe("topic-a")
	if err != nil {
		t.Fatalf("first subscribe failed: %v", err)
	}
	defer unsub1()

	// Second subscriber on same topic rejected by MaxPerTopic=1 -> HTTP 429 on ServeTopic.
	rec429 := httptest.NewRecorder()
	broker.ServeTopic(rec429, httptest.NewRequest(http.MethodGet, "/events", nil), "topic-a", nil)
	if rec429.Code != http.StatusTooManyRequests || rec429.Header().Get("Retry-After") == "" {
		t.Fatalf("expected 429 on per-topic cap, got %d", rec429.Code)
	}

	// Different topic allowed up to MaxClients=2.
	_, unsub2, err := broker.TrySubscribe("topic-b")
	if err != nil {
		t.Fatalf("second topic failed: %v", err)
	}
	defer unsub2()

	if broker.TotalSubscribers() != 2 {
		t.Fatalf("expected TotalSubscribers=2, got %d", broker.TotalSubscribers())
	}

	// Third global subscriber rejected by MaxClients=2.
	if _, _, err := broker.TrySubscribe("topic-c"); err != sse.ErrTooManyClients {
		t.Fatalf("expected ErrTooManyClients on global cap, got %v", err)
	}
}
