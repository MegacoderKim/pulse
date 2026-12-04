// Command pulse provides developer workflow tools for Pulse applications:
//
//   pulse new <name>      Scaffold a new reactive Pulse app
//   pulse dev             Run the local app with file watching and live reload
//   pulse inspect         Inspect a running Pulse app's manifest and reactive DAG
package main

import (
	"fmt"
	"os"
)

// version and defaultModuleVersion can be overridden at release build time via
// -ldflags "-X main.version=... -X main.defaultModuleVersion=...". Keeping
// defaultModuleVersion pinned to the latest published module tag ensures
// development version bumps don't break `pulse new` before a new tag is published.
var (
	version              = "0.4.0"
	defaultModuleVersion = "v0.4.0"
)

func main() {
	if len(os.Args) < 2 {
		printUsage()
		os.Exit(1)
	}

	var err error
	switch os.Args[1] {
	case "new":
		err = runNew(os.Args[2:])
	case "dev":
		err = runDev(os.Args[2:])
	case "inspect":
		err = runInspect(os.Args[2:])
	case "mcp":
		err = runMCP(os.Args[2:])
	case "version", "-v", "--version":
		fmt.Printf("pulse v%s\n", version)
		return
	case "help", "-h", "--help":
		printUsage()
		return
	default:
		fmt.Fprintf(os.Stderr, "pulse: unknown command %q\n\n", os.Args[1])
		printUsage()
		os.Exit(1)
	}

	if err != nil {
		fmt.Fprintf(os.Stderr, "pulse %s: %v\n", os.Args[1], err)
		os.Exit(1)
	}
}

func printUsage() {
	fmt.Print(`Pulse — Go-native reactive web apps with server-rendered HTML and HTMX

Usage:
  pulse <command> [flags]

Commands:
  new <name>      Scaffold a new Pulse application in ./<name>
  dev             Watch .go/.tmpl/.css files, rebuild, and live-reload locally
  inspect         Fetch and display a running Pulse app's manifest & reactive graph
  mcp             Start a read-only stdio MCP server exposing Pulse introspection tools
  version         Print Pulse CLI version

Examples:
  pulse new my-dashboard
  cd my-dashboard && go mod tidy && pulse dev --addr :8080
  pulse inspect --url http://localhost:8080 --format mermaid
  pulse mcp --url http://localhost:8080
`)
}
