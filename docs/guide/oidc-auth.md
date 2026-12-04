# OIDC Login & Role Enforcement (`auth/oidc`)

Pulse includes a **zero-dependency Go standard library OpenID Connect provider** (`github.com/MegacoderKim/pulse/auth/oidc`) implementing Authorization Code + **PKCE (S256)**, OIDC Discovery, JWKS (`RS256`/`RS384`/`RS512`/`ES256`/`ES384`/`ES512`) ID token verification, explicit group-to-role allowlisting, and revocable logout sessions.

---

## Security Properties

- **Canonical issuer + subject identity:** Authenticated principals receive `Principal.ID = "<issuer>|<sub>"` (`oidc.CanonicalSubject`), preventing cross-issuer subject collisions.
- **Explicit group allowlist (`GroupRoleMap`):** Only verified IdP groups present in `GroupRoleMap` are mapped to Pulse roles (`viewer`, `operator`, `admin`). Unmapped groups are ignored, and users with no mapped roles receive `403 Forbidden`.
- **Protected app, reactive endpoints, and event streams:** Enabling OIDC sets `app.Config.RequireAuth = true` and `LoginPath = "/auth/login"`, redirecting unauthenticated browser `GET /` visits to sign-in while rejecting unauthenticated `/_pulse/input/*`, `/_pulse/action/*`, `/_pulse/manifest`, `/metrics`, and `/events` (SSE) requests with HTTP `401 Unauthorized` (plus `HX-Redirect` for HTMX callers).
- **Immediate logout revocation (single & multi-replica):** `POST /auth/logout` (protected by Go stdlib `CrossOriginProtection`) revokes the server-side auth session, clears auth and reactive cookies, and immediately rejects any replayed cookie. Pass a shared `oidc.Config.SessionStore` (such as a shared `session.FileStore`, Redis, or PostgreSQL `session.Store`) alongside the shared `CookieSecret` so login sessions, TTL expiry, and logout revocations take effect immediately across every replica (failing closed on store errors). Omitting `SessionStore` stores OIDC sessions in process memory and is intended for single-replica deployments only.
- **Account-switch isolation & prior-cookie revocation:** Completing `/auth/callback` revokes any prior browser OIDC session cookie before issuing the new one, and `App.RotateSession` preserves reactive inputs only for anonymous→authenticated sign-in or same-`Principal.ID` rotation—resetting inputs to defaults on cross-account switches (User A → User B) or authenticated→anonymous rotation.
- **Demo switcher disabled in production:** When `OIDC` (or any real `Authenticator`) is configured, the Incident Console strictly disables the demo role switcher and refuses to mount `/demo-role`.

---

## Configuring OIDC on the Incident Console

```bash
export DATABASE_URL="postgres://pulse:<strong-password>@db.internal:5432/pulse?sslmode=require"
export PULSE_COOKIE_SECRET="$(openssl rand -hex 32)"
export PULSE_OIDC_ISSUER="https://idp.company.example/realms/pulse"
export PULSE_OIDC_CLIENT_ID="pulse-incident-console"
export PULSE_OIDC_CLIENT_SECRET="<client-secret>"
export PULSE_OIDC_REDIRECT_URL="https://ops.company.example/auth/callback"
export PULSE_OIDC_GROUPS_CLAIM="groups" # or "realm_access.roles" for Keycloak
export PULSE_OIDC_ROLE_MAP="sre-admins=admin,oncall-ops=operator,eng-viewers=viewer"

./incident-console --addr 127.0.0.1:8083 --init-db --data /var/lib/pulse/sessions
```

Register `https://ops.company.example/auth/callback` as an allowed redirect URI in your identity provider (Okta, Google Workspace, Microsoft Entra ID, Auth0, or Keycloak).

---

## Wiring OIDC in Any Pulse App

```go
oidcProvider, err := oidc.New(oidc.Config{
    Issuer:       os.Getenv("PULSE_OIDC_ISSUER"),
    ClientID:     os.Getenv("PULSE_OIDC_CLIENT_ID"),
    ClientSecret: os.Getenv("PULSE_OIDC_CLIENT_SECRET"),
    RedirectURL:  os.Getenv("PULSE_OIDC_REDIRECT_URL"),
    GroupsClaim:  "groups", // supports nested paths like "realm_access.roles"
    GroupRoleMap: map[string]string{
        "sre-admins":  "admin",
        "oncall-ops":  "operator",
        "eng-viewers": "viewer",
    },
    CookieSecret: []byte(os.Getenv("PULSE_COOKIE_SECRET")),
    SessionStore: sessStore, // optional shared session.Store for multi-replica TTL & logout revocation
})
if err != nil {
    log.Fatal(err)
}

a := app.New(app.Config{
    Name:          "Incident Console",
    Renderer:      renderer,
    Authenticator: oidcProvider.Authenticator(),
    RequireAuth:   true,
    LoginPath:     oidcProvider.LoginPath(),
})
oidcProvider.Mount(a) // mounts GET /auth/login, GET /auth/callback, POST /auth/logout
```

### Role Matrix (Incident Console)

| Role | View & Filter (`GET /`, `/_pulse/input/*`, `/events`) | Acknowledge (`ack_incident`) | Resolve (`resolve_incident`) |
| :--- | :--- | :--- | :--- |
| Anonymous | Redirect to `/auth/login` (`GET /`) / `401` (reactive & SSE) | `401 Unauthorized` | `401 Unauthorized` |
| `viewer` | Allowed (`200`) | `403 Forbidden` | `403 Forbidden` |
| `operator` | Allowed (`200`) | Allowed (`200`) | `403 Forbidden` |
| `admin` | Allowed (`200`) | Allowed (`200`) | Allowed (`200`) |
