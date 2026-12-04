package htmx_test

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/MegacoderKim/pulse/htmx"
)

func TestHTMXRequestAndRedirect(t *testing.T) {
	// HTMX request -> HX-Redirect + 204
	req := httptest.NewRequest(http.MethodPost, "/save", nil)
	req.Header.Set("HX-Request", "true")
	req.Header.Set("HX-Current-URL", "http://localhost:8080/dashboard")
	if !htmx.IsHTMX(req) {
		t.Fatalf("expected IsHTMX=true")
	}
	if htmx.CurrentURL(req) != "http://localhost:8080/dashboard" {
		t.Fatalf("unexpected CurrentURL: %q", htmx.CurrentURL(req))
	}

	rec := httptest.NewRecorder()
	htmx.Redirect(rec, req, "/next", http.StatusSeeOther)
	if rec.Code != http.StatusNoContent || rec.Header().Get("HX-Redirect") != "/next" {
		t.Fatalf("expected 204 + HX-Redirect, got %d header=%q", rec.Code, rec.Header().Get("HX-Redirect"))
	}

	// Plain HTTP request -> standard 303 redirect
	reqPlain := httptest.NewRequest(http.MethodPost, "/save", nil)
	recPlain := httptest.NewRecorder()
	htmx.Redirect(recPlain, reqPlain, "/next", http.StatusSeeOther)
	if recPlain.Code != http.StatusSeeOther || recPlain.Header().Get("Location") != "/next" {
		t.Fatalf("expected 303 + Location, got %d header=%q", recPlain.Code, recPlain.Header().Get("Location"))
	}
}

func TestValidationErrorAndWrapOOB(t *testing.T) {
	rec := httptest.NewRecorder()
	htmx.WriteValidationError(rec, []byte(`<p class="error">Invalid rate</p>`))
	if rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("expected 422, got %d", rec.Code)
	}
	if !strings.Contains(rec.Header().Get("Content-Type"), "text/html") {
		t.Fatalf("expected text/html content type, got %q", rec.Header().Get("Content-Type"))
	}

	oob := htmx.WrapOOB("section", "kpi-cards", "innerHTML", "<p>42</p>")
	want := `<section id="kpi-cards" hx-swap-oob="innerHTML"><p>42</p></section>`
	if oob != want {
		t.Fatalf("WrapOOB = %q, want %q", oob, want)
	}
}

func TestHTMXAllRequestAndResponseHelpers(t *testing.T) {
	req := httptest.NewRequest(http.MethodPost, "/action", nil)
	req.Header.Set("HX-Request", "true")
	req.Header.Set("HX-Boosted", "true")
	req.Header.Set("HX-Current-URL", "http://localhost:8080/items")
	req.Header.Set("HX-Target", "results")
	req.Header.Set("HX-Trigger", "search-btn")
	req.Header.Set("HX-Trigger-Name", "query")

	if !htmx.IsHTMX(req) || !htmx.IsBoosted(req) {
		t.Fatalf("expected IsHTMX and IsBoosted true")
	}
	if htmx.Target(req) != "results" || htmx.TriggerID(req) != "search-btn" || htmx.TriggerName(req) != "query" {
		t.Fatalf("unexpected header reads: target=%q trigger=%q name=%q", htmx.Target(req), htmx.TriggerID(req), htmx.TriggerName(req))
	}

	// Non-3xx fallback status defaults to 303 See Other.
	plainReq := httptest.NewRequest(http.MethodPost, "/go", nil)
	rec := httptest.NewRecorder()
	htmx.Redirect(rec, plainReq, "/done", 200)
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/done" {
		t.Fatalf("expected 303 fallback, got %d loc=%q", rec.Code, rec.Header().Get("Location"))
	}

	// All response header setters.
	rec2 := httptest.NewRecorder()
	htmx.Refresh(rec2)
	htmx.PushURL(rec2, "/pushed")
	htmx.ReplaceURL(rec2, "/replaced")
	htmx.Retarget(rec2, "#other")
	htmx.Reswap(rec2, "outerHTML")
	htmx.Trigger(rec2, "item:saved")
	htmx.NoContent(rec2)

	if rec2.Code != http.StatusNoContent {
		t.Fatalf("expected 204, got %d", rec2.Code)
	}
	wantHeaders := map[string]string{
		"HX-Refresh":     "true",
		"HX-Push-Url":    "/pushed",
		"HX-Replace-Url": "/replaced",
		"HX-Retarget":    "#other",
		"HX-Reswap":      "outerHTML",
		"HX-Trigger":     "item:saved",
	}
	for k, want := range wantHeaders {
		if got := rec2.Header().Get(k); got != want {
			t.Fatalf("header %s = %q, want %q", k, got, want)
		}
	}

	// TriggerJSON valid & invalid payloads.
	rec3 := httptest.NewRecorder()
	if err := htmx.TriggerJSON(rec3, map[string]any{"pulse:updated": map[string]int{"epoch": 3}}); err != nil {
		t.Fatalf("TriggerJSON valid: %v", err)
	}
	if !strings.Contains(rec3.Header().Get("HX-Trigger"), `"epoch":3`) {
		t.Fatalf("unexpected HX-Trigger JSON: %q", rec3.Header().Get("HX-Trigger"))
	}
	if err := htmx.TriggerJSON(rec3, map[string]any{"bad": make(chan int)}); err == nil {
		t.Fatalf("expected TriggerJSON error on unmarshalable channel")
	}

	// WrapOOB defaults for empty tag and strategy.
	got := htmx.WrapOOB("", "panel", "", "<b>ok</b>")
	want := `<div id="panel" hx-swap-oob="innerHTML"><b>ok</b></div>`
	if got != want {
		t.Fatalf("WrapOOB defaults = %q, want %q", got, want)
	}
}

func TestSafeRedirectOpenRedirectDefense(t *testing.T) {
	safe := []string{"/", "/dashboard", "/pricing/?seats=25&tier=pro", "/items/42#details"}
	for _, u := range safe {
		if !htmx.IsSafeRedirectURL(u) {
			t.Fatalf("expected %q to be safe", u)
		}
	}

	unsafe := []string{
		"",
		"//evil.example/phish",
		`/\evil.example`,
		"https://evil.example",
		"http://evil.example",
		"javascript:alert(1)",
		"/ok\r\nSet-Cookie: pwn=1",
		"relative/no-slash",
	}
	for _, u := range unsafe {
		if htmx.IsSafeRedirectURL(u) {
			t.Fatalf("expected %q to be REJECTED as unsafe", u)
		}
		req := httptest.NewRequest(http.MethodPost, "/login", nil)
		req.Header.Set("HX-Request", "true")
		rec := httptest.NewRecorder()
		htmx.SafeRedirect(rec, req, u, "/safe-home", http.StatusSeeOther)
		if got := rec.Header().Get("HX-Redirect"); got != "/safe-home" {
			t.Fatalf("SafeRedirect(%q) = %q, want /safe-home", u, got)
		}
	}
}

func TestWrapOOBEscapesHTMLAttributesAndSanitizesTag(t *testing.T) {
	// Ordinary punctuation and attribute-breakout payloads must stay encoded inside a single attribute.
	got := htmx.WrapOOB("div", `field" hx-on:click="alert(1)'<&>`, `innerHTML" data-evil="1`, `<p>err</p>`)
	want := `<div id="field&#34; hx-on:click=&#34;alert(1)&#39;&lt;&amp;&gt;" hx-swap-oob="innerHTML&#34; data-evil=&#34;1"><p>err</p></div>`
	if got != want {
		t.Fatalf("WrapOOB escaping mismatch:\ngot:  %s\nwant: %s", got, want)
	}
	if strings.Contains(got, `\"`) {
		t.Fatalf("WrapOOB must not use Go backslash quoting in HTML attributes: %s", got)
	}

	// Invalid tag names must fall back safely to div.
	for _, badTag := range []string{"div onclick=alert(1)", "<script>", "123", "span/evil"} {
		oob := htmx.WrapOOB(badTag, "panel", "innerHTML", "ok")
		if !strings.HasPrefix(oob, `<div id="panel"`) || !strings.HasSuffix(oob, `</div>`) {
			t.Fatalf("WrapOOB(%q, ...) did not fall back to div: %s", badTag, oob)
		}
	}
}
