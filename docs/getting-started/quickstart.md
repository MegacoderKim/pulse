# Quick Start

Get an interactive Pulse dashboard running locally in under 5 minutes—no Node.js, no frontend build pipeline, and zero third-party Go modules.

## Prerequisites

- **Go 1.25+** (`go version`)

## 1. Run the Flagship Example

Clone or enter the Pulse repository and launch the Population Projection dashboard in dev mode:

```bash
go run ./examples/population --dev
```

Open `http://localhost:8080`. As you drag sliders or switch demographic scenarios:

- Inputs send debounced requests to `POST /_pulse/input/{name}` with `hx-swap="none"`.
- Pulse computes the shared `projection_model` **once** and streams only affected HTML regions back via `hx-swap-oob="innerHTML"`.
- The navbar **Reactive Trace** pill updates live with the graph epoch, updated/skipped output counts, and recompute latency in milliseconds.

## 2. Inspect the Live Reactive Graph

In a second terminal, query the app's auto-generated manifest and DAG:

```bash
go run ./cmd/pulse inspect --url http://localhost:8080
go run ./cmd/pulse inspect --url http://localhost:8080 --format mermaid
```

When you're done exploring, press `Ctrl-C` in the first terminal to stop the Population example and free port `8080` (or pass `--addr :8090` in the steps below).

## 3. Scaffold a New Pulse App

Install the CLI and generate a self-contained starter application:

```bash
go install github.com/MegacoderKim/pulse/cmd/pulse@latest

pulse new my-dashboard
cd my-dashboard
go mod tidy
pulse dev --addr :8080
```

*(Developing against a local checkout of Pulse? Pass `--pulse-dir /path/to/pulse` to `pulse new` to add a local `replace` directive in `go.mod`.)*

## 4. Build a Single-Binary Production Executable

Press `Ctrl-C` to stop `pulse dev`, then build and run your generated app directly from inside `my-dashboard`:

```bash
go build -o my-dashboard .
./my-dashboard --addr :8080
```

All HTML templates, Bulma CSS, Pulse CSS, and HTMX 2.0 are embedded via `embed.FS` inside the single binary.
