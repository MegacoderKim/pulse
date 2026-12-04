package main

import (
	"github.com/MegacoderKim/pulse/examples/hello-histogram/demo"
	"github.com/MegacoderKim/pulse/examples/internal/demokit"
)

func main() {
	demokit.Serve(demo.Demo())
}
