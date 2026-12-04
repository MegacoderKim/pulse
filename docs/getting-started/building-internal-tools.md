# Internal Tools, Dashboards & Microsites

Product, ops, and data teams constantly need **live dashboards, approval consoles, calculators, and interactive microsites** — and real line-of-business apps need more than sliders and charts. They need **safe mutations, role checks, company SSO, background jobs, audit trails, and durable state**. Pulse ships all of these directly in Go so your team can deliver complete tools without spinning up a separate frontend stack or paying per-seat SaaS fees.

---

## From Team Request to Shipped Tool

- **Ops & Support Consoles:** Triage incidents, approve expenses, manage customer tickets, and record transactional audit trails behind RBAC and SSO.
- **Live Business Dashboards:** Filter metrics, slice cohorts, and render crisp SVG charts that recompute only what changed.
- **Interactive Microsites & Calculators:** Publish pricing configurators, A/B power simulators, or multi-step onboarding wizards on a bookmarkable URL.
- **Self-Serve Data Portals:** Let stakeholders upload CSVs, explore tables interactively, and export reports directly from your Go services.

---

## Everything You Need to Ship Complete Apps

| Capability | Pulse Primitive | How to Use It |
|---|---|---|
| **Typed Server Actions** | `app.ActionDef` (`POST /_pulse/action/{name}`) | Run imperative Go business logic (`ack_incident`, `upload_csv`, `start_simulation`), enforce role guards, publish events, refresh only affected OOB fragments, and display toast notifications. |
| **Non-Blocking Background Jobs** | `reactive.Task[T]` + `sse.Broker` | Execute long-running simulations, batch jobs, or upstream API calls outside the reactive flush, cancel cleanly via `context.Context`, and stream live HTML progress over Server-Sent Events. |
| **Built-In Auth & RBAC Guards** | `app.Principal`, `Authenticator`, `RequiredRole`, `OpsRole` | Plug in any identity provider (SSO headers, JWT, session lookup), bind sessions to principals with automatic rotation, and guard both routes (`app.RequireRole`) and actions (`ActionDef.RequiredRole`) with clean `401`/`403` responses. |
| **Collision-Free Composition** | `app.Namespace` + shared `base.tmpl` | Mount the exact same reusable module multiple times on one page (such as per-region SLA panels) with automatic signal, input, and DOM ID isolation. |
| **Session persistence** | `session.FileStore` and `session.CookieCodec` | Store input snapshots on a persistent volume and reuse the cookie-signing key across deployments so a returning browser can reopen its session. |
| **Multi-app routing** | `http.ServeMux`, `http.StripPrefix`, and `App.Handler()` | Register each app under its own path and set its matching `BasePath`. The multi-app example enables URL bookmarks and exposes a shared metrics collector. |
| **Request protection** | `security/` and `app.Config` | Pulse enables nonce-based CSP, CSRF protection, bounded session runtimes, and request body limits by default. Set `Config.RateLimiter` to enable rate limiting. |
| **Session-specific event streams** | `App.VerifySession` and `sse.Broker.ServeTopic` | In the SSE handler, verify the signed session cookie and check that its session ID owns the requested stream before calling `ServeTopic`. |

---

## Designed for Engineering Velocity — Not Lock-In

- **Plain Git-tracked code:** Every Pulse app lives in clean `.go` and `.tmpl` files. Standard code reviews, IDE refactoring, `go test -race`, `gosec`, and AI coding agents work seamlessly with zero proprietary visual builders or vendor lock-in.
- **Instant first paint, tiny payloads:** No client-side language runtimes or multi-megabyte JavaScript bundles. Browsers receive clean server-rendered HTML and SVG with embedded HTMX 2.0 and Bulma CSS.
- **Direct access to your Go stack:** Call your existing Go domain packages, SQL repositories, gRPC clients, and internal SDKs in-process with zero serialization boilerplate.

---

## See It in Action

Try all 24 live apps right now at **[https://pulse-gallery.fly.dev](https://pulse-gallery.fly.dev)**, explore the [Examples Gallery](../examples/gallery.md), or launch the entire showcase locally in one binary:

```bash
make gallery
# Or launch the classic 6 examples on separate loopback ports (127.0.0.1:8080-8085):
make examples
```
