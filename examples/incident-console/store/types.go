// Package store defines the persistence boundary and standard-library SQL
// implementation for Pulse's Incident Console.
//
// Because SQLStore depends only on Go's database/sql package, Pulse's core
// module remains 100% zero external dependencies while production binaries can
// plug in any PostgreSQL database/sql driver (such as adapters/postgres with
// pgx/v5/stdlib).
package store

import (
	"context"
	"errors"
	"strings"
	"time"
)

const (
	// DefaultPageSize is the default number of incidents returned per page.
	DefaultPageSize = 5
	// MaxPageSize caps page size so callers cannot request unbounded scans.
	MaxPageSize = 50
	// DefaultAuditLimit is the default number of recent audit records shown.
	DefaultAuditLimit = 12
	// MaxAuditLimit caps audit history queries.
	MaxAuditLimit = 100
)

// ErrNotFound reports that the requested incident ID does not exist.
var ErrNotFound = errors.New("incident store: incident not found")

// ErrReadOnly reports that a connector supports reads only and rejects mutations.
var ErrReadOnly = errors.New("incident store: read-only data source")

// Incident represents one operational incident record.
type Incident struct {
	ID        string    `json:"id"`
	Title     string    `json:"title"`
	Region    string    `json:"region"`
	Severity  string    `json:"severity"` // SEV-1 | SEV-2 | SEV-3
	Status    string    `json:"status"`   // open | acked | resolved
	Owner     string    `json:"owner"`
	UpdatedAt time.Time `json:"updated_at"`
}

// AuditRecord records one committed incident state transition.
type AuditRecord struct {
	ID         int64     `json:"id"`
	IncidentID string    `json:"incident_id"`
	Topic      string    `json:"topic"`
	Actor      string    `json:"actor"`
	Payload    string    `json:"payload"`
	CreatedAt  time.Time `json:"created_at"`
}

// ListFilter controls severity filtering and bounded pagination.
type ListFilter struct {
	Severity string
	Page     int
	PageSize int
}

// Normalize clamps filter parameters to safe bounded values.
func (f ListFilter) Normalize() ListFilter {
	sev := strings.TrimSpace(f.Severity)
	switch sev {
	case "SEV-1", "SEV-2", "SEV-3":
		f.Severity = sev
	default:
		f.Severity = "all"
	}
	if f.Page < 1 {
		f.Page = 1
	}
	if f.PageSize <= 0 {
		f.PageSize = DefaultPageSize
	}
	if f.PageSize > MaxPageSize {
		f.PageSize = MaxPageSize
	}
	return f
}

// IncidentPage holds one bounded page of incidents plus pagination metadata.
type IncidentPage struct {
	Items      []Incident `json:"items"`
	Total      int        `json:"total"`
	Page       int        `json:"page"`
	PageSize   int        `json:"page_size"`
	TotalPages int        `json:"total_pages"`
	HasPrev    bool       `json:"has_prev"`
	HasNext    bool       `json:"has_next"`
	PrevPage   int        `json:"prev_page"`
	NextPage   int        `json:"next_page"`
}

// Repository is the persistence port injected into the Incident Console.
type Repository interface {
	// Init ensures schema/tables exist and seeds initial incidents when empty.
	Init(ctx context.Context) error
	// List returns a filtered, bounded page of incidents honoring ctx.
	List(ctx context.Context, filter ListFilter) (IncidentPage, error)
	// UpdateStatusWithAudit atomically updates an incident's status and owner
	// and appends a matching audit record in a single transaction.
	UpdateStatusWithAudit(ctx context.Context, id, status, actor, topic, payload string) (Incident, AuditRecord, error)
	// ListAudit returns the most recent committed audit records (newest first).
	ListAudit(ctx context.Context, limit int) ([]AuditRecord, error)
	// Close releases any underlying connection pool resources.
	Close() error
}

// DefaultIncidents returns deterministic seed incidents for new databases and
// local in-memory demos.
func DefaultIncidents(now time.Time) []Incident {
	if now.IsZero() {
		now = time.Now().UTC()
	}
	return []Incident{
		{ID: "INC-101", Title: "Checkout p99 latency > 1.8s", Region: "us-east", Severity: "SEV-1", Status: "open", Owner: "unassigned", UpdatedAt: now},
		{ID: "INC-102", Title: "Webhook retry queue backlog", Region: "eu-west", Severity: "SEV-2", Status: "open", Owner: "unassigned", UpdatedAt: now},
		{ID: "INC-103", Title: "Cache hit ratio dip on shard 4", Region: "us-east", Severity: "SEV-3", Status: "acked", Owner: "oncall-bot", UpdatedAt: now},
		{ID: "INC-104", Title: "TLS cert renewal warning (7d)", Region: "eu-west", Severity: "SEV-2", Status: "open", Owner: "unassigned", UpdatedAt: now},
		{ID: "INC-105", Title: "Primary replica lag > 3.5s", Region: "us-east", Severity: "SEV-1", Status: "open", Owner: "unassigned", UpdatedAt: now},
		{ID: "INC-106", Title: "Search indexer batch stall", Region: "ap-south", Severity: "SEV-3", Status: "open", Owner: "unassigned", UpdatedAt: now},
	}
}

func buildPage(items []Incident, total, page, pageSize int) IncidentPage {
	totalPages := (total + pageSize - 1) / pageSize
	if totalPages < 1 {
		totalPages = 1
	}
	if page > totalPages {
		page = totalPages
	}
	prevPage := page - 1
	if prevPage < 1 {
		prevPage = 1
	}
	nextPage := page + 1
	if nextPage > totalPages {
		nextPage = totalPages
	}
	return IncidentPage{
		Items:      items,
		Total:      total,
		Page:       page,
		PageSize:   pageSize,
		TotalPages: totalPages,
		HasPrev:    page > 1,
		HasNext:    page < totalPages,
		PrevPage:   prevPage,
		NextPage:   nextPage,
	}
}

func clampAuditLimit(limit int) int {
	if limit <= 0 {
		return DefaultAuditLimit
	}
	if limit > MaxAuditLimit {
		return MaxAuditLimit
	}
	return limit
}
