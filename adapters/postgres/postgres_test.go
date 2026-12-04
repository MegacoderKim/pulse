package postgres_test

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"slices"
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

func listPublicTables(ctx context.Context, db *sql.DB) ([]string, error) {
	rows, err := db.QueryContext(ctx, `
		SELECT tablename
		FROM pg_tables
		WHERE schemaname = 'public'
		ORDER BY tablename
	`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	var tables []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return nil, err
		}
		tables = append(tables, name)
	}
	return tables, rows.Err()
}

func schemaExists(ctx context.Context, db *sql.DB, schema string) (bool, error) {
	var count int
	if err := db.QueryRowContext(ctx, `
		SELECT COUNT(*)
		FROM information_schema.schemata
		WHERE schema_name = $1
	`, schema).Scan(&count); err != nil {
		return false, err
	}
	return count > 0, nil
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
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()

	// Open admin pool solely to create/drop disposable test schemas and inspect catalog
	// metadata. NEVER call Init or mutate application tables in public.
	adminDB, err := postgres.Open(ctx, dsn)
	if err != nil {
		t.Fatalf("Open adminDB: %v", err)
	}
	// Registered FIRST so LIFO t.Cleanup closes adminDB LAST, after every DROP SCHEMA cleanup.
	t.Cleanup(func() {
		if err := adminDB.Close(); err != nil {
			t.Errorf("close adminDB: %v", err)
		}
	})

	publicBefore, err := listPublicTables(ctx, adminDB)
	if err != nil {
		t.Fatalf("snapshot public tables before test: %v", err)
	}

	// Run the entire dual-schema isolated integration cycle TWICE to prove cleanup
	// leaves zero schemas or fixtures behind and public tables remain completely untouched.
	for run := 1; run <= 2; run++ {
		t.Run(fmt.Sprintf("cycle_%d", run), func(t *testing.T) {
			runIsolatedPostgresCycle(t, ctx, dsn, adminDB, publicBefore)
		})
	}
}

func runIsolatedPostgresCycle(t *testing.T, ctx context.Context, dsn string, adminDB *sql.DB, publicBefore []string) {
	t.Helper()

	// Create TWO test-owned schemas:
	//  - sentinelSchema holds sibling application tables + a sentinel row proving
	//    operations in workSchema never leak across schemas.
	//  - workSchema runs the full integration workflow.
	sentinelSchema := randomTestSchema(t)
	workSchema := randomTestSchema(t)

	for _, sc := range []string{sentinelSchema, workSchema} {
		if _, err := adminDB.ExecContext(ctx, fmt.Sprintf(`CREATE SCHEMA %s`, sc)); err != nil {
			t.Fatalf("create test schema %s: %v", sc, err)
		}
		schemaName := sc
		t.Cleanup(func() {
			cleanCtx, cleanCancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cleanCancel()
			if _, err := adminDB.ExecContext(cleanCtx, fmt.Sprintf(`DROP SCHEMA IF EXISTS %s CASCADE`, schemaName)); err != nil {
				t.Errorf("cleanup drop schema %s: %v", schemaName, err)
			}
		})
	}

	sentinelStore, err := postgres.OpenIncidentStoreWithSchema(ctx, dsn, sentinelSchema, true)
	if err != nil {
		t.Fatalf("OpenIncidentStoreWithSchema(sentinel): %v", err)
	}
	sentinelClosed := false
	t.Cleanup(func() {
		if !sentinelClosed {
			if err := sentinelStore.Close(); err != nil {
				t.Errorf("close sentinelStore: %v", err)
			}
		}
	})

	const sentinelID = "INC-SENTINEL-SIBLING"
	if _, err := sentinelStore.DB().ExecContext(ctx, `
		INSERT INTO incidents (id, title, region, severity, status, owner)
		VALUES ($1, 'Sibling schema sentinel', 'us-east', 'SEV-1', 'open', 'keep-me')
	`, sentinelID); err != nil {
		t.Fatalf("insert sentinel row in %s: %v", sentinelSchema, err)
	}

	s1, err := postgres.OpenIncidentStoreWithSchema(ctx, dsn, workSchema, true)
	if err != nil {
		t.Fatalf("OpenIncidentStoreWithSchema(work): %v", err)
	}
	s1Closed := false
	t.Cleanup(func() {
		if !s1Closed {
			if err := s1.Close(); err != nil {
				t.Errorf("close s1: %v", err)
			}
		}
	})

	// 1. Parameterized severity filter + bounded pagination on isolated workSchema.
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

	// 2. Inject a PostgreSQL BEFORE INSERT trigger failure inside workSchema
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

	// Simulate complete process restart: close app1 & s1, open fresh s2 & app2 on workSchema.
	if err := app1.Close(); err != nil {
		t.Fatalf("Close app1: %v", err)
	}
	s1Closed = true
	if err := s1.Close(); err != nil {
		t.Fatalf("Close s1: %v", err)
	}

	s2, err := postgres.OpenIncidentStoreWithSchema(ctx, dsn, workSchema, true)
	if err != nil {
		t.Fatalf("OpenIncidentStoreWithSchema #2: %v", err)
	}
	s2Closed := false
	t.Cleanup(func() {
		if !s2Closed {
			if err := s2.Close(); err != nil {
				t.Errorf("close s2: %v", err)
			}
		}
	})

	app2, err := console.BuildApp(console.Config{DevMode: false, AllowDemoAuth: true, Store: s2, PageSize: 5})
	if err != nil {
		t.Fatalf("BuildApp #2: %v", err)
	}
	app2Closed := false
	t.Cleanup(func() {
		if !app2Closed {
			if err := app2.Close(); err != nil {
				t.Errorf("close app2: %v", err)
			}
		}
	})

	afterRestart := httptest.NewRecorder()
	app2.Handler().ServeHTTP(afterRestart, httptest.NewRequest(http.MethodGet, "/", nil))
	body := afterRestart.Body.String()
	if afterRestart.Code != http.StatusOK ||
		!strings.Contains(body, "acked") ||
		!strings.Contains(body, "Harrison (operator)") ||
		!strings.Contains(body, "incident.acked") {
		t.Fatalf("updated incident and audit history did not survive app restart:\nstatus=%d\nbody=%s", afterRestart.Code, body)
	}

	// 4. Verify sibling sentinelSchema rows (both custom sentinel and its own INC-101)
	// survived completely untouched by mutations in workSchema!
	var sentinelStatus, sentinelOwner string
	if err := sentinelStore.DB().QueryRowContext(ctx, `SELECT status, owner FROM incidents WHERE id = $1`, sentinelID).Scan(&sentinelStatus, &sentinelOwner); err != nil {
		t.Fatalf("sentinel row in %s missing: %v", sentinelSchema, err)
	}
	if sentinelStatus != "open" || sentinelOwner != "keep-me" {
		t.Fatalf("sentinel row mutated: status=%q owner=%q", sentinelStatus, sentinelOwner)
	}
	var siblingInc101Status, siblingInc101Owner string
	if err := sentinelStore.DB().QueryRowContext(ctx, `SELECT status, owner FROM incidents WHERE id = 'INC-101'`).Scan(&siblingInc101Status, &siblingInc101Owner); err != nil {
		t.Fatalf("sibling INC-101 missing: %v", err)
	}
	if siblingInc101Status != "open" || siblingInc101Owner != "unassigned" {
		t.Fatalf("workSchema mutation leaked into sibling schema INC-101: status=%q owner=%q", siblingInc101Status, siblingInc101Owner)
	}

	// 5. Explicitly close pools and drop BOTH test-owned schemas, checking every error,
	// then assert neither schema remains and public tables are strictly unchanged!
	app2Closed = true
	if err := app2.Close(); err != nil {
		t.Fatalf("Close app2: %v", err)
	}
	s2Closed = true
	if err := s2.Close(); err != nil {
		t.Fatalf("Close s2: %v", err)
	}
	sentinelClosed = true
	if err := sentinelStore.Close(); err != nil {
		t.Fatalf("Close sentinelStore: %v", err)
	}

	for _, sc := range []string{workSchema, sentinelSchema} {
		if _, err := adminDB.ExecContext(ctx, fmt.Sprintf(`DROP SCHEMA %s CASCADE`, sc)); err != nil {
			t.Fatalf("DROP SCHEMA %s CASCADE: %v", sc, err)
		}
		exists, err := schemaExists(ctx, adminDB, sc)
		if err != nil {
			t.Fatalf("check schema %s removed: %v", sc, err)
		}
		if exists {
			t.Fatalf("schema %s was left behind after cleanup", sc)
		}
	}

	publicAfter, err := listPublicTables(ctx, adminDB)
	if err != nil {
		t.Fatalf("snapshot public tables after cycle: %v", err)
	}
	if !slices.Equal(publicBefore, publicAfter) {
		t.Fatalf("public schema tables changed during isolated test cycle: before=%v after=%v", publicBefore, publicAfter)
	}
}
