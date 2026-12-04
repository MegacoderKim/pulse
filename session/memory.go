package session

import (
	"context"
	"sync"
	"time"
)

// MemoryStore is a goroutine-safe, TTL-expiring in-memory implementation of Store.
type MemoryStore struct {
	mu      sync.RWMutex
	entries map[string]*Snapshot
	ttl     time.Duration
	now     func() time.Time
	stopCh  chan struct{}
	once    sync.Once
}

// MemoryOption configures a MemoryStore.
type MemoryOption func(*MemoryStore)

// WithTTL sets the sliding expiration window for sessions (default: 30 minutes).
func WithTTL(d time.Duration) MemoryOption {
	return func(m *MemoryStore) {
		if d > 0 {
			m.ttl = d
		}
	}
}

// WithClock overrides the clock used for expiration checks (useful in tests).
func WithClock(now func() time.Time) MemoryOption {
	return func(m *MemoryStore) {
		if now != nil {
			m.now = now
		}
	}
}

// NewMemoryStore creates an in-memory session store and starts a background
// cleanup reaper. Call Close on application shutdown to stop the reaper.
func NewMemoryStore(opts ...MemoryOption) *MemoryStore {
	m := &MemoryStore{
		entries: make(map[string]*Snapshot),
		ttl:     30 * time.Minute,
		now:     time.Now,
		stopCh:  make(chan struct{}),
	}
	for _, opt := range opts {
		opt(m)
	}

	cleanupEvery := m.ttl / 2
	if cleanupEvery < time.Second {
		cleanupEvery = time.Second
	}
	if cleanupEvery > 5*time.Minute {
		cleanupEvery = 5 * time.Minute
	}

	go m.reapLoop(cleanupEvery)
	return m
}

func (m *MemoryStore) reapLoop(interval time.Duration) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ticker.C:
			m.PurgeExpired()
		case <-m.stopCh:
			return
		}
	}
}

// PurgeExpired removes all sessions whose ExpiresAt is in the past.
func (m *MemoryStore) PurgeExpired() int {
	now := m.now()
	m.mu.Lock()
	defer m.mu.Unlock()
	removed := 0
	for id, snap := range m.entries {
		if !snap.ExpiresAt.IsZero() && now.After(snap.ExpiresAt) {
			delete(m.entries, id)
			removed++
		}
	}
	return removed
}

// Load retrieves a cloned copy of the session snapshot if present and unexpired.
func (m *MemoryStore) Load(ctx context.Context, id string) (*Snapshot, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	m.mu.RLock()
	snap, ok := m.entries[id]
	if !ok {
		m.mu.RUnlock()
		return nil, ErrNotFound
	}
	now := m.now()
	expired := !snap.ExpiresAt.IsZero() && now.After(snap.ExpiresAt)
	if expired {
		m.mu.RUnlock()
		_ = m.Delete(ctx, id)
		return nil, ErrNotFound
	}
	cp := snap.Clone()
	m.mu.RUnlock()
	return cp, nil
}

// Save stores a cloned copy of snap, bumps Version monotonically, and refreshes
// its sliding TTL.
func (m *MemoryStore) Save(ctx context.Context, snap *Snapshot) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	now := m.now()
	cp := snap.Clone()
	if cp.CreatedAt.IsZero() {
		cp.CreatedAt = now
	}
	cp.UpdatedAt = now
	cp.ExpiresAt = now.Add(m.ttl)

	m.mu.Lock()
	var nextVer uint64 = 1
	if prev, ok := m.entries[cp.ID]; ok && prev != nil {
		nextVer = prev.Version + 1
	} else if cp.Version > 0 {
		nextVer = cp.Version + 1
	}
	cp.Version = nextVer
	m.entries[cp.ID] = cp
	m.mu.Unlock()

	snap.Version = cp.Version
	snap.CreatedAt = cp.CreatedAt
	snap.UpdatedAt = cp.UpdatedAt
	snap.ExpiresAt = cp.ExpiresAt
	return nil
}

// SaveIfVersion atomically persists snap only if the currently stored snapshot
// has Version == expectedVersion (or does not exist when expectedVersion == 0).
func (m *MemoryStore) SaveIfVersion(ctx context.Context, expectedVersion uint64, snap *Snapshot) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	now := m.now()
	cp := snap.Clone()
	if cp.CreatedAt.IsZero() {
		cp.CreatedAt = now
	}
	cp.UpdatedAt = now
	cp.ExpiresAt = now.Add(m.ttl)

	m.mu.Lock()
	var curVer uint64
	if prev, ok := m.entries[cp.ID]; ok && prev != nil {
		if prev.ExpiresAt.IsZero() || !now.After(prev.ExpiresAt) {
			curVer = prev.Version
		}
	}
	if curVer != expectedVersion {
		m.mu.Unlock()
		return ErrVersionConflict
	}
	cp.Version = expectedVersion + 1
	m.entries[cp.ID] = cp
	m.mu.Unlock()

	snap.Version = cp.Version
	snap.CreatedAt = cp.CreatedAt
	snap.UpdatedAt = cp.UpdatedAt
	snap.ExpiresAt = cp.ExpiresAt
	return nil
}

// Delete removes a session by ID.
func (m *MemoryStore) Delete(ctx context.Context, id string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	m.mu.Lock()
	delete(m.entries, id)
	m.mu.Unlock()
	return nil
}

// Count returns the number of currently stored (possibly unexpired) sessions.
func (m *MemoryStore) Count() int {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return len(m.entries)
}

// Close stops the background cleanup goroutine.
func (m *MemoryStore) Close() error {
	m.once.Do(func() {
		close(m.stopCh)
	})
	return nil
}
