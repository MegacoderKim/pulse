package main

import (
	"github.com/MegacoderKim/pulse/examples/internal/demokit"
	"github.com/MegacoderKim/pulse/examples/oidc-rbac-playground/demo"
)

func main() {
	demokit.Serve(demo.Demo())
}
