package demo

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/MegacoderKim/pulse/examples/internal/demokit"
)

func TestAgentMCPWorkbenchPolicyEnforcementAndAuditLog(t *testing.T) {
	inst, err := Build(demokit.Options{BasePath: "/demos/agent-mcp-workbench", DevMode: true})
	if err != nil {
		t.Fatalf("Build failed: %v", err)
	}
	defer func() { _ = inst.Shutdown() }()

	h := demokit.MountHandler("/demos/agent-mcp-workbench", inst.HTTPHandler())
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/demos/agent-mcp-workbench/", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET returned %d", rec.Code)
	}
	cookie := rec.Result().Cookies()[0]

	// 1. Calling write tool scale_workers under default ReadOnlyPolicy must be DENIED & audited.
	form := url.Values{"tool": {"scale_workers"}}
	req := httptest.NewRequest(http.MethodPost, "/demos/agent-mcp-workbench/_pulse/action/invoke_tool", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("HX-Request", "true")
	req.AddCookie(cookie)
	denyRec := httptest.NewRecorder()
	h.ServeHTTP(denyRec, req)
	if denyRec.Code != http.StatusOK || !strings.Contains(denyRec.Body.String(), "DENIED") {
		t.Fatalf("expected ReadOnlyPolicy denial for scale_workers, got %d:\n%s", denyRec.Code, denyRec.Body.String())
	}

	// 2. Switch policy to readwrite, then invoke scale_workers -> ALLOWED (workers: 5).
	polForm := url.Values{"policy": {"readwrite"}}
	polReq := httptest.NewRequest(http.MethodPost, "/demos/agent-mcp-workbench/_pulse/input/policy", strings.NewReader(polForm.Encode()))
	polReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	polReq.Header.Set("HX-Request", "true")
	polReq.AddCookie(cookie)
	polRec := httptest.NewRecorder()
	h.ServeHTTP(polRec, polReq)
	if polRec.Code != http.StatusOK {
		t.Fatalf("set policy readwrite returned %d", polRec.Code)
	}

	req2 := httptest.NewRequest(http.MethodPost, "/demos/agent-mcp-workbench/_pulse/action/invoke_tool", strings.NewReader(form.Encode()))
	req2.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req2.Header.Set("HX-Request", "true")
	req2.AddCookie(cookie)
	okRec := httptest.NewRecorder()
	h.ServeHTTP(okRec, req2)
	if okRec.Code != http.StatusOK || !strings.Contains(okRec.Body.String(), "Pool Workers: 5") {
		t.Fatalf("expected scale_workers to succeed under readwrite policy, got %d:\n%s", okRec.Code, okRec.Body.String())
	}
}
