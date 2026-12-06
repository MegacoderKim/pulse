// Command pulse provides developer workflow tools for Pulse applications:
//
//   pulse new <name>      Scaffold a new reactive Pulse app
//   pulse dev             Run the local app with file watching and live reload
//   pulse inspect         Inspect a running Pulse app's manifest and reactive DAG
package main

import (
	"fmt"
	"os"
	"regexp"
	"runtime/debug"
	"strings"
)

const (
	// fallbackCLIVersion and fallbackModuleVersion keep local/development builds
	// (where Go build info reports "(devel)" or a pseudo-version) pointed at the
	// latest published module tag so `pulse new` works before a new tag ships.
	fallbackCLIVersion    = "0.6.0"
	fallbackModuleVersion = "v0.6.0"
)

// version and defaultModuleVersion may optionally be injected at release build
// time via -ldflags "-X main.version=... -X main.defaultModuleVersion=...".
// When empty (such as `go install github.com/MegacoderKim/pulse/cmd/pulse@latest`),
// effectiveVersions resolves the tag automatically from Go's embedded build info.
var (
	version              = ""
	defaultModuleVersion = ""
)

var pseudoVersionRe = regexp.MustCompile(`(?:^|[-.])\d{14}-[0-9a-f]{12,}$`)

func isTaggedModuleVersion(v string) bool {
	v = strings.TrimSpace(v)
	if !strings.HasPrefix(v, "v") || v == "(devel)" || strings.Contains(v, "+dirty") {
		return false
	}
	return !pseudoVersionRe.MatchString(v)
}

func resolveVersions(bi *debug.BuildInfo, ldVersion, ldModuleVersion string) (cliVer, modVer string) {
	cliVer = strings.TrimSpace(ldVersion)
	modVer = strings.TrimSpace(ldModuleVersion)

	if bi != nil && isTaggedModuleVersion(bi.Main.Version) {
		if cliVer == "" {
			cliVer = strings.TrimPrefix(bi.Main.Version, "v")
		}
		if modVer == "" {
			modVer = bi.Main.Version
		}
	}
	if cliVer == "" {
		cliVer = fallbackCLIVersion
	}
	if modVer == "" {
		modVer = fallbackModuleVersion
	}
	return cliVer, modVer
}

func effectiveVersions() (cliVer, modVer string) {
	bi, _ := debug.ReadBuildInfo()
	return resolveVersions(bi, version, defaultModuleVersion)
}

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
		cliVer, _ := effectiveVersions()
		fmt.Printf("pulse v%s\n", cliVer)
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
  pulse new my-ops --template ops-console
  pulse new my-forecast --template analytics
  pulse new my-map --template map
  cd my-dashboard && go mod tidy && pulse dev --addr :8080
  pulse inspect --url http://localhost:8080 --format mermaid
  pulse mcp --url http://localhost:8080
`)
}
