package session_test

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/harrisonkimani/pulse/session"
)

func TestFileStorePersistenceExpiryAndSecurity(t *testing.T) {
	if _, err := session.NewFileStore(""); err == nil {
		t.Fatalf("expected error for empty dir")
	}

	dir := t.TempDir()
	now := time.Date(2026, 12, 3, 10, 0, 0, 0, time.UTC)
	var mu sync.Mutex
	clock := func() time.Time {
		mu.Lock()
		defer mu.Unlock()
		return now
	}

	store1, err := session.NewFileStore(dir, session.WithFileTTL(10*time.Minute), session.WithFileClock(clock))
	if err != nil {
		t.Fatalf("NewFileStore: %v", err)
	}
	defer store1.Close()

	ctx := context.Background()
	id, _ := session.NewID()
	if err := store1.Save(ctx, &session.Snapshot{
		ID:     id,
		Values: map[string]any{"rate": 3.5, "scenario": "urban_acceleration"},
	}); err != nil {
		t.Fatalf("Save: %v", err)
	}

	// Simulate process restart with a brand new FileStore pointing to same dir.
	store2, err := session.NewFileStore(dir, session.WithFileTTL(10*time.Minute), session.WithFileClock(clock))
	if err != nil {
		t.Fatalf("NewFileStore restart: %v", err)
	}
	loaded, err := store2.Load(ctx, id)
	if err != nil {
		t.Fatalf("Load after restart: %v", err)
	}
	if loaded.Values["rate"] != 3.5 || loaded.Values["scenario"] != "urban_acceleration" {
		t.Fatalf("unexpected rehydrated values: %+v", loaded.Values)
	}

	// Path traversal session IDs must be rejected safely.
	if _, err := store2.Load(ctx, "../etc/passwd"); !errors.Is(err, session.ErrNotFound) {
		t.Fatalf("expected ErrNotFound on path traversal id, got %v", err)
	}
	if err := store2.Save(ctx, &session.Snapshot{ID: "../evil"}); err == nil {
		t.Fatalf("expected error saving traversal id")
	}

	// Expire and purge.
	mu.Lock()
	now = now.Add(15 * time.Minute)
	mu.Unlock()
	if purged := store2.PurgeExpired(); purged != 1 {
		t.Fatalf("expected 1 purged file, got %d", purged)
	}
	if _, err := store2.Load(ctx, id); !errors.Is(err, session.ErrNotFound) {
		t.Fatalf("expected ErrNotFound after purge, got %v", err)
	}
}
