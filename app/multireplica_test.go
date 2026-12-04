package app_test

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/fstest"

	"github.com/MegacoderKim/pulse/app"
	"github.com/MegacoderKim/pulse/reactive"
	"github.com/MegacoderKim/pulse/render"
	"github.com/MegacoderKim/pulse/session"
)

func buildReplicaApp(t *testing.T, store session.Store, secret []byte) *app.App {
	t.Helper()
	fsys := fstest.MapFS{
		"base.tmpl":         &fstest.MapFile{Data: []byte(`{{define "base"}}{{template "content" .}}{{end}}`)},
		"partials/out.tmpl": &fstest.MapFile{Data: []byte(`{{define "summary"}}SEATS={{.Seats}};TIER={{.Tier}};TOTAL={{.Total}}{{end}}`)},
		"pages/index.tmpl":  &fstest.MapFile{Data: []byte(`{{define "content"}}<div id="summary">{{template "summary" .Outputs.summary}}</div>{{end}}`)},
	}
	renderer, err := render.NewTemplateRenderer(render.Config{FS: fsys})
	if err != nil {
		t.Fatal(err)
	}

	inSeats := app.IntInput("seats", "Seats", 25, app.IntRange(1, 500))
	inTier := app.SelectInput("tier", "Tier", "pro", []string{"starter", "pro", "enterprise"})

	a := app.New(app.Config{
		Name:         "PricingReplica",
		Renderer:     renderer,
		SessionStore: store,
		CookieCodec:  session.NewCookieCodec(secret),
		Logger:       slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	a.RegisterInputs(inSeats, inTier)
	a.OnSession(func(rt *app.Runtime) {
		seats := app.Bind(rt, inSeats)
		tier := app.Bind(rt, inTier)
		rt.Output("summary", "summary", func(r *reactive.ReadCtx) (any, error) {
			s := seats.Get(r)
			tr := tier.Get(r)
			rate := 20
			if tr == "enterprise" {
				rate = 50
			} else if tr == "starter" {
				rate = 10
			}
			return map[string]any{"Seats": s, "Tier": tr, "Total": s * rate}, nil
		})
	})
	return a
}

func TestWarmTwoReplicasAndFreshReplicaStayConsistent(t *testing.T) {
	secret := []byte("0123456789abcdef0123456789abcdef")

	stores := []struct {
		name  string
		build func(t *testing.T) (session.Store, session.Store, session.Store)
	}{
		{
			name: "shared_memory_store",
			build: func(t *testing.T) (session.Store, session.Store, session.Store) {
				ms := session.NewMemoryStore()
				t.Cleanup(func() { _ = ms.Close() })
				return ms, ms, ms
			},
		},
		{
			name: "shared_file_store",
			build: func(t *testing.T) (session.Store, session.Store, session.Store) {
				dir := t.TempDir()
				sA, err := session.NewFileStore(dir)
				if err != nil {
					t.Fatal(err)
				}
				sB, err := session.NewFileStore(dir)
				if err != nil {
					t.Fatal(err)
				}
				sC, err := session.NewFileStore(dir)
				if err != nil {
					t.Fatal(err)
				}
				return sA, sB, sC
			},
		},
	}

	for _, sc := range stores {
		t.Run(sc.name, func(t *testing.T) {
			storeA, storeB, storeC := sc.build(t)
			replicaA := buildReplicaApp(t, storeA, secret)
			replicaB := buildReplicaApp(t, storeB, secret)
			hA := replicaA.Handler()
			hB := replicaB.Handler()

			// 1. Warm Replica A at default 25 seats and capture signed session cookie.
			recA0 := httptest.NewRecorder()
			hA.ServeHTTP(recA0, httptest.NewRequest(http.MethodGet, "/", nil))
			if recA0.Code != http.StatusOK || !strings.Contains(recA0.Body.String(), "SEATS=25;TIER=pro;TOTAL=500") {
				t.Fatalf("Replica A initial GET / failed: %d %s", recA0.Code, recA0.Body.String())
			}
			cookie := recA0.Result().Cookies()[0]

			// 2. Warm Replica B at 25 seats with the SAME session cookie.
			reqB0 := httptest.NewRequest(http.MethodGet, "/", nil)
			reqB0.AddCookie(cookie)
			recB0 := httptest.NewRecorder()
			hB.ServeHTTP(recB0, reqB0)
			if recB0.Code != http.StatusOK || !strings.Contains(recB0.Body.String(), "SEATS=25;TIER=pro;TOTAL=500") {
				t.Fatalf("Replica B warmup failed: %d %s", recB0.Code, recB0.Body.String())
			}

			// 3. Change seats to 80 on Replica A.
			updA := httptest.NewRequest(http.MethodPost, "/_pulse/input/seats", strings.NewReader("seats=80"))
			updA.Header.Set("Content-Type", "application/x-www-form-urlencoded")
			updA.Header.Set("HX-Request", "true")
			updA.AddCookie(cookie)
			recUpdA := httptest.NewRecorder()
			hA.ServeHTTP(recUpdA, updA)
			if recUpdA.Code != http.StatusOK || !strings.Contains(recUpdA.Body.String(), "SEATS=80;TIER=pro;TOTAL=1600") {
				t.Fatalf("Replica A update to 80 failed: %d %s", recUpdA.Code, recUpdA.Body.String())
			}

			// 4. Read on WARM Replica B with the same cookie -> MUST show 80 (not stale 25)!
			reqB1 := httptest.NewRequest(http.MethodGet, "/", nil)
			reqB1.AddCookie(cookie)
			recB1 := httptest.NewRecorder()
			hB.ServeHTTP(recB1, reqB1)
			if recB1.Code != http.StatusOK || !strings.Contains(recB1.Body.String(), "SEATS=80;TIER=pro;TOTAL=1600") {
				t.Fatalf("warm Replica B served stale state instead of 80: %d %s", recB1.Code, recB1.Body.String())
			}

			// 5. Read on a brand-new FRESH Replica C -> MUST also show 80!
			replicaC := buildReplicaApp(t, storeC, secret)
			reqC := httptest.NewRequest(http.MethodGet, "/", nil)
			reqC.AddCookie(cookie)
			recC := httptest.NewRecorder()
			replicaC.Handler().ServeHTTP(recC, reqC)
			if recC.Code != http.StatusOK || !strings.Contains(recC.Body.String(), "SEATS=80;TIER=pro;TOTAL=1600") {
				t.Fatalf("fresh Replica C did not read 80: %d %s", recC.Code, recC.Body.String())
			}
		})
	}
}

// barrierCASStore forces two concurrent SaveIfVersion calls at the same
// expectedVersion to overlap deterministically so we can prove CAS conflict
// detection, reload, merge, and retry without flaky timing sleeps.
type barrierCASStore struct {
	session.CASStore
	targetVer uint64
	arrived   atomic.Int32
	gate      chan struct{}
	once      sync.Once
	conflicts atomic.Int64
}

func (b *barrierCASStore) SaveIfVersion(ctx context.Context, expectedVersion uint64, snap *session.Snapshot) error {
	if expectedVersion == b.targetVer {
		if b.arrived.Add(1) >= 2 {
			b.once.Do(func() { close(b.gate) })
		} else {
			select {
			case <-b.gate:
			case <-ctx.Done():
				return ctx.Err()
			}
		}
	}
	err := b.CASStore.SaveIfVersion(ctx, expectedVersion, snap)
	if err == session.ErrVersionConflict {
		b.conflicts.Add(1)
	}
	return err
}

func TestOverlappingUpdatesAcrossTwoWarmReplicasFollowConcurrencyPolicy(t *testing.T) {
	secret := []byte("0123456789abcdef0123456789abcdef")

	// 1. Disjoint overlapping updates (Replica A sets seats=80, Replica B sets tier=enterprise
	// concurrently from the SAME base version) -> CAS merge-and-retry preserves BOTH updates!
	baseStore := session.NewMemoryStore()
	defer func() { _ = baseStore.Close() }()

	shared := &barrierCASStore{
		CASStore:  baseStore,
		targetVer: 1,
		gate:      make(chan struct{}),
	}

	replicaA := buildReplicaApp(t, shared, secret)
	replicaB := buildReplicaApp(t, shared, secret)
	hA, hB := replicaA.Handler(), replicaB.Handler()

	// Warm both replicas at version 1 (seats=25, tier=pro).
	initA := httptest.NewRecorder()
	hA.ServeHTTP(initA, httptest.NewRequest(http.MethodGet, "/", nil))
	cookie := initA.Result().Cookies()[0]

	warmB := httptest.NewRequest(http.MethodGet, "/", nil)
	warmB.AddCookie(cookie)
	hB.ServeHTTP(httptest.NewRecorder(), warmB)

	var wg sync.WaitGroup
	wg.Add(2)
	var codeA, codeB int
	go func() {
		defer wg.Done()
		req := httptest.NewRequest(http.MethodPost, "/_pulse/input/seats", strings.NewReader("seats=80"))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Set("HX-Request", "true")
		req.AddCookie(cookie)
		rec := httptest.NewRecorder()
		hA.ServeHTTP(rec, req)
		codeA = rec.Code
	}()
	go func() {
		defer wg.Done()
		req := httptest.NewRequest(http.MethodPost, "/_pulse/input/tier", strings.NewReader("tier=enterprise"))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Set("HX-Request", "true")
		req.AddCookie(cookie)
		rec := httptest.NewRecorder()
		hB.ServeHTTP(rec, req)
		codeB = rec.Code
	}()
	wg.Wait()

	if codeA != http.StatusOK || codeB != http.StatusOK {
		t.Fatalf("expected both concurrent updates to succeed, got A=%d B=%d", codeA, codeB)
	}
	if shared.conflicts.Load() < 1 {
		t.Fatalf("expected at least 1 deterministic CAS conflict retry, got %d", shared.conflicts.Load())
	}

	// Both replicas + fresh replica MUST converge on BOTH seats=80 AND tier=enterprise (total=4000)!
	replicaC := buildReplicaApp(t, shared, secret)
	for name, h := range map[string]http.Handler{"A": hA, "B": hB, "C": replicaC.Handler()} {
		req := httptest.NewRequest(http.MethodGet, "/", nil)
		req.AddCookie(cookie)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "SEATS=80;TIER=enterprise;TOTAL=4000") {
			t.Fatalf("replica %s lost disjoint concurrent update: %d %s", name, rec.Code, rec.Body.String())
		}
	}

	// 2. Conflicting concurrent updates to the SAME input (seats=60 vs seats=95) ->
	// last-commit-wins deterministically and ALL replicas converge to the identical winning value!
	shared2 := &barrierCASStore{
		CASStore:  baseStore,
		targetVer: 3, // current version after 2 commits above (1 -> 2 -> 3)
		gate:      make(chan struct{}),
	}
	repA2 := buildReplicaApp(t, shared2, secret)
	repB2 := buildReplicaApp(t, shared2, secret)

	wg.Add(2)
	for _, tc := range []struct {
		h   http.Handler
		val int
	}{
		{repA2.Handler(), 60},
		{repB2.Handler(), 95},
	} {
		h, val := tc.h, tc.val
		go func() {
			defer wg.Done()
			req := httptest.NewRequest(http.MethodPost, "/_pulse/input/seats", strings.NewReader(fmt.Sprintf("seats=%d", val)))
			req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
			req.Header.Set("HX-Request", "true")
			req.AddCookie(cookie)
			h.ServeHTTP(httptest.NewRecorder(), req)
		}()
	}
	wg.Wait()

	readBody := func(h http.Handler) string {
		req := httptest.NewRequest(http.MethodGet, "/", nil)
		req.AddCookie(cookie)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec.Body.String()
	}
	finalA := readBody(repA2.Handler())
	finalB := readBody(repB2.Handler())
	finalC := readBody(buildReplicaApp(t, shared2, secret).Handler())
	if finalA != finalB || finalB != finalC {
		t.Fatalf("replicas diverged after overlapping same-input edits:\nA=%s\nB=%s\nC=%s", finalA, finalB, finalC)
	}
	if !strings.Contains(finalA, "SEATS=60") && !strings.Contains(finalA, "SEATS=95") {
		t.Fatalf("unexpected converged value: %s", finalA)
	}
}
