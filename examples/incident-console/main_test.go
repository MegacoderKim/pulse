package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/MegacoderKim/pulse/app"
	"github.com/MegacoderKim/pulse/examples/incident-console/console"
	"github.com/MegacoderKim/pulse/examples/incident-console/store"
	"github.com/MegacoderKim/pulse/session"
)

func TestIncidentConsoleRequiresAuthUnlessDemoOptIn(t *testing.T) {
	if _, err := console.BuildApp(console.Config{Store: store.NewMemoryStore()}); err == nil {
		t.Fatalf("expected error when neither Authenticator nor AllowDemoAuth is configured")
	}
}

func TestIncidentConsoleRBACActionsEventBusAndNamespaces(t *testing.T) {
	repo := store.NewMemoryStore()
	a, err := console.BuildApp(console.Config{DevMode: false, AllowDemoAuth: true, Store: repo, PageSize: 5})
	if err != nil {
		t.Fatalf("BuildApp: %v", err)
	}
	defer a.Close()

	h := a.Handler()
	initRec := httptest.NewRecorder()
	h.ServeHTTP(initRec, httptest.NewRequest(http.MethodGet, "/", nil))
	if initRec.Code != http.StatusOK || !strings.Contains(initRec.Body.String(), "INC-101") {
		t.Fatalf("GET / failed: %d", initRec.Code)
	}
	if !strings.Contains(initRec.Body.String(), "Page 1 of 2") {
		t.Fatalf("expected bounded pagination indicator 'Page 1 of 2'")
	}
	cookie := initRec.Result().Cookies()[0]

	// 1. Viewer role cannot ack (403).
	form := url.Values{"id": {"INC-101"}}
	req403 := httptest.NewRequest(http.MethodPost, "/_pulse/action/ack_incident", strings.NewReader(form.Encode()))
	req403.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req403.Header.Set("HX-Request", "true")
	req403.Header.Set("X-Pulse-Role", "viewer")
	req403.AddCookie(cookie)
	rec403 := httptest.NewRecorder()
	h.ServeHTTP(rec403, req403)
	if rec403.Code != http.StatusForbidden {
		t.Fatalf("viewer ack expected 403, got %d", rec403.Code)
	}

	// 2. Operator role can ack -> updates incident table + commits durable audit log.
	reqAck := httptest.NewRequest(http.MethodPost, "/_pulse/action/ack_incident", strings.NewReader(form.Encode()))
	reqAck.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	reqAck.Header.Set("HX-Request", "true")
	reqAck.Header.Set("X-Pulse-Role", "operator")
	reqAck.AddCookie(cookie)
	recAck := httptest.NewRecorder()
	h.ServeHTTP(recAck, reqAck)
	if recAck.Code != http.StatusOK ||
		!strings.Contains(recAck.Body.String(), "Acknowledged INC-101") ||
		!strings.Contains(recAck.Body.String(), "incident.acked") {
		t.Fatalf("operator ack failed: %d %s", recAck.Code, recAck.Body.String())
	}

	// 3. Operator cannot resolve (requires admin -> 403); admin succeeds (200).
	reqResOp := httptest.NewRequest(http.MethodPost, "/_pulse/action/resolve_incident", strings.NewReader(form.Encode()))
	reqResOp.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	reqResOp.Header.Set("HX-Request", "true")
	reqResOp.Header.Set("X-Pulse-Role", "operator")
	reqResOp.AddCookie(cookie)
	recResOp := httptest.NewRecorder()
	h.ServeHTTP(recResOp, reqResOp)
	if recResOp.Code != http.StatusForbidden {
		t.Fatalf("operator resolve expected 403, got %d", recResOp.Code)
	}

	reqResAdm := httptest.NewRequest(http.MethodPost, "/_pulse/action/resolve_incident", strings.NewReader(form.Encode()))
	reqResAdm.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	reqResAdm.Header.Set("HX-Request", "true")
	reqResAdm.Header.Set("X-Pulse-Role", "admin")
	reqResAdm.AddCookie(cookie)
	recResAdm := httptest.NewRecorder()
	h.ServeHTTP(recResAdm, reqResAdm)
	if recResAdm.Code != http.StatusOK || !strings.Contains(recResAdm.Body.String(), "Resolved INC-101") {
		t.Fatalf("admin resolve failed: %d %s", recResAdm.Code, recResAdm.Body.String())
	}

	// 4. Bounded pagination navigates cleanly to page 2 (INC-106).
	pageReq := httptest.NewRequest(http.MethodPost, "/_pulse/input/page", strings.NewReader("page=2"))
	pageReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	pageReq.Header.Set("HX-Request", "true")
	pageReq.AddCookie(cookie)
	pageRec := httptest.NewRecorder()
	h.ServeHTTP(pageRec, pageReq)
	if pageRec.Code != http.StatusOK || !strings.Contains(pageRec.Body.String(), "INC-106") || !strings.Contains(pageRec.Body.String(), "Page 2 of 2") {
		t.Fatalf("pagination to page 2 failed: %d %s", pageRec.Code, pageRec.Body.String())
	}

	// 5. Updating us_east__target updates ONLY us_east__budget, NOT eu_west__budget!
	nsReq := httptest.NewRequest(http.MethodPost, "/_pulse/input/us_east__target", strings.NewReader("us_east__target=99.0"))
	nsReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	nsReq.Header.Set("HX-Request", "true")
	nsReq.AddCookie(cookie)
	nsRec := httptest.NewRecorder()
	h.ServeHTTP(nsRec, nsReq)
	if nsRec.Code != http.StatusOK ||
		!strings.Contains(nsRec.Body.String(), `id="us_east__budget"`) ||
		strings.Contains(nsRec.Body.String(), `id="eu_west__budget"`) {
		t.Fatalf("namespace isolation failed: %d %s", nsRec.Code, nsRec.Body.String())
	}

	// 6. Restart survival: fresh App using same repo still renders committed incident & audit history.
	a2, err := console.BuildApp(console.Config{DevMode: false, AllowDemoAuth: true, Store: repo, PageSize: 5})
	if err != nil {
		t.Fatalf("BuildApp restart: %v", err)
	}
	defer a2.Close()

	restartRec := httptest.NewRecorder()
	a2.Handler().ServeHTTP(restartRec, httptest.NewRequest(http.MethodGet, "/", nil))
	if restartRec.Code != http.StatusOK ||
		!strings.Contains(restartRec.Body.String(), "resolved") ||
		!strings.Contains(restartRec.Body.String(), "incident.resolved") {
		t.Fatalf("committed state did not survive app restart: %d", restartRec.Code)
	}
}

// largeFakeRepo simulates >5,000 incidents to verify pagination beyond page 1,000.
type largeFakeRepo struct {
	total int
}

func (r *largeFakeRepo) Init(context.Context) error { return nil }
func (r *largeFakeRepo) Close() error               { return nil }
func (r *largeFakeRepo) List(_ context.Context, filter store.ListFilter) (store.IncidentPage, error) {
	f := filter.Normalize()
	totalPages := (r.total + f.PageSize - 1) / f.PageSize
	page := f.Page
	if page > totalPages {
		page = totalPages
	}
	startIdx := (page-1)*f.PageSize + 1
	endIdx := min(startIdx+f.PageSize-1, r.total)
	items := make([]store.Incident, 0, endIdx-startIdx+1)
	for i := startIdx; i <= endIdx; i++ {
		items = append(items, store.Incident{
			ID:       fmt.Sprintf("INC-%05d", i),
			Title:    fmt.Sprintf("Incident #%d", i),
			Region:   "us-east",
			Severity: "SEV-2",
			Status:   "open",
			Owner:    "unassigned",
		})
	}
	return store.IncidentPage{
		Items:      items,
		Total:      r.total,
		Page:       page,
		PageSize:   f.PageSize,
		TotalPages: totalPages,
		HasPrev:    page > 1,
		HasNext:    page < totalPages,
		PrevPage:   max(1, page-1),
		NextPage:   min(totalPages, page+1),
	}, nil
}
func (r *largeFakeRepo) UpdateStatusWithAudit(context.Context, string, string, string, string, string) (store.Incident, store.AuditRecord, error) {
	return store.Incident{}, store.AuditRecord{}, store.ErrNotFound
}
func (r *largeFakeRepo) ListAudit(context.Context, int) ([]store.AuditRecord, error) { return nil, nil }

func TestIncidentConsolePaginationBeyondPage1000(t *testing.T) {
	a, err := console.BuildApp(console.Config{AllowDemoAuth: true, Store: &largeFakeRepo{total: 5012}, PageSize: 5})
	if err != nil {
		t.Fatalf("BuildApp: %v", err)
	}
	defer a.Close()

	h := a.Handler()
	initRec := httptest.NewRecorder()
	h.ServeHTTP(initRec, httptest.NewRequest(http.MethodGet, "/", nil))
	if initRec.Code != http.StatusOK || !strings.Contains(initRec.Body.String(), "Page 1 of 1003") {
		t.Fatalf("expected Page 1 of 1003, got %d", initRec.Code)
	}
	cookie := initRec.Result().Cookies()[0]

	// Navigate to page 1001 (records 5001..5005) — must succeed (200), not 422!
	req := httptest.NewRequest(http.MethodPost, "/_pulse/input/page", strings.NewReader("page=1001"))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("HX-Request", "true")
	req.AddCookie(cookie)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK ||
		!strings.Contains(rec.Body.String(), "INC-05001") ||
		!strings.Contains(rec.Body.String(), "Page 1001 of 1003") {
		t.Fatalf("expected page 1001 with INC-05001, got %d: %s", rec.Code, rec.Body.String())
	}
}

type flakyRepo struct {
	store.Repository
	failReads atomic.Bool
}

func (f *flakyRepo) List(ctx context.Context, filter store.ListFilter) (store.IncidentPage, error) {
	if f.failReads.Load() {
		return store.IncidentPage{}, errors.New("temporary database outage")
	}
	return f.Repository.List(ctx, filter)
}

func (f *flakyRepo) ListAudit(ctx context.Context, limit int) ([]store.AuditRecord, error) {
	if f.failReads.Load() {
		return nil, errors.New("temporary database outage")
	}
	return f.Repository.ListAudit(ctx, limit)
}

func TestTwoSessionsReloadRefreshAndRetry(t *testing.T) {
	repo := &flakyRepo{Repository: store.NewMemoryStore()}
	a, err := console.BuildApp(console.Config{AllowDemoAuth: true, Store: repo, PageSize: 5})
	if err != nil {
		t.Fatalf("BuildApp: %v", err)
	}
	defer a.Close()

	h := a.Handler()

	// Warm Session A and Session B simultaneously.
	recA0 := httptest.NewRecorder()
	h.ServeHTTP(recA0, httptest.NewRequest(http.MethodGet, "/", nil))
	cookieA := recA0.Result().Cookies()[0]

	recB0 := httptest.NewRecorder()
	h.ServeHTTP(recB0, httptest.NewRequest(http.MethodGet, "/", nil))
	cookieB := recB0.Result().Cookies()[0]

	// Session B filters to SEV-1 (must be preserved across refresh!).
	sevReq := httptest.NewRequest(http.MethodPost, "/_pulse/input/severity", strings.NewReader("severity=SEV-1"))
	sevReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	sevReq.Header.Set("HX-Request", "true")
	sevReq.AddCookie(cookieB)
	h.ServeHTTP(httptest.NewRecorder(), sevReq)

	// Session A acknowledges INC-101.
	ackReq := httptest.NewRequest(http.MethodPost, "/_pulse/action/ack_incident", strings.NewReader("id=INC-101"))
	ackReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	ackReq.Header.Set("HX-Request", "true")
	ackReq.Header.Set("X-Pulse-Role", "operator")
	ackReq.AddCookie(cookieA)
	ackRec := httptest.NewRecorder()
	h.ServeHTTP(ackRec, ackReq)
	if ackRec.Code != http.StatusOK {
		t.Fatalf("Session A ack failed: %d", ackRec.Code)
	}

	// 1. Session B clicks Refresh -> sees updated status/owner/audit AND keeps SEV-1 filter (INC-102 absent).
	refReq := httptest.NewRequest(http.MethodPost, "/_pulse/action/refresh_incidents", nil)
	refReq.Header.Set("HX-Request", "true")
	refReq.AddCookie(cookieB)
	refRec := httptest.NewRecorder()
	h.ServeHTTP(refRec, refReq)
	bodyRef := refRec.Body.String()
	if refRec.Code != http.StatusOK ||
		!strings.Contains(bodyRef, "acked") ||
		!strings.Contains(bodyRef, "Harrison (operator)") ||
		!strings.Contains(bodyRef, "incident.acked") ||
		strings.Contains(bodyRef, "INC-102") {
		t.Fatalf("Session B Refresh failed to show fresh filtered state:\n%s", bodyRef)
	}

	// 2. Session C warms up before an update, then reloads GET / -> sees fresh state without stale cache!
	recC0 := httptest.NewRecorder()
	h.ServeHTTP(recC0, httptest.NewRequest(http.MethodGet, "/", nil))
	cookieC := recC0.Result().Cookies()[0]

	resReq := httptest.NewRequest(http.MethodPost, "/_pulse/action/resolve_incident", strings.NewReader("id=INC-101"))
	resReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resReq.Header.Set("HX-Request", "true")
	resReq.Header.Set("X-Pulse-Role", "admin")
	resReq.AddCookie(cookieA)
	h.ServeHTTP(httptest.NewRecorder(), resReq)

	reloadReq := httptest.NewRequest(http.MethodGet, "/", nil)
	reloadReq.AddCookie(cookieC)
	reloadRec := httptest.NewRecorder()
	h.ServeHTTP(reloadRec, reloadReq)
	if reloadRec.Code != http.StatusOK ||
		!strings.Contains(reloadRec.Body.String(), "resolved") ||
		!strings.Contains(reloadRec.Body.String(), "incident.resolved") {
		t.Fatalf("Session C GET / reload returned stale cached data:\n%s", reloadRec.Body.String())
	}

	// 3. Simulated read failure shows inline Retry button; Retry recovers cleanly.
	repo.failReads.Store(true)
	failRef := httptest.NewRequest(http.MethodPost, "/_pulse/action/refresh_incidents", nil)
	failRef.Header.Set("HX-Request", "true")
	failRef.AddCookie(cookieB)
	failRec := httptest.NewRecorder()
	h.ServeHTTP(failRec, failRef)
	if failRec.Code != http.StatusOK || !strings.Contains(failRec.Body.String(), "temporary database outage") || !strings.Contains(failRec.Body.String(), "Retry") {
		t.Fatalf("expected inline error + Retry on read failure, got %d: %s", failRec.Code, failRec.Body.String())
	}

	repo.failReads.Store(false)
	retryRef := httptest.NewRequest(http.MethodPost, "/_pulse/action/refresh_incidents", nil)
	retryRef.Header.Set("HX-Request", "true")
	retryRef.AddCookie(cookieB)
	retryRec := httptest.NewRecorder()
	h.ServeHTTP(retryRec, retryRef)
	if retryRec.Code != http.StatusOK || !strings.Contains(retryRec.Body.String(), "INC-101") || !strings.Contains(retryRec.Body.String(), "incident.resolved") {
		t.Fatalf("Retry failed to recover: %d %s", retryRec.Code, retryRec.Body.String())
	}
}

func TestCrossSessionAuthenticatedRefreshKeepsFilterRetriesAndSurvivesRestart(t *testing.T) {
	repo := &flakyRepo{Repository: store.NewMemoryStore()}
	sessDir := t.TempDir()
	secret := []byte("0123456789abcdef0123456789abcdef")

	auth := func(r *http.Request) (*app.Principal, error) {
		user := strings.TrimSpace(r.Header.Get("X-Test-User"))
		if user == "" {
			return nil, nil
		}
		role := strings.TrimSpace(r.Header.Get("X-Test-Role"))
		if role == "" {
			role = "viewer"
		}
		return &app.Principal{ID: user, Name: user, Roles: []string{role}}, nil
	}

	build := func() *app.App {
		t.Helper()
		fs, err := session.NewFileStore(sessDir)
		if err != nil {
			t.Fatalf("NewFileStore: %v", err)
		}
		a, err := console.BuildApp(console.Config{
			AllowDemoAuth: false,
			Store:         repo,
			PageSize:      5,
			SessionStore:  fs,
			CookieCodec:   session.NewCookieCodec(secret),
			Authenticator: auth,
		})
		if err != nil {
			t.Fatalf("BuildApp: %v", err)
		}
		return a
	}

	app1 := build()
	h1 := app1.Handler()

	// Operator A (alice) and Operator B (bob) sign in separately.
	reqA0 := httptest.NewRequest(http.MethodGet, "/", nil)
	reqA0.Header.Set("X-Test-User", "alice@corp.example")
	reqA0.Header.Set("X-Test-Role", "operator")
	recA0 := httptest.NewRecorder()
	h1.ServeHTTP(recA0, reqA0)
	if recA0.Code != http.StatusOK {
		t.Fatalf("Operator A initial GET /: %d", recA0.Code)
	}
	cookieA := recA0.Result().Cookies()[0]

	reqB0 := httptest.NewRequest(http.MethodGet, "/", nil)
	reqB0.Header.Set("X-Test-User", "bob@corp.example")
	reqB0.Header.Set("X-Test-Role", "viewer")
	recB0 := httptest.NewRecorder()
	h1.ServeHTTP(recB0, reqB0)
	if recB0.Code != http.StatusOK {
		t.Fatalf("Operator B initial GET /: %d", recB0.Code)
	}
	cookieB := recB0.Result().Cookies()[0]

	// Operator B selects SEV-1 filter.
	sevReq := httptest.NewRequest(http.MethodPost, "/_pulse/input/severity", strings.NewReader("severity=SEV-1"))
	sevReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	sevReq.Header.Set("HX-Request", "true")
	sevReq.Header.Set("X-Test-User", "bob@corp.example")
	sevReq.Header.Set("X-Test-Role", "viewer")
	sevReq.AddCookie(cookieB)
	h1.ServeHTTP(httptest.NewRecorder(), sevReq)

	// Operator A acknowledges INC-101.
	ackReq := httptest.NewRequest(http.MethodPost, "/_pulse/action/ack_incident", strings.NewReader("id=INC-101"))
	ackReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	ackReq.Header.Set("HX-Request", "true")
	ackReq.Header.Set("X-Test-User", "alice@corp.example")
	ackReq.Header.Set("X-Test-Role", "operator")
	ackReq.AddCookie(cookieA)
	ackRec := httptest.NewRecorder()
	h1.ServeHTTP(ackRec, ackReq)
	if ackRec.Code != http.StatusOK {
		t.Fatalf("Operator A ack failed: %d %s", ackRec.Code, ackRec.Body.String())
	}

	// Operator B clicks Refresh without signing in again -> sees alice's owner/status/audit
	// AND keeps the SEV-1 filter (INC-102 is SEV-2 and must stay filtered out).
	refReq := httptest.NewRequest(http.MethodPost, "/_pulse/action/refresh_incidents", nil)
	refReq.Header.Set("HX-Request", "true")
	refReq.Header.Set("X-Test-User", "bob@corp.example")
	refReq.Header.Set("X-Test-Role", "viewer")
	refReq.AddCookie(cookieB)
	refRec := httptest.NewRecorder()
	h1.ServeHTTP(refRec, refReq)
	body := refRec.Body.String()
	if refRec.Code != http.StatusOK ||
		!strings.Contains(body, "acked") ||
		!strings.Contains(body, "alice@corp.example") ||
		!strings.Contains(body, "incident.acked") ||
		!strings.Contains(body, "Synced ") ||
		strings.Contains(body, "INC-102") {
		t.Fatalf("Operator B Refresh failed:\nstatus=%d\n%s", refRec.Code, body)
	}

	// Simulated read outage -> Refresh renders Retry button; Retry recovers cleanly with filter intact.
	repo.failReads.Store(true)
	failReq := httptest.NewRequest(http.MethodPost, "/_pulse/action/refresh_incidents", nil)
	failReq.Header.Set("HX-Request", "true")
	failReq.Header.Set("X-Test-User", "bob@corp.example")
	failReq.Header.Set("X-Test-Role", "viewer")
	failReq.AddCookie(cookieB)
	failRec := httptest.NewRecorder()
	h1.ServeHTTP(failRec, failReq)
	if failRec.Code != http.StatusOK || !strings.Contains(failRec.Body.String(), "Retry") {
		t.Fatalf("expected Retry button on read failure, got %d %s", failRec.Code, failRec.Body.String())
	}

	repo.failReads.Store(false)
	retryReq := httptest.NewRequest(http.MethodPost, "/_pulse/action/refresh_incidents", nil)
	retryReq.Header.Set("HX-Request", "true")
	retryReq.Header.Set("X-Test-User", "bob@corp.example")
	retryReq.Header.Set("X-Test-Role", "viewer")
	retryReq.AddCookie(cookieB)
	retryRec := httptest.NewRecorder()
	h1.ServeHTTP(retryRec, retryReq)
	if retryRec.Code != http.StatusOK || !strings.Contains(retryRec.Body.String(), "alice@corp.example") || strings.Contains(retryRec.Body.String(), "INC-102") {
		t.Fatalf("Retry failed to recover filtered state: %d %s", retryRec.Code, retryRec.Body.String())
	}

	// App restart: both Operator A and Operator B still see committed record & Operator B keeps SEV-1 filter!
	if err := app1.Close(); err != nil {
		t.Fatalf("Close app1: %v", err)
	}
	app2 := build()
	defer app2.Close()
	h2 := app2.Handler()

	for _, tc := range []struct {
		user       string
		role       string
		cookie     *http.Cookie
		expectFilt bool
	}{
		{"alice@corp.example", "operator", cookieA, false},
		{"bob@corp.example", "viewer", cookieB, true},
	} {
		req := httptest.NewRequest(http.MethodGet, "/", nil)
		req.Header.Set("X-Test-User", tc.user)
		req.Header.Set("X-Test-Role", tc.role)
		req.AddCookie(tc.cookie)
		rec := httptest.NewRecorder()
		h2.ServeHTTP(rec, req)
		b := rec.Body.String()
		if rec.Code != http.StatusOK || !strings.Contains(b, "acked") || !strings.Contains(b, "alice@corp.example") || !strings.Contains(b, "incident.acked") {
			t.Fatalf("user %s missed committed record after restart: status=%d", tc.user, rec.Code)
		}
		if tc.expectFilt && strings.Contains(b, "INC-102") {
			t.Fatalf("Operator B lost SEV-1 filter across app restart")
		}
	}
}

func TestDemoConsoleLoopbackBindingGuard(t *testing.T) {
	for _, okAddr := range []string{"127.0.0.1:8083", "localhost:8083", "[::1]:8083"} {
		if err := validateDemoListenAddr(okAddr, false); err != nil {
			t.Fatalf("expected loopback addr %q to be allowed, got %v", okAddr, err)
		}
	}
	for _, badAddr := range []string{":8083", "0.0.0.0:8083", "192.168.1.10:8083"} {
		if err := validateDemoListenAddr(badAddr, false); err == nil {
			t.Fatalf("expected non-loopback demo addr %q to be rejected by default", badAddr)
		}
		if err := validateDemoListenAddr(badAddr, true); err != nil {
			t.Fatalf("expected explicit opt-in to allow %q, got %v", badAddr, err)
		}
	}
}
