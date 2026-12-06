package main

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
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
		"demo-app/Dockerfile",
		"demo-app/docker-compose.yml",
		"demo-app/Caddyfile",
		"demo-app/.env.example",
		"demo-app/.dockerignore",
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

func TestRunNewSingleVMPackagingSessionPersistenceAndProxySSE(t *testing.T) {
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

	if err := runNew([]string{"vm-app", "--pulse-dir", repoRoot}); err != nil {
		t.Fatalf("runNew: %v", err)
	}
	appDir := filepath.Join(tmp, "vm-app")

	// Verify generated Dockerfile builds from "." and Compose configures PULSE_COOKIE_SECRET + volume.
	dfBytes, err := os.ReadFile(filepath.Join(appDir, "Dockerfile"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(dfBytes), "go build") || !strings.Contains(string(dfBytes), " .") {
		t.Fatalf("Dockerfile must build app from '.':\n%s", string(dfBytes))
	}
	compBytes, err := os.ReadFile(filepath.Join(appDir, "docker-compose.yml"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(compBytes), "PULSE_COOKIE_SECRET") || !strings.Contains(string(compBytes), "pulse-sessions:/data/sessions") {
		t.Fatalf("docker-compose.yml missing secret or session.FileStore volume:\n%s", string(compBytes))
	}
	caddyBytes, err := os.ReadFile(filepath.Join(appDir, "Caddyfile"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(caddyBytes), "flush_interval -1") {
		t.Fatalf("Caddyfile missing SSE flush_interval -1:\n%s", string(caddyBytes))
	}
	envExampleBytes, err := os.ReadFile(filepath.Join(appDir, ".env.example"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(envExampleBytes), "PULSE_COOKIE_SECRET=\n") {
		t.Fatalf(".env.example must ship an empty PULSE_COOKIE_SECRET sample:\n%s", string(envExampleBytes))
	}
	if strings.Contains(string(envExampleBytes), "replace-with-openssl-rand-hex-32") {
		t.Fatalf(".env.example must not ship the published 32-byte placeholder key:\n%s", string(envExampleBytes))
	}

	binPath := filepath.Join(tmp, "vm-app-bin")
	build := exec.Command("go", "build", "-o", binPath, ".")
	build.Dir = appDir
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("go build generated app: %v\n%s", err, string(out))
	}

	sessDir := filepath.Join(tmp, "sessions")
	secret := strings.Repeat("a1b2", 16)

	// Starting with --data and an empty or placeholder PULSE_COOKIE_SECRET must fail fast!
	for _, badSecret := range []string{"", "replace-with-openssl-rand-hex-32", "change-me-in-production-32-byte-secret"} {
		badCmd := exec.Command(binPath, "--addr", "127.0.0.1:0", "--data", sessDir)
		badCmd.Dir = appDir
		badCmd.Env = append(os.Environ(), "PULSE_COOKIE_SECRET="+badSecret)
		if err := badCmd.Run(); err == nil {
			t.Fatalf("expected non-zero exit when --data set with PULSE_COOKIE_SECRET=%q", badSecret)
		}
	}

	startInstance := func() (string, func()) {
		t.Helper()
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		addr := ln.Addr().String()
		_ = ln.Close()

		ctx, cancel := context.WithCancel(context.Background())
		cmd := exec.CommandContext(ctx, binPath, "--addr", addr, "--data", sessDir)
		cmd.Dir = appDir
		cmd.Env = append(os.Environ(), "PULSE_COOKIE_SECRET="+secret)
		if err := cmd.Start(); err != nil {
			cancel()
			t.Fatalf("start instance: %v", err)
		}
		stop := func() {
			cancel()
			_ = cmd.Wait()
		}

		client := &http.Client{Timeout: time.Second}
		ready := false
		for i := 0; i < 40; i++ {
			resp, err := client.Get("http://" + addr + "/healthz")
			if err == nil && resp.StatusCode == http.StatusOK {
				_ = resp.Body.Close()
				ready = true
				break
			}
			if resp != nil {
				_ = resp.Body.Close()
			}
			time.Sleep(100 * time.Millisecond)
		}
		if !ready {
			stop()
			t.Fatalf("instance failed /healthz on %s", addr)
		}
		return addr, stop
	}

	// Front the instance with an unbuffered reverse proxy (matching Caddy flush_interval -1).
	var target atomic.Pointer[url.URL]
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rp := httputil.NewSingleHostReverseProxy(target.Load())
		rp.FlushInterval = -1
		rp.ServeHTTP(w, r)
	}))
	defer proxy.Close()

	// 1. Start Instance 1, verify /healthz, change rate=12.5, and verify SSE through reverse proxy!
	addr1, stop1 := startInstance()
	u1, _ := url.Parse("http://" + addr1)
	target.Store(u1)

	jar, _ := cookiejar.New(nil)
	browser := &http.Client{Jar: jar, Timeout: 5 * time.Second}

	hResp, err := browser.Get(proxy.URL + "/healthz")
	if err != nil || hResp.StatusCode != http.StatusOK {
		t.Fatalf("proxy /healthz failed: err=%v resp=%v", err, hResp)
	}
	_ = hResp.Body.Close()

	initResp, err := browser.Get(proxy.URL + "/")
	if err != nil || initResp.StatusCode != http.StatusOK {
		t.Fatalf("initial GET / failed: err=%v", err)
	}
	_ = initResp.Body.Close()

	updReq, _ := http.NewRequest(http.MethodPost, proxy.URL+"/_pulse/input/rate", strings.NewReader("rate=12.5"))
	updReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	updReq.Header.Set("HX-Request", "true")
	updResp, err := browser.Do(updReq)
	if err != nil || updResp.StatusCode != http.StatusOK {
		t.Fatalf("POST /_pulse/input/rate failed: err=%v", err)
	}
	_ = updResp.Body.Close()

	// Verify SSE reaches browser through the reverse proxy!
	sseCtx, cancelSSE := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancelSSE()
	sseReq, _ := http.NewRequestWithContext(sseCtx, http.MethodGet, proxy.URL+"/events", nil)
	sseResp, err := browser.Do(sseReq)
	if err != nil {
		t.Fatalf("GET /events via proxy: %v", err)
	}
	if sseResp.StatusCode != http.StatusOK || !strings.Contains(sseResp.Header.Get("Content-Type"), "text/event-stream") {
		_ = sseResp.Body.Close()
		t.Fatalf("proxy /events expected 200 text/event-stream, got %d %q", sseResp.StatusCode, sseResp.Header.Get("Content-Type"))
	}
	reader := bufio.NewReader(sseResp.Body)
	line1, _ := reader.ReadString('\n')
	line2, _ := reader.ReadString('\n')
	_ = sseResp.Body.Close()
	if !strings.Contains(line1+line2, "event: ready") || !strings.Contains(line1+line2, "data: connected") {
		t.Fatalf("expected SSE ready/connected frames through proxy, got %q %q", line1, line2)
	}

	// 2. Replace Instance 1 with Instance 2 using the same FileStore volume & PULSE_COOKIE_SECRET!
	stop1()
	addr2, stop2 := startInstance()
	defer stop2()
	u2, _ := url.Parse("http://" + addr2)
	target.Store(u2)

	// 3. Same browser session cookie restores rate=12.5 cleanly after replacement!
	afterResp, err := browser.Get(proxy.URL + "/")
	if err != nil {
		t.Fatalf("GET / after container replacement: %v", err)
	}
	defer func() { _ = afterResp.Body.Close() }()
	afterBody, _ := io.ReadAll(afterResp.Body)
	if afterResp.StatusCode != http.StatusOK || !strings.Contains(string(afterBody), "12.5%") {
		t.Fatalf("session state 12.5%% did not restore after replacement: status=%d", afterResp.StatusCode)
	}
}

func TestRunNewTemplatesBuildAndSmoke(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping template compilation smoke tests in -short mode")
	}

	if err := runNew([]string{"bad-tmpl-app", "--template", "unknown-kind"}); err == nil || !strings.Contains(err.Error(), "ops-console") {
		t.Fatalf("expected invalid --template error listing valid templates, got %v", err)
	}
	if msg := formatNewNextStepsForTemplate("/tmp/ops", "ops", "ops-console"); !strings.Contains(msg, "(ops-console template)") {
		t.Fatalf("expected template label in next steps, got %q", msg)
	}

	repoRoot, err := filepath.Abs("../..")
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

	startApp := func(t *testing.T, appName, tmpl string) (string, *http.Client) {
		t.Helper()
		if err := runNew([]string{appName, "--template", tmpl, "--pulse-dir", repoRoot}); err != nil {
			t.Fatalf("runNew(%s, %s): %v", appName, tmpl, err)
		}
		appDir := filepath.Join(tmp, appName)
		binPath := filepath.Join(appDir, "app-bin")
		buildCmd := exec.Command("go", "build", "-o", binPath, ".")
		buildCmd.Dir = appDir
		if out, err := buildCmd.CombinedOutput(); err != nil {
			t.Fatalf("go build (%s) failed: %v\n%s", tmpl, err, string(out))
		}

		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		addr := ln.Addr().String()
		_ = ln.Close()

		cmd := exec.Command(binPath, "--addr", addr)
		cmd.Dir = appDir
		cmd.Env = append(os.Environ(), "PULSE_DEV=0")
		if err := cmd.Start(); err != nil {
			t.Fatalf("start %s: %v", tmpl, err)
		}
		t.Cleanup(func() {
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
		})

		baseURL := "http://" + addr
		deadline := time.Now().Add(8 * time.Second)
		for time.Now().Before(deadline) {
			resp, err := http.Get(baseURL + "/healthz")
			if err == nil && resp.StatusCode == http.StatusOK {
				_ = resp.Body.Close()
				jar, _ := cookiejar.New(nil)
				return baseURL, &http.Client{Jar: jar, Timeout: 5 * time.Second}
			}
			if resp != nil {
				_ = resp.Body.Close()
			}
			time.Sleep(50 * time.Millisecond)
		}
		t.Fatalf("%s server did not become healthy on %s", tmpl, baseURL)
		return "", nil
	}

	assertCleanPage := func(t *testing.T, body, csp string) {
		t.Helper()
		if !strings.Contains(csp, "nonce-") {
			t.Fatalf("expected nonce-based CSP, got %q", csp)
		}
		for _, forbidden := range []string{"onclick=", "onchange=", "oninput="} {
			if strings.Contains(strings.ToLower(body), forbidden) {
				t.Fatalf("generated HTML must not contain inline event handler %q", forbidden)
			}
		}
	}

	t.Run("ops-console", func(t *testing.T) {
		baseURL, client := startApp(t, "ops-demo", "ops-console")
		resp, err := client.Get(baseURL + "/")
		if err != nil || resp.StatusCode != http.StatusOK {
			t.Fatalf("GET /: err=%v status=%v", err, resp)
		}
		raw, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		body := string(raw)
		assertCleanPage(t, body, resp.Header.Get("Content-Security-Policy"))
		if !strings.Contains(body, "OPS-101") || !strings.Contains(body, "/_pulse/action/ack_item") {
			t.Fatalf("expected ops queue table and ack_item action in ops-console page")
		}

		// RBAC check: viewer role is denied ack_item (403); operator succeeds; admin resolves.
		postAction := func(action, role, form string) (int, string) {
			req, _ := http.NewRequest(http.MethodPost, baseURL+"/_pulse/action/"+action, strings.NewReader(form))
			req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
			req.Header.Set("HX-Request", "true")
			req.Header.Set("X-Pulse-Role", role)
			r, err := client.Do(req)
			if err != nil {
				t.Fatalf("POST %s (%s): %v", action, role, err)
			}
			b, _ := io.ReadAll(r.Body)
			_ = r.Body.Close()
			return r.StatusCode, string(b)
		}
		if code, _ := postAction("ack_item", "viewer", "id=OPS-101"); code != http.StatusForbidden {
			t.Fatalf("expected viewer ack_item -> 403, got %d", code)
		}
		if code, oob := postAction("ack_item", "operator", "id=OPS-101"); code != http.StatusOK || !strings.Contains(oob, "Acknowledged OPS-101") {
			t.Fatalf("expected operator ack_item -> 200 with toast, got %d", code)
		}
		if code, _ := postAction("resolve_item", "operator", "id=OPS-101"); code != http.StatusForbidden {
			t.Fatalf("expected operator resolve_item -> 403, got %d", code)
		}
		if code, oob := postAction("resolve_item", "admin", "id=OPS-101"); code != http.StatusOK || !strings.Contains(oob, "Resolved OPS-101") {
			t.Fatalf("expected admin resolve_item -> 200 with toast, got %d", code)
		}
	})

	t.Run("analytics", func(t *testing.T) {
		baseURL, client := startApp(t, "analytics-demo", "analytics")
		resp, err := client.Get(baseURL + "/")
		if err != nil || resp.StatusCode != http.StatusOK {
			t.Fatalf("GET /: err=%v status=%v", err, resp)
		}
		raw, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		body := string(raw)
		assertCleanPage(t, body, resp.Header.Get("Content-Security-Policy"))
		if !strings.Contains(body, `aria-label="Probabilistic forecast confidence band chart"`) ||
			!strings.Contains(body, `aria-label="Donut breakdown chart"`) {
			t.Fatalf("expected zero-JS SVG FanBand and Donut charts in analytics page")
		}

		req, _ := http.NewRequest(http.MethodPost, baseURL+"/_pulse/action/apply_preset", strings.NewReader("preset=upside"))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Set("HX-Request", "true")
		actResp, err := client.Do(req)
		if err != nil || actResp.StatusCode != http.StatusOK {
			t.Fatalf("apply_preset failed: err=%v resp=%v", err, actResp)
		}
		actRaw, _ := io.ReadAll(actResp.Body)
		_ = actResp.Body.Close()
		if !strings.Contains(string(actRaw), "Applied Upside plan") {
			t.Fatalf("expected preset toast in OOB response, got:\n%s", string(actRaw))
		}
	})

	t.Run("map", func(t *testing.T) {
		baseURL, client := startApp(t, "map-demo", "map")
		resp, err := client.Get(baseURL + "/")
		if err != nil || resp.StatusCode != http.StatusOK {
			t.Fatalf("GET /: err=%v status=%v", err, resp)
		}
		raw, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		body := string(raw)
		csp := resp.Header.Get("Content-Security-Policy")
		assertCleanPage(t, body, csp)
		if !strings.Contains(csp, "https://tile.openstreetmap.org") {
			t.Fatalf("expected OpenStreetMap img-src allowance in map CSP, got %q", csp)
		}
		if !strings.Contains(body, `id="map_payload"`) || !strings.Contains(body, "data-island=") {
			t.Fatalf("expected hidden #map_payload data-island carrier in map page")
		}

		for _, asset := range []string{"/assets/leaflet.js", "/assets/leaflet.css"} {
			aResp, err := client.Get(baseURL + asset)
			if err != nil || aResp.StatusCode != http.StatusOK {
				t.Fatalf("GET %s failed: err=%v resp=%v", asset, err, aResp)
			}
			_ = aResp.Body.Close()
		}

		// Selective drill-down OOB swap when clicking Nairobi marker.
		req, _ := http.NewRequest(http.MethodPost, baseURL+"/_pulse/input/selected_city", strings.NewReader("selected_city=nairobi"))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Set("HX-Request", "true")
		selResp, err := client.Do(req)
		if err != nil || selResp.StatusCode != http.StatusOK {
			t.Fatalf("select city failed: err=%v resp=%v", err, selResp)
		}
		selRaw, _ := io.ReadAll(selResp.Body)
		_ = selResp.Body.Close()
		selOOB := string(selRaw)
		if !strings.Contains(selOOB, `id="city_drilldown"`) || !strings.Contains(selOOB, "Nairobi") {
			t.Fatalf("expected Nairobi in city_drilldown OOB response, got:\n%s", selOOB)
		}
		if strings.Contains(selOOB, `id="map_kpis"`) {
			t.Fatalf("selecting a city should NOT re-render unrelated map_kpis output")
		}
	})
}
