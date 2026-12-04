# Examples Gallery

Pulse ships with **6 complete, race-tested example applications** (all with built-in **Light/Dark mode togglers** and server-rendered SVG reactive graph inspectors):

| Example | Default Port | Run Locally | Key Capabilities |
|---|---:|---|---|
| **1. Population Projection** (`examples/population`) | `:8080` | `go run ./examples/population --dev` | 5 typed inputs, memoized `projection_model`, 8 granular OOB outputs, server-rendered SVG comparison chart, live trace pill & DAG SVG |
| **2. SSE Background Task Runner** (`examples/task-stream`) | `:8081` | `go run ./examples/task-stream --dev` | Non-blocking `reactive.Task[T]` Monte Carlo simulation, live SSE progress bars via `sse.Broker`, Start/Cancel Actions, server-rendered histogram SVG |
| **3. CSV Data Explorer** (`examples/csv-explorer`) | `:8082` | `go run ./examples/csv-explorer --dev` | Multipart `.csv` file upload Action, instant search/category/min-amount/sort filters, KPIs, progress bars, bookmarkable URL state |
| **4. Incident Ops Console** (`examples/incident-console`) | `:8083` | `go run ./examples/incident-console --dev` | Role-guarded RBAC Actions (`viewer` / `operator` / `admin`), live `events.Bus` audit feed, `app.Namespace` multi-region SLA cards, `/metrics` |
| **5. Multi-App Suite** (`examples/multi-app`) | `:8084` | `go run ./examples/multi-app --dev` | Two Pulse apps mounted under `/pricing/` & `/capacity/`, durable `session.FileStore`, URL query bookmarking, shared Prometheus `/metrics` |
| **6. Charts Studio** (`examples/charts-studio`) | `:8085` | `go run ./examples/charts-studio --dev` | 6 complex zero-JS SVG charts (OHLC Candlestick+SMA+Volume, Forecast Fan Band, 7×24 Heatmap, OLS Bubble Scatter, MRR Waterfall, Donut) across 3 disjoint reactive subgraphs |

## Run All 6 Locally (No Docker)

```bash
make examples
# or: ./scripts/run-examples.sh
```

This launches all 6 examples concurrently on ports `8080`–`8085` and stops all of them cleanly on `Ctrl-C`.

## Run Every Example Test Suite

```bash
go test -race -timeout=30s -v ./examples/...
```

## Launch All 6 Together via Docker

```bash
docker compose up --build
```

See the [Docker & Deployment Guide](../guide/docker-deployment.md) for production builds, persistent volumes, and Cloud Run / Fly.io / Kubernetes recipes.
