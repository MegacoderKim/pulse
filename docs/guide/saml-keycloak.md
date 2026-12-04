# SAML 2.0 Sign-In Through Keycloak (Identity Broker)

When your organization uses a **SAML-only identity provider** (such as ADFS, Shibboleth, PingFederate, or a SAML-only Okta/Entra enterprise app), use **Keycloak** as an identity broker in front of Pulse. Pulse stays strictly on its zero-dependency OpenID Connect adapter (`auth/oidc`) while Keycloak translates SAML 2.0 assertions and maps SAML group attributes into verified OIDC claims.

---

## Architecture

```mermaid
sequenceDiagram
    participant B as Browser
    participant P as Pulse Incident Console (OIDC)
    participant K as Keycloak Broker (OIDC + SAML SP)
    participant S as Company SAML 2.0 IdP

    B->>P: GET /
    P-->>B: 302 /auth/login -> Keycloak /auth (PKCE S256)
    B->>K: GET /realms/pulse/protocol/openid-connect/auth
    K-->>B: Redirect SAML AuthnRequest -> Company SAML IdP
    B->>S: Authenticate at Company SAML IdP
    S-->>B: Signed SAMLResponse (NameID + memberOf)
    B->>K: POST /realms/pulse/broker/corp-saml-idp/endpoint
    K->>K: Validate SAML XML + map memberOf -> realm_access.roles
    K-->>B: 302 /auth/callback?code=...&state=...
    B->>P: GET /auth/callback
    P->>K: POST /token (code + PKCE verifier)
    K-->>P: Signed RS256 ID Token (realm_access.roles)
    P->>P: Verify JWKS + map explicit GroupRoleMap -> Principal
    P-->>B: 303 / (authenticated session)
```

---

## Step-by-Step Setup

### 1. Import the Realm Configuration

Pulse ships a pre-configured Keycloak realm template at [`deploy/keycloak/realm-pulse-saml-broker.json`](https://github.com/MegacoderKim/pulse/blob/main/deploy/keycloak/realm-pulse-saml-broker.json) and a starter Compose stack at [`deploy/keycloak/docker-compose.saml.yml`](https://github.com/MegacoderKim/pulse/blob/main/deploy/keycloak/docker-compose.saml.yml):

1. Generate deployment-specific signing and OIDC client secrets and start the stack:
   ```bash
   export PULSE_COOKIE_SECRET="$(openssl rand -hex 32)"
   export PULSE_OIDC_CLIENT_SECRET="$(openssl rand -hex 24)"
   docker compose -f deploy/keycloak/docker-compose.saml.yml up --build
   ```
   `keycloak-realm-init` runs `deploy/keycloak/render-realm.sh` to reject missing/placeholder `PULSE_OIDC_CLIENT_SECRET` values and inject your secret into `realm-pulse-saml-broker.json` (which explicitly defines `basic`, `profile`, `email`, and `groups` client scopes for Keycloak 26 compatibility). `keycloak` and `incident-console` share one loopback network namespace (`network_mode: "service:keycloak"`) so both the host browser and the console reach the exact same issuer URL (`http://127.0.0.1:8090/realms/pulse`).
2. Or, for an existing Keycloak instance, open Keycloak Admin Console → **Create Realm** → import `realm-pulse-saml-broker.json`, then replace the `__PULSE_OIDC_CLIENT_SECRET__` client secret placeholder on `pulse-incident-console` with your deployment-specific secret.
3. Under **Identity providers → `corp-saml-idp`**:
   - Paste your company IdP's **Single Sign-On Service URL**, **Single Logout Service URL**, **IdP Entity ID**, and **X.509 signing certificate** (or import your IdP's SAML metadata XML directly).
   - Keep **Want Assertions Signed = ON**, **Validate Signature = ON**, and **Sync Mode = FORCE** so group removals in your SAML IdP propagate on every sign-in.
4. Export Keycloak's SAML SP metadata (`https://<keycloak>/realms/pulse/broker/corp-saml-idp/endpoint/descriptor`) and register it in your company SAML IdP, releasing `NameID` (email) and `memberOf` (groups).

### 2. Configure SAML Attribute-to-Role Mappers

In Keycloak (**Identity providers → `corp-saml-idp` → Mappers**), map upstream SAML `memberOf` values to Keycloak realm roles (`Sync Mode = FORCE`):

| SAML `memberOf` Attribute Value | Keycloak Realm Role (`realm_access.roles`) | Pulse Role (`PULSE_OIDC_ROLE_MAP`) | Incident Console Permissions |
| :--- | :--- | :--- | :--- |
| `corp-sre-admins` | `pulse-admins` | `admin` | Read, filter, refresh, **acknowledge**, **resolve** |
| `corp-oncall-ops` | `pulse-operators` | `operator` | Read, filter, refresh, **acknowledge** (`resolve` -> `403`) |
| `corp-eng-viewers` | `pulse-viewers` | `viewer` | Read, filter, refresh (`ack` & `resolve` -> `403`) |

### 3. Point Pulse at Keycloak's OIDC Endpoints

Pulse reads Keycloak's nested `realm_access.roles` claim natively via `PULSE_OIDC_GROUPS_CLAIM`:

```bash
export DATABASE_URL="postgres://pulse:<strong-password>@db.internal:5432/pulse?sslmode=require"
export PULSE_COOKIE_SECRET="$(openssl rand -hex 32)"
export PULSE_OIDC_ISSUER="https://sso.company.example/realms/pulse"
export PULSE_OIDC_CLIENT_ID="pulse-incident-console"
export PULSE_OIDC_CLIENT_SECRET="<keycloak-client-secret>"
export PULSE_OIDC_REDIRECT_URL="https://ops.company.example/auth/callback"
export PULSE_OIDC_GROUPS_CLAIM="realm_access.roles"
export PULSE_OIDC_ROLE_MAP="pulse-admins=admin,pulse-operators=operator,pulse-viewers=viewer"

./incident-console --addr 127.0.0.1:8083 --init-db --data /var/lib/pulse/sessions
```

### 4. Verify End-to-End Flow

1. Visit `https://ops.company.example/` while signed out → redirected through Keycloak to your SAML IdP.
2. Sign in as an operator (`memberOf=corp-oncall-ops`) → returns to Pulse showing your display name.
3. **Permitted action:** Click **Ack** on `INC-101` → succeeds (`200 OK`) and appends a committed audit entry.
4. **Denied action:** Click **Resolve** on `INC-101` → rejected (`403 Forbidden`, requires `admin`).
5. **Logout:** Click **Sign out** (`POST /auth/logout`) → session revoked immediately; navigating back to `/` redirects to `/auth/login` and API/SSE requests return `401 Unauthorized`.

This entire 3-party SAML XML → Keycloak Broker → Pulse OIDC flow (including permitted `ack_incident`, denied `resolve_incident`, and logout revocation) is verified automatically both in unit/integration tests (`examples/incident-console/saml_keycloak_test.go`) and against a live Keycloak 26 + PostgreSQL + Incident Console Docker Compose stack via `./deploy/keycloak/verify-saml-compose.sh` (run on every PR in CI as `Keycloak SAML Broker Compose E2E`).

---

## Architecture Decision Record: Direct SAML 2.0 Integration Deferred

- **Decision:** Do **not** add a direct SAML 2.0 XML signature/encryption library to Pulse's zero-dependency core module (`go.mod`). Support SAML-only enterprise IdPs via Keycloak OIDC brokering.
- **Rationale:** SAML 2.0 XML canonicalization (`xml-exc-c14n`) and XML Digital Signatures carry a large attack surface (XML signature wrapping, entity expansion, DTD issues) and require third-party XML crypto dependencies, whereas brokering through Keycloak keeps Pulse's core binary 100% Go standard library and reuses one hardened PKCE + JWKS OIDC code path.
- **Future Trigger:** If a customer explicitly prohibits operating an identity broker (Keycloak / Dex / Okta OIDC bridge) and mandates direct SAML 2.0 SP termination in Go, revisit this decision by introducing an **optional isolated submodule** (`adapters/saml`, mirroring `adapters/postgres`) that produces an `app.Authenticator` without adding dependencies to the root `github.com/MegacoderKim/pulse` module.
