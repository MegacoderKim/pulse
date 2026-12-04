#!/bin/sh
set -eu

# Provision a deployment-specific OIDC client secret into the Keycloak realm
# import file without committing or accepting a fixed placeholder secret.
src="${1:-/src/realm-pulse-saml-broker.json}"
dst="${2:-/out/realm-pulse-saml-broker.json}"
secret="${PULSE_OIDC_CLIENT_SECRET:-}"

if [ "${#secret}" -lt 16 ]; then
  echo "ERROR: PULSE_OIDC_CLIENT_SECRET must be at least 16 bytes (generate with: openssl rand -hex 24)" >&2
  exit 1
fi

lower="$(printf '%s' "$secret" | tr '[:upper:]' '[:lower:]')"
case "$lower" in
  *replace-with*|*change-me*|*__pulse_oidc_client_secret__*)
    echo "ERROR: PULSE_OIDC_CLIENT_SECRET must not use a placeholder value" >&2
    exit 1
    ;;
esac

awk '
  BEGIN {
    raw = ENVIRON["PULSE_OIDC_CLIENT_SECRET"]
    esc = ""
    for (i = 1; i <= length(raw); i++) {
      c = substr(raw, i, 1)
      if (c == "\\") {
        esc = esc "\\\\"
      } else if (c == "\"") {
        esc = esc "\\\""
      } else {
        esc = esc c
      }
    }
    token = "__PULSE_OIDC_CLIENT_SECRET__"
  }
  {
    idx = index($0, token)
    while (idx > 0) {
      $0 = substr($0, 1, idx - 1) esc substr($0, idx + length(token))
      idx = index($0, token)
    }
    print
  }
' "$src" > "$dst"

if [ "$(id -u)" = "0" ]; then
  chown 1000:0 "$dst"
  chmod 0640 "$dst"
else
  chmod 0600 "$dst"
fi
