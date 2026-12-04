package demokit

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"
)

func TestUnionFSAndRendererFallback(t *testing.T) {
	demoFS := fstest.MapFS{
		"pages/index.tmpl": {
			Data: []byte(`{{define "content"}}<p>Hello {{.AppName}} from {{.BasePath}}</p>{{end}}`),
		},
	}

	r, err := NewRenderer(demoFS, false, nil)
	if err != nil {
		t.Fatalf("NewRenderer failed: %v", err)
	}
	out, err := r.RenderPage(context.Background(), "index", map[string]any{
		"AppName":  "Demo App",
		"BasePath": "/demos/test",
		"Graph":    map[string]any{"Epoch": 1, "Nodes": []int{1, 2}},
	})
	if err != nil {
		t.Fatalf("RenderPage failed: %v", err)
	}
	html := string(out)
	if !strings.Contains(html, "← All Examples") {
		t.Fatalf("expected gallery back-link when BasePath is set, got:\n%s", html)
	}
	if !strings.Contains(html, "/demos/test/_pulse/assets/pulse.css") {
		t.Fatalf("expected BasePath-prefixed asset link, got:\n%s", html)
	}
}

func TestUnionFSPrimaryOverridesBaseTemplate(t *testing.T) {
	demoFS := fstest.MapFS{
		"base.tmpl": {
			Data: []byte(`{{define "base"}}CUSTOM_SHELL:{{template "content" .}}{{end}}`),
		},
		"pages/index.tmpl": {
			Data: []byte(`{{define "content"}}BODY{{end}}`),
		},
	}

	r, err := NewRenderer(demoFS, false, nil)
	if err != nil {
		t.Fatalf("NewRenderer failed: %v", err)
	}
	out, err := r.RenderPage(context.Background(), "index", nil)
	if err != nil {
		t.Fatalf("RenderPage failed: %v", err)
	}
	if string(out) != "CUSTOM_SHELL:BODY" {
		t.Fatalf("expected custom base template to override default, got %q", string(out))
	}
}

func TestCookieCodecScopedBySlugAndBasePath(t *testing.T) {
	c1 := CookieCodec("hello-histogram", "")
	if c1.Name != "pulse_sid_hello_histogram" || c1.Path != "/" {
		t.Fatalf("unexpected standalone cookie codec: %+v", c1)
	}
	c2 := CookieCodec("hello-histogram", "/demos/hello-histogram/")
	if c2.Name != "pulse_sid_hello_histogram" || c2.Path != "/demos/hello-histogram" {
		t.Fatalf("unexpected mounted cookie codec: %+v", c2)
	}
}

func TestMountHandlerRedirectsBarePrefix(t *testing.T) {
	inner := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("PATH=" + r.URL.Path))
	})
	h := MountHandler("/demos/foo", inner)

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/demos/foo?x=1", nil))
	if rec.Code != http.StatusMovedPermanently || rec.Header().Get("Location") != "/demos/foo/?x=1" {
		t.Fatalf("expected 301 redirect to /demos/foo/?x=1, got %d %q", rec.Code, rec.Header().Get("Location"))
	}

	rec2 := httptest.NewRecorder()
	h.ServeHTTP(rec2, httptest.NewRequest(http.MethodGet, "/demos/foo/healthz", nil))
	if rec2.Code != http.StatusOK || rec2.Body.String() != "PATH=/healthz" {
		t.Fatalf("expected stripped path /healthz, got %d %q", rec2.Code, rec2.Body.String())
	}
}
