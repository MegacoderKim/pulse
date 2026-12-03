package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/harrisonkimani/pulse/app"
)

func runInspect(args []string) error {
	fsFlags := flag.NewFlagSet("inspect", flag.ContinueOnError)
	baseURL := fsFlags.String("url", "http://localhost:8080", "Base URL of running Pulse app")
	format := fsFlags.String("format", "text", "Output format: text | json | mermaid")
	if err := fsFlags.Parse(args); err != nil {
		return err
	}

	endpoint := strings.TrimRight(*baseURL, "/") + "/_pulse/manifest"
	client := &http.Client{Timeout: 5 * time.Second}
	resp, err := client.Get(endpoint)
	if err != nil {
		return fmt.Errorf("fetch %s: %w", endpoint, err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return err
	}
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("GET %s returned HTTP %d: %s", endpoint, resp.StatusCode, strings.TrimSpace(string(body)))
	}

	var m app.AppManifest
	if err := json.Unmarshal(body, &m); err != nil {
		return fmt.Errorf("parse manifest JSON: %w", err)
	}

	switch *format {
	case "json":
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		return enc.Encode(m)
	case "mermaid":
		fmt.Println(m.Mermaid)
		return nil
	case "text":
		fmt.Printf("App:     %s (v%s)\n", m.Name, m.Version)
		if m.Description != "" {
			fmt.Printf("Summary: %s\n", m.Description)
		}
		fmt.Printf("Modules: %s\n\n", strings.Join(m.Modules, ", "))

		fmt.Printf("Inputs (%d):\n", len(m.Inputs))
		for _, in := range m.Inputs {
			fmt.Printf("  - %-16s (%s) default=%v\n", in.Name, in.Kind, in.Default)
		}

		fmt.Printf("\nOutputs (%d):\n", len(m.Outputs))
		for _, out := range m.Outputs {
			fmt.Printf("  - %-18s target=#%-16s template=%-16s deps=%v\n", out.ID, out.TargetID, out.Template, out.Deps)
		}

		fmt.Printf("\nReactive Graph (%d nodes, %d edges):\n", len(m.Graph.Nodes), len(m.Graph.Edges))
		for _, e := range m.Graph.Edges {
			fmt.Printf("  %s -> %s\n", e.From, e.To)
		}
		return nil
	default:
		return fmt.Errorf("unsupported format %q (use text, json, or mermaid)", *format)
	}
}
