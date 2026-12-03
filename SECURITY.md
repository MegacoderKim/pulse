# Security Policy

## Supported Versions

| Version | Supported |
|---|---|
| `v0.4.x` | Yes |
| `< v0.4.0` | Upgrade to latest minor release |

## Built-In Security Guarantees

Pulse ships secure defaults out of the box with zero external Go dependencies:

- **CSRF Protection:** Go standard library `http.NewCrossOriginProtection()` protects all state-changing requests (`POST /_pulse/*`).
- **CSP & Security Headers:** Per-request 128-bit cryptographic CSP nonces (`PageData.CSPNonce`), `X-Frame-Options: DENY`, `X-Content-Type-Options: nosniff`, `Referrer-Policy`, `Permissions-Policy`, and automatic `Strict-Transport-Security` over TLS.
- **Bounded Resources (DoS Defense):** `MaxActiveRuntimes` LRU+TTL session cache eviction, `MaxBodyBytes` (`http.MaxBytesReader` returning `413`), `sse.Broker` global & per-topic caps (`429`), and `security.RateLimiter` with bounded client tracking.
- **Session & Identity Integrity:** HMAC-SHA256 signed `HttpOnly` cookies with `PreviousSecrets` zero-downtime key rotation, automatic `Secure` flag over HTTPS, `Principal.ID` session binding, and automatic session-ID rotation on anonymous→authenticated transitions.
- **HTML Auto-Escaping & Redirect Safety:** Go `html/template` escaping is enforced everywhere; raw `safeHTML` is disabled by default (`AllowUnsafeHTML: false`), and `htmx.SafeRedirect` blocks open redirects.
- **Agent Plane Least Privilege:** `agent.ReadOnlyPolicy()` denies write tools by default and records every tool call to a secret-free `AuditLog`.

## Reporting a Vulnerability

Please **do not** open a public GitHub issue for security vulnerabilities.

Instead, report privately via [GitHub Security Advisories](https://github.com/MegacoderKim/pulse/security/advisories/new) or email the maintainer listed in `git log`. Include:

1. Affected package/version and reproduction steps (or a failing Go test).
2. Potential impact and suggested mitigation if known.

We aim to acknowledge reports within 48 hours and publish a patched release promptly.
