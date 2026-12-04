# Actions, Events, SSE, Auth & Telemetry

Pulse includes batteries-included primitives for full-stack internal tools — typed server actions, live event broadcasting, SSE streaming, namespaced modules, and RBAC guards — all with zero external Go dependencies.

## 1. Typed Server Actions (`app.ActionDef`)

Use `RegisterAction` for imperative server operations (creating records, approving workflows, launching background jobs, handling file uploads):

```go
a.RegisterAction(app.ActionDef{
    Name:         "ack_incident",
    Description:  "Acknowledge an active incident",
    RequiredRole: "operator",
    Handler: func(ac *app.ActionContext) error {
        id := ac.Params.Get("id")
        if err := store.Ack(id, ac.Principal.Name); err != nil {
            return err
        }
        _ = ac.Bus.Publish(ac, events.Event{Topic: "incident.acked", Payload: id})
        ac.Refresh("incident_table", "audit_feed")
        ac.Toast("is-info", "Acknowledged "+id)
        return nil
    },
})
```

Invoke from HTML with standard HTMX:

```html
<button hx-post="/_pulse/action/ack_incident" hx-vals='{"id":"INC-101"}' hx-swap="none">
  Acknowledge
</button>
```

!!! note "Concurrency & Panic Safety in Actions"
    Read-only actions (that do not mutate session inputs) skip snapshot writes completely so they never clobber concurrent replica edits. Actions that mutate inputs persist through optimistic CAS (`SaveIfVersion`) and merge only the inputs changed by the action on conflict—without replaying `ActionDef.Handler` side effects. Panicking action handlers safely release the session lock and roll back uncommitted input edits.

## 2. Composable Namespaced Modules (`app.Namespace`)

Mount the exact same Go module multiple times on one page without signal or DOM ID collisions:

```go
ns := app.NewNamespace("us_east")
target := ns.FloatInput("target", "US-East SLA (%)", 99.9, app.FloatRange(95, 99.99))
a.RegisterInputs(target)
a.OnSession(func(rt *app.Runtime) {
    sig := app.Bind(rt, target)
    ns.Output(rt, "budget", "sla_card", func(r *reactive.ReadCtx) (any, error) {
        return calcBudget(sig.Get(r)), nil
    })
})
```

## 3. Event Bus (`events/`)

Every `App` exposes `a.Bus()` (default `events.NewMemoryBus(100)`), supporting exact-topic and wildcard (`"*"`) subscribers plus ring-buffer `History(limit)` for audit feeds.

## 4. Server-Sent Events (`sse/`)

Use `sse.NewBroker()` to stream real-time HTML fragments, logs, or `reactive.Task[T]` progress frames over W3C `text/event-stream` with automatic keepalive heartbeats:

```go
broker := sse.NewBroker()
a.Handle("GET", "/events/{sid}", "SSE progress stream", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
    broker.ServeTopic(w, r, r.PathValue("sid"), nil)
}))
```

## 5. Auth & Role Guards (`app.Principal`)

Wire any authentication source (reverse-proxy headers, OIDC session cookie, JWT) via `Config.Authenticator`:

```go
Config{
    Authenticator: func(r *http.Request) (*app.Principal, error) {
        return &app.Principal{ID: "u1", Name: "Harrison", Roles: []string{"operator"}}, nil
    },
}
```

Use `ActionDef.RequiredRole` for action-level RBAC or `app.RequireRole("admin", handler)` for custom routes. On login or account change, `App.RotateSession` isolates sessions across account switches (resetting inputs to defaults on A→B switches while preserving anonymous→authenticated sign-in). See [OIDC Login (`auth/oidc`)](oidc-auth.md) and [SAML 2.0 via Keycloak](saml-keycloak.md) for zero-dependency SSO.

## 6. URL Bookmarkable State & Telemetry (`/metrics`)

- Set `BookmarkURL: true` to hydrate initial input signals from URL query parameters (`GET /?seats=100&tier=enterprise`) and automatically sync updates via `HX-Replace-Url`.
- Set `Telemetry: telemetry.NewCollector(logger)` to expose Prometheus text exposition metrics at `GET /metrics` (`pulse_http_requests_total`, `pulse_reactive_flushes_total`, `pulse_reactive_outputs_rendered_total`, `pulse_actions_total`). HTTP request instrumentation wraps `Authenticator` and panic recovery so every completed request—including early `401` auth rejections and recovered pre-response `500` panics—is counted and logged exactly once.
