package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestGalleryHubMountsAll24DemosAndFiltersReactively(t *testing.T) {
	h, hubApp, cleanup, err := buildGallery(t.TempDir(), false)
	if err != nil {
		t.Fatalf("buildGallery failed: %v", err)
	}
	defer func() { _ = cleanup() }()

	demos := allDemos()
	if len(demos) != 24 {
		t.Fatalf("expected 24 registered demos, got %d", len(demos))
	}

	// 1. Gallery landing page renders all 24 cards.
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET / returned %d", rec.Code)
	}
	landing := rec.Body.String()
	for _, d := range demos {
		if !strings.Contains(landing, "/demos/"+d.Slug+"/") {
			t.Fatalf("landing page missing launch URL for %q", d.Slug)
		}
	}

	// 2. Reactive category + search filtering.
	ts, err := hubApp.NewTestSession(context.Background())
	if err != nil {
		t.Fatalf("NewTestSession: %v", err)
	}
	resCat, err := ts.SetInput(context.Background(), "category", "Extensions")
	if err != nil {
		t.Fatalf("SetInput category: %v", err)
	}
	if !strings.Contains(resCat.Fragments["gallery_grid"], "Showing <strong>7</strong>") {
		t.Fatalf("expected 7 Extensions demos, got:\n%s", resCat.Fragments["gallery_grid"])
	}
	resQ, err := ts.SetInput(context.Background(), "q", "OIDC")
	if err != nil {
		t.Fatalf("SetInput q: %v", err)
	}
	if !strings.Contains(resQ.Fragments["gallery_grid"], "oidc-rbac-playground") {
		t.Fatalf("expected OIDC search match, got:\n%s", resQ.Fragments["gallery_grid"])
	}

	// 3. Every single one of the 24 mounted demos serves HTTP 200 OK with back-to-gallery navigation!
	for _, d := range demos {
		t.Run("mounted/"+d.Slug, func(t *testing.T) {
			urlPath := "/demos/" + d.Slug + "/"
			demoRec := httptest.NewRecorder()
			h.ServeHTTP(demoRec, httptest.NewRequest(http.MethodGet, urlPath, nil))
			if demoRec.Code != http.StatusOK {
				t.Fatalf("GET %s returned %d: %s", urlPath, demoRec.Code, demoRec.Body.String())
			}
			body := demoRec.Body.String()
			if !strings.Contains(body, "← All Examples") {
				t.Fatalf("GET %s missing gallery back-link '← All Examples'", urlPath)
			}
			// Bare prefix redirects cleanly to trailing slash.
			bareRec := httptest.NewRecorder()
			h.ServeHTTP(bareRec, httptest.NewRequest(http.MethodGet, "/demos/"+d.Slug, nil))
			if bareRec.Code != http.StatusMovedPermanently {
				t.Fatalf("GET /demos/%s expected 301 redirect, got %d", d.Slug, bareRec.Code)
			}
		})
	}
}
