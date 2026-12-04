# Docker & Deployment Guide

Because Pulse compiles your Go code, HTML templates, HTMX, Bulma CSS, and Pulse theme into a **single static binary**, container images are tiny (~20 MB), start in milliseconds, and run identically locally and in production.

## Run All 6 Examples Locally with Docker Compose

From the repository root:

```bash
# Build and start all 6 example apps
docker compose up --build
```

| Service | Local URL | Capabilities Showcased |
|---|---|---|
| `population` | `http://localhost:8080` | Flagship SVG projection dashboard, memoized graph, live trace |
| `task-stream` | `http://localhost:8081` | Non-blocking `reactive.Task[T]` + live SSE streaming |
| `csv-explorer` | `http://localhost:8082` | Multipart CSV upload, reactive search/filter/sort table |
| `incident-console` | `http://localhost:8083` | Role-guarded RBAC Actions, EventBus audit feed, namespaced modules |
| `multi-app` | `http://localhost:8084` | Multi-app mounting (`/pricing/`, `/capacity/`), `FileStore` volume, `/metrics` |
| `charts-studio` | `http://localhost:8085` | 6 zero-JS dark-mode SVG charts across 3 disjoint reactive subgraphs |

To also serve the MkDocs documentation locally via Docker (`http://localhost:8000`):

```bash
docker compose --profile docs up --build
```

Stop and clean up:

```bash
docker compose down
```

## Build a Single Production Container

The root `Dockerfile` accepts `APP` so you can package any Pulse binary cleanly:

```bash
# Build the Population Projection dashboard image
docker build --build-arg APP=./examples/population -t pulse-population:latest .

# Run locally on port 8080
docker run --rm -p 8080:8080 pulse-population:latest
```

### Multi-App Image with Persistent `FileStore` Volume

```bash
docker build --build-arg APP=./examples/multi-app -t pulse-suite:latest .

docker run --rm -p 8084:8080 \
  -v pulse_sessions:/data/sessions \
  pulse-suite:latest --addr :8080 --data /data/sessions
```

## Production Deployment Checklist

1. **Stable Cookie Signing Key:** Set a persistent 32+ byte secret on `session.NewCookieCodec([]byte(os.Getenv("PULSE_COOKIE_SECRET")))` and enable `codec.Secure = true` behind HTTPS.
2. **Session Persistence:**
   - Single-node / persistent volume (Fly.io, Render, VPS, Docker): use `session.NewFileStore("/data/sessions")`.
   - Multi-replica / auto-scaled (Kubernetes, Cloud Run): plug a Redis or Postgres adapter into `session.Store`—live reactive graphs rehydrate deterministically from `Snapshot`.
3. **Health & Metrics:**
   - Wire liveness/readiness probes to `GET /healthz`.
   - Scrape Prometheus metrics from `GET /metrics` when `telemetry.NewCollector` is configured.
4. **Manifest Exposure:** Keep `EnableManifest: false` in untrusted public environments, or gate `/_pulse/manifest` behind `app.RequireRole("admin", ...)` / internal VPC routing.
5. **Graceful Shutdown:** `app.ListenAndServe` automatically handles `SIGINT` and `SIGTERM`, draining in-flight HTTP requests and stopping the session reaper cleanly.

## Deploying to Cloud Platforms

=== "Fly.io"
    ```bash
    fly launch --dockerfile Dockerfile --build-arg APP=./examples/population
    fly deploy
    ```

=== "Google Cloud Run"
    ```bash
    gcloud builds submit --tag gcr.io/$PROJECT_ID/pulse-app \
      --build-arg APP=./examples/population .
    gcloud run deploy pulse-app \
      --image gcr.io/$PROJECT_ID/pulse-app \
      --port 8080 --allow-unauthenticated
    ```

=== "Kubernetes"
    ```yaml
    apiVersion: apps/v1
    kind: Deployment
    metadata:
      name: pulse-app
    spec:
      replicas: 2
      selector:
        matchLabels: { app: pulse-app }
      template:
        metadata:
          labels: { app: pulse-app }
        spec:
          containers:
            - name: pulse
              image: pulse-population:latest
              ports: [{ containerPort: 8080 }]
              livenessProbe:
                httpGet: { path: /healthz, port: 8080 }
              readinessProbe:
                httpGet: { path: /healthz, port: 8080 }
    ```
