package store

import (
	"context"
	"sync"
	"time"
)

// MemoryStore is a goroutine-safe in-memory Repository used for local demos
// and unit tests when PostgreSQL is not configured.
type MemoryStore struct {
	mu        sync.RWMutex
	incidents []Incident
	audits    []AuditRecord
	nextAudit int64
}

// NewMemoryStore initializes a MemoryStore seeded with DefaultIncidents.
func NewMemoryStore() *MemoryStore {
	return &MemoryStore{
		incidents: DefaultIncidents(time.Now().UTC()),
		nextAudit: 1,
	}
}

// Init is a no-op for MemoryStore (already seeded on construction).
func (s *MemoryStore) Init(ctx context.Context) error {
	return ctx.Err()
}

// List filters by severity and returns a bounded page of incidents.
func (s *MemoryStore) List(ctx context.Context, filter ListFilter) (IncidentPage, error) {
	if err := ctx.Err(); err != nil {
		return IncidentPage{}, err
	}
	f := filter.Normalize()

	s.mu.RLock()
	defer s.mu.RUnlock()

	filtered := make([]Incident, 0, len(s.incidents))
	for _, inc := range s.incidents {
		if f.Severity == "all" || inc.Severity == f.Severity {
			filtered = append(filtered, inc)
		}
	}

	total := len(filtered)
	totalPages := (total + f.PageSize - 1) / f.PageSize
	if totalPages < 1 {
		totalPages = 1
	}
	page := f.Page
	if page > totalPages {
		page = totalPages
	}

	start := (page - 1) * f.PageSize
	if start > total {
		start = total
	}
	end := start + f.PageSize
	if end > total {
		end = total
	}

	items := make([]Incident, end-start)
	copy(items, filtered[start:end])
	return buildPage(items, total, page, f.PageSize), nil
}

// UpdateStatusWithAudit atomically updates the incident and appends an audit
// record under a single write lock.
func (s *MemoryStore) UpdateStatusWithAudit(ctx context.Context, id, status, actor, topic, payload string) (Incident, AuditRecord, error) {
	if err := ctx.Err(); err != nil {
		return Incident{}, AuditRecord{}, err
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	now := time.Now().UTC()
	for i := range s.incidents {
		if s.incidents[i].ID == id {
			s.incidents[i].Status = status
			s.incidents[i].Owner = actor
			s.incidents[i].UpdatedAt = now
			updated := s.incidents[i]

			rec := AuditRecord{
				ID:         s.nextAudit,
				IncidentID: id,
				Topic:      topic,
				Actor:      actor,
				Payload:    payload,
				CreatedAt:  now,
			}
			s.nextAudit++
			s.audits = append(s.audits, rec)
			return updated, rec, nil
		}
	}
	return Incident{}, AuditRecord{}, ErrNotFound
}

// ListAudit returns the newest committed audit records up to limit.
func (s *MemoryStore) ListAudit(ctx context.Context, limit int) ([]AuditRecord, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	limit = clampAuditLimit(limit)

	s.mu.RLock()
	defer s.mu.RUnlock()

	n := len(s.audits)
	if n == 0 {
		return nil, nil
	}
	count := min(n, limit)
	out := make([]AuditRecord, 0, count)
	for i := n - 1; i >= n-count; i-- {
		out = append(out, s.audits[i])
	}
	return out, nil
}

// Close is a no-op for MemoryStore.
func (s *MemoryStore) Close() error { return nil }
