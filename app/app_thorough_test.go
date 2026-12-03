package app_test

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/harrisonkimani/pulse/app"
	"github.com/harrisonkimani/pulse/reactive"
	"github.com/harrisonkimani/pulse/render"
	"github.com/harrisonkimani/pulse/session"
)

func TestAllInputDefsParseCoerceAndValidate(t *testing.T) {
	// FloatInput with Range + Step
	f := app.FloatInput("temp", "Temperature", 20.5, app.FloatRange(-10, 50), app.FloatStep(0.5))
	if f.Default() != 20.5 || f.Constraints().Step == nil || *f.Constraints().Step != 0.5 {
		t.Fatalf("unexpected float defaults/constraints: %+v", f.Constraints())
	}
	if v, err := f.Parse(" 32.5 "); err != nil || v != 32.5 {
		t.Fatalf("FloatInput.Parse valid = %v, %v", v, err)
	}
	if _, err := f.Parse("not-a-number"); err == nil {
		t.Fatalf("expected parse error for non-number")
	}
	if _, err := f.Parse("99"); err == nil {
		t.Fatalf("expected range error for 99")
	}
	for _, raw := range []any{float64(12.5), float32(12.5), int(12), int64(12), "12.5"} {
		if _, err := f.Coerce(raw); err != nil {
			t.Fatalf("FloatInput.Coerce(%T) unexpected error: %v", raw, err)
		}
	}
	// Out-of-range or invalid Coerce falls back to defaultVal with error.
	if v, err := f.Coerce(999.0); err == nil || v != 20.5 {
		t.Fatalf("expected range coerce fallback, got v=%v err=%v", v, err)
	}
	if v, err := f.Coerce(struct{}{}); err == nil || v != 20.5 {
		t.Fatalf("expected bad-type coerce fallback, got v=%v err=%v", v, err)
	}
	if v, err := f.Coerce(nil); err != nil || v != 20.5 {
		t.Fatalf("nil coerce should return default without error, got v=%v err=%v", v, err)
	}

	// IntInput with Range
	in := app.IntInput("count", "Count", 5, app.IntRange(1, 10))
	if in.Default() != 5 {
		t.Fatalf("unexpected int default")
	}
	if _, err := in.Parse("3.14"); err == nil {
		t.Fatalf("expected int parse error")
	}
	if _, err := in.Parse("99"); err == nil {
		t.Fatalf("expected int range error")
	}
	for _, raw := range []any{int(7), int64(7), float64(7), "7"} {
		if v, err := in.Coerce(raw); err != nil || v != 7 {
			t.Fatalf("IntInput.Coerce(%T) = %v, %v", raw, v, err)
		}
	}
	if _, err := in.Coerce(true); err == nil {
		t.Fatalf("expected error coercing bool to int")
	}

	// SelectInput
	sel := app.SelectInput("mode", "Mode", "fast", []string{"fast", "safe"})
	if v, err := sel.Parse("safe"); err != nil || v != "safe" {
		t.Fatalf("SelectInput.Parse valid = %v, %v", v, err)
	}
	if _, err := sel.Parse("turbo"); err == nil {
		t.Fatalf("SelectInput should reject unknown option")
	}
	if _, err := sel.Coerce(123); err == nil {
		t.Fatalf("SelectInput should reject non-string Coerce")
	}

	// BoolInput
	b := app.BoolInput("enabled", "Enabled", false)
	for _, truthy := range []string{"true", "1", "on", "yes", "TRUE"} {
		if v, err := b.Parse(truthy); err != nil || v != true {
			t.Fatalf("BoolInput.Parse(%q) = %v, %v", truthy, v, err)
		}
	}
	for _, falsy := range []string{"false", "0", "off", "no", ""} {
		if v, err := b.Parse(falsy); err != nil || v != false {
			t.Fatalf("BoolInput.Parse(%q) = %v, %v", falsy, v, err)
		}
	}
	if _, err := b.Parse("maybe"); err == nil {
		t.Fatalf("BoolInput should reject 'maybe'")
	}
	if v, err := b.Coerce(true); err != nil || v != true {
		t.Fatalf("BoolInput.Coerce(true) = %v, %v", v, err)
	}
	if v, err := b.Coerce("true"); err != nil || v != true {
		t.Fatalf("BoolInput.Coerce(\"true\") = %v, %v", v, err)
	}
	if _, err := b.Coerce(42); err == nil {
		t.Fatalf("BoolInput.Coerce(42) should error")
	}

	// StringInput with custom validator
	str := app.StringInput("tag", "Tag", "alpha", func(s string) error {
		if len(s) < 3 {
			return errors.New("too short")
		}
		return nil
	})
	if v, err := str.Parse("beta"); err != nil || v != "beta" {
		t.Fatalf("StringInput valid = %v, %v", v, err)
	}
	if _, err := str.Parse("a"); err == nil {
		t.Fatalf("StringInput should fail custom validator")
	}
	if v, err := str.Coerce("gamma"); err != nil || v != "gamma" {
		t.Fatalf("StringInput.Coerce = %v, %v", v, err)
	}
	if _, err := str.Coerce(99); err == nil {
		t.Fatalf("StringInput.Coerce(99) should error")
	}
}

type richModule struct {
	failOutput bool
}

func (m *richModule) Name() string { return "rich" }

func (m *richModule) Mount(a *app.App) error {
	rate := app.FloatInput("rate", "Rate", 2.0, app.FloatRange(0, 10))
	flag := app.BoolInput("flag", "Flag", true)
	a.RegisterInputs(rate, flag, nil)

	a.OnSession(func(rt *app.Runtime) {
		rSig := app.Bind(rt, rate)
		fSig := app.Bind(rt, flag)

		rt.Output("status", "status", func(r *reactive.ReadCtx) (any, error) {
			if m.failOutput {
				return nil, errors.New("computed boom")
			}
			return map[string]any{"Rate": rSig.Get(r), "Flag": fSig.Get(r)}, nil
		}, app.WithTargetID("custom-status"), app.WithSwapStrategy("outerHTML"))
	})

	a.Handle("GET", "/custom-ping", "Custom ping endpoint", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("pong:" + app.RequestIDFromContext(r.Context())))
	}))
	a.Handle("GET", "/panic-me", "Intentional panic test", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		panic("secret stack info")
	}))
	return nil
}

func makeRichApp(t *testing.T, devMode bool, store session.Store, codec *session.CookieCodec, mod *richModule) *app.App {
	t.Helper()
	fsys := fstest.MapFS{
		"base.tmpl":         &fstest.MapFile{Data: []byte(`{{define "base"}}{{template "content" .}}{{end}}`)},
		"partials/out.tmpl": &fstest.MapFile{Data: []byte(`{{define "status"}}R={{fmtFloat 1 .Rate}},F={{.Flag}}{{end}}`)},
		"pages/index.tmpl":  &fstest.MapFile{Data: []byte(`{{define "content"}}<div id="custom-status">{{template "status" .Outputs.status}}</div>{{end}}`)},
	}
	renderer, err := render.NewTemplateRenderer(render.Config{FS: fsys})
	if err != nil {
		t.Fatal(err)
	}
	a := app.New(app.Config{
		Name:         "RichApp",
		Renderer:     renderer,
		SessionStore: store,
		CookieCodec:  codec,
		DevMode:      devMode,
		Logger:       slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	if err := a.Mount(mod); err != nil {
		t.Fatal(err)
	}
	return a
}

func TestBatchInputsResetRehydrationAndCustomRoutes(t *testing.T) {
	store := session.NewMemoryStore()
	defer store.Close()
	codec := session.NewCookieCodec([]byte("shared-secret-for-rehydration"))

	app1 := makeRichApp(t, false, store, codec, &richModule{})
	h1 := app1.Handler()

	// 1. Initial GET creates session cookie.
	rec := httptest.NewRecorder()
	h1.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	if !strings.Contains(rec.Body.String(), "R=2.0,F=true") {
		t.Fatalf("unexpected initial page: %s", rec.Body.String())
	}
	cookie := rec.Result().Cookies()[0]

	// 2. Batch POST /_pulse/inputs updates both rate and flag atomically, using custom target/swap.
	form := url.Values{"rate": {"6.5"}, "flag": {"false"}, "ignored_field": {"abc"}}
	batchReq := httptest.NewRequest(http.MethodPost, "/_pulse/inputs", strings.NewReader(form.Encode()))
	batchReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	batchReq.Header.Set("HX-Request", "true")
	batchReq.AddCookie(cookie)
	batchRec := httptest.NewRecorder()
	h1.ServeHTTP(batchRec, batchReq)
	if batchRec.Code != http.StatusOK {
		t.Fatalf("batch POST = %d body=%s", batchRec.Code, batchRec.Body.String())
	}
	if !strings.Contains(batchRec.Body.String(), `id="custom-status" hx-swap-oob="outerHTML"`) ||
		!strings.Contains(batchRec.Body.String(), "R=6.5,F=false") {
		t.Fatalf("unexpected batch OOB body: %s", batchRec.Body.String())
	}

	// 3. Rehydration: spin up a BRAND NEW App instance sharing the same store & cookie secret.
	app2 := makeRichApp(t, false, store, codec, &richModule{})
	h2 := app2.Handler()
	rehyReq := httptest.NewRequest(http.MethodGet, "/", nil)
	rehyReq.AddCookie(cookie)
	rehyRec := httptest.NewRecorder()
	h2.ServeHTTP(rehyRec, rehyReq)
	if !strings.Contains(rehyRec.Body.String(), "R=6.5,F=false") {
		t.Fatalf("expected rehydrated state R=6.5,F=false on new replica, got: %s", rehyRec.Body.String())
	}

	// 4. Checkbox unchecked POST /_pulse/input/flag (omitted form key -> false) + non-HTMX redirect.
	plainReq := httptest.NewRequest(http.MethodPost, "/_pulse/input/flag", strings.NewReader(""))
	plainReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	plainReq.AddCookie(cookie)
	plainRec := httptest.NewRecorder()
	h2.ServeHTTP(plainRec, plainReq)
	if plainRec.Code != http.StatusSeeOther {
		t.Fatalf("non-HTMX POST expected 303 redirect, got %d", plainRec.Code)
	}

	// 5. Custom route + X-Request-ID propagation.
	pingReq := httptest.NewRequest(http.MethodGet, "/custom-ping", nil)
	pingReq.Header.Set("X-Request-ID", "req-xyz-123")
	pingRec := httptest.NewRecorder()
	h2.ServeHTTP(pingRec, pingReq)
	if pingRec.Code != http.StatusOK || pingRec.Body.String() != "pong:req-xyz-123" {
		t.Fatalf("custom route failed: %d %q", pingRec.Code, pingRec.Body.String())
	}
	if pingRec.Header().Get("X-Request-ID") != "req-xyz-123" {
		t.Fatalf("X-Request-ID not echoed")
	}

	// 6. POST /_pulse/reset clears session and sends HX-Redirect: /.
	resetReq := httptest.NewRequest(http.MethodPost, "/_pulse/reset", nil)
	resetReq.Header.Set("HX-Request", "true")
	resetReq.AddCookie(cookie)
	resetRec := httptest.NewRecorder()
	h2.ServeHTTP(resetRec, resetReq)
	if resetRec.Code != http.StatusNoContent || resetRec.Header().Get("HX-Redirect") != "/" {
		t.Fatalf("reset expected 204 + HX-Redirect, got %d %q", resetRec.Code, resetRec.Header().Get("HX-Redirect"))
	}
	if _, err := store.Load(context.Background(), "anything"); !errors.Is(err, session.ErrNotFound) {
		t.Fatalf("expected store clean")
	}
}

func TestOperationalMiddlewareCSRFDevReloadErrorsAndShutdown(t *testing.T) {
	// Prod mode panic recovery hides panic details; dev mode exposes them.
	prodApp := makeRichApp(t, false, nil, nil, &richModule{})
	defer prodApp.Close()
	prodRec := httptest.NewRecorder()
	prodApp.Handler().ServeHTTP(prodRec, httptest.NewRequest(http.MethodGet, "/panic-me", nil))
	if prodRec.Code != http.StatusInternalServerError || strings.Contains(prodRec.Body.String(), "secret stack info") {
		t.Fatalf("prod panic leaked details or wrong code: %d %q", prodRec.Code, prodRec.Body.String())
	}

	devApp := makeRichApp(t, true, nil, nil, &richModule{})
	defer devApp.Close()
	devRec := httptest.NewRecorder()
	devApp.Handler().ServeHTTP(devRec, httptest.NewRequest(http.MethodGet, "/panic-me", nil))
	if devRec.Code != http.StatusInternalServerError || !strings.Contains(devRec.Body.String(), "secret stack info") {
		t.Fatalf("dev panic should include detail: %d %q", devRec.Code, devRec.Body.String())
	}

	// CSRF CrossOriginProtection rejects cross-site browser POSTs.
	csrfReq := httptest.NewRequest(http.MethodPost, "/_pulse/reset", nil)
	csrfReq.Header.Set("Sec-Fetch-Site", "cross-site")
	csrfReq.Header.Set("Origin", "https://evil.example")
	csrfRec := httptest.NewRecorder()
	prodApp.Handler().ServeHTTP(csrfRec, csrfReq)
	if csrfRec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 CSRF rejection for cross-site POST, got %d", csrfRec.Code)
	}

	// Dev live-reload SSE endpoint streams ready event and exits on context cancel.
	sseCtx, cancelSSE := context.WithCancel(context.Background())
	sseReq := httptest.NewRequest(http.MethodGet, "/_pulse/dev/reload", nil).WithContext(sseCtx)
	sseRec := httptest.NewRecorder()
	done := make(chan struct{})
	go func() {
		defer close(done)
		devApp.Handler().ServeHTTP(sseRec, sseReq)
	}()
	time.Sleep(20 * time.Millisecond)
	cancelSSE()
	<-done
	if !strings.Contains(sseRec.Body.String(), "event: ready") {
		t.Fatalf("expected SSE ready event, got %q", sseRec.Body.String())
	}

	// Computed error produces clean 500 OOB error fragment.
	failingApp := makeRichApp(t, true, nil, nil, &richModule{failOutput: true})
	defer failingApp.Close()
	errRec := httptest.NewRecorder()
	failingApp.Handler().ServeHTTP(errRec, httptest.NewRequest(http.MethodGet, "/", nil))
	if errRec.Code != http.StatusInternalServerError || !strings.Contains(errRec.Body.String(), "computed boom") {
		t.Fatalf("expected 500 with computed boom in dev mode, got %d %q", errRec.Code, errRec.Body.String())
	}

	// Missing renderer returns 500 cleanly.
	noRenderApp := app.New(app.Config{Logger: slog.New(slog.NewTextHandler(io.Discard, nil))})
	defer noRenderApp.Close()
	nrRec := httptest.NewRecorder()
	noRenderApp.Handler().ServeHTTP(nrRec, httptest.NewRequest(http.MethodGet, "/", nil))
	if nrRec.Code != http.StatusInternalServerError {
		t.Fatalf("expected 500 without renderer, got %d", nrRec.Code)
	}
	if err := noRenderApp.Mount(nil); err == nil {
		t.Fatalf("expected error mounting nil module")
	}

	// Unknown input returns 422.
	unkReq := httptest.NewRequest(http.MethodPost, "/_pulse/input/does_not_exist", strings.NewReader("does_not_exist=1"))
	unkReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	unkReq.Header.Set("HX-Request", "true")
	unkRec := httptest.NewRecorder()
	prodApp.Handler().ServeHTTP(unkRec, unkReq)
	if unkRec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("unknown input expected 422, got %d", unkRec.Code)
	}

	// RequestIDFromContext on empty context returns "".
	if app.RequestIDFromContext(context.Background()) != "" {
		t.Fatalf("expected empty request ID")
	}

	// TestKit error & Runtime() paths.
	ts, err := prodApp.NewTestSession(nil)
	if err != nil {
		t.Fatalf("NewTestSession: %v", err)
	}
	if ts.Runtime() == nil {
		t.Fatalf("expected non-nil Runtime")
	}
	if _, err := ts.SetInput(nil, "unknown", "1"); err == nil {
		t.Fatalf("expected unknown input error")
	}
	if _, err := ts.SetInput(context.Background(), "rate", "999"); err == nil {
		t.Fatalf("expected validation error")
	}

	// ListenAndServe graceful shutdown on cancelled context.
	srvCtx, cancelSrv := context.WithCancel(context.Background())
	srvApp := makeRichApp(t, false, nil, nil, &richModule{})
	errCh := make(chan error, 1)
	go func() {
		errCh <- srvApp.ListenAndServe(srvCtx, "127.0.0.1:0")
	}()
	time.Sleep(30 * time.Millisecond)
	cancelSrv()
	select {
	case err := <-errCh:
		if err != nil {
			t.Fatalf("ListenAndServe graceful shutdown error: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatalf("ListenAndServe did not shut down cleanly")
	}
}
