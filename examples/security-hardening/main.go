package main

import (
	"github.com/MegacoderKim/pulse/examples/internal/demokit"
	"github.com/MegacoderKim/pulse/examples/security-hardening/demo"
)

func main() {
	demokit.Serve(demo.Demo())
}
