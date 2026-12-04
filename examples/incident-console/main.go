// Incident Ops Console — local demo entrypoint bound to loopback by default
// with explicit demo role switching enabled for local RBAC testing.
// For PostgreSQL-backed shared deployments, see adapters/postgres/cmd/incident-console.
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
		DevMode:       devMode,
		AllowDemoAuth: true,
		Store:         store.NewMemoryStore(),
	})
}

func main() {
	addr := flag.String("addr", "127.0.0.1:8083", "HTTP listen address (loopback by default)")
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
