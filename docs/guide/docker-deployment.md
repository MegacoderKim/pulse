# Docker & Single-VM Deployment Guide

Because Pulse compiles your Go code, HTML templates, HTMX, Bulma CSS, and Pulse theme into a **single static binary**, container images are tiny (~20 MB), start in milliseconds, and run identically locally and on a single production VM.

---

## Supported Starting Point: One Replica on a Single VM

**Start with one Pulse replica on a single VM** (for example a Hetzner Cloud CX22 or CAX11 instance) backed by `session.FileStore` on a persistent Docker volume and Caddy for automatic Let's Encrypt HTTPS.

> **Scaling beyond one replica:** Pulse supports consistent input state across warm replicas when every pod shares the same `PULSE_COOKIE_SECRET` and a shared `session.CASStore` backend (re-syncing cached runtimes from `Snapshot.Version` on every request and merging overlapping disjoint edits via CAS retry). If you use `auth/oidc`, also pass that shared `session.Store` into `oidc.Config.SessionStore` so OIDC session TTLs and logout revocations apply across every replica. In-process SSE streams and `events.MemoryBus` remain pod-local, so multi-replica deployments require sticky routing (`sessionAffinity: ClientIP`) for per-session SSE and an external `events.Bus` (Redis/NATS/Postgres `LISTEN/NOTIFY`) for cross-replica broadcast SSE. See [Sessions & Scaling](sessions.md) and [`deploy/kubernetes/pulse-deployment.yaml`](https://github.com/MegacoderKim/pulse/blob/main/deploy/kubernetes/pulse-deployment.yaml).

---

## Single-VM Hetzner Deployment (Generated Apps)

Every app scaffolded with `pulse new` ships ready-to-run single-VM deployment files:

- **`Dockerfile`** — multi-stage Go 1.27 Alpine build compiling from `.` into a minimal non-root `alpine:3.24` image with a built-in `/healthz` health check.
- **`docker-compose.yml`** — runs one `app` container with a persistent `PULSE_COOKIE_SECRET` and a named `pulse-sessions:/data/sessions` volume for `session.FileStore`, fronted by `caddy:2-alpine` on ports `80` and `443`.
- **`Caddyfile`** — provisions automatic Let's Encrypt HTTPS and sets `flush_interval -1` so Server-Sent Events (`/events`) stream straight through to the browser without proxy buffering.
- **`.env.example`** — documents `APP_DOMAIN` and ships an empty `PULSE_COOKIE_SECRET=` (generated apps reject empty, `<32`-byte, or placeholder `replace-with*` / `change-me*` secrets at startup when durable sessions are enabled via `--data` / `PULSE_DATA_DIR`).

### 1. Provision a Hetzner Cloud VM

1. Create an **Ubuntu 24.04** server on Hetzner Cloud (CX22 / CAX11 is plenty for dozens of concurrent internal users).
2. Attach a Hetzner Firewall allowing inbound **TCP 22** (SSH), **TCP 80** (ACME HTTP-01 + HTTP->HTTPS redirect), and **TCP/UDP 443** (HTTPS / HTTP/3).
3. Point your DNS `A` (and `AAAA`) record (`ops.example.com`) to the VM's public IP.
4. Install Docker Engine + the Compose plugin on the VM:

```bash
curl -fsSL https://get.docker.com | sh
sudo usermod -aG docker "$USER"
```

### 2. Scaffold, Configure `.env`, and Launch

```bash
# On your workstation or directly on the VM:
pulse new my-ops-app
cd my-ops-app
go mod tidy

# Create production .env with a persistent >=32-byte HMAC cookie signing secret
cat > .env <<EOF
APP_DOMAIN=ops.example.com
PULSE_COOKIE_SECRET=$(openssl rand -hex 32)
EOF
chmod 600 .env

# Build and launch one Pulse container + Caddy HTTPS proxy
docker compose up -d --build
```

### 3. Verify Health, SSE Streaming, and Zero-Loss Container Replacement

```bash
# 1. Health check succeeds through Caddy HTTPS
curl -fsS https://ops.example.com/healthz

# 2. Create a session, update an input, and verify SSE reaches the browser through Caddy
curl -fsS -c cookies.txt https://ops.example.com/ > /dev/null
curl -fsS -b cookies.txt -c cookies.txt -X POST -d "rate=12.5" \
  https://ops.example.com/_pulse/input/rate > /dev/null
curl -fsSN --max-time 3 -b cookies.txt https://ops.example.com/events | head -n 2
# Expect:
#   event: ready
#   data: connected

# 3. Replace the Pulse container completely — the same browser cookie restores rate=12.5!
docker compose up -d --force-recreate --no-deps app
curl -fsS -b cookies.txt https://ops.example.com/ | grep "12.5%"
```

---

## Run the Classic 6 Repo Examples Locally with Docker Compose

From the Pulse repository root (or launch all 24 showcase apps in one binary via `make gallery`):

```bash
# Build and start the classic 6 zero-dependency example apps
docker compose up --build
```

| Service | Local URL | Capabilities Showcased |
|---|---|---|
| `population` | `http://localhost:8080` | Flagship SVG projection dashboard, memoized graph, live trace |
| `task-stream` | `http://localhost:8081` | Non-blocking `reactive.Task[T]` + live SSE streaming |
| `csv-explorer` | `http://localhost:8082` | Multipart CSV upload, reactive search/filter/sort table |
| `incident-console` | `http://127.0.0.1:8083` | Role-guarded RBAC Actions, audit history, namespaced modules (loopback by default) |
| `multi-app` | `http://localhost:8084` | Multi-app mounting (`/pricing/`, `/capacity/`), `FileStore` volume, `/metrics` |
| `charts-studio` | `http://localhost:8085` | 6 zero-JS dark-mode SVG charts across 3 disjoint reactive subgraphs |

!!! note "Loopback-by-Default Demo Bindings"
    Because demo-role consoles allow switching roles locally, `docker-compose.yml` binds both `incident-console` (`127.0.0.1:8083`) and `incident-console-pg` (`127.0.0.1:8086`) to host loopback by default (set `PULSE_DEMO_BIND_HOST=0.0.0.0` only if you intentionally want LAN access). Likewise, `make examples` (`scripts/run-examples.sh`) binds `127.0.0.1` by default (`PULSE_EXAMPLES_BIND_HOST` opt-in).

To run the PostgreSQL-backed Incident Console profile locally:

```bash
export PULSE_COOKIE_SECRET="$(openssl rand -hex 32)"
docker compose --profile postgres up --build
```

To serve the MkDocs documentation locally via Docker (`http://localhost:8000`):

```bash
docker compose --profile docs up --build
```

---

## Production Deployment Checklist

1. **Stable Cookie Signing Key:** Set a persistent 32+ byte secret in `PULSE_COOKIE_SECRET` (never regenerate it on deploy or existing session cookies become invalid).
2. **Single-VM Session Persistence:** Mount a named volume at `/data/sessions` for `session.NewFileStore("/data/sessions")`. Back up the volume alongside your PostgreSQL database.
3. **Unbuffered Reverse Proxy for SSE:** Keep `flush_interval -1` in Caddy (or `proxy_buffering off;` in Nginx) so Server-Sent Events stream immediately.
4. **Health & Metrics:** Wire liveness/readiness probes to `GET /healthz`. Gate `/metrics` and `/_pulse/manifest` behind `app.Config.OpsRole` or `RequireAuth` in shared environments.
5. **Graceful Shutdown:** `app.ListenAndServe` automatically handles `SIGINT` and `SIGTERM`, draining in-flight HTTP requests and stopping the session reaper cleanly.
