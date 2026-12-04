package demo

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/MegacoderKim/pulse/examples/internal/demokit"
)

func TestHTTPWebhookConnectorRetryErrorAndHMAC(t *testing.T) {
	inst, err := Build(demokit.Options{BasePath: "/demos/http-webhook-connector", DevMode: true})
	if err != nil {
		t.Fatalf("Build failed: %v", err)
	}
	defer func() { _ = inst.Shutdown() }()

	// 1. Flaky upstream succeeds automatically on retry (attempt 2).
	ts, err := inst.App.NewTestSession(context.Background())
	if err != nil {
		t.Fatalf("NewTestSession: %v", err)
	}
	res, err := ts.SetInput(context.Background(), "upstream_mode", "flaky")
	if err != nil {
		t.Fatalf("SetInput flaky: %v", err)
	}
	if !strings.Contains(res.Fragments["deployments_panel"], "checkout-api") || !strings.Contains(res.Fragments["deployments_panel"], "<strong>2</strong> attempt(s)") {
		t.Fatalf("expected flaky upstream to recover on attempt 2, got:\n%s", res.Fragments["deployments_panel"])
	}

	// 2. Down upstream renders graceful error boundary + Retry button.
	resDown, err := ts.SetInput(context.Background(), "upstream_mode", "down")
	if err != nil {
		t.Fatalf("SetInput down: %v", err)
	}
	if !strings.Contains(resDown.Fragments["deployments_panel"], "Upstream Connector Error") {
		t.Fatalf("expected error boundary when upstream is down, got:\n%s", resDown.Fragments["deployments_panel"])
	}

	// 3. Valid vs tampered HMAC webhooks.
	h := demokit.MountHandler("/demos/http-webhook-connector", inst.HTTPHandler())
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/demos/http-webhook-connector/", nil))
	cookie := rec.Result().Cookies()[0]

	goodForm := url.Values{"tamper": {"0"}}
	reqGood := httptest.NewRequest(http.MethodPost, "/demos/http-webhook-connector/_pulse/action/send_webhook", strings.NewReader(goodForm.Encode()))
	reqGood.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	reqGood.Header.Set("HX-Request", "true")
	reqGood.AddCookie(cookie)
	goodRec := httptest.NewRecorder()
	h.ServeHTTP(goodRec, reqGood)
	if goodRec.Code != http.StatusOK || !strings.Contains(goodRec.Body.String(), "202 Verified") {
		t.Fatalf("expected 202 Verified webhook, got %d:\n%s", goodRec.Code, goodRec.Body.String())
	}

	badForm := url.Values{"tamper": {"1"}}
	reqBad := httptest.NewRequest(http.MethodPost, "/demos/http-webhook-connector/_pulse/action/send_webhook", strings.NewReader(badForm.Encode()))
	reqBad.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	reqBad.Header.Set("HX-Request", "true")
	reqBad.AddCookie(cookie)
	badRec := httptest.NewRecorder()
	h.ServeHTTP(badRec, reqBad)
	if badRec.Code != http.StatusOK || !strings.Contains(badRec.Body.String(), "401 Bad HMAC") {
		t.Fatalf("expected 401 Bad HMAC rejection, got %d:\n%s", badRec.Code, badRec.Body.String())
	}
}
