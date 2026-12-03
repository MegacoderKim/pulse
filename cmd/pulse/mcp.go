package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/harrisonkimani/pulse/agent"
	"github.com/harrisonkimani/pulse/app"
)

func runMCP(args []string) error {
	fsFlags := flag.NewFlagSet("mcp", flag.ContinueOnError)
	baseURL := fsFlags.String("url", "http://localhost:8080", "Base URL of running Pulse app")
	if err := fsFlags.Parse(args); err != nil {
		return err
	}

	endpoint := strings.TrimRight(*baseURL, "/") + "/_pulse/manifest"
	client := &http.Client{Timeout: 5 * time.Second}

	fetchManifest := func(ctx context.Context) (app.AppManifest, error) {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
		if err != nil {
			return app.AppManifest{}, err
		}
		resp, err := client.Do(req)
		if err != nil {
			return app.AppManifest{}, err
		}
		defer resp.Body.Close()
		body, err := io.ReadAll(resp.Body)
		if err != nil {
			return app.AppManifest{}, err
		}
		if resp.StatusCode != http.StatusOK {
			return app.AppManifest{}, fmt.Errorf("GET %s returned %d", endpoint, resp.StatusCode)
		}
		var m app.AppManifest
		if err := json.Unmarshal(body, &m); err != nil {
			return app.AppManifest{}, err
		}
		return m, nil
	}

	reg := agent.NewRegistry(agent.ReadOnlyPolicy(), nil)
	if err := agent.RegisterPulseTools(reg, fetchManifest); err != nil {
		return err
	}
	return agent.ServeStdio(context.Background(), os.Stdin, os.Stdout, reg, "pulse-mcp-cli")
}
