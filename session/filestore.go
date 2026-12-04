package session

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// FileStore is a zero-dependency durable implementation of Store backed by
// atomic JSON files on disk. Sessions survive process restarts and container
// redeploys when mounted on a persistent volume, and per-session lockfiles
// serialize compare-and-swap updates across multiple FileStore handles and
// processes sharing the same directory.
type FileStore struct {
	mu  sync.RWMutex
	dir string
	ttl time.Duration
	now func() time.Time
}

const staleLockAge = 30 * time.Second

func acquireFileLock(ctx context.Context, lockPath string) (func(), error) {
	backoff := 200 * time.Microsecond
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		lf, err := os.OpenFile(lockPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if err == nil {
			_ = lf.Close()
			return func() {
				_ = os.Remove(lockPath)
			}, nil
		}
		if !os.IsExist(err) {
			return nil, err
		}
		if info, statErr := os.Stat(lockPath); statErr == nil && time.Since(info.ModTime()) > staleLockAge {
			_ = os.Remove(lockPath)
			continue
		}
		timer := time.NewTimer(backoff)
		select {
		case <-ctx.Done():
			timer.Stop()
			return nil, ctx.Err()
		case <-timer.C:
		}
		if backoff < 5*time.Millisecond {
			backoff *= 2
		}
	}
}

// FileOption configures a FileStore.
type FileOption func(*FileStore)

// WithFileTTL sets the sliding session expiration duration (default: 24h).
func WithFileTTL(d time.Duration) FileOption {
	return func(f *FileStore) {
		if d > 0 {
			f.ttl = d
		}
	}
}

// WithFileClock overrides time.Now for deterministic expiration testing.
func WithFileClock(now func() time.Time) FileOption {
	return func(f *FileStore) {
		if now != nil {
			f.now = now
		}
	}
}

// NewFileStore creates dir if needed and returns a durable FileStore.
func NewFileStore(dir string, opts ...FileOption) (*FileStore, error) {
	if strings.TrimSpace(dir) == "" {
		return nil, fmt.Errorf("session: FileStore directory is required")
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("session: create store dir: %w", err)
	}
	f := &FileStore{
		dir: dir,
		ttl: 24 * time.Hour,
		now: time.Now,
	}
	for _, opt := range opts {
		opt(f)
	}
	return f, nil
}

func (f *FileStore) pathFor(id string) (string, error) {
	if id == "" || strings.ContainsAny(id, `/\..`) {
		return "", ErrNotFound
	}
	return filepath.Join(f.dir, id+".json"), nil
}

// Load reads and decodes the persisted Snapshot if present and unexpired.
func (f *FileStore) Load(ctx context.Context, id string) (*Snapshot, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	p, err := f.pathFor(id)
	if err != nil {
		return nil, err
	}

	f.mu.RLock()
	data, err := os.ReadFile(p)
	f.mu.RUnlock()
	if err != nil {
		if os.IsNotExist(err) {
			return nil, ErrNotFound
		}
		return nil, err
	}

	var snap Snapshot
	if err := json.Unmarshal(data, &snap); err != nil {
		return nil, err
	}
	if !snap.ExpiresAt.IsZero() && f.now().After(snap.ExpiresAt) {
		_ = f.Delete(ctx, id)
		return nil, ErrNotFound
	}
	if snap.Values == nil {
		snap.Values = make(map[string]any)
	}
	return snap.Clone(), nil
}

// Save persists snap atomically via temp file + rename, bumps Version
// monotonically, and refreshes TTL.
func (f *FileStore) Save(ctx context.Context, snap *Snapshot) error {
	return f.saveInternal(ctx, false, 0, snap)
}

// SaveIfVersion atomically persists snap only if the on-disk snapshot currently
// has Version == expectedVersion (or does not exist when expectedVersion == 0).
func (f *FileStore) SaveIfVersion(ctx context.Context, expectedVersion uint64, snap *Snapshot) error {
	return f.saveInternal(ctx, true, expectedVersion, snap)
}

func (f *FileStore) saveInternal(ctx context.Context, checkVersion bool, expectedVersion uint64, snap *Snapshot) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if snap == nil {
		return fmt.Errorf("session: nil snapshot")
	}
	p, err := f.pathFor(snap.ID)
	if err != nil {
		return fmt.Errorf("session: invalid session id %q", snap.ID)
	}

	now := f.now()
	cp := snap.Clone()
	if cp.CreatedAt.IsZero() {
		cp.CreatedAt = now
	}
	cp.UpdatedAt = now
	cp.ExpiresAt = now.Add(f.ttl)

	unlock, err := acquireFileLock(ctx, p+".lock")
	if err != nil {
		return err
	}
	defer unlock()

	f.mu.Lock()
	defer f.mu.Unlock()

	var curVer uint64
	if raw, err := os.ReadFile(p); err == nil {
		var prev Snapshot
		if json.Unmarshal(raw, &prev) == nil && (prev.ExpiresAt.IsZero() || !now.After(prev.ExpiresAt)) {
			curVer = prev.Version
		}
	}
	if checkVersion {
		if curVer != expectedVersion {
			return ErrVersionConflict
		}
		cp.Version = expectedVersion + 1
	} else {
		if curVer > 0 {
			cp.Version = curVer + 1
		} else if cp.Version > 0 {
			cp.Version = cp.Version + 1
		} else {
			cp.Version = 1
		}
	}

	payload, err := json.MarshalIndent(cp, "", "  ")
	if err != nil {
		return err
	}

	tmp, err := os.CreateTemp(f.dir, "pulse-sess-*.tmp")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	if _, err := tmp.Write(payload); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	if err := os.Rename(tmpName, p); err != nil {
		_ = os.Remove(tmpName)
		return err
	}

	snap.Version = cp.Version
	snap.CreatedAt = cp.CreatedAt
	snap.UpdatedAt = cp.UpdatedAt
	snap.ExpiresAt = cp.ExpiresAt
	return nil
}

// Delete removes the persisted JSON file for id if it exists.
func (f *FileStore) Delete(ctx context.Context, id string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	p, err := f.pathFor(id)
	if err != nil {
		return nil
	}
	unlock, err := acquireFileLock(ctx, p+".lock")
	if err != nil {
		return err
	}
	defer unlock()

	f.mu.Lock()
	defer f.mu.Unlock()
	if err := os.Remove(p); err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}

// PurgeExpired scans the store directory and deletes expired snapshot files.
func (f *FileStore) PurgeExpired() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	entries, err := os.ReadDir(f.dir)
	if err != nil {
		return 0
	}
	now := f.now()
	removed := 0
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".json") {
			continue
		}
		p := filepath.Join(f.dir, entry.Name())
		raw, err := os.ReadFile(p)
		if err != nil {
			continue
		}
		var snap Snapshot
		if json.Unmarshal(raw, &snap) == nil && !snap.ExpiresAt.IsZero() && now.After(snap.ExpiresAt) {
			if os.Remove(p) == nil {
				removed++
			}
		}
	}
	return removed
}

// Close satisfies Store cleanly.
func (f *FileStore) Close() error { return nil }
