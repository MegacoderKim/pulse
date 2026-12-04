package main

import (
	"github.com/MegacoderKim/pulse/examples/expense-approvals/demo"
	"github.com/MegacoderKim/pulse/examples/internal/demokit"
)

func main() {
	demokit.Serve(demo.Demo())
}
