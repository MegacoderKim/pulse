package main

import (
	"context"
	"flag"
	"log/slog"
	"os"
	"time"

	"github.com/MegacoderKim/pulse/app"
	"github.com/MegacoderKim/pulse/examples/internal/demokit"
	"github.com/MegacoderKim/pulse/examples/task-stream/demo"
)

func buildApp(devMode bool, stepDelay time.Duration) (*app.App, *demo.TaskStreamModule, error) {
	return demo.BuildApp(demokit.Options{DevMode: devMode}, stepDelay)
}

func main() {
	addr := flag.String("addr", ":8081", "HTTP listen address")
	dev := flag.Bool("dev", os.Getenv("PULSE_DEV") == "1", "Enable dev mode")
	flag.Parse()

	a, _, err := buildApp(*dev, 120*time.Millisecond)
	if err != nil {
		slog.Error("init failed", "err", err)
		os.Exit(1)
	}
	if err := a.ListenAndServe(context.Background(), *addr); err != nil {
		slog.Error("server error", "err", err)
		os.Exit(1)
	}
}
