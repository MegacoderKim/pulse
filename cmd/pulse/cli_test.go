package main

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime/debug"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/MegacoderKim/pulse/app"
	"github.com/MegacoderKim/pulse/reactive"
)

func TestRunNewValidationAndScaffolding(t *testing.T) {
	// Missing app name -> error.
	if err := runNew(nil); err == nil {
		t.Fatalf("expected error with no args")
	}
	// Invalid app name with slash -> error.
	if err := runNew([]string{"bad/name"}); err == nil {
		t.Fatalf("expected error on invalid app name")
	}

	tmp := t.TempDir()
	origWD, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(tmp); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chdir(origWD) })

	// Flags AFTER positional app name must parse cleanly.
	if err := runNew([]string{"demo-app", "--module", "example.com/demo", "--pulse-dir", "/tmp/pulse-local"}); err != nil {
		t.Fatalf("runNew failed: %v", err)
	}

	for _, rel := range []string{
		"demo-app/go.mod",
		"demo-app/main.go",
		"demo-app/templates/base.tmpl",
		"demo-app/templates/pages/index.tmpl",
		"demo-app/templates/partials/outputs.tmpl",
	} {
		if _, err := os.Stat(filepath.Join(tmp, rel)); err != nil {
			t.Fatalf("expected scaffolded file %s: %v", rel, err)
		}
	}

	goModBytes, err := os.ReadFile(filepath.Join(tmp, "demo-app/go.mod"))
	if err != nil {
		t.Fatal(err)
	}
	goMod := string(goModBytes)
	if !strings.Contains(goMod, "module example.com/demo") ||
		!strings.Contains(goMod, "go 1.25") ||
		!strings.Contains(goMod, "replace github.com/MegacoderKim/pulse =>") {
		t.Fatalf("unexpected go.mod:\n%s", goMod)
	}

	// Re-running in the same directory must refuse to overwrite.
	if err := runNew([]string{"demo-app"}); err == nil {
		t.Fatalf("expected error when directory already exists")
	}

	// Generating without --pulse-dir pins the published defaultModuleVersion with no replace directive,
	// even if CLI version is bumped to an unreleased development version.
	origVersion := version
	version = "0.99.0-dev"
	t.Cleanup(func() { version = origVersion })

	if err := runNew([]string{"released-app"}); err != nil {
		t.Fatalf("runNew(released-app) failed: %v", err)
	}
	relModBytes, err := os.ReadFile(filepath.Join(tmp, "released-app/go.mod"))
	if err != nil {
		t.Fatal(err)
	}
	relMod := string(relModBytes)
	_, wantModVer := effectiveVersions()
	wantReq := "require github.com/MegacoderKim/pulse " + wantModVer
	if !strings.Contains(relMod, wantReq) || strings.Contains(relMod, "replace ") {
		t.Fatalf("expected released go.mod with %q and no replace, got:\n%s", wantReq, relMod)
	}

	// Explicit --pulse-version override supports untagged release-candidate testing.
	if err := runNew([]string{"candidate-app", "--pulse-version", "v0.99.0-rc.1"}); err != nil {
		t.Fatalf("runNew(candidate-app) failed: %v", err)
	}
	candModBytes, err := os.ReadFile(filepath.Join(tmp, "candidate-app/go.mod"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(candModBytes), "require github.com/MegacoderKim/pulse v0.99.0-rc.1") {
		t.Fatalf("unexpected candidate go.mod:\n%s", string(candModBytes))
	}
	if err := runNew([]string{"badver-app", "--pulse-version", "0.5.0"}); err == nil {
		t.Fatalf("expected error for --pulse-version missing leading 'v'")
	}
}

func TestResolveVersionsFromBuildInfoAndFallbacks(t *testing.T) {
	cases := []struct {
		name      string
		mainVer   string
		ldVer     string
		ldModVer  string
		wantCLI   string
		wantMod   string
	}{
		{
			name:    "tagged pre-release go install",
			mainVer: "v0.99.0-rc.1",
			wantCLI: "0.99.0-rc.1",
			wantMod: "v0.99.0-rc.1",
		},
		{
			name:    "tagged release go install",
			mainVer: "v0.5.0",
			wantCLI: "0.5.0",
			wantMod: "v0.5.0",
		},
		{
			name:    "local devel build falls back to published tag",
			mainVer: "(devel)",
			wantCLI: fallbackCLIVersion,
			wantMod: fallbackModuleVersion,
		},
		{
			name:    "pseudo-version falls back to published tag",
			mainVer: "v0.4.1-0.20261204081800-abcdef123456",
			wantCLI: fallbackCLIVersion,
			wantMod: fallbackModuleVersion,
		},
		{
			name:    "dirty tagged build falls back to published tag",
			mainVer: "v0.5.0+dirty",
			wantCLI: fallbackCLIVersion,
			wantMod: fallbackModuleVersion,
		},
		{
			name:     "explicit ldflags override build info",
			mainVer:  "(devel)",
			ldVer:    "0.6.0",
			ldModVer: "v0.6.0",
			wantCLI:  "0.6.0",
			wantMod:  "v0.6.0",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			bi := &debug.BuildInfo{Main: debug.Module{Version: tc.mainVer}}
			gotCLI, gotMod := resolveVersions(bi, tc.ldVer, tc.ldModVer)
			if gotCLI != tc.wantCLI || gotMod != tc.wantMod {
				t.Fatalf("resolveVersions(%q, %q, %q) = (%q, %q), want (%q, %q)",
					tc.mainVer, tc.ldVer, tc.ldModVer, gotCLI, gotMod, tc.wantCLI, tc.wantMod)
			}
		})
	}
}

func TestNewInstructionsMatchREADME(t *testing.T) {
	readmeBytes, err := os.ReadFile(filepath.Join("..", "..", "README.md"))
	if err != nil {
		t.Fatalf("read README.md: %v", err)
	}
	readme := string(readmeBytes)

	steps := formatNewNextSteps("/tmp/my-dashboard", "my-dashboard")
	for _, cmd := range []string{
		"cd my-dashboard",
		"go mod tidy",
		"pulse dev --addr :8080",
	} {
		if !strings.Contains(steps, cmd) {
			t.Fatalf("generated next steps missing %q:\n%s", cmd, steps)
		}
		if !strings.Contains(readme, cmd) {
			t.Fatalf("README.md missing matching CLI step %q", cmd)
		}
	}
}

func TestRunInspectFormatsAndErrors(t *testing.T) {
	manifest := app.AppManifest{
		Name:        "InspectTest",
		Version:     "0.1.0",
		Description: "Sample app",
		Modules:     []string{"core"},
		Inputs: []app.InputManifest{
			{Name: "rate", Label: "Rate", Kind: app.InputKindFloat, Default: 2.5},
		},
		Outputs: []app.OutputManifest{
			{ID: "card", TargetID: "card", Template: "card", Swap: "innerHTML", Deps: []string{"rate"}},
		},
		Graph: reactive.GraphSnapshot{
			Nodes: []reactive.NodeInfo{
				{ID: "rate", Kind: reactive.KindSignal},
				{ID: "out:card", Kind: reactive.KindComputed},
			},
			Edges: []reactive.Edge{{From: "rate", To: "out:card"}},
		},
		Mermaid: "flowchart LR\n  n_rate --> n_out_card\n",
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/_pulse/manifest" {
			_ = json.NewEncoder(w).Encode(manifest)
			return
		}
		http.NotFound(w, r)
	}))
	defer srv.Close()

	for _, format := range []string{"text", "json", "mermaid"} {
		if err := runInspect([]string{"--url", srv.URL, "--format", format}); err != nil {
			t.Fatalf("runInspect(%s) failed: %v", format, err)
		}
	}

	// Unsupported format -> error.
	if err := runInspect([]string{"--url", srv.URL, "--format", "yaml"}); err == nil {
		t.Fatalf("expected error for unsupported format")
	}

	// Server returning 500 -> error.
	errSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "boom", http.StatusInternalServerError)
	}))
	defer errSrv.Close()
	if err := runInspect([]string{"--url", errSrv.URL}); err == nil {
		t.Fatalf("expected error on HTTP 500")
	}

	// Invalid JSON -> error.
	badJSON := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("{not-json"))
	}))
	defer badJSON.Close()
	if err := runInspect([]string{"--url", badJSON.URL}); err == nil {
		t.Fatalf("expected error on invalid manifest JSON")
	}
}

func TestRunInspectTriggersZeroDatabaseAndHTTPQueries(t *testing.T) {
	var dbQueries atomic.Int64
	var httpCalls atomic.Int64

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		httpCalls.Add(1)
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer upstream.Close()

	inSev := app.SelectInput("severity", "Severity", "all", []string{"all", "SEV-1"})
	a := app.New(app.Config{
		Name:           "InspectZeroIO",
		EnableManifest: true,
		Logger:         slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	defer a.Close()

	a.RegisterInputs(inSev)
	a.OnSession(func(rt *app.Runtime) {
		sev := app.Bind(rt, inSev)
		rt.Output("incidents", "tbl", func(r *reactive.ReadCtx) (any, error) {
			dbQueries.Add(1)
			req, _ := http.NewRequestWithContext(context.Background(), http.MethodGet, upstream.URL, nil)
			if resp, err := upstream.Client().Do(req); err == nil {
				_ = resp.Body.Close()
			}
			return sev.Get(r), nil
		}, app.WithInputDeps(inSev))
	})

	appSrv := httptest.NewServer(a.Handler())
	defer appSrv.Close()

	for _, format := range []string{"text", "json", "mermaid"} {
		if err := runInspect([]string{"--url", appSrv.URL, "--format", format}); err != nil {
			t.Fatalf("runInspect(%s) failed: %v", format, err)
		}
	}

	if dbQueries.Load() != 0 {
		t.Fatalf("pulse inspect executed %d database queries, want 0", dbQueries.Load())
	}
	if httpCalls.Load() != 0 {
		t.Fatalf("pulse inspect executed %d upstream HTTP requests, want 0", httpCalls.Load())
	}
}

func TestRunNewColdManifestIncludesCalculationEdges(t *testing.T) {
	repoRoot, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	tmp := t.TempDir()
	origWD, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(tmp); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chdir(origWD) })

	if err := runNew([]string{"cold-starter", "--pulse-dir", repoRoot}); err != nil {
		t.Fatalf("runNew: %v", err)
	}

	appDir := filepath.Join(tmp, "cold-starter")
	binPath := filepath.Join(tmp, "cold-starter-bin")
	build := exec.Command("go", "build", "-o", binPath, ".")
	build.Dir = appDir
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build generated starter failed: %v\n%s", err, string(out))
	}

	// Pick a free loopback port.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	_ = ln.Close()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	srv := exec.CommandContext(ctx, binPath, "--addr", addr)
	srv.Dir = appDir
	if err := srv.Start(); err != nil {
		t.Fatalf("start starter binary: %v", err)
	}
	t.Cleanup(func() {
		cancel()
		_ = srv.Wait()
	})

	// Query /_pulse/manifest COLD (never requesting GET / first!).
	manifestURL := "http://" + addr + "/_pulse/manifest"
	var manifest app.AppManifest
	var fetched bool
	client := &http.Client{Timeout: 2 * time.Second}
	for i := 0; i < 40; i++ {
		resp, err := client.Get(manifestURL)
		if err == nil && resp.StatusCode == http.StatusOK {
			err = json.NewDecoder(resp.Body).Decode(&manifest)
			_ = resp.Body.Close()
			if err != nil {
				t.Fatalf("decode cold manifest: %v", err)
			}
			fetched = true
			break
		}
		if resp != nil {
			_ = resp.Body.Close()
		}
		time.Sleep(100 * time.Millisecond)
	}
	if !fetched {
		t.Fatalf("starter failed to serve %s", manifestURL)
	}

	outDeps := make(map[string][]string, len(manifest.Outputs))
	for _, o := range manifest.Outputs {
		outDeps[o.ID] = o.Deps
	}
	if !slices.Contains(outDeps["result_card"], "multiplier") ||
		!slices.Contains(outDeps["val_rate"], "rate") ||
		!slices.Contains(outDeps["val_years"], "years") {
		t.Fatalf("cold starter manifest missing output deps: %+v", outDeps)
	}
	for _, wantEdge := range []string{
		"n_rate --> n_multiplier",
		"n_years --> n_multiplier",
		"n_multiplier --> n_out_result_card",
		"n_rate --> n_out_val_rate",
		"n_years --> n_out_val_years",
	} {
		if !strings.Contains(manifest.Mermaid, wantEdge) {
			t.Fatalf("cold starter mermaid missing %q:\n%s", wantEdge, manifest.Mermaid)
		}
	}
}

func TestDevFileWatcherSnapshotsAndDiff(t *testing.T) {
	tmp := t.TempDir()
	mustWrite := func(rel, body string) string {
		t.Helper()
		full := filepath.Join(tmp, rel)
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
		return full
	}

	goFile := mustWrite("main.go", "package main")
	mustWrite("templates/base.tmpl", "{{define \"base\"}}{{end}}")
	mustWrite("styles.css", "body{}")
	mustWrite("go.mod", "module test")
	mustWrite("notes.txt", "ignored")
	mustWrite(".git/HEAD.go", "ignored dir")

	snap1 := snapshotWatchedFiles(tmp)
	if len(snap1) != 4 {
		t.Fatalf("expected 4 watched files (.go, .tmpl, .css, go.mod), got %d: %v", len(snap1), snap1)
	}
	if len(diffSnapshots(snap1, snap1)) != 0 {
		t.Fatalf("identical snapshots should have empty diff")
	}

	// Touch main.go with a newer timestamp and add a new template.
	future := time.Now().Add(2 * time.Second)
	if err := os.Chtimes(goFile, future, future); err != nil {
		t.Fatal(err)
	}
	added := mustWrite("templates/extra.tmpl", "hi")

	snap2 := snapshotWatchedFiles(tmp)
	changed := diffSnapshots(snap1, snap2)
	if len(changed) != 2 {
		t.Fatalf("expected 2 changes (main.go + extra.tmpl), got %v", changed)
	}

	// Delete added file and ensure diffSnapshots catches removals.
	if err := os.Remove(added); err != nil {
		t.Fatal(err)
	}
	snap3 := snapshotWatchedFiles(tmp)
	removed := diffSnapshots(snap2, snap3)
	if len(removed) != 1 || removed[0] != "extra.tmpl" {
		t.Fatalf("expected extra.tmpl removal, got %v", removed)
	}
}
