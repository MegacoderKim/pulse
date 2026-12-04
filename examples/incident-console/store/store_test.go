package store_test

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"io"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/MegacoderKim/pulse/examples/incident-console/store"
)

func TestMemoryStoreFilterPaginationAndAudit(t *testing.T) {
	ctx := context.Background()
	s := store.NewMemoryStore()
	if err := s.Init(ctx); err != nil {
		t.Fatalf("Init: %v", err)
	}

	// Bounded pagination: 6 default incidents, page size 2 -> 3 pages.
	p1, err := s.List(ctx, store.ListFilter{Severity: "all", Page: 1, PageSize: 2})
	if err != nil {
		t.Fatalf("List page 1: %v", err)
	}
	if p1.Total != 6 || p1.TotalPages != 3 || len(p1.Items) != 2 || p1.HasPrev || !p1.HasNext || p1.NextPage != 2 {
		t.Fatalf("unexpected page 1: %+v", p1)
	}

	// Huge pageSize is clamped to MaxPageSize, invalid page clamped to 1..TotalPages.
	clamped, err := s.List(ctx, store.ListFilter{Severity: "SEV-1", Page: 99, PageSize: 500})
	if err != nil {
		t.Fatalf("List clamped: %v", err)
	}
	if clamped.PageSize != store.MaxPageSize || clamped.Page != 1 || clamped.Total != 2 || len(clamped.Items) != 2 {
		t.Fatalf("unexpected clamped SEV-1 page: %+v", clamped)
	}

	// Atomic status + audit update.
	updated, rec, err := s.UpdateStatusWithAudit(ctx, "INC-101", "acked", "alice", "incident.acked", "alice acked INC-101")
	if err != nil {
		t.Fatalf("UpdateStatusWithAudit: %v", err)
	}
	if updated.Status != "acked" || updated.Owner != "alice" || rec.ID != 1 {
		t.Fatalf("unexpected update result: inc=%+v rec=%+v", updated, rec)
	}

	audits, err := s.ListAudit(ctx, 10)
	if err != nil || len(audits) != 1 || audits[0].Actor != "alice" {
		t.Fatalf("unexpected audits: %v %+v", err, audits)
	}

	// Missing incident -> ErrNotFound and no new audit.
	if _, _, err := s.UpdateStatusWithAudit(ctx, "INC-999", "acked", "alice", "incident.acked", "missing"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("expected ErrNotFound, got %v", err)
	}
	audits2, _ := s.ListAudit(ctx, 10)
	if len(audits2) != 1 {
		t.Fatalf("failed update must not append audit record, got %d", len(audits2))
	}
}

// --- In-process transactional database/sql/driver fake for SQLStore unit tests ---

type fakePGBackend struct {
	mu              sync.Mutex
	incidents       map[string]store.Incident
	audits          []store.AuditRecord
	nextAuditID     int64
	failAuditInsert bool
	queriesSeen     []string
}

func newFakePGBackend() *fakePGBackend {
	return &fakePGBackend{
		incidents:   make(map[string]store.Incident),
		nextAuditID: 1,
	}
}

type fakePGConnector struct {
	backend *fakePGBackend
}

func (c *fakePGConnector) Connect(ctx context.Context) (driver.Conn, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return &fakePGConn{backend: c.backend}, nil
}

func (c *fakePGConnector) Driver() driver.Driver { return nil }

type fakePGConn struct {
	backend *fakePGBackend
	inTx    bool
	txInc   map[string]store.Incident
	txAudit []store.AuditRecord
	txNext  int64
}

func (c *fakePGConn) Prepare(string) (driver.Stmt, error) { return nil, errors.New("not used") }
func (c *fakePGConn) Close() error                        { return nil }
func (c *fakePGConn) Begin() (driver.Tx, error)           { return c.BeginTx(context.Background(), driver.TxOptions{}) }

func (c *fakePGConn) BeginTx(ctx context.Context, _ driver.TxOptions) (driver.Tx, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	c.backend.mu.Lock()
	defer c.backend.mu.Unlock()
	c.inTx = true
	c.txInc = make(map[string]store.Incident, len(c.backend.incidents))
	for k, v := range c.backend.incidents {
		c.txInc[k] = v
	}
	c.txAudit = append([]store.AuditRecord(nil), c.backend.audits...)
	c.txNext = c.backend.nextAuditID
	return &fakePGTx{conn: c}, nil
}

type fakePGTx struct{ conn *fakePGConn }

func (tx *fakePGTx) Commit() error {
	c := tx.conn
	c.backend.mu.Lock()
	defer c.backend.mu.Unlock()
	if !c.inTx {
		return errors.New("not in tx")
	}
	c.backend.incidents = c.txInc
	c.backend.audits = c.txAudit
	c.backend.nextAuditID = c.txNext
	c.inTx = false
	return nil
}

func (tx *fakePGTx) Rollback() error {
	tx.conn.inTx = false
	tx.conn.txInc = nil
	tx.conn.txAudit = nil
	return nil
}

func (c *fakePGConn) incMap() map[string]store.Incident {
	if c.inTx {
		return c.txInc
	}
	return c.backend.incidents
}

func (c *fakePGConn) auditSlice() []store.AuditRecord {
	if c.inTx {
		return c.txAudit
	}
	return c.backend.audits
}

func (c *fakePGConn) ExecContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Result, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	c.backend.mu.Lock()
	defer c.backend.mu.Unlock()
	c.backend.queriesSeen = append(c.backend.queriesSeen, query)

	switch {
	case strings.Contains(query, "CREATE TABLE"):
		return driver.RowsAffected(0), nil
	case strings.Contains(query, "INSERT INTO incidents"):
		inc := store.Incident{
			ID:        args[0].Value.(string),
			Title:     args[1].Value.(string),
			Region:    args[2].Value.(string),
			Severity:  args[3].Value.(string),
			Status:    args[4].Value.(string),
			Owner:     args[5].Value.(string),
			UpdatedAt: args[6].Value.(time.Time),
		}
		m := c.incMap()
		if _, exists := m[inc.ID]; !exists {
			m[inc.ID] = inc
		}
		return driver.RowsAffected(1), nil
	default:
		return nil, errors.New("unsupported exec: " + query)
	}
}

func (c *fakePGConn) QueryContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Rows, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	c.backend.mu.Lock()
	defer c.backend.mu.Unlock()
	c.backend.queriesSeen = append(c.backend.queriesSeen, query)

	switch {
	case strings.Contains(query, "SELECT COUNT(*)") && strings.Contains(query, "WHERE"):
		sev := args[0].Value.(string)
		cnt := int64(0)
		for _, inc := range c.incMap() {
			if sev == "all" || inc.Severity == sev {
				cnt++
			}
		}
		return &fakeRows{cols: []string{"count"}, data: [][]driver.Value{{cnt}}}, nil

	case strings.Contains(query, "SELECT COUNT(*) FROM incidents"):
		return &fakeRows{cols: []string{"count"}, data: [][]driver.Value{{int64(len(c.incMap()))}}}, nil

	case strings.Contains(query, "SELECT id, title, region, severity, status, owner, updated_at"):
		sev := args[0].Value.(string)
		limit := int(args[1].Value.(int64))
		offset := int(args[2].Value.(int64))
		var list []store.Incident
		for _, inc := range c.incMap() {
			if sev == "all" || inc.Severity == sev {
				list = append(list, inc)
			}
		}
		sort.Slice(list, func(i, j int) bool { return list[i].ID < list[j].ID })
		if offset > len(list) {
			offset = len(list)
		}
		end := min(offset+limit, len(list))
		rows := make([][]driver.Value, 0, end-offset)
		for _, inc := range list[offset:end] {
			rows = append(rows, []driver.Value{inc.ID, inc.Title, inc.Region, inc.Severity, inc.Status, inc.Owner, inc.UpdatedAt})
		}
		return &fakeRows{cols: []string{"id", "title", "region", "severity", "status", "owner", "updated_at"}, data: rows}, nil

	case strings.Contains(query, "UPDATE incidents"):
		status := args[0].Value.(string)
		owner := args[1].Value.(string)
		now := args[2].Value.(time.Time)
		id := args[3].Value.(string)
		m := c.incMap()
		inc, ok := m[id]
		if !ok {
			return &fakeRows{cols: []string{"id", "title", "region", "severity", "status", "owner", "updated_at"}}, nil
		}
		inc.Status = status
		inc.Owner = owner
		inc.UpdatedAt = now
		m[id] = inc
		return &fakeRows{
			cols: []string{"id", "title", "region", "severity", "status", "owner", "updated_at"},
			data: [][]driver.Value{{inc.ID, inc.Title, inc.Region, inc.Severity, inc.Status, inc.Owner, inc.UpdatedAt}},
		}, nil

	case strings.Contains(query, "INSERT INTO incident_audit_logs"):
		if c.backend.failAuditInsert {
			return nil, errors.New("simulated audit insert failure")
		}
		rec := store.AuditRecord{
			ID:         c.txNext,
			IncidentID: args[0].Value.(string),
			Topic:      args[1].Value.(string),
			Actor:      args[2].Value.(string),
			Payload:    args[3].Value.(string),
			CreatedAt:  args[4].Value.(time.Time),
		}
		c.txNext++
		c.txAudit = append(c.txAudit, rec)
		return &fakeRows{cols: []string{"id"}, data: [][]driver.Value{{rec.ID}}}, nil

	case strings.Contains(query, "SELECT id, incident_id, topic, actor, payload, created_at"):
		limit := int(args[0].Value.(int64))
		audits := c.auditSlice()
		rows := make([][]driver.Value, 0, min(limit, len(audits)))
		for i := len(audits) - 1; i >= 0 && len(rows) < limit; i-- {
			a := audits[i]
			rows = append(rows, []driver.Value{a.ID, a.IncidentID, a.Topic, a.Actor, a.Payload, a.CreatedAt})
		}
		return &fakeRows{cols: []string{"id", "incident_id", "topic", "actor", "payload", "created_at"}, data: rows}, nil

	default:
		return nil, errors.New("unsupported query: " + query)
	}
}

type fakeRows struct {
	cols []string
	data [][]driver.Value
	idx  int
}

func (r *fakeRows) Columns() []string { return r.cols }
func (r *fakeRows) Close() error      { return nil }
func (r *fakeRows) Next(dest []driver.Value) error {
	if r.idx >= len(r.data) {
		return io.EOF
	}
	copy(dest, r.data[r.idx])
	r.idx++
	return nil
}

func TestSQLStoreTransactionalCommitRollbackPaginationAndRestart(t *testing.T) {
	ctx := context.Background()
	backend := newFakePGBackend()

	db1 := sql.OpenDB(&fakePGConnector{backend: backend})
	s1 := store.NewOwnedSQLStore(db1)

	if err := s1.Init(ctx); err != nil {
		t.Fatalf("Init: %v", err)
	}

	// 1. Parameterized severity filter + bounded pagination.
	page1, err := s1.List(ctx, store.ListFilter{Severity: "all", Page: 1, PageSize: 2})
	if err != nil {
		t.Fatalf("List page 1: %v", err)
	}
	if page1.Total != 6 || page1.TotalPages != 3 || len(page1.Items) != 2 || page1.Items[0].ID != "INC-101" {
		t.Fatalf("unexpected page1: %+v", page1)
	}
	sev1, err := s1.List(ctx, store.ListFilter{Severity: "SEV-1", Page: 1, PageSize: 5})
	if err != nil || sev1.Total != 2 || len(sev1.Items) != 2 {
		t.Fatalf("unexpected SEV-1 page: err=%v page=%+v", err, sev1)
	}

	// 2. Request context cancellation is honored.
	canceledCtx, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := s1.List(canceledCtx, store.ListFilter{}); err == nil {
		t.Fatalf("expected error on canceled request context")
	}

	// 3. Failed transaction rolls back BOTH incident update and audit insert.
	backend.mu.Lock()
	backend.failAuditInsert = true
	backend.mu.Unlock()

	if _, _, err := s1.UpdateStatusWithAudit(ctx, "INC-101", "acked", "operator-a", "incident.acked", "should rollback"); err == nil {
		t.Fatalf("expected simulated audit insert error")
	}

	afterFail, err := s1.List(ctx, store.ListFilter{Severity: "SEV-1", Page: 1, PageSize: 5})
	if err != nil {
		t.Fatalf("List after rollback: %v", err)
	}
	if afterFail.Items[0].Status != "open" || afterFail.Items[0].Owner != "unassigned" {
		t.Fatalf("rollback failed: incident mutated to %+v", afterFail.Items[0])
	}
	auditsAfterFail, err := s1.ListAudit(ctx, 10)
	if err != nil || len(auditsAfterFail) != 0 {
		t.Fatalf("rollback failed: audit history mutated: err=%v audits=%+v", err, auditsAfterFail)
	}

	// 4. Successful atomic transaction commits both incident and audit record.
	backend.mu.Lock()
	backend.failAuditInsert = false
	backend.mu.Unlock()

	updated, rec, err := s1.UpdateStatusWithAudit(ctx, "INC-101", "acked", "operator-a", "incident.acked", "operator-a acknowledged INC-101")
	if err != nil {
		t.Fatalf("UpdateStatusWithAudit commit: %v", err)
	}
	if updated.Status != "acked" || updated.Owner != "operator-a" || rec.ID != 1 {
		t.Fatalf("unexpected committed values: inc=%+v rec=%+v", updated, rec)
	}

	// 5. Simulate app restart: close first pool/store and open a fresh store on same DB.
	if err := s1.Close(); err != nil {
		t.Fatalf("Close s1: %v", err)
	}
	db2 := sql.OpenDB(&fakePGConnector{backend: backend})
	s2 := store.NewOwnedSQLStore(db2)
	defer func() { _ = s2.Close() }()

	if err := s2.Init(ctx); err != nil {
		t.Fatalf("re-Init after restart must be idempotent: %v", err)
	}
	restartedPage, err := s2.List(ctx, store.ListFilter{Severity: "SEV-1", Page: 1, PageSize: 5})
	if err != nil {
		t.Fatalf("List after restart: %v", err)
	}
	if restartedPage.Items[0].Status != "acked" || restartedPage.Items[0].Owner != "operator-a" {
		t.Fatalf("incident did not survive restart: %+v", restartedPage.Items[0])
	}
	restartedAudits, err := s2.ListAudit(ctx, 10)
	if err != nil || len(restartedAudits) != 1 || restartedAudits[0].Actor != "operator-a" {
		t.Fatalf("audit history did not survive restart: err=%v audits=%+v", err, restartedAudits)
	}

	// Verify parameterized SQL placeholders ($1/$2/$3) were used.
	for _, q := range backend.queriesSeen {
		if strings.Contains(q, "operator-a") || strings.Contains(q, "SEV-1") {
			t.Fatalf("query interpolated untrusted value instead of parameters: %s", q)
		}
	}
}
