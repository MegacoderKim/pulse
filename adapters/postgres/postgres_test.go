package postgres_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/MegacoderKim/pulse/adapters/postgres"
	"github.com/MegacoderKim/pulse/examples/incident-console/console"
	"github.com/MegacoderKim/pulse/examples/incident-console/store"
)

func requireTestDSN(t *testing.T) string {
	t.Helper()
	dsn := strings.TrimSpace(os.Getenv("PULSE_TEST_POSTGRES_DSN"))
	if dsn == "" {
		t.Skip("set PULSE_TEST_POSTGRES_DSN to run PostgreSQL integration tests")
	}
	return dsn
}

func resetTables(t *testing.T, s *store.SQLStore) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if _, err := s.DB().ExecContext(ctx, `DROP TABLE IF EXISTS incident_audit_logs; DROP TABLE IF EXISTS incidents;`); err != nil {
		t.Fatalf("reset tables: %v", err)
	}
	if err := s.Init(ctx); err != nil {
		t.Fatalf("Init: %v", err)
	}
}

func TestOpenRejectsEmptyDSN(t *testing.T) {
	if _, err := postgres.Open(context.Background(), ""); err == nil {
		t.Fatalf("expected error on empty DSN")
	}
}

func TestPostgresIncidentStoreFilterPaginationRollbackAndRestart(t *testing.T) {
	dsn := requireTestDSN(t)
	ctx := context.Background()

	s1, err := postgres.OpenIncidentStore(ctx, dsn, true)
	if err != nil {
		t.Fatalf("OpenIncidentStore: %v", err)
	}
	resetTables(t, s1)

	// 1. Parameterized severity filter + bounded pagination on real PostgreSQL.
	p1, err := s1.List(ctx, store.ListFilter{Severity: "all", Page: 1, PageSize: 2})
	if err != nil {
		t.Fatalf("List page 1: %v", err)
	}
	if p1.Total != 6 || p1.TotalPages != 3 || len(p1.Items) != 2 || p1.Items[0].ID != "INC-101" {
		t.Fatalf("unexpected page 1: %+v", p1)
	}

	sev1, err := s1.List(ctx, store.ListFilter{Severity: "SEV-1", Page: 1, PageSize: 5})
	if err != nil || sev1.Total != 2 || len(sev1.Items) != 2 {
		t.Fatalf("unexpected SEV-1 list: err=%v page=%+v", err, sev1)
	}

	// Request context cancellation is honored.
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := s1.List(canceled, store.ListFilter{}); err == nil {
		t.Fatalf("expected error on canceled context")
	}

	// 2. Inject a PostgreSQL BEFORE INSERT trigger failure on incident_audit_logs
	// and verify a failed transaction rolls back BOTH incident and audit history!
	_, err = s1.DB().ExecContext(ctx, `
		CREATE OR REPLACE FUNCTION pulse_fail_audit_insert() RETURNS trigger AS $$
		BEGIN
			RAISE EXCEPTION 'simulated audit write failure';
		END;
		$$ LANGUAGE plpgsql;
		CREATE TRIGGER trg_pulse_fail_audit
		BEFORE INSERT ON incident_audit_logs
		FOR EACH ROW EXECUTE FUNCTION pulse_fail_audit_insert();
	`)
	if err != nil {
		t.Fatalf("install failure trigger: %v", err)
	}

	if _, _, err := s1.UpdateStatusWithAudit(ctx, "INC-101", "acked", "op-rollback", "incident.acked", "must roll back"); err == nil {
		t.Fatalf("expected transaction error when audit trigger fails")
	}

	// Both incident and audit log must remain in their prior state.
	afterFail, err := s1.List(ctx, store.ListFilter{Severity: "SEV-1", Page: 1, PageSize: 5})
	if err != nil {
		t.Fatalf("List after failed tx: %v", err)
	}
	if afterFail.Items[0].Status != "open" || afterFail.Items[0].Owner != "unassigned" {
		t.Fatalf("failed tx did not roll back incident: %+v", afterFail.Items[0])
	}
	auditsAfterFail, err := s1.ListAudit(ctx, 10)
	if err != nil || len(auditsAfterFail) != 0 {
		t.Fatalf("failed tx left audit rows: err=%v audits=%+v", err, auditsAfterFail)
	}

	// Remove failure trigger.
	if _, err := s1.DB().ExecContext(ctx, `DROP TRIGGER trg_pulse_fail_audit ON incident_audit_logs; DROP FUNCTION pulse_fail_audit_insert();`); err != nil {
		t.Fatalf("drop failure trigger: %v", err)
	}

	// Missing incident returns ErrNotFound.
	if _, _, err := s1.UpdateStatusWithAudit(ctx, "INC-999", "acked", "op", "incident.acked", "missing"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("expected ErrNotFound, got %v", err)
	}

	// 3. Full HTTP Incident Console Ack + App Restart Survival against real PostgreSQL.
	app1, err := console.BuildApp(console.Config{DevMode: false, Store: s1, PageSize: 5})
	if err != nil {
		t.Fatalf("BuildApp #1: %v", err)
	}
	initRec := httptest.NewRecorder()
	app1.Handler().ServeHTTP(initRec, httptest.NewRequest(http.MethodGet, "/", nil))
	if initRec.Code != http.StatusOK {
		t.Fatalf("GET / = %d", initRec.Code)
	}
	cookie := initRec.Result().Cookies()[0]

	form := url.Values{"id": {"INC-101"}}
	ackReq := httptest.NewRequest(http.MethodPost, "/_pulse/action/ack_incident", strings.NewReader(form.Encode()))
	ackReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	ackReq.Header.Set("HX-Request", "true")
	ackReq.Header.Set("X-Pulse-Role", "operator")
	ackReq.AddCookie(cookie)
	ackRec := httptest.NewRecorder()
	app1.Handler().ServeHTTP(ackRec, ackReq)
	if ackRec.Code != http.StatusOK || !strings.Contains(ackRec.Body.String(), "Acknowledged INC-101") {
		t.Fatalf("ack failed: %d %s", ackRec.Code, ackRec.Body.String())
	}

	// Simulate complete process restart: close app1 & s1, open fresh s2 & app2.
	app1.Close()
	if err := s1.Close(); err != nil {
		t.Fatalf("Close s1: %v", err)
	}

	s2, err := postgres.OpenIncidentStore(ctx, dsn, true)
	if err != nil {
		t.Fatalf("OpenIncidentStore #2: %v", err)
	}
	defer func() { _ = s2.Close() }()

	app2, err := console.BuildApp(console.Config{DevMode: false, Store: s2, PageSize: 5})
	if err != nil {
		t.Fatalf("BuildApp #2: %v", err)
	}
	defer app2.Close()

	afterRestart := httptest.NewRecorder()
	app2.Handler().ServeHTTP(afterRestart, httptest.NewRequest(http.MethodGet, "/", nil))
	body := afterRestart.Body.String()
	if afterRestart.Code != http.StatusOK ||
		!strings.Contains(body, "acked") ||
		!strings.Contains(body, "Harrison (operator)") ||
		!strings.Contains(body, "incident.acked") {
		t.Fatalf("updated incident and audit history did not survive app restart:\nstatus=%d\nbody=%s", afterRestart.Code, body)
	}
}
