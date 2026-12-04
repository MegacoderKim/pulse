#!/usr/bin/env bash
set -euo pipefail

# End-to-end verification of the real deploy/keycloak/docker-compose.saml.yml stack:
#   1. Rejects placeholder/weak client secrets in keycloak-realm-init.
#   2. Boots Postgres + Keycloak (with provisioned deployment-specific secret) + Incident Console.
#   3. Verifies one shared OIDC issuer reachable from both host browser and Incident Console.
#   4. Configures a real SAML 2.0 IdP realm in Keycloak and completes a full SAML 2.0 login,
#      token exchange, JWKS verification, RBAC allow/deny, and logout revocation flow.

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
COMPOSE_FILE="${SCRIPT_DIR}/docker-compose.saml.yml"
PROJECT_NAME="pulse-saml-verify-$$"

export PULSE_COOKIE_SECRET="${PULSE_COOKIE_SECRET:-$(openssl rand -hex 32)}"
export PULSE_OIDC_CLIENT_SECRET="${PULSE_OIDC_CLIENT_SECRET:-$(openssl rand -hex 24)}"
export KC_ADMIN_PASSWORD="${KC_ADMIN_PASSWORD:-$(openssl rand -hex 16)}"

cleanup() {
  local rc=$?
  if [ "$rc" -ne 0 ]; then
    echo "--- Compose logs (failure diagnostics) ---" >&2
    docker compose -p "$PROJECT_NAME" -f "$COMPOSE_FILE" logs --tail=100 >&2 || true
  fi
  docker compose -p "$PROJECT_NAME" -f "$COMPOSE_FILE" down -v --remove-orphans >/dev/null 2>&1 || true
}
trap cleanup EXIT

echo "1. Verifying placeholder client secret rejection..."
if PULSE_OIDC_CLIENT_SECRET="replace-with-strong-client-secret" \
   docker compose -p "$PROJECT_NAME" -f "$COMPOSE_FILE" run --rm keycloak-realm-init >/dev/null 2>&1; then
  echo "ERROR: keycloak-realm-init accepted placeholder client secret!" >&2
  exit 1
fi
echo "   Placeholder client secret rejected cleanly."

echo "2. Starting real Keycloak + PostgreSQL + Incident Console Compose stack..."
docker compose -p "$PROJECT_NAME" -f "$COMPOSE_FILE" up -d --build

echo "3. Waiting for Keycloak discovery and Incident Console /healthz..."
for i in $(seq 1 60); do
  KC_CODE="$(curl -s -o /dev/null -w '%{http_code}' http://127.0.0.1:8090/realms/pulse/.well-known/openid-configuration || true)"
  APP_CODE="$(curl -s -o /dev/null -w '%{http_code}' http://127.0.0.1:8083/healthz || true)"
  if [ "$KC_CODE" = "200" ] && [ "$APP_CODE" = "200" ]; then
    break
  fi
  sleep 2
done
curl -fsS http://127.0.0.1:8090/realms/pulse/.well-known/openid-configuration | grep -q '"issuer":"http://127.0.0.1:8090/realms/pulse"'
curl -fsS http://127.0.0.1:8083/healthz | grep -q '"status":"ok"'
echo "   Both Keycloak (127.0.0.1:8090) and Incident Console (127.0.0.1:8083) are healthy."

echo "4. Running real discovery, SAML 2.0 broker sign-in, OIDC token exchange, RBAC & logout verification..."
python3 - <<'PY'
import http.cookiejar
import json
import os
import re
import sys
import urllib.error
import urllib.parse
import urllib.request
import xml.etree.ElementTree as ET
from html.parser import HTMLParser

KC_BASE = "http://127.0.0.1:8090"
APP_BASE = "http://127.0.0.1:8083"
ADMIN_PASS = os.environ["KC_ADMIN_PASSWORD"]


class FormAndLinkParser(HTMLParser):
    def __init__(self):
        super().__init__()
        self.links = []
        self.forms = []
        self._cur_form = None

    def handle_starttag(self, tag, attrs):
        d = dict(attrs)
        if tag == "a" and "href" in d:
            self.links.append((d.get("id", ""), d["href"]))
        elif tag == "form":
            self._cur_form = {
                "id": d.get("id", ""),
                "action": d.get("action", ""),
                "method": d.get("method", "get").lower(),
                "inputs": {},
            }
            self.forms.append(self._cur_form)
        elif tag == "input" and self._cur_form is not None and "name" in d:
            self._cur_form["inputs"][d["name"]] = d.get("value", "")

    def handle_endtag(self, tag):
        if tag == "form":
            self._cur_form = None


class NoRedirect(urllib.request.HTTPRedirectHandler):
    def redirect_request(self, req, fp, code, msg, headers, newurl):
        return None


def http_json(method, url, body=None, headers=None):
    hdrs = dict(headers or {})
    data = None
    if body is not None:
        if isinstance(body, (dict, list)):
            data = json.dumps(body).encode("utf-8")
            hdrs.setdefault("Content-Type", "application/json")
        else:
            data = body.encode("utf-8")
    req = urllib.request.Request(url, data=data, headers=hdrs, method=method)
    with urllib.request.urlopen(req, timeout=20) as resp:
        raw = resp.read().decode("utf-8")
        return resp.status, (json.loads(raw) if raw.strip() else None)


# A. Verify discovery document advertises the single shared issuer URL.
_, disc = http_json("GET", f"{KC_BASE}/realms/pulse/.well-known/openid-configuration")
assert disc["issuer"] == f"{KC_BASE}/realms/pulse", f"unexpected issuer: {disc['issuer']}"
assert disc["authorization_endpoint"].startswith(f"{KC_BASE}/realms/pulse/"), disc["authorization_endpoint"]
assert disc["token_endpoint"].startswith(f"{KC_BASE}/realms/pulse/"), disc["token_endpoint"]
assert disc["jwks_uri"].startswith(f"{KC_BASE}/realms/pulse/"), disc["jwks_uri"]
print("   [OK] Discovery issuer and endpoints use single shared URL:", disc["issuer"])

# B. Verify Incident Console reaches Keycloak over the SAME issuer URL on /auth/login.
no_redir = urllib.request.build_opener(NoRedirect())
try:
    no_redir.open(f"{APP_BASE}/auth/login", timeout=15)
    raise AssertionError("expected 302 redirect from /auth/login")
except urllib.error.HTTPError as e:
    assert e.code == 302, f"expected 302 from /auth/login, got {e.code}"
    loc = e.headers.get("Location", "")
    assert loc.startswith(f"{KC_BASE}/realms/pulse/protocol/openid-connect/auth?"), f"bad login redirect: {loc}"
print("   [OK] Incident Console /auth/login discovered Keycloak and redirected to shared issuer")

# C. Configure a live SAML 2.0 IdP realm (corp-saml-sim) inside Keycloak via Admin API.
token_body = urllib.parse.urlencode({
    "grant_type": "password",
    "client_id": "admin-cli",
    "username": "admin",
    "password": ADMIN_PASS,
})
_, tok = http_json(
    "POST",
    f"{KC_BASE}/realms/master/protocol/openid-connect/token",
    body=token_body,
    headers={"Content-Type": "application/x-www-form-urlencoded"},
)
auth_hdr = {"Authorization": f"Bearer {tok['access_token']}"}

saml_idp_realm = {
    "realm": "corp-saml-sim",
    "enabled": True,
    "groups": [{"name": "corp-oncall-ops"}],
    "users": [
        {
            "username": "alice@corp.example",
            "email": "alice@corp.example",
            "firstName": "Alice",
            "lastName": "Ops",
            "enabled": True,
            "emailVerified": True,
            "credentials": [{"type": "password", "value": "AlicePass123!", "temporary": False}],
            "groups": ["/corp-oncall-ops"],
        }
    ],
    "clients": [
        {
            "clientId": f"{KC_BASE}/realms/pulse",
            "name": "Pulse Keycloak SAML Broker SP",
            "enabled": True,
            "protocol": "saml",
            "frontchannelLogout": True,
            "redirectUris": [f"{KC_BASE}/realms/pulse/broker/corp-saml-idp/endpoint"],
            "attributes": {
                "saml.authnstatement": "true",
                "saml.server.signature": "true",
                "saml.assertion.signature": "true",
                "saml.client.signature": "false",
                "saml_name_id_format": "email",
                "saml_force_name_id_format": "true",
                "saml.force.post.binding": "true",
            },
            "protocolMappers": [
                {
                    "name": "memberOf-groups",
                    "protocol": "saml",
                    "protocolMapper": "saml-group-membership-mapper",
                    "consentRequired": False,
                    "config": {
                        "attribute.name": "memberOf",
                        "attribute.nameformat": "Basic",
                        "single": "false",
                        "full.path": "false",
                    },
                },
                {
                    "name": "email",
                    "protocol": "saml",
                    "protocolMapper": "saml-user-property-mapper",
                    "consentRequired": False,
                    "config": {
                        "user.attribute": "email",
                        "attribute.name": "email",
                        "attribute.nameformat": "Basic",
                    },
                },
                {
                    "name": "firstName",
                    "protocol": "saml",
                    "protocolMapper": "saml-user-property-mapper",
                    "consentRequired": False,
                    "config": {
                        "user.attribute": "firstName",
                        "attribute.name": "firstName",
                        "attribute.nameformat": "Basic",
                    },
                },
                {
                    "name": "lastName",
                    "protocol": "saml",
                    "protocolMapper": "saml-user-property-mapper",
                    "consentRequired": False,
                    "config": {
                        "user.attribute": "lastName",
                        "attribute.name": "lastName",
                        "attribute.nameformat": "Basic",
                    },
                },
            ],
        }
    ],
}
http_json("POST", f"{KC_BASE}/admin/realms", body=saml_idp_realm, headers=auth_hdr)

# Extract the live SAML IdP signing certificate from its SAML descriptor XML.
with urllib.request.urlopen(f"{KC_BASE}/realms/corp-saml-sim/protocol/saml/descriptor", timeout=15) as resp:
    desc_xml = resp.read().decode("utf-8")
root = ET.fromstring(desc_xml)
cert_el = root.find(".//{http://www.w3.org/2000/09/xmldsig#}X509Certificate")
assert cert_el is not None and cert_el.text, "missing X509Certificate in SAML IdP descriptor"
cert_b64 = re.sub(r"\s+", "", cert_el.text)

# Wire pulse realm's corp-saml-idp broker to the live SAML 2.0 IdP.
_, idp_cfg = http_json(
    "GET",
    f"{KC_BASE}/admin/realms/pulse/identity-provider/instances/corp-saml-idp",
    headers=auth_hdr,
)
idp_cfg["config"]["entityId"] = f"{KC_BASE}/realms/pulse"
idp_cfg["config"]["idpEntityId"] = f"{KC_BASE}/realms/corp-saml-sim"
idp_cfg["config"]["singleSignOnServiceUrl"] = f"{KC_BASE}/realms/corp-saml-sim/protocol/saml"
idp_cfg["config"]["singleLogoutServiceUrl"] = f"{KC_BASE}/realms/corp-saml-sim/protocol/saml"
idp_cfg["config"]["signingCertificate"] = cert_b64
idp_cfg["config"]["wantAssertionsSigned"] = "true"
idp_cfg["config"]["validateSignature"] = "true"
idp_cfg["config"]["postBindingResponse"] = "true"
idp_cfg["config"]["postBindingAuthnRequest"] = "false"
http_json(
    "PUT",
    f"{KC_BASE}/admin/realms/pulse/identity-provider/instances/corp-saml-idp",
    body=idp_cfg,
    headers=auth_hdr,
)
print("   [OK] Wired pulse/corp-saml-idp to live SAML 2.0 IdP with real X.509 certificate")

# D. Complete a real browser SAML 2.0 login flow against the Compose stack.
class LoopbackSecureCookiePolicy(http.cookiejar.DefaultCookiePolicy):
    # Modern browsers (W3C Secure Contexts) store and transmit Secure cookies on
    # loopback HTTP (127.0.0.1 / localhost), which Keycloak 26 uses in start-dev.
    def return_ok_secure(self, cookie, request):
        if cookie.secure and request.host.split(":")[0] in ("127.0.0.1", "localhost"):
            return True
        return super().return_ok_secure(cookie, request)


jar = http.cookiejar.CookieJar(policy=LoopbackSecureCookiePolicy())
browser = urllib.request.build_opener(urllib.request.HTTPCookieProcessor(jar))

def fetch(url, data=None, headers=None):
    hdrs = dict(headers or {})
    enc = None
    if data is not None:
        enc = urllib.parse.urlencode(data).encode("utf-8")
        hdrs.setdefault("Content-Type", "application/x-www-form-urlencoded")
    req = urllib.request.Request(url, data=enc, headers=hdrs)
    try:
        with browser.open(req, timeout=20) as resp:
            return resp.status, resp.geturl(), resp.read().decode("utf-8", errors="replace")
    except urllib.error.HTTPError as e:
        err_body = e.read().decode("utf-8", errors="replace")
        print(f"   [ERR] HTTP {e.code} on {req.full_url}:", file=sys.stderr)
        print(err_body[:800], file=sys.stderr)
        raise

# 1. GET / -> redirects to /auth/login -> Keycloak pulse login page.
st, cur_url, html = fetch(f"{APP_BASE}/")
assert st == 200 and "/realms/pulse/" in cur_url, f"expected pulse login page, got {st} {cur_url}"

parser = FormAndLinkParser()
parser.feed(html)
broker_href = next((href for lid, href in parser.links if "corp-saml-idp" in lid or "/broker/corp-saml-idp/" in href), None)
assert broker_href, f"corp-saml-idp broker link not found on {cur_url}"
broker_url = urllib.parse.urljoin(cur_url, broker_href)

# 2. Click corp-saml-idp -> Keycloak sends SAML AuthnRequest -> lands on corp-saml-sim login form.
st, cur_url, html = fetch(broker_url)
assert st == 200 and "/realms/corp-saml-sim/" in cur_url, f"expected SAML IdP login page, got {st} {cur_url}"

parser = FormAndLinkParser()
parser.feed(html)
login_form = next((f for f in parser.forms if f["id"] == "kc-form-login" or f["method"] == "post"), None)
assert login_form, f"SAML IdP login form not found on {cur_url}"

# 3. Authenticate at SAML IdP -> receives auto-POST form with signed SAMLResponse!
form_data = dict(login_form["inputs"])
form_data["username"] = "alice@corp.example"
form_data["password"] = "AlicePass123!"
st, cur_url, html = fetch(urllib.parse.urljoin(cur_url, login_form["action"]), data=form_data)
assert st == 200, f"SAML IdP login failed: {st} {cur_url}"

parser = FormAndLinkParser()
parser.feed(html)
saml_form = next((f for f in parser.forms if "SAMLResponse" in f["inputs"]), None)
assert saml_form is not None, f"expected signed SAMLResponse auto-POST form, landed on {cur_url}"
print("   [OK] Received signed SAML 2.0 SAMLResponse from SAML IdP")

# 4. Submit SAMLResponse to Keycloak pulse broker endpoint.
st, cur_url, html = fetch(urllib.parse.urljoin(cur_url, saml_form["action"]), data=saml_form["inputs"])

# Handle Keycloak First Broker Login "Update Account Information" review form if presented.
if "/realms/pulse/" in cur_url:
    parser = FormAndLinkParser()
    parser.feed(html)
    review_form = next((f for f in parser.forms if f["method"] == "post"), None)
    assert review_form is not None, f"stuck on Keycloak page {cur_url}"
    profile = dict(review_form["inputs"])
    for k, v in (
        ("email", "alice@corp.example"),
        ("firstName", "Alice"),
        ("lastName", "Ops"),
        ("username", "alice@corp.example"),
    ):
        if not profile.get(k):
            profile[k] = v
    st, cur_url, html = fetch(urllib.parse.urljoin(cur_url, review_form["action"]), data=profile)

# 5. Should now be back on Incident Console / with authenticated operator session!
assert st == 200 and cur_url.rstrip("/") == APP_BASE, f"expected authenticated landing on {APP_BASE}, got {st} {cur_url}\n{html[:500]}"
assert "Alice" in html or "alice@corp.example" in html, "authenticated user identity not rendered on /"
assert "/demo-role" not in html, "demo role switcher must be disabled when OIDC is enabled"
print("   [OK] Completed SAML->Keycloak->OIDC token exchange (with provisioned secret) and landed authenticated as Alice!")

# 6. Verify RBAC: operator CAN ack_incident (200) and CANNOT resolve_incident (403).
ack_req = urllib.request.Request(
    f"{APP_BASE}/_pulse/action/ack_incident",
    data=b"id=INC-101",
    headers={
        "Content-Type": "application/x-www-form-urlencoded",
        "HX-Request": "true",
        "Origin": APP_BASE,
    },
    method="POST",
)
with browser.open(ack_req, timeout=15) as resp:
    assert resp.status == 200, f"expected 200 on ack_incident, got {resp.status}"
print("   [OK] Permitted operator action ack_incident returned HTTP 200")

res_req = urllib.request.Request(
    f"{APP_BASE}/_pulse/action/resolve_incident",
    data=b"id=INC-101",
    headers={
        "Content-Type": "application/x-www-form-urlencoded",
        "HX-Request": "true",
        "Origin": APP_BASE,
    },
    method="POST",
)
try:
    browser.open(res_req, timeout=15)
    raise AssertionError("expected 403 Forbidden on resolve_incident for operator")
except urllib.error.HTTPError as e:
    assert e.code == 403, f"expected 403 on resolve_incident, got {e.code}"
print("   [OK] Denied admin action resolve_incident returned HTTP 403")

# 7. Verify POST /auth/logout revokes session immediately.
logout_req = urllib.request.Request(
    f"{APP_BASE}/auth/logout",
    data=b"",
    headers={"Origin": APP_BASE},
    method="POST",
)
no_redir_jar = urllib.request.build_opener(urllib.request.HTTPCookieProcessor(jar), NoRedirect())
try:
    no_redir_jar.open(logout_req, timeout=15)
    raise AssertionError("expected 303 redirect from /auth/logout")
except urllib.error.HTTPError as e:
    assert e.code == 303, f"expected 303 from /auth/logout, got {e.code}"

try:
    no_redir_jar.open(f"{APP_BASE}/", timeout=15)
    raise AssertionError("expected 302 redirect to /auth/login after logout")
except urllib.error.HTTPError as e:
    assert e.code == 302 and "/auth/login" in e.headers.get("Location", ""), f"unexpected post-logout GET /: {e.code} {e.headers.get('Location')}"
print("   [OK] Logout revoked session immediately")
PY

echo "Keycloak SAML Compose end-to-end verification PASSED!"
