package main

import (
	"context"
	"flag"
	"log/slog"
	"os"

	"github.com/MegacoderKim/pulse/app"
	"github.com/MegacoderKim/pulse/examples/internal/demokit"
	"github.com/MegacoderKim/pulse/examples/population/demo"
)

// CalculateProjection re-exports the demographic model for unit tests.
var CalculateProjection = demo.CalculateProjection

func buildApp(devMode bool) (*app.App, error) {
	return demo.BuildApp(demokit.Options{DevMode: devMode})
}

func main() {
	addr := flag.String("addr", ":8080", "HTTP listen address")
	dev := flag.Bool("dev", os.Getenv("PULSE_DEV") == "1", "Enable dev mode (live template reload + verbose errors)")
	flag.Parse()

	a, err := buildApp(*dev)
	if err != nil {
		slog.Error("failed to initialize pulse app", "err", err)
		os.Exit(1)
	}

	if err := a.ListenAndServe(context.Background(), *addr); err != nil {
		slog.Error("server exited with error", "err", err)
		os.Exit(1)
	}
}
