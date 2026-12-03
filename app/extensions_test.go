package app_test

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/harrisonkimani/pulse/app"
	"github.com/harrisonkimani/pulse/events"
	"github.com/harrisonkimani/pulse/reactive"
	"github.com/harrisonkimani/pulse/render"
	"github.com/harrisonkimani/pulse/telemetry"
)

func TestActionsAuthNamespacesBookmarkAndTelemetry(t *testing.T) {
	fsys := fstest.MapFS{
		"base.tmpl":         &fstest.MapFile{Data: []byte(`{{define "base"}}{{template "content" .}}{{end}}`)},
		"partials/out.tmpl": &fstest.MapFile{Data: []byte(`{{define "val"}}V={{.}}{{end}}`)},
		"pages/index.tmpl":  &fstest.MapFile{Data: []byte(`{{define "content"}}A={{.Outputs.east__total}},B={{.Outputs.west__total}},Counter={{.Outputs.counter}}{{end}}`)},
	}
	renderer, err := render.NewTemplateRenderer(render.Config{FS: fsys})
	if err != nil {
		t.Fatal(err)
	}

	col := telemetry.NewCollector(nil)
	externalCounter := 0

	a := app.New(app.Config{
		Name:           "ExtApp",
		BasePath:       "/ops",
		Renderer:       renderer,
		Telemetry:      col,
		EnableManifest: true,
		BookmarkURL:    true,
		Logger:         slog.New(slog.NewTextHandler(io.Discard, nil)),
		Authenticator: func(r *http.Request) (*app.Principal, error) {
			role := r.Header.Get("X-Test-Role")
			if role == "" {
				return nil, nil
			}
			return &app.Principal{ID: "u1", Name: "Harrison", Roles: []string{role}}, nil
		},
	})
	defer a.Close()

	// Mount the SAME namespaced logic twice (east & west) without collisions!
	mountRegion := func(prefix string) {
		ns := app.NewNamespace(prefix)
		rate := ns.FloatInput("rate", "Rate", 2.0, app.FloatRange(0, 10))
		a.RegisterInputs(rate)
		a.OnSession(func(rt *app.Runtime) {
			sig := app.Bind(rt, rate)
			ns.Output(rt, "total", "val", func(r *reactive.ReadCtx) (any, error) {
				return sig.Get(r) * 10, nil
			})
		})
	}
	mountRegion("east")
	mountRegion("west")

	a.OnSession(func(rt *app.Runtime) {
		rt.Output("counter", "val", func(r *reactive.ReadCtx) (any, error) {
			return externalCounter, nil
		})
	})

	a.RegisterAction(app.ActionDef{
		Name:         "increment",
		Description:  "Increment external counter",
		RequiredRole: "operator",
		Handler: func(ac *app.ActionContext) error {
			externalCounter++
			_ = ac.Bus.Publish(ac, events.Event{Topic: "counter.inc", Payload: externalCounter})
			ac.Refresh("counter")
			ac.Toast("is-success", "Incremented!")
			return nil
		},
	})

	h := a.Handler()

	// 1. URL bookmark hydration on GET /?east__rate=4.5
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/?east__rate=4.5", nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "A=45,B=20,Counter=0") {
		t.Fatalf("URL bookmark hydration failed: %d %s", rec.Code, rec.Body.String())
	}
	cookie := rec.Result().Cookies()[0]

	// 2. Updating west__rate sets HX-Replace-Url with BasePath + query params!
	inReq := httptest.NewRequest(http.MethodPost, "/_pulse/input/west__rate", strings.NewReader("west__rate=7"))
	inReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	inReq.Header.Set("HX-Request", "true")
	inReq.AddCookie(cookie)
	inRec := httptest.NewRecorder()
	h.ServeHTTP(inRec, inReq)
	if !strings.Contains(inRec.Header().Get("HX-Replace-Url"), "/ops/?") ||
		!strings.Contains(inRec.Header().Get("HX-Replace-Url"), "west__rate=7") {
		t.Fatalf("expected HX-Replace-Url with bookmark query, got %q", inRec.Header().Get("HX-Replace-Url"))
	}

	// 3. Action without auth -> 401; wrong role -> 403; operator role -> 200 + OOB refresh + toast + EventBus!
	actNoAuth := httptest.NewRequest(http.MethodPost, "/_pulse/action/increment", nil)
	actNoAuth.Header.Set("HX-Request", "true")
	rec401 := httptest.NewRecorder()
	h.ServeHTTP(rec401, actNoAuth)
	if rec401.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 without principal, got %d", rec401.Code)
	}

	actViewer := httptest.NewRequest(http.MethodPost, "/_pulse/action/increment", nil)
	actViewer.Header.Set("HX-Request", "true")
	actViewer.Header.Set("X-Test-Role", "viewer")
	rec403 := httptest.NewRecorder()
	h.ServeHTTP(rec403, actViewer)
	if rec403.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for viewer role, got %d", rec403.Code)
	}

	actOp := httptest.NewRequest(http.MethodPost, "/_pulse/action/increment", nil)
	actOp.Header.Set("HX-Request", "true")
	actOp.Header.Set("X-Test-Role", "operator")
	actOp.AddCookie(cookie)
	rec200 := httptest.NewRecorder()
	h.ServeHTTP(rec200, actOp)
	if rec200.Code != http.StatusOK ||
		!strings.Contains(rec200.Body.String(), "V=1") ||
		!strings.Contains(rec200.Body.String(), "Incremented!") {
		t.Fatalf("expected refreshed counter V=1 + toast, got %d %s", rec200.Code, rec200.Body.String())
	}
	if len(a.Bus().History(10)) != 1 {
		t.Fatalf("expected 1 event recorded on EventBus")
	}

	// 4. GET /metrics serves Prometheus metrics.
	mRec := httptest.NewRecorder()
	h.ServeHTTP(mRec, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	if mRec.Code != http.StatusOK || !strings.Contains(mRec.Body.String(), `pulse_actions_total{action="increment"} 3`) {
		t.Fatalf("unexpected /metrics: %d\n%s", mRec.Code, mRec.Body.String())
	}

	// 5. RequireRole middleware check.
	guarded := app.RequireRole("admin", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	rAnon := httptest.NewRecorder()
	guarded.ServeHTTP(rAnon, httptest.NewRequest(http.MethodGet, "/admin", nil))
	if rAnon.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401, got %d", rAnon.Code)
	}
	rAdmin := httptest.NewRecorder()
	reqAdmin := httptest.NewRequest(http.MethodGet, "/admin", nil)
	reqAdmin = reqAdmin.WithContext(app.WithPrincipal(context.Background(), &app.Principal{ID: "a1", Roles: []string{"admin"}}))
	guarded.ServeHTTP(rAdmin, reqAdmin)
	if rAdmin.Code != http.StatusOK {
		t.Fatalf("expected 200 for admin, got %d", rAdmin.Code)
	}
}
