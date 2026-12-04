package main

import (
	"github.com/MegacoderKim/pulse/examples/agent-mcp-workbench/demo"
	"github.com/MegacoderKim/pulse/examples/internal/demokit"
)

func main() {
	demokit.Serve(demo.Demo())
}
