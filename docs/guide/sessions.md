# Sessions & Scaling (`session/`)

Pulse isolates reactive state per user while keeping horizontal scaling straightforward.

## Snapshot vs. Live Runtime

A common pitfall in stateful web frameworks is trying to serialize live closures or channels into Redis. Pulse cleanly separates the two:

1. **Persisted `session.Snapshot`** — plain, JSON-serializable map of input values (`ID`, `Values map[string]any`, `CreatedAt`, `UpdatedAt`, `ExpiresAt`).
2. **In-process `*app.Runtime`** — the live `reactive.Graph` with memoized `Computed[T]` caches and output bindings, cached per process and protected by a per-session mutex.

When a request arrives on a new replica (or after a process restart), `App.resolveSession` loads the `Snapshot` from `session.Store`, rehydrates a fresh `Runtime` from your module wiring, primes its reactive edges, and resumes seamlessly.

## The `session.Store` Port

```go
type Store interface {
    Load(ctx context.Context, id string) (*Snapshot, error)
    Save(ctx context.Context, snap *Snapshot) error
    Delete(ctx context.Context, id string) error
    Close() error
}
```

### Default In-Memory Adapter (`MemoryStore`)

- Sliding TTL expiration (default `30 * time.Minute`, configurable via `session.WithTTL`).
- Background cleanup reaper stopped cleanly on `App.Close()` / graceful shutdown.
- Deep-clones `Snapshot.Values` on `Load` and `Save` to eliminate shared-map races.

### Signed Session Cookies (`CookieCodec`)

- Signs session IDs with **HMAC-SHA256** (`<id>.<hmac_hex>`) and verifies using constant-time `hmac.Equal`.
- Sets `HttpOnly: true` and `SameSite: http.SameSiteLaxMode` by default.
- Rejects missing, malformed, or tampered cookies cleanly (`ErrNotFound` / `ErrInvalidSignature`).
- Provide a stable `CookieCodec` secret across replicas in production:

```go
codec := session.NewCookieCodec([]byte(os.Getenv("PULSE_COOKIE_SECRET")))
codec.Secure = true // enable over HTTPS
```
