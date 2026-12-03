package render_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/MegacoderKim/pulse/render"
)

func TestTemplateRendererPageAndFragment(t *testing.T) {
	fsys := fstest.MapFS{
		"base.tmpl": &fstest.MapFile{
			Data: []byte(`{{define "base"}}<html><body>{{template "content" .}}</body></html>{{end}}`),
		},
		"partials/badge.tmpl": &fstest.MapFile{
			Data: []byte(`{{define "badge"}}<span>{{compactNum .}}</span>{{end}}`),
		},
		"pages/home.tmpl": &fstest.MapFile{
			Data: []byte(`{{define "content"}}<h1>{{.Title}}</h1>{{template "badge" .Count}}{{end}}`),
		},
	}

	r, err := render.NewTemplateRenderer(render.Config{FS: fsys})
	if err != nil {
		t.Fatalf("NewTemplateRenderer: %v", err)
	}

	ctx := context.Background()
	pageBytes, err := r.RenderPage(ctx, "home", map[string]any{
		"Title": "Pulse",
		"Count": 1_500_000.0,
	})
	if err != nil {
		t.Fatalf("RenderPage: %v", err)
	}
	page := string(pageBytes)
	if !strings.Contains(page, "<h1>Pulse</h1>") || !strings.Contains(page, "<span>1.50M</span>") {
		t.Fatalf("unexpected page HTML: %s", page)
	}

	fragBytes, err := r.RenderFragment(ctx, "badge", 2_300.0)
	if err != nil {
		t.Fatalf("RenderFragment: %v", err)
	}
	if string(fragBytes) != "<span>2.3K</span>" {
		t.Fatalf("unexpected fragment HTML: %s", string(fragBytes))
	}
}

func TestTemplateRendererErrorsReloadAndFuncMap(t *testing.T) {
	// Missing FS error.
	if _, err := render.NewTemplateRenderer(render.Config{}); err == nil {
		t.Fatalf("expected error on nil FS")
	}

	// Empty FS (no matching shared templates).
	if _, err := render.NewTemplateRenderer(render.Config{FS: fstest.MapFS{}}); err == nil {
		t.Fatalf("expected error when no shared templates match")
	}

	// Syntax error in shared template.
	badShared := fstest.MapFS{
		"base.tmpl": &fstest.MapFile{Data: []byte(`{{define "base"}}{{.Bad{{end}}`)},
	}
	if _, err := render.NewTemplateRenderer(render.Config{FS: badShared}); err == nil {
		t.Fatalf("expected parse error for invalid shared template")
	}

	// Syntax error in page template.
	badPage := fstest.MapFS{
		"base.tmpl":       &fstest.MapFile{Data: []byte(`{{define "base"}}{{template "content" .}}{{end}}`)},
		"pages/home.tmpl": &fstest.MapFile{Data: []byte(`{{define "content"}}{{if}}{{end}}`)},
	}
	if _, err := render.NewTemplateRenderer(render.Config{FS: badPage}); err == nil {
		t.Fatalf("expected parse error for invalid page template")
	}

	// Missing page / fragment + cancellation + custom FuncMap.
	fsys := fstest.MapFS{
		"base.tmpl":          &fstest.MapFile{Data: []byte(`{{define "base"}}{{template "content" .}}{{end}}`)},
		"partials/test.tmpl": &fstest.MapFile{Data: []byte(`{{define "p"}}{{shout .}}{{end}}`)},
		"pages/home.tmpl":    &fstest.MapFile{Data: []byte(`{{define "content"}}ok{{end}}`)},
	}
	r, err := render.NewTemplateRenderer(render.Config{
		FS:    fsys,
		Funcs: map[string]any{"shout": strings.ToUpper},
	})
	if err != nil {
		t.Fatalf("NewTemplateRenderer: %v", err)
	}

	out, err := r.RenderFragment(context.Background(), "p", "pulse")
	if err != nil || string(out) != "PULSE" {
		t.Fatalf("custom FuncMap got %q err=%v", out, err)
	}
	if _, err := r.RenderPage(context.Background(), "missing", nil); err == nil {
		t.Fatalf("expected error on missing page")
	}
	if _, err := r.RenderFragment(context.Background(), "missing", nil); err == nil {
		t.Fatalf("expected error on missing fragment")
	}

	cctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := r.RenderPage(cctx, "home", nil); err == nil {
		t.Fatalf("expected cancellation error on RenderPage")
	}
	if _, err := r.RenderFragment(cctx, "p", "x"); err == nil {
		t.Fatalf("expected cancellation error on RenderFragment")
	}

	// Reload: true picks up template edits on disk immediately.
	tmp := t.TempDir()
	mustWrite := func(rel, content string) {
		t.Helper()
		full := filepath.Join(tmp, rel)
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	mustWrite("base.tmpl", `{{define "base"}}{{template "content" .}}{{end}}`)
	mustWrite("partials/frag.tmpl", `{{define "frag"}}v1{{end}}`)
	mustWrite("pages/home.tmpl", `{{define "content"}}page-v1{{end}}`)

	reloader, err := render.NewTemplateRenderer(render.Config{FS: os.DirFS(tmp), Reload: true})
	if err != nil {
		t.Fatalf("NewTemplateRenderer reload: %v", err)
	}
	b1, _ := reloader.RenderPage(context.Background(), "home", nil)
	if string(b1) != "page-v1" {
		t.Fatalf("want page-v1, got %q", b1)
	}

	mustWrite("pages/home.tmpl", `{{define "content"}}page-v2{{end}}`)
	mustWrite("partials/frag.tmpl", `{{define "frag"}}v2{{end}}`)
	b2, err := reloader.RenderPage(context.Background(), "home", nil)
	if err != nil || string(b2) != "page-v2" {
		t.Fatalf("expected reloaded page-v2, got %q err=%v", b2, err)
	}
	f2, err := reloader.RenderFragment(context.Background(), "frag", nil)
	if err != nil || string(f2) != "v2" {
		t.Fatalf("expected reloaded frag v2, got %q err=%v", f2, err)
	}
}

func TestDefaultFuncMapHelpers(t *testing.T) {
	fm := render.DefaultFuncMap()

	if got := fm["fmtFloat"].(func(int, float64) string)(2, 3.14159); got != "3.14" {
		t.Fatalf("fmtFloat = %q", got)
	}
	if got := fm["pct"].(func(float64) string)(12.5); got != "12.50%" {
		t.Fatalf("pct = %q", got)
	}

	commaFn := fm["commaInt"].(func(int64) string)
	commaCases := []struct {
		in   int64
		want string
	}{
		{0, "0"},
		{42, "42"},
		{-42, "-42"},
		{999, "999"},
		{1000, "1,000"},
		{1234567, "1,234,567"},
		{-1234567, "-1,234,567"},
		{100000, "100,000"},
	}
	for _, tc := range commaCases {
		if got := commaFn(tc.in); got != tc.want {
			t.Fatalf("commaInt(%d) = %q, want %q", tc.in, got, tc.want)
		}
	}

	compactFn := fm["compactNum"].(func(float64) string)
	compactCases := []struct {
		in   float64
		want string
	}{
		{500, "500"},
		{1500, "1.5K"},
		{2_500_000, "2.50M"},
		{3_250_000_000, "3.25B"},
		{-1_500_000, "-1.50M"},
	}
	for _, tc := range compactCases {
		if got := compactFn(tc.in); got != tc.want {
			t.Fatalf("compactNum(%g) = %q, want %q", tc.in, got, tc.want)
		}
	}

	if _, exists := fm["safeHTML"]; exists {
		t.Fatalf("safeHTML must be opt-in (AllowUnsafeHTML: true), not present in DefaultFuncMap")
	}

	// Verify AllowUnsafeHTML: false rejects {{safeHTML .}}, while AllowUnsafeHTML: true enables it.
	unsafeFS := fstest.MapFS{
		"base.tmpl":       &fstest.MapFile{Data: []byte(`{{define "base"}}{{template "content" .}}{{end}}`)},
		"pages/home.tmpl": &fstest.MapFile{Data: []byte(`{{define "content"}}{{safeHTML .}}{{end}}`)},
	}
	if _, err := render.NewTemplateRenderer(render.Config{FS: unsafeFS}); err == nil {
		t.Fatalf("expected error parsing safeHTML when AllowUnsafeHTML is false")
	}
	rUnsafe, err := render.NewTemplateRenderer(render.Config{FS: unsafeFS, AllowUnsafeHTML: true})
	if err != nil {
		t.Fatalf("expected safeHTML to succeed with AllowUnsafeHTML=true: %v", err)
	}
	if out, err := rUnsafe.RenderPage(context.Background(), "home", "<b>ok</b>"); err != nil || string(out) != "<b>ok</b>" {
		t.Fatalf("AllowUnsafeHTML render = %q err=%v", out, err)
	}

	toJSON := fm["toJSON"].(func(any) string)
	if got := toJSON(map[string]int{"a": 1}); !strings.Contains(got, `"a": 1`) {
		t.Fatalf("toJSON valid = %q", got)
	}
	if got := toJSON(make(chan int)); got != "{}" {
		t.Fatalf("toJSON fallback = %q, want {}", got)
	}
}
