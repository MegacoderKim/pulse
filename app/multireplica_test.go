package app_test

import (
	"context"
	"errors"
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

type failingCASStore struct {
	session.CASStore
	failSaveIfVersion func(expectedVersion uint64, snap *session.Snapshot) error
	uncondSaves       atomic.Int64
	saveIfCalls       atomic.Int64
}

func (f *failingCASStore) Save(ctx context.Context, snap *session.Snapshot) error {
	f.uncondSaves.Add(1)
	return f.CASStore.Save(ctx, snap)
}

func (f *failingCASStore) SaveIfVersion(ctx context.Context, expectedVersion uint64, snap *session.Snapshot) error {
	f.saveIfCalls.Add(1)
	if f.failSaveIfVersion != nil {
		if err := f.failSaveIfVersion(expectedVersion, snap); err != nil {
			return err
		}
	}
	return f.CASStore.SaveIfVersion(ctx, expectedVersion, snap)
}

type failingPlainStore struct {
	inner    session.Store
	failSave atomic.Bool
}

func (f *failingPlainStore) Load(ctx context.Context, id string) (*session.Snapshot, error) {
	return f.inner.Load(ctx, id)
}
func (f *failingPlainStore) Save(ctx context.Context, snap *session.Snapshot) error {
	if f.failSave.Load() {
		return errors.New("plain store write failed")
	}
	return f.inner.Save(ctx, snap)
}
func (f *failingPlainStore) Delete(ctx context.Context, id string) error {
	return f.inner.Delete(ctx, id)
}
func (f *failingPlainStore) Close() error { return f.inner.Close() }

func TestInputPersistenceFailureAndExhaustedCASPreserveCommittedState(t *testing.T) {
	secret := []byte("0123456789abcdef0123456789abcdef")

	readBody := func(h http.Handler, cookie *http.Cookie) string {
		req := httptest.NewRequest(http.MethodGet, "/", nil)
		req.AddCookie(cookie)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("GET / status=%d body=%s", rec.Code, rec.Body.String())
		}
		return rec.Body.String()
	}

	postSeats := func(h http.Handler, cookie *http.Cookie, val string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/_pulse/input/seats", strings.NewReader("seats="+val))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Set("HX-Request", "true")
		req.AddCookie(cookie)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}

	t.Run("cas_storage_error_surfaces_500_without_unconditional_fallback", func(t *testing.T) {
		base := session.NewMemoryStore()
		defer func() { _ = base.Close() }()
		store := &failingCASStore{CASStore: base}

		a := buildReplicaApp(t, store, secret)
		h := a.Handler()

		initRec := httptest.NewRecorder()
		h.ServeHTTP(initRec, httptest.NewRequest(http.MethodGet, "/", nil))
		cookie := initRec.Result().Cookies()[0]
		savesBefore := store.uncondSaves.Load()

		// Inject storage failure on SaveIfVersion.
		store.failSaveIfVersion = func(uint64, *session.Snapshot) error {
			return errors.New("storage backend unavailable")
		}

		rec := postSeats(h, cookie, "90")
		if rec.Code != http.StatusInternalServerError {
			t.Fatalf("expected HTTP 500 on storage error, got %d body=%s", rec.Code, rec.Body.String())
		}
		if got := store.uncondSaves.Load(); got != savesBefore {
			t.Fatalf("unconditional Save fallback must not run on storage error (calls went %d -> %d)", savesBefore, got)
		}

		// Both the warm replica and a fresh replica must preserve the last committed snapshot (SEATS=25).
		if body := readBody(h, cookie); !strings.Contains(body, "SEATS=25;TIER=pro;TOTAL=500") {
			t.Fatalf("warm replica leaked uncommitted speculative state: %s", body)
		}
		fresh := buildReplicaApp(t, base, secret)
		if body := readBody(fresh.Handler(), cookie); !strings.Contains(body, "SEATS=25;TIER=pro;TOTAL=500") {
			t.Fatalf("fresh replica did not preserve committed state: %s", body)
		}
	})

	t.Run("non_cas_storage_error_surfaces_500_and_restores_runtime", func(t *testing.T) {
		base := session.NewMemoryStore()
		defer func() { _ = base.Close() }()
		store := &failingPlainStore{inner: base}

		a := buildReplicaApp(t, store, secret)
		h := a.Handler()

		initRec := httptest.NewRecorder()
		h.ServeHTTP(initRec, httptest.NewRequest(http.MethodGet, "/", nil))
		cookie := initRec.Result().Cookies()[0]

		store.failSave.Store(true)
		rec := postSeats(h, cookie, "77")
		if rec.Code != http.StatusInternalServerError {
			t.Fatalf("expected HTTP 500 on plain Save error, got %d body=%s", rec.Code, rec.Body.String())
		}
		if body := readBody(h, cookie); !strings.Contains(body, "SEATS=25;TIER=pro;TOTAL=500") {
			t.Fatalf("warm replica retained uncommitted value after plain Save failure: %s", body)
		}
		fresh := buildReplicaApp(t, base, secret)
		if body := readBody(fresh.Handler(), cookie); !strings.Contains(body, "SEATS=25;TIER=pro;TOTAL=500") {
			t.Fatalf("fresh replica unexpected state: %s", body)
		}
	})

	t.Run("exhausted_cas_conflicts_surface_409_and_preserve_last_committed_snapshot", func(t *testing.T) {
		base := session.NewMemoryStore()
		defer func() { _ = base.Close() }()
		store := &failingCASStore{CASStore: base}

		replicaA := buildReplicaApp(t, store, secret)
		replicaB := buildReplicaApp(t, base, secret)
		hA, hB := replicaA.Handler(), replicaB.Handler()

		initRec := httptest.NewRecorder()
		hA.ServeHTTP(initRec, httptest.NewRequest(http.MethodGet, "/", nil))
		cookie := initRec.Result().Cookies()[0]

		// Replica B commits seats=80 legitimately.
		if recB := postSeats(hB, cookie, "80"); recB.Code != http.StatusOK {
			t.Fatalf("Replica B commit failed: %d %s", recB.Code, recB.Body.String())
		}

		// Force every CAS attempt from Replica A to conflict so all retries are exhausted.
		savesBefore := store.uncondSaves.Load()
		store.failSaveIfVersion = func(uint64, *session.Snapshot) error {
			return session.ErrVersionConflict
		}

		recA := postSeats(hA, cookie, "120")
		if recA.Code != http.StatusConflict {
			t.Fatalf("expected HTTP 409 on exhausted CAS retries, got %d body=%s", recA.Code, recA.Body.String())
		}
		if got := store.uncondSaves.Load(); got != savesBefore {
			t.Fatalf("exhausted CAS retries triggered unconditional Save fallback (%d -> %d)", savesBefore, got)
		}
		if store.saveIfCalls.Load() < 2 {
			t.Fatalf("expected multiple CAS retry attempts before exhaustion, got %d", store.saveIfCalls.Load())
		}

		// Store, warm Replica A, and fresh Replica C must all preserve seats=80 (NOT 120 or stale 25).
		if body := readBody(hA, cookie); !strings.Contains(body, "SEATS=80;TIER=pro;TOTAL=1600") {
			t.Fatalf("warm Replica A did not sync to last committed snapshot (80): %s", body)
		}
		fresh := buildReplicaApp(t, base, secret)
		if body := readBody(fresh.Handler(), cookie); !strings.Contains(body, "SEATS=80;TIER=pro;TOTAL=1600") {
			t.Fatalf("fresh replica did not preserve last committed snapshot (80): %s", body)
		}
	})
}

func TestActionConcurrencySkipsReadOnlyWritesAndMergesWithoutSideEffectReplay(t *testing.T) {
	secret := []byte("0123456789abcdef0123456789abcdef")

	readBody := func(h http.Handler, cookie *http.Cookie) string {
		req := httptest.NewRequest(http.MethodGet, "/", nil)
		req.AddCookie(cookie)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("GET / status=%d body=%s", rec.Code, rec.Body.String())
		}
		return rec.Body.String()
	}

	t.Run("read_only_action_does_not_overwrite_concurrent_replica_edit", func(t *testing.T) {
		base := session.NewMemoryStore()
		defer func() { _ = base.Close() }()
		spy := &failingCASStore{CASStore: base}

		replicaA := buildReplicaApp(t, spy, secret)
		replicaB := buildReplicaApp(t, base, secret)

		entered := make(chan struct{})
		release := make(chan struct{})
		replicaA.RegisterAction(app.ActionDef{
			Name: "noop",
			Handler: func(ac *app.ActionContext) error {
				close(entered)
				<-release
				ac.Toast("is-info", "checked")
				return nil
			},
		})

		hA, hB := replicaA.Handler(), replicaB.Handler()

		// Warm both replicas at seats=25 (version 1).
		initRec := httptest.NewRecorder()
		hA.ServeHTTP(initRec, httptest.NewRequest(http.MethodGet, "/", nil))
		cookie := initRec.Result().Cookies()[0]

		warmB := httptest.NewRequest(http.MethodGet, "/", nil)
		warmB.AddCookie(cookie)
		hB.ServeHTTP(httptest.NewRecorder(), warmB)

		savesBefore := spy.uncondSaves.Load()
		casBefore := spy.saveIfCalls.Load()

		// Start read-only action on Replica A.
		actDone := make(chan *httptest.ResponseRecorder, 1)
		go func() {
			req := httptest.NewRequest(http.MethodPost, "/_pulse/action/noop", nil)
			req.Header.Set("HX-Request", "true")
			req.AddCookie(cookie)
			rec := httptest.NewRecorder()
			hA.ServeHTTP(rec, req)
			actDone <- rec
		}()
		<-entered

		// While Replica A is running noop, Replica B commits seats=80.
		updB := httptest.NewRequest(http.MethodPost, "/_pulse/input/seats", strings.NewReader("seats=80"))
		updB.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		updB.Header.Set("HX-Request", "true")
		updB.AddCookie(cookie)
		recB := httptest.NewRecorder()
		hB.ServeHTTP(recB, updB)
		if recB.Code != http.StatusOK || !strings.Contains(recB.Body.String(), "SEATS=80") {
			t.Fatalf("Replica B seats=80 failed: %d %s", recB.Code, recB.Body.String())
		}

		// Let Replica A's read-only action finish.
		close(release)
		actRec := <-actDone
		if actRec.Code != http.StatusOK {
			t.Fatalf("noop action status=%d body=%s", actRec.Code, actRec.Body.String())
		}
		if spy.uncondSaves.Load() != savesBefore || spy.saveIfCalls.Load() != casBefore {
			t.Fatalf("read-only action must skip snapshot writes (uncond %d->%d, cas %d->%d)",
				savesBefore, spy.uncondSaves.Load(), casBefore, spy.saveIfCalls.Load())
		}

		// Warm Replica A, Replica B, and fresh Replica C must ALL read seats=80 (NOT 25)!
		fresh := buildReplicaApp(t, base, secret)
		for name, h := range map[string]http.Handler{"A": hA, "B": hB, "C": fresh.Handler()} {
			if body := readBody(h, cookie); !strings.Contains(body, "SEATS=80;TIER=pro;TOTAL=1600") {
				t.Fatalf("replica %s lost seats=80 after read-only action: %s", name, body)
			}
		}
	})

	t.Run("mutating_action_merges_changed_inputs_via_cas_without_replaying_side_effects", func(t *testing.T) {
		base := session.NewMemoryStore()
		defer func() { _ = base.Close() }()

		var sideEffects atomic.Int32
		entered := make(chan struct{})
		release := make(chan struct{})

		inSeats := app.IntInput("seats", "Seats", 25, app.IntRange(1, 500))
		inTier := app.SelectInput("tier", "Tier", "pro", []string{"starter", "pro", "enterprise"})

		buildWithUpgradeAction := func(store session.Store) *app.App {
			fsys := fstest.MapFS{
				"base.tmpl":         &fstest.MapFile{Data: []byte(`{{define "base"}}{{template "content" .}}{{end}}`)},
				"partials/out.tmpl": &fstest.MapFile{Data: []byte(`{{define "summary"}}SEATS={{.Seats}};TIER={{.Tier}};TOTAL={{.Total}}{{end}}`)},
				"pages/index.tmpl":  &fstest.MapFile{Data: []byte(`{{define "content"}}<div id="summary">{{template "summary" .Outputs.summary}}</div>{{end}}`)},
			}
			renderer, err := render.NewTemplateRenderer(render.Config{FS: fsys})
			if err != nil {
				t.Fatal(err)
			}
			a := app.New(app.Config{
				Name:         "PricingActionReplica",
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
			a.RegisterAction(app.ActionDef{
				Name: "upgrade_tier",
				Handler: func(ac *app.ActionContext) error {
					sideEffects.Add(1)
					close(entered)
					<-release
					app.Bind(ac.Runtime, inTier).Set("enterprise")
					return nil
				},
			})
			return a
		}

		replicaA := buildWithUpgradeAction(base)
		replicaB := buildWithUpgradeAction(base)
		hA, hB := replicaA.Handler(), replicaB.Handler()

		// Warm both replicas at seats=25, tier=pro (version 1).
		initRec := httptest.NewRecorder()
		hA.ServeHTTP(initRec, httptest.NewRequest(http.MethodGet, "/", nil))
		cookie := initRec.Result().Cookies()[0]

		warmB := httptest.NewRequest(http.MethodGet, "/", nil)
		warmB.AddCookie(cookie)
		hB.ServeHTTP(httptest.NewRecorder(), warmB)

		// Start upgrade_tier action on Replica A (reads version 1).
		actDone := make(chan *httptest.ResponseRecorder, 1)
		go func() {
			req := httptest.NewRequest(http.MethodPost, "/_pulse/action/upgrade_tier", nil)
			req.Header.Set("HX-Request", "true")
			req.AddCookie(cookie)
			rec := httptest.NewRecorder()
			hA.ServeHTTP(rec, req)
			actDone <- rec
		}()
		<-entered

		// Concurrently commit seats=80 on Replica B (advances store to version 2).
		updB := httptest.NewRequest(http.MethodPost, "/_pulse/input/seats", strings.NewReader("seats=80"))
		updB.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		updB.Header.Set("HX-Request", "true")
		updB.AddCookie(cookie)
		recB := httptest.NewRecorder()
		hB.ServeHTTP(recB, updB)
		if recB.Code != http.StatusOK {
			t.Fatalf("Replica B seats=80 failed: %d %s", recB.Code, recB.Body.String())
		}

		// Release Replica A's action; CAS conflict must merge tier=enterprise onto seats=80 without replaying handler.
		close(release)
		actRec := <-actDone
		if actRec.Code != http.StatusOK {
			t.Fatalf("upgrade_tier action status=%d body=%s", actRec.Code, actRec.Body.String())
		}
		if got := sideEffects.Load(); got != 1 {
			t.Fatalf("action handler side effect must execute exactly once, got %d", got)
		}
		if !strings.Contains(actRec.Body.String(), "SEATS=80;TIER=enterprise;TOTAL=4000") {
			t.Fatalf("action response did not reflect merged state (seats=80, tier=enterprise): %s", actRec.Body.String())
		}

		fresh := buildWithUpgradeAction(base)
		for name, h := range map[string]http.Handler{"A": hA, "B": hB, "C": fresh.Handler()} {
			if body := readBody(h, cookie); !strings.Contains(body, "SEATS=80;TIER=enterprise;TOTAL=4000") {
				t.Fatalf("replica %s diverged after concurrent action merge: %s", name, body)
			}
		}
	})
}
