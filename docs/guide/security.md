# Security Hardening Guide (`security/`)

Pulse is designed to be **secure by default**—defending against CSRF, XSS, session fixation, IDOR, open redirects, memory exhaustion, and oversized payloads using pure Go standard library primitives.

## Defense-in-Depth Controls Built Into `app.App`

| Layer | Protection | Configuration |
|---|---|---|
| **CSRF** | Go stdlib `http.NewCrossOriginProtection()` blocks cross-site browser POSTs (`403`) | Always enabled |
| **CSP & Headers** | `X-Frame-Options: DENY`, `Permissions-Policy`, `X-Content-Type-Options: nosniff`, `HSTS` (over TLS), and per-request 128-bit CSP nonce (`PageData.CSPNonce`) | `Config.SecurityHeaders` (enabled by default) |
| **Runtime Memory Cap** | LRU + idle TTL eviction on in-process session runtimes prevents cookie-less `GET /` OOM DoS | `Config.MaxActiveRuntimes` (default `4096`), `Config.RuntimeIdleTTL` (default `30m`) |
| **Body Size Cap** | `http.MaxBytesReader` enforces hard request size limits (`413 Payload Too Large`) across inputs, batches, and actions | `Config.MaxBodyBytes` (default `1 MiB`), `ActionDef.MaxBodyBytes` (e.g. `2 MiB` uploads) |
| **Rate Limiting** | Memory-bounded token-bucket limiter (`429 Too Many Requests` + `Retry-After`) with opt-in trusted proxy CIDRs | `Config.RateLimiter = security.NewRateLimiter(...)` |
| **Session Integrity** | HMAC-SHA256 `HttpOnly` cookies, auto-`Secure` over TLS, `PreviousSecrets` key rotation, `Principal.ID` binding, cross-account reset on A→B rotation, and shared OIDC logout revocation | `session.CookieCodec`, `app.RotateSession`, `app.VerifySession`, `oidc.Config.SessionStore` |
| **Ops Endpoint RBAC** | Gate `GET /_pulse/manifest` and `GET /metrics` behind an admin/ops role | `Config.OpsRole: "admin"` |
| **Template, SVG & Redirect Hygiene** | `safeHTML` disabled by default (`AllowUnsafeHTML: false`); `htmx.WrapOOB` escapes attributes & sanitizes tags; unknown-field errors route to `#pulse-global-error`; `charts.Donut` validates/escapes colors; `htmx.SafeRedirect` blocks `//evil.com` and external schemes | `render.Config.AllowUnsafeHTML`, `htmx.WrapOOB`, `htmx.SafeRedirect`, `charts.Donut` |
| **SSE Flood & IDOR Defense** | `sse.WithMaxClients` / `sse.WithMaxPerTopic` (`429`) + `a.VerifySession(r)` ownership check | `sse.NewBroker(...)` |

## Example: Production-Hardened `app.Config`

```go
codec := session.NewCookieCodec([]byte(os.Getenv("PULSE_COOKIE_SECRET")))
codec.PreviousSecrets = [][]byte{[]byte(os.Getenv("PULSE_COOKIE_SECRET_PREV"))}
codec.Secure = true

limiter := security.NewRateLimiter(security.RateLimitConfig{
    RequestsPerSecond: 15,
    Burst:             30,
    MaxClients:        10000,
    TrustedProxies:    []string{"10.0.0.0/8"},
})

a := app.New(app.Config{
    Name:              "Internal Ops Portal",
    Renderer:          renderer,
    SessionStore:      fileStore,
    CookieCodec:       codec,
    RateLimiter:       limiter,
    OpsRole:           "admin",
    MaxBodyBytes:      512 << 10, // 512 KiB
    MaxActiveRuntimes: 2048,
    RuntimeIdleTTL:    20 * time.Minute,
    EnableManifest:    true,
})
```

## Using Nonce CSP in Templates

Every page render receives a fresh cryptographic nonce in `{{.CSPNonce}}`:

```html
<script nonce="{{.CSPNonce}}">
  document.body.addEventListener("pulse:updated", function(evt) {
    // Runs safely under strict script-src 'self' 'nonce-...'
  });
</script>
```

Avoid inline `onclick="..."` / `onchange="..."` HTML attributes—attach listeners inside a nonced `<script>` block or use HTMX attributes (`hx-post`, `hx-trigger`).

## Protecting Session-Scoped SSE Endpoints Against IDOR

Always verify the caller's signed session cookie matches the requested SSE topic:

```go
a.Handle("GET", "/events/{sid}", "Session SSE stream", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
    sid := r.PathValue("sid")
    callerSID, err := a.VerifySession(r)
    if err != nil || callerSID == "" || callerSID != sid {
        http.Error(w, "Forbidden", http.StatusForbidden)
        return
    }
    broker.ServeTopic(w, r, sid, nil)
}))
```

## Secret Hygiene & Loopback Demo Defaults

- **No committed placeholder cookie secrets:** `pulse new` writes an empty `PULSE_COOKIE_SECRET=` in `.env.example`. When durable session storage (`--data` / `PULSE_DATA_DIR`) is enabled in generated starters or in `adapters/postgres/cmd/incident-console`, startup fails fast if `PULSE_COOKIE_SECRET` is empty, shorter than 32 bytes, or matches a placeholder prefix (`replace-with*`, `change-me*`).
- **Loopback-by-default demo consoles:** `examples/incident-console` binds `127.0.0.1:8083` by default and refuses non-loopback `--addr` values unless `PULSE_ALLOW_NON_LOOPBACK_DEMO=1` is set explicitly. Similarly, `docker-compose.yml` binds `incident-console` (`127.0.0.1:8083`) and `incident-console-pg` (`127.0.0.1:8086`) to host loopback unless `PULSE_DEMO_BIND_HOST` is overridden, and `scripts/run-examples.sh` (`make examples`) binds `127.0.0.1` unless `PULSE_EXAMPLES_BIND_HOST` is set.

## Automated Security Scanning & Verification in CI

Every push, pull request, and weekly Monday schedule runs `.github/workflows/security.yml` alongside `.github/workflows/ci.yml`:

- **`govulncheck ./...`** — official Go vulnerability database check.
- **`gosec`** — static AST security analysis across all core Pulse packages.
- **Runtime & Deployment Security Checks (`ci.yml`)** — verifies loopback-by-default Docker Compose bindings, startup rejection of missing/placeholder secrets, `PostgreSQL Persistence Integration`, and full `Keycloak SAML Broker Compose E2E` login & logout revocation.
- **Dependabot** (`.github/dependabot.yml`) monitors GitHub Actions, Docker base images, and MkDocs dependencies weekly.
