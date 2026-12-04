// Incident Ops Console — local demo entrypoint bound to loopback by default
// with explicit demo role switching enabled for local RBAC testing.
// For PostgreSQL-backed shared deployments, see adapters/postgres/cmd/incident-console.
package main

import (
	"context"
	"flag"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/MegacoderKim/pulse/app"
	"github.com/MegacoderKim/pulse/examples/incident-console/console"
	"github.com/MegacoderKim/pulse/examples/incident-console/store"
)

func isLoopbackAddr(addr string) bool {
	host, _, err := net.SplitHostPort(strings.TrimSpace(addr))
	if err != nil {
		return false
	}
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func validateDemoListenAddr(addr string, allowNonLoopback bool) error {
	if !allowNonLoopback && !isLoopbackAddr(addr) {
		return fmt.Errorf("refusing to bind demo-role Incident Console to non-loopback address %q (bind to 127.0.0.1 or explicitly set PULSE_ALLOW_NON_LOOPBACK_DEMO=1)", addr)
	}
	return nil
}

func buildApp(devMode bool) (*app.App, error) {
	return console.BuildApp(console.Config{
		DevMode:       devMode,
		AllowDemoAuth: true,
		Store:         store.NewMemoryStore(),
	})
}

func main() {
	addr := flag.String("addr", "127.0.0.1:8083", "HTTP listen address (loopback by default)")
	httpAPI := flag.String("http-api", os.Getenv("PULSE_INCIDENT_API_URL"), "Optional read-only HTTP/JSON incident API base URL")
	dev := flag.Bool("dev", os.Getenv("PULSE_DEV") == "1", "Enable dev mode")
	flag.Parse()

	if err := validateDemoListenAddr(*addr, os.Getenv("PULSE_ALLOW_NON_LOOPBACK_DEMO") == "1"); err != nil {
		slog.Error("invalid demo listen address", "err", err)
		os.Exit(1)
	}

	var repo store.Repository = store.NewMemoryStore()
	if *httpAPI != "" {
		hs, err := store.NewHTTPStore(store.HTTPStoreConfig{
			BaseURL: *httpAPI,
			Client:  &http.Client{Timeout: 5 * time.Second},
		})
		if err != nil {
			slog.Error("http connector init failed", "err", err)
			os.Exit(1)
		}
		repo = hs
	}

	a, err := console.BuildApp(console.Config{
		DevMode:       *dev,
		AllowDemoAuth: true,
		Store:         repo,
	})
	if err != nil {
		slog.Error("init failed", "err", err)
		os.Exit(1)
	}
	if err := a.ListenAndServe(context.Background(), *addr); err != nil {
		slog.Error("server error", "err", err)
		os.Exit(1)
	}
}
