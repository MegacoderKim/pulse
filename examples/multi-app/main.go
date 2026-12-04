package main

import (
	"context"
	"flag"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"github.com/MegacoderKim/pulse/examples/internal/demokit"
	"github.com/MegacoderKim/pulse/examples/multi-app/demo"
)

func buildSuite(storeDir string, devMode bool) (http.Handler, func() error, error) {
	return demo.BuildSuite(demokit.Options{DataDir: storeDir, DevMode: devMode})
}

func main() {
	addr := flag.String("addr", ":8084", "HTTP listen address")
	dataDir := flag.String("data", filepath.Join(os.TempDir(), "pulse-multi-app-sessions"), "Durable FileStore directory")
	dev := flag.Bool("dev", os.Getenv("PULSE_DEV") == "1", "Enable dev mode")
	flag.Parse()

	handler, cleanup, err := buildSuite(*dataDir, *dev)
	if err != nil {
		slog.Error("init failed", "err", err)
		os.Exit(1)
	}
	defer func() { _ = cleanup() }()

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	srv := &http.Server{Addr: *addr, Handler: handler, ReadHeaderTimeout: 10 * time.Second}
	go func() {
		slog.Info("multi-app suite listening", "addr", *addr, "sessions_dir", *dataDir)
		if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			slog.Error("server error", "err", err)
			os.Exit(1)
		}
	}()
	<-ctx.Done()
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = srv.Shutdown(shutdownCtx)
	fmt.Println("multi-app suite stopped cleanly")
}
