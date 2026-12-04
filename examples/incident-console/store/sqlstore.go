package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"
)

const schemaDDL = `
CREATE TABLE IF NOT EXISTS incidents (
	id TEXT PRIMARY KEY,
	title TEXT NOT NULL,
	region TEXT NOT NULL,
	severity TEXT NOT NULL,
	status TEXT NOT NULL,
	owner TEXT NOT NULL,
	updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE TABLE IF NOT EXISTS incident_audit_logs (
	id BIGSERIAL PRIMARY KEY,
	incident_id TEXT NOT NULL REFERENCES incidents(id) ON DELETE CASCADE,
	topic TEXT NOT NULL,
	actor TEXT NOT NULL,
	payload TEXT NOT NULL,
	created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_incidents_severity_id ON incidents (severity, id);
CREATE INDEX IF NOT EXISTS idx_incident_audit_logs_created ON incident_audit_logs (id DESC);
`

// ConfigurePool tunes shared connection-pool settings on db for production web
// workloads so sessions share one bounded pool instead of opening per-request
// database connections.
func ConfigurePool(db *sql.DB) {
	if db == nil {
		return
	}
	db.SetMaxOpenConns(16)
	db.SetMaxIdleConns(8)
	db.SetConnMaxLifetime(30 * time.Minute)
	db.SetConnMaxIdleTime(5 * time.Minute)
}

// SQLStore persists incidents and audit history in PostgreSQL using Go's
// standard database/sql package with parameterized queries ($1, $2, ...),
// request-scoped contexts, and atomic transactions.
type SQLStore struct {
	db      *sql.DB
	ownsDB  bool
}

// NewSQLStore wraps an existing shared *sql.DB connection pool. Callers retain
// ownership of db unless WithOwnDB is used.
func NewSQLStore(db *sql.DB) *SQLStore {
	ConfigurePool(db)
	return &SQLStore{db: db}
}

// NewOwnedSQLStore wraps db and closes it when SQLStore.Close is invoked.
func NewOwnedSQLStore(db *sql.DB) *SQLStore {
	ConfigurePool(db)
	return &SQLStore{db: db, ownsDB: true}
}

// DB exposes the underlying shared connection pool for health checks and tests.
func (s *SQLStore) DB() *sql.DB { return s.db }

// Init creates the incidents and incident_audit_logs tables (idempotently) and
// seeds DefaultIncidents when the incidents table is empty.
func (s *SQLStore) Init(ctx context.Context) error {
	if s.db == nil {
		return errors.New("incident store: nil *sql.DB")
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin init tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	if _, err := tx.ExecContext(ctx, schemaDDL); err != nil {
		return fmt.Errorf("apply schema: %w", err)
	}

	var count int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM incidents`).Scan(&count); err != nil {
		return fmt.Errorf("count incidents: %w", err)
	}
	if count == 0 {
		const insertSeed = `
			INSERT INTO incidents (id, title, region, severity, status, owner, updated_at)
			VALUES ($1, $2, $3, $4, $5, $6, $7)
			ON CONFLICT (id) DO NOTHING
		`
		now := time.Now().UTC()
		for _, inc := range DefaultIncidents(now) {
			if _, err := tx.ExecContext(ctx, insertSeed,
				inc.ID, inc.Title, inc.Region, inc.Severity, inc.Status, inc.Owner, inc.UpdatedAt,
			); err != nil {
				return fmt.Errorf("seed incident %s: %w", inc.ID, err)
			}
		}
	}

	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit init tx: %w", err)
	}
	return nil
}

// List browses incidents with parameterized severity filtering and bounded
// LIMIT/OFFSET pagination using the caller's request context.
func (s *SQLStore) List(ctx context.Context, filter ListFilter) (IncidentPage, error) {
	if s.db == nil {
		return IncidentPage{}, errors.New("incident store: nil *sql.DB")
	}
	f := filter.Normalize()

	const countQuery = `
		SELECT COUNT(*)
		FROM incidents
		WHERE ($1 = 'all' OR severity = $1)
	`
	var total int
	if err := s.db.QueryRowContext(ctx, countQuery, f.Severity).Scan(&total); err != nil {
		return IncidentPage{}, fmt.Errorf("count incidents: %w", err)
	}

	totalPages := (total + f.PageSize - 1) / f.PageSize
	if totalPages < 1 {
		totalPages = 1
	}
	page := f.Page
	if page > totalPages {
		page = totalPages
	}
	offset := (page - 1) * f.PageSize

	const listQuery = `
		SELECT id, title, region, severity, status, owner, updated_at
		FROM incidents
		WHERE ($1 = 'all' OR severity = $1)
		ORDER BY id ASC
		LIMIT $2 OFFSET $3
	`
	rows, err := s.db.QueryContext(ctx, listQuery, f.Severity, f.PageSize, offset)
	if err != nil {
		return IncidentPage{}, fmt.Errorf("list incidents: %w", err)
	}
	defer func() { _ = rows.Close() }()

	items := make([]Incident, 0, f.PageSize)
	for rows.Next() {
		var inc Incident
		if err := rows.Scan(
			&inc.ID, &inc.Title, &inc.Region, &inc.Severity,
			&inc.Status, &inc.Owner, &inc.UpdatedAt,
		); err != nil {
			return IncidentPage{}, fmt.Errorf("scan incident: %w", err)
		}
		items = append(items, inc)
	}
	if err := rows.Err(); err != nil {
		return IncidentPage{}, fmt.Errorf("iterate incidents: %w", err)
	}

	return buildPage(items, total, page, f.PageSize), nil
}

// UpdateStatusWithAudit updates an incident's status & owner and records an
// audit log entry inside a single SQL transaction. If either statement fails or
// commit fails, the transaction rolls back leaving both tables unchanged.
func (s *SQLStore) UpdateStatusWithAudit(ctx context.Context, id, status, actor, topic, payload string) (Incident, AuditRecord, error) {
	if s.db == nil {
		return Incident{}, AuditRecord{}, errors.New("incident store: nil *sql.DB")
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Incident{}, AuditRecord{}, fmt.Errorf("begin update tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	now := time.Now().UTC()
	const updateSQL = `
		UPDATE incidents
		SET status = $1, owner = $2, updated_at = $3
		WHERE id = $4
		RETURNING id, title, region, severity, status, owner, updated_at
	`
	var updated Incident
	err = tx.QueryRowContext(ctx, updateSQL, status, actor, now, id).Scan(
		&updated.ID, &updated.Title, &updated.Region, &updated.Severity,
		&updated.Status, &updated.Owner, &updated.UpdatedAt,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return Incident{}, AuditRecord{}, ErrNotFound
	}
	if err != nil {
		return Incident{}, AuditRecord{}, fmt.Errorf("update incident %s: %w", id, err)
	}

	const insertAuditSQL = `
		INSERT INTO incident_audit_logs (incident_id, topic, actor, payload, created_at)
		VALUES ($1, $2, $3, $4, $5)
		RETURNING id
	`
	rec := AuditRecord{
		IncidentID: updated.ID,
		Topic:      topic,
		Actor:      actor,
		Payload:    payload,
		CreatedAt:  now,
	}
	if err := tx.QueryRowContext(ctx, insertAuditSQL,
		rec.IncidentID, rec.Topic, rec.Actor, rec.Payload, rec.CreatedAt,
	).Scan(&rec.ID); err != nil {
		return Incident{}, AuditRecord{}, fmt.Errorf("insert audit log for %s: %w", id, err)
	}

	if err := tx.Commit(); err != nil {
		return Incident{}, AuditRecord{}, fmt.Errorf("commit update tx: %w", err)
	}
	return updated, rec, nil
}

// ListAudit returns the newest committed audit records up to a bounded limit.
func (s *SQLStore) ListAudit(ctx context.Context, limit int) ([]AuditRecord, error) {
	if s.db == nil {
		return nil, errors.New("incident store: nil *sql.DB")
	}
	limit = clampAuditLimit(limit)

	const auditQuery = `
		SELECT id, incident_id, topic, actor, payload, created_at
		FROM incident_audit_logs
		ORDER BY id DESC
		LIMIT $1
	`
	rows, err := s.db.QueryContext(ctx, auditQuery, limit)
	if err != nil {
		return nil, fmt.Errorf("list audit logs: %w", err)
	}
	defer func() { _ = rows.Close() }()

	out := make([]AuditRecord, 0, limit)
	for rows.Next() {
		var rec AuditRecord
		if err := rows.Scan(
			&rec.ID, &rec.IncidentID, &rec.Topic, &rec.Actor, &rec.Payload, &rec.CreatedAt,
		); err != nil {
			return nil, fmt.Errorf("scan audit log: %w", err)
		}
		out = append(out, rec)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate audit logs: %w", err)
	}
	return out, nil
}

// Close closes the underlying *sql.DB if owned by this store.
func (s *SQLStore) Close() error {
	if s.ownsDB && s.db != nil {
		return s.db.Close()
	}
	return nil
}
