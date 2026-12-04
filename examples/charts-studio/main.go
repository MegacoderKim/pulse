package main

import (
	"context"
	"flag"
	"log/slog"
	"os"

	"github.com/MegacoderKim/pulse/app"
	"github.com/MegacoderKim/pulse/examples/charts-studio/demo"
	"github.com/MegacoderKim/pulse/examples/internal/demokit"
)

func buildApp(devMode bool) (*app.App, error) {
	return demo.BuildApp(demokit.Options{DevMode: devMode})
}

func main() {
	addr := flag.String("addr", ":8085", "HTTP listen address")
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
