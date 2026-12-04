#!/usr/bin/env bash
set -euo pipefail

# Deploy the Pulse 24-Example Gallery Hub to your Fly.io account without
# storing personal Fly.io app names, orgs, or secrets in tracked git files.
#
# Usage:
#   cp deploy/fly/fly.local.env.example .fly.local.env
#   # edit .fly.local.env with your FLY_APP / FLY_ORG / FLY_REGION
#   ./scripts/deploy-fly-gallery.sh
#
# Or pass overrides inline:
#   FLY_APP=my-pulse-demos FLY_REGION=lhr ./scripts/deploy-fly-gallery.sh

ROOT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
TEMPLATE_TOML="${ROOT_DIR}/deploy/fly/fly.gallery.example.toml"
ENV_FILE="${FLY_ENV_FILE:-${ROOT_DIR}/.fly.local.env}"

# Preserve explicit caller environment overrides over .fly.local.env defaults.
CLI_FLY_APP="${FLY_APP-}"
CLI_FLY_ORG="${FLY_ORG-}"
CLI_FLY_REGION="${FLY_REGION-}"
CLI_FLY_AUTO_STOP="${FLY_AUTO_STOP-}"
CLI_FLY_MIN_MACHINES="${FLY_MIN_MACHINES-}"
CLI_FLY_VM_SIZE="${FLY_VM_SIZE-}"
CLI_FLY_MEMORY="${FLY_MEMORY-}"
CLI_FLY_HA="${FLY_HA-}"
CLI_PULSE_PUBLIC_ORIGIN="${PULSE_PUBLIC_ORIGIN-}"

if [ -f "${ENV_FILE}" ]; then
  # shellcheck disable=SC1090
  set -a
  source "${ENV_FILE}"
  set +a
fi

FLY_APP="${CLI_FLY_APP:-${FLY_APP:-}}"
FLY_ORG="${CLI_FLY_ORG:-${FLY_ORG:-personal}}"
FLY_REGION="${CLI_FLY_REGION:-${FLY_REGION:-lhr}}"
FLY_AUTO_STOP="${CLI_FLY_AUTO_STOP:-${FLY_AUTO_STOP:-suspend}}"
FLY_MIN_MACHINES="${CLI_FLY_MIN_MACHINES:-${FLY_MIN_MACHINES:-0}}"
FLY_VM_SIZE="${CLI_FLY_VM_SIZE:-${FLY_VM_SIZE:-shared-cpu-1x}}"
FLY_MEMORY="${CLI_FLY_MEMORY:-${FLY_MEMORY:-256mb}}"
FLY_HA="${CLI_FLY_HA:-${FLY_HA:-false}}"
PULSE_PUBLIC_ORIGIN="${CLI_PULSE_PUBLIC_ORIGIN:-${PULSE_PUBLIC_ORIGIN:-}}"

if command -v fly >/dev/null 2>&1; then
  FLY_BIN="fly"
elif command -v flyctl >/dev/null 2>&1; then
  FLY_BIN="flyctl"
else
  echo "ERROR: flyctl is not installed. Install it via https://fly.io/docs/flyctl/install/" >&2
  exit 1
fi

if [ -z "${FLY_APP}" ] || [ "${FLY_APP}" = "your-pulse-gallery" ]; then
  echo "ERROR: Set FLY_APP to your own Fly.io app name in .fly.local.env (gitignored) or via FLY_APP=..." >&2
  echo "Hint: cp deploy/fly/fly.local.env.example .fly.local.env" >&2
  exit 1
fi

if ! printf '%s' "${FLY_APP}" | grep -Eq '^[a-z0-9][a-z0-9-]{1,61}[a-z0-9]$'; then
  echo "ERROR: Invalid FLY_APP '${FLY_APP}' (use lowercase letters, digits, and hyphens)." >&2
  exit 1
fi

if ! printf '%s' "${FLY_MIN_MACHINES}" | grep -Eq '^[0-9]+$'; then
  echo "ERROR: FLY_MIN_MACHINES must be a non-negative integer, got '${FLY_MIN_MACHINES}'." >&2
  exit 1
fi

case "${FLY_AUTO_STOP}" in
  off|stop|suspend) ;;
  *)
    echo "ERROR: FLY_AUTO_STOP must be one of off, stop, suspend (got '${FLY_AUTO_STOP}')." >&2
    exit 1
    ;;
esac

case "${FLY_HA}" in
  true|false) ;;
  *)
    echo "ERROR: FLY_HA must be true or false (got '${FLY_HA}')." >&2
    exit 1
    ;;
esac

if ! "${FLY_BIN}" auth whoami >/dev/null 2>&1; then
  echo "ERROR: Not authenticated with Fly.io. Run '${FLY_BIN} auth login' first." >&2
  exit 1
fi

if [ ! -f "${TEMPLATE_TOML}" ]; then
  echo "ERROR: Missing Fly config template at ${TEMPLATE_TOML}" >&2
  exit 1
fi

# Render the temporary Fly config inside ROOT_DIR using a gitignored +
# dockerignored *.fly.local.toml filename so flyctl resolves Dockerfile
# relative to the repo root without leaving tracked files behind.
TMP_TOML="${ROOT_DIR}/.pulse-deploy.$$.fly.local.toml"
trap 'rm -f "${TMP_TOML}"' EXIT

sed \
  -e "s|__FLY_APP__|${FLY_APP}|g" \
  -e "s|__FLY_REGION__|${FLY_REGION}|g" \
  -e "s|__FLY_AUTO_STOP__|${FLY_AUTO_STOP}|g" \
  -e "s|__FLY_MIN_MACHINES__|${FLY_MIN_MACHINES}|g" \
  -e "s|__FLY_VM_SIZE__|${FLY_VM_SIZE}|g" \
  -e "s|__FLY_MEMORY__|${FLY_MEMORY}|g" \
  "${TEMPLATE_TOML}" > "${TMP_TOML}"

# Create the Fly app if it does not exist yet in your account.
if ! "${FLY_BIN}" status --app "${FLY_APP}" >/dev/null 2>&1; then
  echo "Creating Fly.io app '${FLY_APP}' in org '${FLY_ORG}'..."
  "${FLY_BIN}" apps create "${FLY_APP}" --org "${FLY_ORG}"
fi

# Ensure a stable 32-byte cookie-signing secret exists in Fly Secrets (deployed or staged; never printed).
if ! "${FLY_BIN}" secrets list --app "${FLY_APP}" 2>/dev/null | grep -Eq '^[[:space:]]*(\*[[:space:]]+)?PULSE_COOKIE_SECRET([[:space:]]|$)'; then
  if ! command -v openssl >/dev/null 2>&1; then
    echo "ERROR: openssl is required to generate PULSE_COOKIE_SECRET automatically." >&2
    exit 1
  fi
  echo "Setting initial PULSE_COOKIE_SECRET on '${FLY_APP}' (staged for next deploy)..."
  SECRET_VAL="$(openssl rand -hex 32)"
  "${FLY_BIN}" secrets set --stage --app "${FLY_APP}" "PULSE_COOKIE_SECRET=${SECRET_VAL}" >/dev/null
  unset SECRET_VAL
fi

DEPLOY_ARGS=(
  deploy "${ROOT_DIR}"
  --config "${TMP_TOML}"
  --app "${FLY_APP}"
  --remote-only
  --ha="${FLY_HA}"
)

if [ -n "${PULSE_PUBLIC_ORIGIN}" ]; then
  DEPLOY_ARGS+=(--env "PULSE_PUBLIC_ORIGIN=${PULSE_PUBLIC_ORIGIN}")
fi

echo "Deploying Pulse 24-Example Gallery Hub to Fly.io app '${FLY_APP}' (region: ${FLY_REGION}, ha: ${FLY_HA})..."
"${FLY_BIN}" "${DEPLOY_ARGS[@]}"

PUBLIC_URL="${PULSE_PUBLIC_ORIGIN:-https://${FLY_APP}.fly.dev}"
echo ""
echo "Checking live health at ${PUBLIC_URL}/healthz ..."
for attempt in $(seq 1 10); do
  if curl -fsS --max-time 5 "${PUBLIC_URL}/healthz" >/dev/null 2>&1; then
    echo "Pulse Gallery Hub is live: ${PUBLIC_URL}"
    exit 0
  fi
  sleep 3
done

echo "Deploy completed, but /healthz did not return 200 within 30s (DNS may still be propagating). Inspect with: ${FLY_BIN} logs --app ${FLY_APP}" >&2
exit 1
