// Command incident-console launches Pulse's Incident Ops Console backed by a
// PostgreSQL database (DATABASE_URL) using pgx/v5/stdlib.
package main

import (
	"context"
	"flag"
	"log/slog"
	"os"
	"time"

	"github.com/MegacoderKim/pulse/adapters/postgres"
	"github.com/MegacoderKim/pulse/examples/incident-console/console"
	"github.com/MegacoderKim/pulse/session"
)

func main() {
	addr := flag.String("addr", ":8083", "HTTP listen address")
	dsn := flag.String("dsn", os.Getenv("DATABASE_URL"), "PostgreSQL connection URL (defaults to DATABASE_URL)")
	initDB := flag.Bool("init-db", true, "Create schema and seed initial incidents when empty")
	dataDir := flag.String("data", os.Getenv("PULSE_DATA_DIR"), "Optional directory for durable session.FileStore")
	dev := flag.Bool("dev", os.Getenv("PULSE_DEV") == "1", "Enable dev mode")
	flag.Parse()

	initCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	repo, err := postgres.OpenIncidentStore(initCtx, *dsn, *initDB)
	if err != nil {
		slog.Error("postgres init failed", "err", err)
		os.Exit(1)
	}
	defer func() { _ = repo.Close() }()

	var sessStore session.Store
	if *dataDir != "" {
		fs, err := session.NewFileStore(*dataDir, session.WithFileTTL(24*time.Hour))
		if err != nil {
			slog.Error("session file store init failed", "err", err)
			os.Exit(1)
		}
		sessStore = fs
	}

	var codec *session.CookieCodec
	if sec := os.Getenv("PULSE_COOKIE_SECRET"); sec != "" {
		codec = session.NewCookieCodec([]byte(sec))
	}

	a, err := console.BuildApp(console.Config{
		DevMode:      *dev,
		Store:        repo,
		SessionStore: sessStore,
		CookieCodec:  codec,
	})
	if err != nil {
		slog.Error("app build failed", "err", err)
		os.Exit(1)
	}

	if err := a.ListenAndServe(context.Background(), *addr); err != nil {
		slog.Error("server error", "err", err)
		os.Exit(1)
	}
}
