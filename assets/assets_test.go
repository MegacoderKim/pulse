package assets_test

import (
	"io/fs"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/MegacoderKim/pulse/assets"
)

func TestStaticFSEmbeddedFiles(t *testing.T) {
	fsys := assets.StaticFS()
	for _, name := range []string{"htmx.min.js", "bulma.min.css", "pulse.css", "pulse.js"} {
		data, err := fs.ReadFile(fsys, name)
		if err != nil {
			t.Fatalf("expected embedded %s: %v", name, err)
		}
		if len(data) < 100 {
			t.Fatalf("embedded %s unexpectedly small (%d bytes)", name, len(data))
		}
	}
}

func TestHandlerCacheHeadersAndServing(t *testing.T) {
	prod := assets.Handler(false)
	dev := assets.Handler(true)

	recProd := httptest.NewRecorder()
	prod.ServeHTTP(recProd, httptest.NewRequest(http.MethodGet, "/pulse.css", nil))
	if recProd.Code != http.StatusOK {
		t.Fatalf("prod GET /pulse.css = %d", recProd.Code)
	}
	if got := recProd.Header().Get("Cache-Control"); got != "public, max-age=86400" {
		t.Fatalf("prod Cache-Control = %q", got)
	}
	if !strings.Contains(recProd.Body.String(), "--pulse-accent") {
		t.Fatalf("expected pulse.css content")
	}

	recDev := httptest.NewRecorder()
	dev.ServeHTTP(recDev, httptest.NewRequest(http.MethodGet, "/htmx.min.js", nil))
	if recDev.Code != http.StatusOK {
		t.Fatalf("dev GET /htmx.min.js = %d", recDev.Code)
	}
	if got := recDev.Header().Get("Cache-Control"); got != "no-store" {
		t.Fatalf("dev Cache-Control = %q", got)
	}

	rec404 := httptest.NewRecorder()
	prod.ServeHTTP(rec404, httptest.NewRequest(http.MethodGet, "/does-not-exist.js", nil))
	if rec404.Code != http.StatusNotFound {
		t.Fatalf("expected 404 for missing asset, got %d", rec404.Code)
	}
}

func TestPulseCSSDarkModeTagAndButtonContrastRules(t *testing.T) {
	data, err := fs.ReadFile(assets.StaticFS(), "pulse.css")
	if err != nil {
		t.Fatalf("read pulse.css: %v", err)
	}
	css := string(data)
	for _, want := range []string{
		"--bulma-light-light-invert-l:",
		`html[data-theme="dark"] .tag.is-light`,
		`html[data-theme="dark"] .button .tag.is-light`,
		`html[data-theme="dark"] .notification.is-light`,
		`html[data-theme="dark"] .button.is-primary.is-light`,
	} {
		if !strings.Contains(css, want) {
			t.Fatalf("pulse.css missing dark-mode contrast rule %q", want)
		}
	}

	jsData, err := fs.ReadFile(assets.StaticFS(), "pulse.js")
	if err != nil {
		t.Fatalf("read pulse.js: %v", err)
	}
	if !strings.Contains(string(jsData), "window.PulseIsland") {
		t.Fatalf("pulse.js missing window.PulseIsland helper")
	}
}
