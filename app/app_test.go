package app_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"

	"github.com/MegacoderKim/pulse/app"
	"github.com/MegacoderKim/pulse/reactive"
	"github.com/MegacoderKim/pulse/render"
	"github.com/MegacoderKim/pulse/telemetry"
)

var (
	testRate    = app.FloatInput("rate", "Growth Rate", 2.0, app.FloatRange(0, 10))
	testHorizon = app.IntInput("horizon", "Horizon", 10, app.IntRange(1, 50))
)

type testModule struct {
	projEvals int
	mu        sync.Mutex
}

func (m *testModule) Name() string { return "demo" }

func (m *testModule) Mount(a *app.App) error {
	a.RegisterInputs(testRate, testHorizon)
	a.OnSession(func(rt *app.Runtime) {
		rate := app.Bind(rt, testRate)
		horizon := app.Bind(rt, testHorizon)

		shared := reactive.NewComputed(rt.Graph, "shared_score", func(r *reactive.ReadCtx) (float64, error) {
			m.mu.Lock()
			m.projEvals++
			m.mu.Unlock()
			return rate.Get(r) * float64(horizon.Get(r)), nil
		})
		rt.Graph.Link("rate", "shared_score")
		rt.Graph.Link("horizon", "shared_score")

		// Depends on shared (rate + horizon)
		rt.Output("summary", "summary", func(r *reactive.ReadCtx) (any, error) {
			return shared.Get(r)
		}, app.WithDeps("shared_score"))
		// Depends ONLY on rate -> should NOT re-render when only horizon changes!
		rt.Output("rate_badge", "rate_badge", func(r *reactive.ReadCtx) (any, error) {
			return rate.Get(r), nil
		}, app.WithInputDeps(testRate))
	})
	return nil
}

func newTestApp(t *testing.T) (*app.App, *testModule) {
	t.Helper()
	fsys := fstest.MapFS{
		"base.tmpl": &fstest.MapFile{
			Data: []byte(`{{define "base"}}<html><body>{{template "content" .}}</body></html>{{end}}`),
		},
		"partials/fragments.tmpl": &fstest.MapFile{
			Data: []byte(`{{define "summary"}}<p>Score={{fmtFloat 1 .}}</p>{{end}}{{define "rate_badge"}}<span>Rate={{fmtFloat 1 .}}</span>{{end}}`),
		},
		"pages/index.tmpl": &fstest.MapFile{
			Data: []byte(`{{define "content"}}<div id="summary">{{template "summary" .Outputs.summary}}</div><div id="rate_badge">{{template "rate_badge" .Outputs.rate_badge}}</div>{{end}}`),
		},
	}
	renderer, err := render.NewTemplateRenderer(render.Config{FS: fsys})
	if err != nil {
		t.Fatalf("NewTemplateRenderer: %v", err)
	}
	a := app.New(app.Config{
		Name:           "TestPulse",
		Renderer:       renderer,
		EnableManifest: true,
		Logger:         slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	mod := &testModule{}
	if err := a.Mount(mod); err != nil {
		t.Fatalf("Mount: %v", err)
	}
	t.Cleanup(func() { _ = a.Close() })
	return a, mod
}

func TestSelectiveOOBInvalidationAndValidation(t *testing.T) {
	a, _ := newTestApp(t)
	handler := a.Handler()

	// 1. Initial GET creates session cookie and renders full page.
	getRec := httptest.NewRecorder()
	getReq := httptest.NewRequest(http.MethodGet, "/", nil)
	handler.ServeHTTP(getRec, getReq)
	if getRec.Code != http.StatusOK {
		t.Fatalf("GET / status = %d", getRec.Code)
	}
	if !strings.Contains(getRec.Body.String(), "Score=20.0") {
		t.Fatalf("expected initial Score=20.0, got %s", getRec.Body.String())
	}
	cookies := getRec.Result().Cookies()
	if len(cookies) == 0 {
		t.Fatalf("expected signed session cookie")
	}

	// 2. Updating ONLY horizon should invalidate summary, NOT rate_badge!
	form := url.Values{"horizon": {"25"}}
	postReq := httptest.NewRequest(http.MethodPost, "/_pulse/input/horizon", strings.NewReader(form.Encode()))
	postReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	postReq.Header.Set("HX-Request", "true")
	postReq.AddCookie(cookies[0])

	postRec := httptest.NewRecorder()
	handler.ServeHTTP(postRec, postReq)
	if postRec.Code != http.StatusOK {
		t.Fatalf("POST horizon status = %d body=%s", postRec.Code, postRec.Body.String())
	}
	body := postRec.Body.String()
	if !strings.Contains(body, `id="summary" hx-swap-oob="innerHTML"`) || !strings.Contains(body, "Score=50.0") {
		t.Fatalf("expected OOB summary update to 50.0, got: %s", body)
	}
	if strings.Contains(body, `id="rate_badge"`) {
		t.Fatalf("rate_badge should NOT have been re-rendered when only horizon changed: %s", body)
	}

	// 3. Invalid input returns HTTP 422 with inline field error OOB fragment.
	badForm := url.Values{"rate": {"999"}}
	badReq := httptest.NewRequest(http.MethodPost, "/_pulse/input/rate", strings.NewReader(badForm.Encode()))
	badReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	badReq.Header.Set("HX-Request", "true")
	badReq.AddCookie(cookies[0])

	badRec := httptest.NewRecorder()
	handler.ServeHTTP(badRec, badReq)
	if badRec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("expected 422 on out-of-range rate, got %d", badRec.Code)
	}
	if !strings.Contains(badRec.Body.String(), `id="error-rate"`) {
		t.Fatalf("expected error-rate OOB fragment, got: %s", badRec.Body.String())
	}
}

func TestSessionIsolationAcrossUsers(t *testing.T) {
	a, _ := newTestApp(t)
	handler := a.Handler()

	// Create two distinct sessions.
	newSession := func() *http.Cookie {
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))
		return rec.Result().Cookies()[0]
	}
	userA := newSession()
	userB := newSession()

	// User A sets rate = 8.0 -> Score = 80.0
	reqA := httptest.NewRequest(http.MethodPost, "/_pulse/input/rate", strings.NewReader("rate=8"))
	reqA.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	reqA.Header.Set("HX-Request", "true")
	reqA.AddCookie(userA)
	recA := httptest.NewRecorder()
	handler.ServeHTTP(recA, reqA)
	if !strings.Contains(recA.Body.String(), "Score=80.0") {
		t.Fatalf("user A expected Score=80.0, got %s", recA.Body.String())
	}

	// User B reloads -> must still see default Score = 20.0 (strict session isolation!).
	reqB := httptest.NewRequest(http.MethodGet, "/", nil)
	reqB.AddCookie(userB)
	recB := httptest.NewRecorder()
	handler.ServeHTTP(recB, reqB)
	if !strings.Contains(recB.Body.String(), "Score=20.0") {
		t.Fatalf("user B leaked user A state! got %s", recB.Body.String())
	}
}

func TestManifestHealthAndBrowserlessTestKit(t *testing.T) {
	a, _ := newTestApp(t)
	handler := a.Handler()

	// Check /_pulse/manifest
	mRec := httptest.NewRecorder()
	handler.ServeHTTP(mRec, httptest.NewRequest(http.MethodGet, "/_pulse/manifest", nil))
	if mRec.Code != http.StatusOK {
		t.Fatalf("GET /_pulse/manifest = %d", mRec.Code)
	}
	var manifest app.AppManifest
	if err := json.Unmarshal(mRec.Body.Bytes(), &manifest); err != nil {
		t.Fatalf("decode manifest: %v", err)
	}
	if manifest.Name != "TestPulse" || len(manifest.Inputs) != 2 || len(manifest.Outputs) != 2 {
		t.Fatalf("unexpected manifest: %+v", manifest)
	}
	if !strings.Contains(manifest.Mermaid, "n_rate --> n_shared_score") {
		t.Fatalf("expected reactive edges in manifest mermaid:\n%s", manifest.Mermaid)
	}

	// Check /healthz
	hRec := httptest.NewRecorder()
	handler.ServeHTTP(hRec, httptest.NewRequest(http.MethodGet, "/healthz", nil))
	if hRec.Code != http.StatusOK || !strings.Contains(hRec.Body.String(), `"status":"ok"`) {
		t.Fatalf("unexpected /healthz: %d %s", hRec.Code, hRec.Body.String())
	}

	// Check browserless TestKit
	ts, err := a.NewTestSession(context.Background())
	if err != nil {
		t.Fatalf("NewTestSession: %v", err)
	}
	res, err := ts.SetInput(context.Background(), "horizon", "15")
	if err != nil {
		t.Fatalf("SetInput: %v", err)
	}
	if len(res.InvalidatedOutputs) != 1 || res.InvalidatedOutputs[0] != "summary" {
		t.Fatalf("expected only summary invalidated, got %v", res.InvalidatedOutputs)
	}
	if res.Fragments["summary"] != "<p>Score=30.0</p>" {
		t.Fatalf("unexpected rendered fragment: %q", res.Fragments["summary"])
	}
}

func TestConcurrentSessionsRaceFree(t *testing.T) {
	a, _ := newTestApp(t)
	handler := a.Handler()

	var wg sync.WaitGroup
	for i := 0; i < 12; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))
			cookie := rec.Result().Cookies()[0]

			for j := 1; j <= 5; j++ {
				form := url.Values{"horizon": {"12"}}
				req := httptest.NewRequest(http.MethodPost, "/_pulse/input/horizon", strings.NewReader(form.Encode()))
				req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
				req.Header.Set("HX-Request", "true")
				req.AddCookie(cookie)
				r2 := httptest.NewRecorder()
				handler.ServeHTTP(r2, req)
				if r2.Code != http.StatusOK {
					t.Errorf("unexpected status %d", r2.Code)
				}
			}
		}()
	}
	wg.Wait()
}

func TestValidationResponsesEscapeAttributesAndUseFixedUnknownContainer(t *testing.T) {
	a, _ := newTestApp(t)
	handler := a.Handler()

	// 1. Unknown input name containing quotes/punctuation must route to fixed pulse-global-error container.
	maliciousName := `bad" hx-on:load="alert(1)'<&>`
	unkReq := httptest.NewRequest(http.MethodPost, "/_pulse/input/"+url.PathEscape(maliciousName), strings.NewReader("x=1"))
	unkReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	unkReq.Header.Set("HX-Request", "true")
	unkRec := httptest.NewRecorder()
	handler.ServeHTTP(unkRec, unkReq)

	if unkRec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("unknown input status = %d, want 422", unkRec.Code)
	}
	body := unkRec.Body.String()
	if !strings.Contains(body, `id="pulse-global-error" hx-swap-oob="innerHTML"`) {
		t.Fatalf("unknown input error must target fixed pulse-global-error container, got: %s", body)
	}
	if strings.Contains(body, `id="error-`) {
		t.Fatalf("unknown input must not reflect caller name into error-* id attribute, got: %s", body)
	}
	if strings.Contains(body, `" hx-on:load=`) {
		t.Fatalf("unescaped attribute injection in validation body: %s", body)
	}

	// 2. Malformed form payload on unknown field also routes to fixed pulse-global-error container.
	malformedUnkReq := httptest.NewRequest(http.MethodPost, "/_pulse/input/"+url.PathEscape(maliciousName), strings.NewReader("%zz=1"))
	malformedUnkReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	malformedUnkReq.Header.Set("HX-Request", "true")
	malformedUnkRec := httptest.NewRecorder()
	handler.ServeHTTP(malformedUnkRec, malformedUnkReq)
	if malformedUnkRec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("malformed unknown input status = %d, want 422", malformedUnkRec.Code)
	}
	if !strings.Contains(malformedUnkRec.Body.String(), `id="pulse-global-error"`) || strings.Contains(malformedUnkRec.Body.String(), `id="error-`) {
		t.Fatalf("malformed unknown input must target pulse-global-error, got: %s", malformedUnkRec.Body.String())
	}

	// 3. Registered field validation errors still render inline to error-<field>.
	regReq := httptest.NewRequest(http.MethodPost, "/_pulse/input/rate", strings.NewReader("rate=999"))
	regReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	regReq.Header.Set("HX-Request", "true")
	regRec := httptest.NewRecorder()
	handler.ServeHTTP(regRec, regReq)
	if regRec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("registered invalid input status = %d, want 422", regRec.Code)
	}
	if !strings.Contains(regRec.Body.String(), `id="error-rate" hx-swap-oob="innerHTML"`) {
		t.Fatalf("registered field validation error must still render inline, got: %s", regRec.Body.String())
	}

	// 4. Even a registered input with ordinary punctuation stays encoded inside one id attribute.
	puncApp := app.New(app.Config{Name: "PunctTest", Logger: slog.New(slog.NewTextHandler(io.Discard, nil))})
	defer puncApp.Close()
	puncName := `rate"quote'&<>`
	puncApp.RegisterInputs(app.FloatInput(puncName, "Punctuated", 1.0, app.FloatRange(0, 5)))
	puncReq := httptest.NewRequest(http.MethodPost, "/_pulse/input/"+url.PathEscape(puncName), strings.NewReader(url.Values{puncName: {"99"}}.Encode()))
	puncReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	puncReq.Header.Set("HX-Request", "true")
	puncRec := httptest.NewRecorder()
	puncApp.Handler().ServeHTTP(puncRec, puncReq)
	if puncRec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("punctuated registered input status = %d, want 422", puncRec.Code)
	}
	wantID := `id="error-rate&#34;quote&#39;&amp;&lt;&gt;" hx-swap-oob="innerHTML"`
	if !strings.Contains(puncRec.Body.String(), wantID) {
		t.Fatalf("expected HTML-escaped single id attribute %s, got: %s", wantID, puncRec.Body.String())
	}
}

func TestRotateSessionOwnershipAndAccountSwitch(t *testing.T) {
	a, _ := newTestApp(t)
	handler := a.Handler()

	// Helper to set rate on a session cookie.
	setRate := func(cookie *http.Cookie, principal *app.Principal, rateVal string) *http.Cookie {
		req := httptest.NewRequest(http.MethodPost, "/_pulse/input/rate", strings.NewReader("rate="+rateVal))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Set("HX-Request", "true")
		if cookie != nil {
			req.AddCookie(cookie)
		}
		if principal != nil {
			req = req.WithContext(app.WithPrincipal(req.Context(), principal))
		}
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("setRate(%s) status=%d body=%s", rateVal, rec.Code, rec.Body.String())
		}
		if cs := rec.Result().Cookies(); len(cs) > 0 {
			return cs[0]
		}
		return cookie
	}

	// Helper to render index and inspect Score.
	readScore := func(cookie *http.Cookie, principal *app.Principal) string {
		req := httptest.NewRequest(http.MethodGet, "/", nil)
		req.AddCookie(cookie)
		if principal != nil {
			req = req.WithContext(app.WithPrincipal(req.Context(), principal))
		}
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("GET / status=%d body=%s", rec.Code, rec.Body.String())
		}
		return rec.Body.String()
	}

	// Helper to call RotateSession with a target principal.
	rotate := func(cookie *http.Cookie, nextPrincipal *app.Principal) *http.Cookie {
		req := httptest.NewRequest(http.MethodPost, "/rotate", nil)
		req.AddCookie(cookie)
		if nextPrincipal != nil {
			req = req.WithContext(app.WithPrincipal(req.Context(), nextPrincipal))
		}
		rec := httptest.NewRecorder()
		if _, err := a.RotateSession(rec, req); err != nil {
			t.Fatalf("RotateSession: %v", err)
		}
		cs := rec.Result().Cookies()
		if len(cs) == 0 {
			t.Fatalf("RotateSession did not issue a cookie")
		}
		return cs[0]
	}

	alice := &app.Principal{ID: "alice", Name: "Alice", Roles: []string{"operator"}}
	bob := &app.Principal{ID: "bob", Name: "Bob", Roles: []string{"operator"}}

	// 1. Anonymous sign-in: anonymous session inputs migrate to Alice.
	initRec := httptest.NewRecorder()
	handler.ServeHTTP(initRec, httptest.NewRequest(http.MethodGet, "/", nil))
	anonCookie := initRec.Result().Cookies()[0]
	anonCookie = setRate(anonCookie, nil, "7.5")

	aliceCookie := rotate(anonCookie, alice)
	if body := readScore(aliceCookie, alice); !strings.Contains(body, "Score=75.0") {
		t.Fatalf("anonymous->alice sign-in should migrate inputs (want Score=75.0), got: %s", body)
	}

	// 2. Same-account rotation: Alice updates input and rotates -> inputs preserved.
	aliceCookie = setRate(aliceCookie, alice, "9")
	aliceRotated := rotate(aliceCookie, alice)
	if body := readScore(aliceRotated, alice); !strings.Contains(body, "Score=90.0") {
		t.Fatalf("same-account rotation should preserve inputs (want Score=90.0), got: %s", body)
	}

	// 3. Account A -> Account B switch in shared browser: Bob MUST receive defaults (Score=20.0).
	bobCookie := rotate(aliceRotated, bob)
	if body := readScore(bobCookie, bob); !strings.Contains(body, "Score=20.0") {
		t.Fatalf("account A->B switch leaked Alice's inputs into Bob! want Score=20.0, got: %s", body)
	}

	// 4. Authenticated -> Anonymous rotation MUST also reset to defaults (not carry Bob's inputs).
	bobCookie = setRate(bobCookie, bob, "6")
	anonAfterBob := rotate(bobCookie, nil)
	if body := readScore(anonAfterBob, nil); !strings.Contains(body, "Score=20.0") {
		t.Fatalf("authenticated->anonymous rotation leaked Bob's inputs! want Score=20.0, got: %s", body)
	}
}

func TestActionPanicReleasesSessionLockAndRecovers(t *testing.T) {
	a, _ := newTestApp(t)
	a.RegisterAction(app.ActionDef{
		Name: "boom",
		Handler: func(ac *app.ActionContext) error {
			// Mutate an input before panicking to verify both lock release and rollback.
			app.Bind(ac.Runtime, testRate).Set(9.5)
			panic("unexpected action crash")
		},
	})
	handler := a.Handler()

	// Establish a session cookie.
	initRec := httptest.NewRecorder()
	handler.ServeHTTP(initRec, httptest.NewRequest(http.MethodGet, "/", nil))
	cookie := initRec.Result().Cookies()[0]

	// Invoke panicking action -> HTTP recovery returns 500.
	panicReq := httptest.NewRequest(http.MethodPost, "/_pulse/action/boom", nil)
	panicReq.Header.Set("HX-Request", "true")
	panicReq.AddCookie(cookie)
	panicRec := httptest.NewRecorder()
	handler.ServeHTTP(panicRec, panicReq)
	if panicRec.Code != http.StatusInternalServerError {
		t.Fatalf("panicking action status = %d, want 500", panicRec.Code)
	}

	// Subsequent requests on the SAME session MUST complete promptly (no mutex deadlock)
	// and must not see the uncommitted 9.5 mutation from the panicked action.
	done := make(chan string, 1)
	go func() {
		req := httptest.NewRequest(http.MethodGet, "/", nil)
		req.AddCookie(cookie)
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			done <- "STATUS_ERR"
			return
		}
		done <- rec.Body.String()
	}()

	select {
	case body := <-done:
		if !strings.Contains(body, "Score=20.0") {
			t.Fatalf("subsequent GET / after panic expected default Score=20.0, got: %s", body)
		}
	case <-time.After(2 * time.Second):
		t.Fatalf("subsequent request on same session deadlocked after action panic")
	}

	// Also verify a subsequent input mutation completes cleanly on the same session.
	updReq := httptest.NewRequest(http.MethodPost, "/_pulse/input/rate", strings.NewReader("rate=4"))
	updReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	updReq.Header.Set("HX-Request", "true")
	updReq.AddCookie(cookie)
	updRec := httptest.NewRecorder()
	handler.ServeHTTP(updRec, updReq)
	if updRec.Code != http.StatusOK || !strings.Contains(updRec.Body.String(), "Score=40.0") {
		t.Fatalf("subsequent input update after panic failed: %d %s", updRec.Code, updRec.Body.String())
	}
}

type countingObserver struct {
	*telemetry.Collector
	mu      sync.Mutex
	records []int
}

func (c *countingObserver) RecordHTTPRequest(method, path string, status int, d time.Duration) {
	c.mu.Lock()
	c.records = append(c.records, status)
	c.mu.Unlock()
	c.Collector.RecordHTTPRequest(method, path, status, d)
}

func TestHTTPMetricsRecordsAuthErrorsAndRecoveredPanicsOnce(t *testing.T) {
	obs := &countingObserver{Collector: telemetry.NewCollector(nil)}
	a := app.New(app.Config{
		Name:      "MetricsTest",
		Logger:    slog.New(slog.NewTextHandler(io.Discard, nil)),
		Telemetry: obs,
		Authenticator: func(r *http.Request) (*app.Principal, error) {
			if r.Header.Get("X-Fail-Auth") == "1" {
				return nil, errors.New("invalid credentials")
			}
			return &app.Principal{ID: "u1", Name: "User"}, nil
		},
	})
	defer a.Close()

	a.Handle("GET", "/ok", "Healthy endpoint", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ok"))
	}))
	a.Handle("GET", "/panic-before", "Panics before writing response", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		panic("boom before header")
	}))
	a.Handle("GET", "/panic-after", "Panics after writing response", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusAccepted)
		_, _ = w.Write([]byte("started"))
		panic("boom after header")
	}))

	h := a.Handler()

	// 1. Authenticator error -> HTTP 401 counted exactly once.
	authReq := httptest.NewRequest(http.MethodGet, "/ok", nil)
	authReq.Header.Set("X-Fail-Auth", "1")
	authRec := httptest.NewRecorder()
	h.ServeHTTP(authRec, authReq)
	if authRec.Code != http.StatusUnauthorized {
		t.Fatalf("auth error status = %d, want 401", authRec.Code)
	}

	// 2. Recovered pre-response panic -> HTTP 500 counted exactly once.
	panicRec := httptest.NewRecorder()
	h.ServeHTTP(panicRec, httptest.NewRequest(http.MethodGet, "/panic-before", nil))
	if panicRec.Code != http.StatusInternalServerError {
		t.Fatalf("pre-response panic status = %d, want 500", panicRec.Code)
	}

	// 3. Normal 200 request -> counted once.
	okRec := httptest.NewRecorder()
	h.ServeHTTP(okRec, httptest.NewRequest(http.MethodGet, "/ok", nil))
	if okRec.Code != http.StatusOK {
		t.Fatalf("ok status = %d, want 200", okRec.Code)
	}

	// 4. Recovered post-response panic -> preserves committed 202 status and counts once.
	afterRec := httptest.NewRecorder()
	h.ServeHTTP(afterRec, httptest.NewRequest(http.MethodGet, "/panic-after", nil))
	if afterRec.Code != http.StatusAccepted {
		t.Fatalf("post-response panic status = %d, want 202", afterRec.Code)
	}

	// Verify exact per-request recording (4 requests -> 4 records).
	wantRecords := []int{http.StatusUnauthorized, http.StatusInternalServerError, http.StatusOK, http.StatusAccepted}
	obs.mu.Lock()
	gotRecords := append([]int(nil), obs.records...)
	obs.mu.Unlock()
	if len(gotRecords) != len(wantRecords) {
		t.Fatalf("recorded %d requests (%v), want %d (%v)", len(gotRecords), gotRecords, len(wantRecords), wantRecords)
	}
	for i := range wantRecords {
		if gotRecords[i] != wantRecords[i] {
			t.Fatalf("record[%d] = %d, want %d (all=%v)", i, gotRecords[i], wantRecords[i], gotRecords)
		}
	}

	// Also verify Prometheus /metrics exposition exposes each status counter at 1.
	mRec := httptest.NewRecorder()
	obs.MetricsHandler().ServeHTTP(mRec, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	body := mRec.Body.String()
	for _, wantLine := range []string{
		`pulse_http_requests_total{method="GET",status="401"} 1`,
		`pulse_http_requests_total{method="GET",status="500"} 1`,
		`pulse_http_requests_total{method="GET",status="200"} 1`,
		`pulse_http_requests_total{method="GET",status="202"} 1`,
	} {
		if !strings.Contains(body, wantLine) {
			t.Fatalf("metrics missing %q:\n%s", wantLine, body)
		}
	}
}
