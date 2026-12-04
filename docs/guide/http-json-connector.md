# Read-Only HTTP/JSON Connector (`store.HTTPStore`)

Pulse keeps external data connectors decoupled behind narrow Go interfaces. Comparing the **PostgreSQL adapter** (`adapters/postgres` + `store.SQLStore`) alongside the **read-only HTTP/JSON adapter** (`store.HTTPStore`) establishes which conventions belong in a future shared connector API and which should stay backend-specific.

---

## Using the HTTP/JSON Connector

`store.HTTPStore` depends solely on Go's standard library (`net/http`, `encoding/json`) and accepts an injected `*http.Client` for timeouts, custom TLS/mTLS transports, or test stubs:

```go
repo, err := store.NewHTTPStore(store.HTTPStoreConfig{
    BaseURL: "https://incidents.internal.example/api/v1",
    Client:  &http.Client{Timeout: 5 * time.Second},
    Headers: http.Header{
        "Authorization": {"Bearer " + os.Getenv("INCIDENTS_API_TOKEN")},
    },
})
if err != nil {
    log.Fatal(err)
}

a, err := console.BuildApp(console.Config{
    Store: repo,
    OIDC:  oidcProvider,
})
```

You can also point the Incident Console directly at any compatible JSON endpoint:

```bash
go run ./examples/incident-console --http-api https://incidents.internal.example/api/v1 --dev
```

### Expected Upstream Endpoints

- `GET /incidents?severity=<all|SEV-1|SEV-2|SEV-3>&page=<1..N>&page_size=<1..50>` → JSON `store.IncidentPage`
- `GET /audit?limit=<1..100>` → JSON array `[]store.AuditRecord` or `{"items": [...]}`

---

## PostgreSQL vs HTTP/JSON Comparison

| Dimension | PostgreSQL (`SQLStore` / `adapters/postgres`) | HTTP/JSON (`HTTPStore`) | Shared Convention? |
| :--- | :--- | :--- | :--- |
| **Context cancellation** | Passed into `QueryContext` / `BeginTx` | Passed into `http.NewRequestWithContext` | **Yes — reuse.** Every connector read accepts `context.Context` and honors cancellation immediately. |
| **Filtering & bounded pagination** | `ListFilter.Normalize()` + `LIMIT/OFFSET` (`MaxPageSize=50`) | `ListFilter.Normalize()` + query params + `buildPage` | **Yes — reuse.** Shared filter normalization and `Page[T]` metadata (`Total`, `TotalPages`, `HasPrev`, `HasNext`). |
| **Error reporting & UI Retry** | `IncidentTableView.LoadError` -> inline Retry button | `HTTP 503` / network error -> inline Retry button | **Yes — reuse.** Connectors return wrapped errors; UI surfaces inline error + Retry while preserving filters. |
| **Explicit Refresh** | `POST /_pulse/action/refresh_incidents` re-queries DB | `POST /_pulse/action/refresh_incidents` re-fetches API | **Yes — reuse.** Invalidating outputs via `ac.Refresh(...)` works identically across backends. |
| **Zero-I/O `pulse inspect`** | `RegisterOutputs` + `OnSessionInit` skips DB calls | `Init` is a no-op; `OnSessionInit` skips HTTP calls | **Yes — reuse.** Cold manifest discovery must never issue DB or HTTP I/O. |
| **Read-only vs transactional writes** | Single SQL transaction (`BeginTx` / `Commit` / `Rollback`) | Returns `store.ErrReadOnly` | **Keep split.** Read ports (`Reader`) should be separate from transactional write ports (`Writer`). |
| **Transport & auth config** | `*sql.DB` pool settings, DSN, `search_path` isolation | Injected `*http.Client`, static/bearer headers, body cap | **Backend-specific.** Never hide `*sql.DB` or `*http.Client` behind a lowest-common-denominator config struct. |

---

## Conventions Warranting Reuse in a Shared Connector API

Based on implementing and contract-testing both adapters (`examples/incident-console/store/contract_test.go`), four minimal conventions warrant standardization before introducing additional connectors:

1. **Split `Reader` from `Writer`:** Many internal dashboards sit on top of read-only REST/GraphQL services. Keep mutations optional (or return `ErrReadOnly`) so read-only connectors do not fake transactional semantics.
2. **Standardized bounded pagination envelope (`Page[T]` + `ListFilter.Normalize()`):** Enforcing `MaxPageSize` and page-clamping in one place prevents accidental unbounded scans across both SQL and HTTP backends.
3. **Strict `context.Context` propagation + bounded reads:** Every call passes the caller's request context and enforces response/row limits (`io.LimitReader` / `LIMIT`).
4. **Shared contract test suite (`RunReadOnlyRepositoryContract`):** Every new connector runs the same behavioral suite covering pagination, filter normalization, out-of-range clamping, and cancellation before merging.
