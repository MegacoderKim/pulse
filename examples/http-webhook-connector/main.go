package main

import (
	"github.com/MegacoderKim/pulse/examples/http-webhook-connector/demo"
	"github.com/MegacoderKim/pulse/examples/internal/demokit"
)

func main() {
	demokit.Serve(demo.Demo())
}
