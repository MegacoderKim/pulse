// Incident Ops Console — internal operations console built on Pulse with:
//   - Pluggable store.Repository (in-memory default; PostgreSQL via adapters/postgres)
//   - Bounded pagination & parameterized severity filtering
//   - Role-guarded transactional Server Actions (ack_incident, resolve_incident)
//   - Durable audit history + live EventBus notifications
//   - Composable namespaced modules (US-East & EU-West SLA widgets)
package main

import (
	"context"
	"flag"
	"log/slog"
	"os"

	"github.com/MegacoderKim/pulse/app"
	"github.com/MegacoderKim/pulse/examples/incident-console/console"
	"github.com/MegacoderKim/pulse/examples/incident-console/store"
)

func buildApp(devMode bool) (*app.App, error) {
	return console.BuildApp(console.Config{
		DevMode: devMode,
		Store:   store.NewMemoryStore(),
	})
}

func main() {
	addr := flag.String("addr", ":8083", "HTTP listen address")
	dev := flag.Bool("dev", os.Getenv("PULSE_DEV") == "1", "Enable dev mode")
	flag.Parse()

	a, err := buildApp(*dev)
	if err != nil {
		slog.Error("init failed", "err", err)
		os.Exit(1)
	}
	if err := a.ListenAndServe(context.Background(), *addr); err != nil {
		slog.Error("server error", "err", err)
		os.Exit(1)
	}
}
