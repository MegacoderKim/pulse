package demo

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/MegacoderKim/pulse/examples/internal/demokit"
)

func TestExpenseApprovalsSubmitRBACAndCSVExport(t *testing.T) {
	inst, err := Build(demokit.Options{BasePath: "/demos/expense-approvals", DevMode: true})
	if err != nil {
		t.Fatalf("Build failed: %v", err)
	}
	defer func() { _ = inst.Shutdown() }()

	h := demokit.MountHandler("/demos/expense-approvals", inst.HTTPHandler())

	// 1. GET page as default Manager.
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/demos/expense-approvals/", nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "KubeCon Flight") {
		t.Fatalf("GET returned %d", rec.Code)
	}
	sidCookie := rec.Result().Cookies()[0]

	// 2. Employee role is rejected with HTTP 403 when trying to approve EXP-1001.
	empForm := url.Values{"id": {"EXP-1001"}, "decision": {"approved"}}
	empReq := httptest.NewRequest(http.MethodPost, "/demos/expense-approvals/_pulse/action/review_expense", strings.NewReader(empForm.Encode()))
	empReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	empReq.Header.Set("HX-Request", "true")
	empReq.AddCookie(sidCookie)
	empReq.AddCookie(&http.Cookie{Name: "pulse_exp_role", Value: "employee"})
	empRec := httptest.NewRecorder()
	h.ServeHTTP(empRec, empReq)
	if empRec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for employee trying to approve expense, got %d", empRec.Code)
	}

	// 3. Manager role approves EXP-1001 cleanly.
	mgrReq := httptest.NewRequest(http.MethodPost, "/demos/expense-approvals/_pulse/action/review_expense", strings.NewReader(empForm.Encode()))
	mgrReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	mgrReq.Header.Set("HX-Request", "true")
	mgrReq.AddCookie(sidCookie)
	mgrRec := httptest.NewRecorder()
	h.ServeHTTP(mgrRec, mgrReq)
	if mgrRec.Code != http.StatusOK || !strings.Contains(mgrRec.Body.String(), "EXP-1001 marked approved") {
		t.Fatalf("manager approval failed: %d:\n%s", mgrRec.Code, mgrRec.Body.String())
	}

	// 4. CSV export contains headers and approved record.
	csvRec := httptest.NewRecorder()
	h.ServeHTTP(csvRec, httptest.NewRequest(http.MethodGet, "/demos/expense-approvals/export.csv", nil))
	if csvRec.Code != http.StatusOK || !strings.Contains(csvRec.Body.String(), "EXP-1001") || !strings.Contains(csvRec.Header().Get("Content-Type"), "text/csv") {
		t.Fatalf("CSV export failed: %d %q", csvRec.Code, csvRec.Header().Get("Content-Type"))
	}
}
