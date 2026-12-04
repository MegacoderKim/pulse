package session_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/MegacoderKim/pulse/session"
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

func TestFileStoreCASSerializedAcrossMultipleHandles(t *testing.T) {
	dir := t.TempDir()
	const numHandles = 6
	handles := make([]*session.FileStore, numHandles)
	for i := range handles {
		s, err := session.NewFileStore(dir)
		if err != nil {
			t.Fatalf("NewFileStore[%d]: %v", i, err)
		}
		defer s.Close()
		handles[i] = s
	}

	ctx := context.Background()
	id, err := session.NewID()
	if err != nil {
		t.Fatal(err)
	}
	if err := handles[0].Save(ctx, &session.Snapshot{
		ID:     id,
		Values: map[string]any{"round": 0},
	}); err != nil {
		t.Fatalf("initial Save: %v", err)
	}

	// Across 20 rounds, every handle concurrently attempts SaveIfVersion against
	// the exact same expectedVersion. Exactly ONE writer must win and all other
	// handles must receive ErrVersionConflict.
	for round := uint64(1); round <= 20; round++ {
		var (
			wg        sync.WaitGroup
			start     = make(chan struct{})
			successes atomic.Int32
			conflicts atomic.Int32
			otherErrs atomic.Int32
		)
		for i, h := range handles {
			wg.Add(1)
			go func(idx int, store *session.FileStore) {
				defer wg.Done()
				<-start
				snap := &session.Snapshot{
					ID:     id,
					Values: map[string]any{"winner": idx, "round": int(round)},
				}
				err := store.SaveIfVersion(ctx, round, snap)
				switch {
				case err == nil:
					successes.Add(1)
					if snap.Version != round+1 {
						t.Errorf("round %d handle %d got version %d, want %d", round, idx, snap.Version, round+1)
					}
				case errors.Is(err, session.ErrVersionConflict):
					conflicts.Add(1)
				default:
					otherErrs.Add(1)
					t.Errorf("round %d handle %d unexpected err: %v", round, idx, err)
				}
			}(i, h)
		}
		close(start)
		wg.Wait()

		if successes.Load() != 1 || conflicts.Load() != numHandles-1 || otherErrs.Load() != 0 {
			t.Fatalf("round %d: successes=%d conflicts=%d other=%d (want 1, %d, 0)",
				round, successes.Load(), conflicts.Load(), otherErrs.Load(), numHandles-1)
		}

		loaded, err := handles[0].Load(ctx, id)
		if err != nil {
			t.Fatalf("round %d Load: %v", round, err)
		}
		if loaded.Version != round+1 {
			t.Fatalf("round %d persisted version=%d, want %d", round, loaded.Version, round+1)
		}
	}
}

func TestFileStoreStaleLockRecoveryAndContextCancel(t *testing.T) {
	dir := t.TempDir()
	store, err := session.NewFileStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	id := "locktest123"
	lockPath := filepath.Join(dir, id+".json.lock")

	// 1. Fresh active lock respects context cancellation.
	if err := os.WriteFile(lockPath, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	shortCtx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	if err := store.SaveIfVersion(shortCtx, 0, &session.Snapshot{ID: id, Values: map[string]any{"k": "v"}}); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected DeadlineExceeded on held lock, got %v", err)
	}

	// 2. Stale lock (>30s old) is automatically reclaimed.
	oldTime := time.Now().Add(-2 * time.Minute)
	if err := os.Chtimes(lockPath, oldTime, oldTime); err != nil {
		t.Fatal(err)
	}
	if err := store.SaveIfVersion(context.Background(), 0, &session.Snapshot{ID: id, Values: map[string]any{"k": "recovered"}}); err != nil {
		t.Fatalf("expected stale lock recovery to succeed, got %v", err)
	}
	loaded, err := store.Load(context.Background(), id)
	if err != nil || loaded.Values["k"] != "recovered" || loaded.Version != 1 {
		t.Fatalf("unexpected snapshot after stale lock recovery: %+v err=%v", loaded, err)
	}
}
