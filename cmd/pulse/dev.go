package main

import (
	"context"
	"flag"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"
)

func runDev(args []string) error {
	fsFlags := flag.NewFlagSet("dev", flag.ContinueOnError)
	addr := fsFlags.String("addr", ":8080", "HTTP address passed to the app")
	dir := fsFlags.String("dir", ".", "Application directory to watch and run")
	interval := fsFlags.Duration("interval", 500*time.Millisecond, "File watch polling interval")
	if err := fsFlags.Parse(args); err != nil {
		return err
	}

	absDir, err := filepath.Abs(*dir)
	if err != nil {
		return err
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	binFile := filepath.Join(os.TempDir(), fmt.Sprintf("pulse-dev-%d", os.Getpid()))
	if runtime.GOOS == "windows" {
		binFile += ".exe"
	}
	defer os.Remove(binFile)

	var running *exec.Cmd
	stopChild := func() {
		if running != nil && running.Process != nil {
			_ = running.Process.Signal(syscall.SIGTERM)
			done := make(chan struct{})
			go func(c *exec.Cmd) {
				_ = c.Wait()
				close(done)
			}(running)
			select {
			case <-done:
			case <-time.After(2 * time.Second):
				_ = running.Process.Kill()
			}
			running = nil
		}
	}
	defer stopChild()

	buildAndStart := func() {
		stopChild()
		fmt.Printf("[pulse dev] building %s ...\n", absDir)
		// #nosec G204 -- local dev CLI compiles the developer's workspace Go package into a temp binary.
		build := exec.CommandContext(ctx, "go", "build", "-o", binFile, ".")
		build.Dir = absDir
		build.Stdout = os.Stdout
		build.Stderr = os.Stderr
		if err := build.Run(); err != nil {
			fmt.Fprintf(os.Stderr, "[pulse dev] build failed: %v\n", err)
			return
		}

		// #nosec G204 -- local dev CLI runs the freshly built workspace binary with user-provided --addr.
		cmd := exec.CommandContext(ctx, binFile, "--dev", "--addr", *addr)
		cmd.Dir = absDir
		cmd.Env = append(os.Environ(), "PULSE_DEV=1")
		cmd.Stdout = os.Stdout
		cmd.Stderr = os.Stderr
		if err := cmd.Start(); err != nil {
			fmt.Fprintf(os.Stderr, "[pulse dev] failed to start app: %v\n", err)
			return
		}
		running = cmd
		displayURL := "http://" + *addr
		if strings.HasPrefix(*addr, ":") {
			displayURL = "http://localhost" + *addr
		}
		fmt.Printf("[pulse dev] running on %s\n", displayURL)
	}

	lastSnap := snapshotWatchedFiles(absDir)
	buildAndStart()

	ticker := time.NewTicker(*interval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			fmt.Println("\n[pulse dev] stopping")
			return nil
		case <-ticker.C:
			curSnap := snapshotWatchedFiles(absDir)
			changed := diffSnapshots(lastSnap, curSnap)
			if len(changed) == 0 {
				continue
			}
			lastSnap = curSnap

			needsRebuild := false
			for _, f := range changed {
				if strings.HasSuffix(f, ".go") || strings.HasSuffix(f, "go.mod") {
					needsRebuild = true
					break
				}
			}
			if needsRebuild {
				fmt.Printf("[pulse dev] Go source changed (%s) -> rebuilding\n", changed[0])
				buildAndStart()
			} else {
				fmt.Printf("[pulse dev] asset/template changed (%s) -> live reload ready\n", changed[0])
			}
		}
	}
}

func snapshotWatchedFiles(root string) map[string]int64 {
	snap := make(map[string]int64)
	_ = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			name := d.Name()
			if name == ".git" || name == "node_modules" || name == "vendor" {
				return filepath.SkipDir
			}
			return nil
		}
		ext := filepath.Ext(p)
		if ext == ".go" || ext == ".tmpl" || ext == ".html" || ext == ".css" || filepath.Base(p) == "go.mod" {
			if info, err := d.Info(); err == nil {
				snap[p] = info.ModTime().UnixNano()
			}
		}
		return nil
	})
	return snap
}

func diffSnapshots(prev, cur map[string]int64) []string {
	var changed []string
	for p, mt := range cur {
		if old, ok := prev[p]; !ok || old != mt {
			changed = append(changed, filepath.Base(p))
		}
	}
	for p := range prev {
		if _, ok := cur[p]; !ok {
			changed = append(changed, filepath.Base(p))
		}
	}
	return changed
}
