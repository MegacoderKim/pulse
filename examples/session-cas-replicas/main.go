package main

import (
	"github.com/MegacoderKim/pulse/examples/internal/demokit"
	"github.com/MegacoderKim/pulse/examples/session-cas-replicas/demo"
)

func main() {
	demokit.Serve(demo.Demo())
}
