package postgres_test

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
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

func randomTestSchema(t *testing.T) string {
	t.Helper()
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		t.Fatalf("rand schema: %v", err)
	}
	return "pulse_test_" + hex.EncodeToString(b[:])
}

func TestOpenRejectsEmptyDSNAndInvalidSchema(t *testing.T) {
	if _, err := postgres.Open(context.Background(), ""); err == nil {
		t.Fatalf("expected error on empty DSN")
	}
	if _, err := postgres.OpenWithSchema(context.Background(), "postgres://localhost/db", "bad; DROP TABLE users"); err == nil {
		t.Fatalf("expected error on unsafe schema identifier")
	}
}

func TestPostgresIncidentStoreIsolatedSchemaFilterPaginationRollbackAndRestart(t *testing.T) {
	dsn := requireTestDSN(t)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	// Seed a pre-existing row in public.incidents (outside the test schema) to
	// prove running the integration suite NEVER drops or mutates existing data!
	adminDB, err := postgres.Open(ctx, dsn)
	if err != nil {
		t.Fatalf("Open adminDB: %v", err)
	}
	defer func() { _ = adminDB.Close() }()

	pubStore := store.NewSQLStore(adminDB)
	if err := pubStore.Init(ctx); err != nil {
		t.Fatalf("init public sentinel table: %v", err)
	}
	const sentinelID = "INC-SENTINEL-PREEXISTING"
	if _, err := adminDB.ExecContext(ctx, `
		INSERT INTO public.incidents (id, title, region, severity, status, owner)
		VALUES ($1, 'Pre-existing production sentinel', 'us-east', 'SEV-1', 'open', 'keep-me')
		ON CONFLICT (id) DO NOTHING
	`, sentinelID); err != nil {
		t.Fatalf("insert sentinel row in public: %v", err)
	}
	t.Cleanup(func() {
		cleanCtx, cleanCancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cleanCancel()
		_, _ = adminDB.ExecContext(cleanCtx, `DELETE FROM public.incidents WHERE id = $1`, sentinelID)
	})

	// Create a disposable schema isolating ALL pooled test connections via search_path.
	testSchema := randomTestSchema(t)
	if _, err := adminDB.ExecContext(ctx, fmt.Sprintf(`CREATE SCHEMA %s`, testSchema)); err != nil {
		t.Fatalf("create isolated schema %s: %v", testSchema, err)
	}
	t.Cleanup(func() {
		cleanCtx, cleanCancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cleanCancel()
		_, _ = adminDB.ExecContext(cleanCtx, fmt.Sprintf(`DROP SCHEMA IF EXISTS %s CASCADE`, testSchema))
	})

	s1, err := postgres.OpenIncidentStoreWithSchema(ctx, dsn, testSchema, true)
	if err != nil {
		t.Fatalf("OpenIncidentStoreWithSchema: %v", err)
	}

	// 1. Parameterized severity filter + bounded pagination on isolated schema.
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
	canceled, cancelReq := context.WithCancel(ctx)
	cancelReq()
	if _, err := s1.List(canceled, store.ListFilter{}); err == nil {
		t.Fatalf("expected error on canceled context")
	}

	// 2. Inject a PostgreSQL BEFORE INSERT trigger failure inside the isolated schema
	// and verify a failed transaction rolls back BOTH incident and audit history.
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

	if _, err := s1.DB().ExecContext(ctx, `DROP TRIGGER trg_pulse_fail_audit ON incident_audit_logs; DROP FUNCTION pulse_fail_audit_insert();`); err != nil {
		t.Fatalf("drop failure trigger: %v", err)
	}

	if _, _, err := s1.UpdateStatusWithAudit(ctx, "INC-999", "acked", "op", "incident.acked", "missing"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("expected ErrNotFound, got %v", err)
	}

	// 3. Full HTTP Incident Console Ack + Two-Session Reload + App Restart Survival.
	app1, err := console.BuildApp(console.Config{DevMode: false, AllowDemoAuth: true, Store: s1, PageSize: 5})
	if err != nil {
		t.Fatalf("BuildApp #1: %v", err)
	}
	initA := httptest.NewRecorder()
	app1.Handler().ServeHTTP(initA, httptest.NewRequest(http.MethodGet, "/", nil))
	cookieA := initA.Result().Cookies()[0]

	initB := httptest.NewRecorder()
	app1.Handler().ServeHTTP(initB, httptest.NewRequest(http.MethodGet, "/", nil))
	cookieB := initB.Result().Cookies()[0]

	form := url.Values{"id": {"INC-101"}}
	ackReq := httptest.NewRequest(http.MethodPost, "/_pulse/action/ack_incident", strings.NewReader(form.Encode()))
	ackReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	ackReq.Header.Set("HX-Request", "true")
	ackReq.Header.Set("X-Pulse-Role", "operator")
	ackReq.AddCookie(cookieA)
	ackRec := httptest.NewRecorder()
	app1.Handler().ServeHTTP(ackRec, ackReq)
	if ackRec.Code != http.StatusOK || !strings.Contains(ackRec.Body.String(), "Acknowledged INC-101") {
		t.Fatalf("ack failed: %d %s", ackRec.Code, ackRec.Body.String())
	}

	// Operator B reloads GET / and immediately sees committed incident + audit entry!
	reloadB := httptest.NewRequest(http.MethodGet, "/", nil)
	reloadB.AddCookie(cookieB)
	recB := httptest.NewRecorder()
	app1.Handler().ServeHTTP(recB, reloadB)
	if recB.Code != http.StatusOK || !strings.Contains(recB.Body.String(), "Harrison (operator)") || !strings.Contains(recB.Body.String(), "incident.acked") {
		t.Fatalf("Operator B reload missed committed PostgreSQL state:\n%s", recB.Body.String())
	}

	// Simulate complete process restart: close app1 & s1, open fresh s2 & app2 on same schema.
	app1.Close()
	if err := s1.Close(); err != nil {
		t.Fatalf("Close s1: %v", err)
	}

	s2, err := postgres.OpenIncidentStoreWithSchema(ctx, dsn, testSchema, true)
	if err != nil {
		t.Fatalf("OpenIncidentStoreWithSchema #2: %v", err)
	}
	defer func() { _ = s2.Close() }()

	app2, err := console.BuildApp(console.Config{DevMode: false, AllowDemoAuth: true, Store: s2, PageSize: 5})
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

	// 4. Verify pre-existing sentinel row in public.incidents survived completely untouched!
	var owner string
	if err := adminDB.QueryRowContext(ctx, `SELECT owner FROM public.incidents WHERE id = $1`, sentinelID).Scan(&owner); err != nil {
		t.Fatalf("pre-existing sentinel row in public.incidents did not survive test suite: %v", err)
	}
	if owner != "keep-me" {
		t.Fatalf("pre-existing sentinel row mutated: owner=%q, want keep-me", owner)
	}
}
