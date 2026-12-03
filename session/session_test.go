package session_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/MegacoderKim/pulse/session"
)

func TestMemoryStoreLifecycleAndExpiry(t *testing.T) {
	now := time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC)
	var mu sync.Mutex
	clock := func() time.Time {
		mu.Lock()
		defer mu.Unlock()
		return now
	}

	store := session.NewMemoryStore(
		session.WithTTL(10*time.Minute),
		session.WithClock(clock),
	)
	defer store.Close()

	ctx := context.Background()
	id, err := session.NewID()
	if err != nil {
		t.Fatalf("NewID: %v", err)
	}

	orig := &session.Snapshot{
		ID:     id,
		Values: map[string]any{"rate": 4.2},
	}
	if err := store.Save(ctx, orig); err != nil {
		t.Fatalf("Save: %v", err)
	}

	// Mutating orig after Save must not affect stored state.
	orig.Values["rate"] = 99.0

	loaded, err := store.Load(ctx, id)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if loaded.Values["rate"] != 4.2 {
		t.Fatalf("expected isolated snapshot 4.2, got %v", loaded.Values["rate"])
	}

	// Advance past TTL -> Load returns ErrNotFound.
	mu.Lock()
	now = now.Add(11 * time.Minute)
	mu.Unlock()

	if _, err := store.Load(ctx, id); !errors.Is(err, session.ErrNotFound) {
		t.Fatalf("expected ErrNotFound after expiry, got %v", err)
	}
}

func TestCookieCodecSignVerifyAndTamperRejection(t *testing.T) {
	codec := session.NewCookieCodec([]byte("super-secret-test-key"))

	rec := httptest.NewRecorder()
	codec.Write(rec, "abc123")

	resp := rec.Result()
	cookies := resp.Cookies()
	if len(cookies) != 1 {
		t.Fatalf("expected 1 cookie, got %d", len(cookies))
	}

	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.AddCookie(cookies[0])

	id, err := codec.Read(req)
	if err != nil || id != "abc123" {
		t.Fatalf("expected abc123, got id=%q err=%v", id, err)
	}

	// Tampering with signature must fail verification.
	tampered := *cookies[0]
	tampered.Value = "abc123.deadbeef"
	req2 := httptest.NewRequest(http.MethodGet, "/", nil)
	req2.AddCookie(&tampered)
	if _, err := codec.Read(req2); !errors.Is(err, session.ErrInvalidSignature) {
		t.Fatalf("expected ErrInvalidSignature, got %v", err)
	}
}

func TestMemoryStorePurgeCountContextAndConcurrency(t *testing.T) {
	now := time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC)
	var mu sync.Mutex
	clock := func() time.Time {
		mu.Lock()
		defer mu.Unlock()
		return now
	}

	store := session.NewMemoryStore(
		session.WithTTL(5*time.Minute),
		session.WithClock(clock),
	)
	defer func() {
		// Double Close must be safe.
		_ = store.Close()
		_ = store.Close()
	}()

	ctx := context.Background()
	_ = store.Save(ctx, &session.Snapshot{ID: "s1", Values: map[string]any{"k": 1}})

	mu.Lock()
	now = now.Add(3 * time.Minute)
	mu.Unlock()
	_ = store.Save(ctx, &session.Snapshot{ID: "s2", Values: map[string]any{"k": 2}})

	if store.Count() != 2 {
		t.Fatalf("expected Count=2, got %d", store.Count())
	}

	// Advance 3 more minutes: s1 expired (6m > 5m), s2 still active (3m <= 5m).
	mu.Lock()
	now = now.Add(3 * time.Minute)
	mu.Unlock()

	removed := store.PurgeExpired()
	if removed != 1 || store.Count() != 1 {
		t.Fatalf("expected 1 purged and 1 remaining, got removed=%d count=%d", removed, store.Count())
	}

	// Cancelled context returns ctx.Err on Load, Save, Delete.
	cctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := store.Load(cctx, "s2"); !errors.Is(err, context.Canceled) {
		t.Fatalf("Load cancelled: got %v", err)
	}
	if err := store.Save(cctx, &session.Snapshot{ID: "s3"}); !errors.Is(err, context.Canceled) {
		t.Fatalf("Save cancelled: got %v", err)
	}
	if err := store.Delete(cctx, "s2"); !errors.Is(err, context.Canceled) {
		t.Fatalf("Delete cancelled: got %v", err)
	}

	// Nil Snapshot.Clone returns nil safely.
	var nilSnap *session.Snapshot
	if nilSnap.Clone() != nil {
		t.Fatalf("expected nil clone")
	}

	// Concurrent Load/Save/Delete/Purge race test.
	var wg sync.WaitGroup
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			key := "sess-" + string(rune('a'+id))
			for j := 0; j < 25; j++ {
				_ = store.Save(ctx, &session.Snapshot{ID: key, Values: map[string]any{"n": j}})
				_, _ = store.Load(ctx, key)
				_ = store.PurgeExpired()
				_ = store.Count()
			}
			_ = store.Delete(ctx, key)
		}(i)
	}
	wg.Wait()
}

func TestCookieCodecEdgeCasesAndClear(t *testing.T) {
	// Nil secret generates a random 32-byte key.
	c1 := session.NewCookieCodec(nil)
	c2 := session.NewCookieCodec(nil)
	if len(c1.Secret) != 32 {
		t.Fatalf("expected 32-byte random secret, got %d", len(c1.Secret))
	}

	signed := c1.Sign("user-1")
	if id, err := c1.Verify(signed); err != nil || id != "user-1" {
		t.Fatalf("Verify own signature failed: id=%q err=%v", id, err)
	}
	// Verifying with a different secret must fail.
	if _, err := c2.Verify(signed); !errors.Is(err, session.ErrInvalidSignature) {
		t.Fatalf("expected cross-secret rejection, got %v", err)
	}

	// Malformed cookie payloads.
	for _, bad := range []string{"", "nodot", ".deadbeef", "id.", "id.not-hex!"} {
		if _, err := c1.Verify(bad); !errors.Is(err, session.ErrInvalidSignature) {
			t.Fatalf("Verify(%q) expected ErrInvalidSignature, got %v", bad, err)
		}
	}

	// Missing cookie returns ErrNotFound.
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	if _, err := c1.Read(req); !errors.Is(err, session.ErrNotFound) {
		t.Fatalf("missing cookie expected ErrNotFound, got %v", err)
	}

	// Clear sets MaxAge = -1 and empty value.
	rec := httptest.NewRecorder()
	c1.Clear(rec)
	cookies := rec.Result().Cookies()
	if len(cookies) != 1 || cookies[0].MaxAge != -1 || cookies[0].Value != "" {
		t.Fatalf("unexpected Clear cookie: %+v", cookies)
	}
}

func TestCookieCodecKeyRotationAndAutoSecure(t *testing.T) {
	oldKey := []byte("old-signing-secret-key-00000001")
	newKey := []byte("new-signing-secret-key-00000002")

	oldCodec := session.NewCookieCodec(oldKey)
	signedOld := oldCodec.Sign("sess-rotate-1")

	rotatedCodec := session.NewCookieCodec(newKey)
	rotatedCodec.PreviousSecrets = [][]byte{oldKey}

	// Old cookie verifies seamlessly under rotated codec.
	if id, err := rotatedCodec.Verify(signedOld); err != nil || id != "sess-rotate-1" {
		t.Fatalf("expected old cookie to verify after rotation, got id=%q err=%v", id, err)
	}

	// WriteForRequest sets Secure:true when X-Forwarded-Proto: https.
	reqHTTPS := httptest.NewRequest(http.MethodGet, "https://example.com/", nil)
	reqHTTPS.Header.Set("X-Forwarded-Proto", "https")
	rec := httptest.NewRecorder()
	rotatedCodec.WriteForRequest(rec, reqHTTPS, "sess-rotate-1")
	cookies := rec.Result().Cookies()
	if len(cookies) != 1 || !cookies[0].Secure || !cookies[0].HttpOnly {
		t.Fatalf("expected Secure+HttpOnly cookie over HTTPS, got %+v", cookies)
	}
	// Fresh cookie is signed with newKey (oldCodec must reject it).
	if _, err := oldCodec.Verify(cookies[0].Value); err == nil {
		t.Fatalf("re-signed cookie should use newKey, not oldKey")
	}
}
