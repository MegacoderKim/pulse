// Package session provides Pulse's session port, serializable state snapshots,
// in-memory TTL adapter, and HMAC-signed session cookie handling.
//
// Crucially, only serializable input snapshots are persisted in Store. Live
// reactive graphs (Go closures, channels, memoized caches) are rehydrated
// deterministically per process from the application schema + snapshot, making
// horizontal scaling and external stores (Redis/Postgres) straightforward.
package session

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"maps"
	"time"
)

// ErrNotFound is returned when a session ID does not exist or has expired.
var ErrNotFound = errors.New("session: not found")

// ErrVersionConflict is returned by CASStore.SaveIfVersion when another replica
// committed a newer Snapshot.Version before this write completed.
var ErrVersionConflict = errors.New("session: snapshot version conflict")

// Snapshot is the serializable state of a single user session.
type Snapshot struct {
	ID          string         `json:"id"`
	PrincipalID string         `json:"principal_id,omitempty"`
	Version     uint64         `json:"version,omitempty"`
	Values      map[string]any `json:"values"`
	CreatedAt   time.Time      `json:"created_at"`
	UpdatedAt   time.Time      `json:"updated_at"`
	ExpiresAt   time.Time      `json:"expires_at"`
}

// Clone returns a shallow-value copy of Snapshot with an independent Values map.
func (s *Snapshot) Clone() *Snapshot {
	if s == nil {
		return nil
	}
	cp := *s
	cp.Values = make(map[string]any, len(s.Values))
	maps.Copy(cp.Values, s.Values)
	return &cp
}

// Store is the persistence port for session snapshots.
type Store interface {
	Load(ctx context.Context, id string) (*Snapshot, error)
	Save(ctx context.Context, snap *Snapshot) error
	Delete(ctx context.Context, id string) error
	Close() error
}

// CASStore is an optional extension of Store supporting optimistic
// compare-and-swap persistence keyed by Snapshot.Version.
type CASStore interface {
	Store
	SaveIfVersion(ctx context.Context, expectedVersion uint64, snap *Snapshot) error
}

// NewID generates a cryptographically random 128-bit hex session identifier.
func NewID() (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(b[:]), nil
}
