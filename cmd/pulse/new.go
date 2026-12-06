package main

import (
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

func runNew(args []string) error {
	// Support flags placed either before or after <app-name> (Go's flag package
	// stops parsing at the first positional argument).
	var flagArgs, posArgs []string
	for i := 0; i < len(args); i++ {
		a := args[i]
		if strings.HasPrefix(a, "-") {
			flagArgs = append(flagArgs, a)
			if !strings.Contains(a, "=") && i+1 < len(args) {
				i++
				flagArgs = append(flagArgs, args[i])
			}
		} else {
			posArgs = append(posArgs, a)
		}
	}

	fs := flag.NewFlagSet("new", flag.ContinueOnError)
	modulePath := fs.String("module", "", "Go module path (defaults to app name)")
	templateFlag := fs.String("template", "starter", "Starter template: starter, ops-console, analytics, or map")
	pulseDir := fs.String("pulse-dir", "", "Optional local path to Pulse repo (adds go.mod replace directive)")
	pulseVersion := fs.String("pulse-version", "", "Optional Pulse module version to require (defaults to latest published release)")
	if err := fs.Parse(flagArgs); err != nil {
		return err
	}
	if len(posArgs) < 1 {
		return fmt.Errorf("usage: pulse new <app-name> [--template starter|ops-console|analytics|map] [--module <path>] [--pulse-dir <local-pulse-path>] [--pulse-version <vX.Y.Z>]")
	}

	name := strings.TrimSpace(posArgs[0])
	if name == "" || name == "." || name == ".." || strings.Contains(name, "..") || strings.ContainsAny(name, `/\`) || filepath.Base(name) != name {
		return fmt.Errorf("invalid app name %q", name)
	}

	tmpl, err := normalizeTemplate(*templateFlag)
	if err != nil {
		return err
	}

	mod := *modulePath
	if mod == "" {
		mod = name
	}

	targetDir, err := filepath.Abs(name)
	if err != nil {
		return err
	}
	// #nosec G703 -- CLI scaffolder intentionally targets a single validated subdirectory name under cwd.
	if _, err := os.Stat(targetDir); err == nil {
		return fmt.Errorf("directory %q already exists", targetDir)
	}

	reqVersion := strings.TrimSpace(*pulseVersion)
	if reqVersion == "" {
		_, reqVersion = effectiveVersions()
	}
	if !strings.HasPrefix(reqVersion, "v") {
		return fmt.Errorf("invalid --pulse-version %q: must start with 'v'", reqVersion)
	}
	replaceLine := ""
	if *pulseDir != "" {
		absPulse, err := filepath.Abs(*pulseDir)
		if err != nil {
			return err
		}
		reqVersion = "v0.0.0"
		replaceLine = fmt.Sprintf("\nreplace github.com/MegacoderKim/pulse => %s\n", absPulse)
	}

	files, err := buildScaffoldFiles(tmpl, name, mod, reqVersion, replaceLine)
	if err != nil {
		return err
	}

	for rel, content := range files {
		full := filepath.Join(targetDir, rel)
		// #nosec G703 -- rel is a hardcoded scaffold filename joined under validated targetDir.
		if err := os.MkdirAll(filepath.Dir(full), 0o750); err != nil {
			return err
		}
		// #nosec G703 -- rel is a hardcoded scaffold filename joined under validated targetDir.
		if err := os.WriteFile(full, content, 0o600); err != nil {
			return err
		}
	}

	fmt.Print(formatNewNextStepsForTemplate(targetDir, name, tmpl))
	return nil
}

func formatNewNextSteps(targetDir, name string) string {
	return formatNewNextStepsForTemplate(targetDir, name, "starter")
}

func formatNewNextStepsForTemplate(targetDir, name, tmpl string) string {
	if tmpl == "" || tmpl == "starter" {
		return fmt.Sprintf("Created Pulse app in %s\n\nNext steps:\n  cd %s\n  go mod tidy\n  pulse dev --addr :8080\n", targetDir, name)
	}
	return fmt.Sprintf("Created Pulse app (%s template) in %s\n\nNext steps:\n  cd %s\n  go mod tidy\n  pulse dev --addr :8080\n", tmpl, targetDir, name)
}
