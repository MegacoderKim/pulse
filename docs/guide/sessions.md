# Sessions & Scaling (`session/`)

Pulse isolates reactive state per user while keeping warm multi-replica consistency deterministic.

## Snapshot vs. Live Runtime

A common pitfall in stateful web frameworks is trying to serialize live closures or channels into Redis. Pulse cleanly separates the two:

1. **Persisted `session.Snapshot`** — plain, JSON-serializable map of input values (`ID`, `PrincipalID`, monotonic `Version`, `Values map[string]any`, `CreatedAt`, `UpdatedAt`, `ExpiresAt`).
2. **In-process `*app.Runtime`** — the live `reactive.Graph` with memoized `Computed[T]` caches and output bindings, cached per process and protected by a per-session mutex.

When a request arrives on **either** a fresh replica **or** an already-warm replica, `App.resolveSession` loads the latest `Snapshot` from `session.Store`. If the cached `Runtime` holds an older `Snapshot.Version`, Pulse automatically batches the latest persisted input values into the warm `Runtime` before rendering or handling the request—so two warm replicas sharing a `session.Store` and `PULSE_COOKIE_SECRET` never serve stale input state.

---

## Multi-Replica Concurrency Policy

Pulse implements an explicit **Optimistic Merge-and-Retry (`session.CASStore`)** policy across warm replicas:

- Every persisted `Snapshot` carries a monotonic `Version uint64`.
- Built-in `MemoryStore` and `FileStore` (and external Redis/PostgreSQL stores implementing `session.CASStore`) expose `SaveIfVersion(ctx, expectedVersion, snap)`, returning `session.ErrVersionConflict` when another replica committed first.
- **Overlapping updates to disjoint inputs** (e.g., Replica A sets `seats=80` while Replica B concurrently sets `tier=enterprise`): the conflicting replica reloads the latest snapshot, merges only its own validated input changes on top, re-evaluates affected outputs, and retries the CAS write—preserving **both** edits with zero lost updates.
- **Overlapping updates to the same input** (e.g., Replica A sets `seats=80` while Replica B concurrently sets `seats=95`): writes serialize deterministically under **last-commit-wins**, and every replica converges to the identical committed value on the next request.
- Custom `session.Store` adapters that do not implement `CASStore` fall back cleanly to unconditional `Save` (last-writer-wins) while still benefiting from per-request warm-cache re-hydration.

---

## Event-Stream (SSE) & EventBus Routing Limits

While HTTP page loads, inputs, and server actions work seamlessly across any warm replica sharing a `session.Store` + `PULSE_COOKIE_SECRET`, long-lived SSE streams have two explicit routing requirements:

1. **Per-session SSE streams** (such as background `reactive.Task[T]` progress in `examples/task-stream`): route via **sticky load-balancer affinity** (e.g., Kubernetes `sessionAffinity: ClientIP` or ingress cookie stickiness) because the background goroutine runs inside the pod that accepted the triggering request.
2. **Cross-session broadcast SSE streams** (such as live updates in `examples/incident-console`): the default `events.MemoryBus` and `sse.Broker` are in-process. To fan out live mutations across multiple pods, plug a shared pub/sub adapter (Redis Pub/Sub, NATS, or PostgreSQL `LISTEN/NOTIFY`) into `app.Config.EventBus`.

---

## The `session.Store` & `session.CASStore` Ports

```go
type Store interface {
    Load(ctx context.Context, id string) (*Snapshot, error)
    Save(ctx context.Context, snap *Snapshot) error
    Delete(ctx context.Context, id string) error
    Close() error
}

type CASStore interface {
    Store
    SaveIfVersion(ctx context.Context, expectedVersion uint64, snap *Snapshot) error
}
```

### Signed Session Cookies (`CookieCodec`)

- Signs session IDs with **HMAC-SHA256** (`<id>.<hmac_hex>`) and verifies using constant-time `hmac.Equal`.
- Sets `HttpOnly: true` and `SameSite: http.SameSiteLaxMode` by default (`Secure` auto-enables on HTTPS).
- Provide an identical 32+ byte `CookieCodec` secret across all replicas:

```go
codec := session.NewCookieCodec([]byte(os.Getenv("PULSE_COOKIE_SECRET")))
codec.Secure = true // enable behind HTTPS
```
