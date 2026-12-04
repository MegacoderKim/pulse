// Package demo implements Multi-Replica Session CAS Consistency showcasing
// Pulse's session.CASStore optimistic compare-and-swap persistence, warm cache
// re-sync across two independent App replicas sharing one FileStore + HMAC
// CookieCodec, and conflict-free merge-and-retry on ErrVersionConflict.
package demo

import (
	"context"
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sync"

	"github.com/MegacoderKim/pulse/app"
	"github.com/MegacoderKim/pulse/examples/internal/demokit"
	"github.com/MegacoderKim/pulse/reactive"
	"github.com/MegacoderKim/pulse/session"
)

//go:embed templates/*
var embeddedTemplates embed.FS

// Demo returns the gallery metadata and constructor for Session CAS Replicas.
func Demo() demokit.Demo {
	return demokit.Demo{
		Slug:        "session-cas-replicas",
		Title:       "Multi-Replica Session CAS",
		Category:    demokit.CategoryExtensions,
		Tagline:     "Shared FileStore + CASStore optimistic merge-and-retry across two simulated replicas.",
		Description: "Inspect how Pulse scales horizontally without sticky sessions: Replica A and Replica B share one HMAC CookieCodec and CASStore (FileStore), advancing Snapshot.Version monotonically and cleanly detecting & merging concurrent ErrVersionConflict writes.",
		DefaultPort: 8114,
		Badges:      []string{"session.CASStore", "FileStore", "ErrVersionConflict", "CookieCodec"},
		SourcePath:  "examples/session-cas-replicas",
		Build:       Build,
	}
}

type casEvent struct {
	Actor   string
	Version uint64
	Result  string
	Detail  string
}

// Build constructs the Multi-Replica Session CAS Consistency Pulse application.
func Build(opts demokit.Options) (*demokit.Instance, error) {
	sub, err := fs.Sub(embeddedTemplates, "templates")
	if err != nil {
		return nil, err
	}
	renderer, err := demokit.NewRenderer(sub, opts.DevMode, nil)
	if err != nil {
		return nil, err
	}

	storeDir := opts.DataDir
	tempCreated := false
	if storeDir == "" {
		dir, err := os.MkdirTemp("", "pulse-session-cas-*")
		if err != nil {
			return nil, err
		}
		storeDir = dir
		tempCreated = true
	} else {
		storeDir = filepath.Join(storeDir, "session-cas-replicas")
	}

	sharedStore, err := session.NewFileStore(storeDir)
	if err != nil {
		return nil, err
	}

	basePath := demokit.NormalizeBasePath(opts.BasePath)
	sharedCodec := demokit.CookieCodec("session-cas-replicas", basePath)

	var logMu sync.Mutex
	var eventsLog []casEvent
	appendEvent := func(actor string, ver uint64, result, detail string) {
		logMu.Lock()
		eventsLog = append([]casEvent{{Actor: actor, Version: ver, Result: result, Detail: detail}}, eventsLog...)
		if len(eventsLog) > 12 {
			eventsLog = eventsLog[:12]
		}
		logMu.Unlock()
	}

	// Build Primary Replica A (also serves the unified inspector UI).
	a := app.New(app.Config{
		Name:           "Multi-Replica Session CAS",
		Version:        "0.5.0",
		Description:    "Shared FileStore + CASStore optimistic concurrency across two simulated replicas.",
		BasePath:       basePath,
		Renderer:       renderer,
		SessionStore:   sharedStore,
		CookieCodec:    sharedCodec,
		DevMode:        opts.DevMode,
		EnableManifest: true,
	})

	// Build Peer Replica B backed by the EXACT SAME FileStore and CookieCodec!
	replicaB := app.New(app.Config{
		Name:         "Replica B",
		Version:      "0.5.0",
		Renderer:     renderer,
		SessionStore: sharedStore,
		CookieCodec:  sharedCodec,
	})

	replicasIn := app.IntInput("replicas", "Target Replicas", 4, app.IntRange(1, 32))
	regionIn := app.SelectInput("region", "Active Region", "us-east", []string{"us-east", "eu-west", "ap-south"})
	canaryIn := app.BoolInput("canary", "Canary Traffic Enabled", false)

	a.RegisterInputs(replicasIn, regionIn, canaryIn)
	replicaB.RegisterInputs(replicasIn, regionIn, canaryIn)

	a.RegisterOutputs(
		app.OutputDef{ID: "replica_state", TargetID: "replica_state", Template: "replica_state", Deps: []string{"replicas", "region", "canary"}},
		app.OutputDef{ID: "cas_log", TargetID: "cas_log", Template: "cas_log"},
	)

	a.OnSession(func(rt *app.Runtime) {
		rep := app.Bind(rt, replicasIn)
		reg := app.Bind(rt, regionIn)
		can := app.Bind(rt, canaryIn)

		rt.Output("replica_state", "replica_state", func(r *reactive.ReadCtx) (any, error) {
			snap, _ := sharedStore.Load(context.Background(), rt.SessionID)
			var ver uint64
			updated := "unsaved"
			if snap != nil {
				ver = snap.Version
				updated = snap.UpdatedAt.UTC().Format("15:04:05.000Z")
			}
			signed := sharedCodec.Sign(rt.SessionID)
			if len(signed) > 28 {
				signed = signed[:28] + "…"
			}
			return map[string]any{
				"SessionID":    rt.SessionID,
				"Version":      ver,
				"UpdatedAt":    updated,
				"Replicas":     rep.Get(r),
				"Region":       reg.Get(r),
				"Canary":       can.Get(r),
				"StoreDir":     storeDir,
				"SignedCookie": signed,
			}, nil
		}, app.WithInputDeps(replicasIn, regionIn, canaryIn))

		rt.Output("cas_log", "cas_log", func(_ *reactive.ReadCtx) (any, error) {
			logMu.Lock()
			cp := append([]casEvent(nil), eventsLog...)
			logMu.Unlock()
			return map[string]any{"Events": cp}, nil
		})
	})

	// Action 1: Replica B independently writes a region toggle into the shared CASStore.
	a.RegisterAction(app.ActionDef{
		Name:        "replica_b_write",
		Description: "Simulate peer Replica B mutating region directly in the shared FileStore (CASStore)",
		Handler: func(ac *app.ActionContext) error {
			snap, err := sharedStore.Load(ac, ac.Runtime.SessionID)
			if err != nil {
				return fmt.Errorf("load shared snapshot: %w", err)
			}
			nextRegion := "eu-west"
			if cur, _ := snap.Values["region"].(string); cur == "eu-west" {
				nextRegion = "ap-south"
			} else if cur == "ap-south" {
				nextRegion = "us-east"
			}
			expected := snap.Version
			snap.Values["region"] = nextRegion
			if err := sharedStore.SaveIfVersion(ac, expected, snap); err != nil {
				return err
			}
			appendEvent("Replica B", snap.Version, "CAS OK", fmt.Sprintf("Advanced version %d → %d (region=%s)", expected, snap.Version, nextRegion))
			ac.RefreshAll()
			ac.Toast("is-info", fmt.Sprintf("Replica B committed region=%s at Snapshot.Version=%d! Replica A will merge cleanly on next write.", nextRegion, snap.Version))
			return nil
		},
	})

	// Action 2: Explicitly reproduce ErrVersionConflict and perform optimistic merge-and-retry!
	a.RegisterAction(app.ActionDef{
		Name:        "simulate_cas_conflict",
		Description: "Reproduce ErrVersionConflict between Replica A and Replica B, then merge-and-retry cleanly",
		Handler: func(ac *app.ActionContext) error {
			// Both Replica A and Replica B read the exact same Snapshot at version V.
			snapA, err := sharedStore.Load(ac, ac.Runtime.SessionID)
			if err != nil {
				return err
			}
			snapB := snapA.Clone()
			v0 := snapA.Version

			// Replica B wins the race and commits canary=true at V+1.
			snapB.Values["canary"] = true
			if err := sharedStore.SaveIfVersion(ac, v0, snapB); err != nil {
				return err
			}
			appendEvent("Replica B", snapB.Version, "CAS OK", fmt.Sprintf("Won race %d → %d (canary=true)", v0, snapB.Version))

			// Replica A tries to commit replicas+1 using stale expectedVersion=v0 -> ErrVersionConflict!
			nextRep := 6
			if rVal, ok := snapA.Values["replicas"].(float64); ok {
				nextRep = int(rVal)%24 + 2
			} else if rVal, ok := snapA.Values["replicas"].(int); ok {
				nextRep = rVal%24 + 2
			}
			snapA.Values["replicas"] = nextRep
			conflictErr := sharedStore.SaveIfVersion(ac, v0, snapA)
			if !errors.Is(conflictErr, session.ErrVersionConflict) {
				return fmt.Errorf("expected ErrVersionConflict, got %v", conflictErr)
			}
			appendEvent("Replica A", v0, "CONFLICT", fmt.Sprintf("Stale write against v%d rejected with session.ErrVersionConflict", v0))

			// Replica A reloads latest v+1, merges ONLY its changed field, and retries CAS -> succeeds at v+2!
			fresh, err := sharedStore.Load(ac, ac.Runtime.SessionID)
			if err != nil {
				return err
			}
			v1 := fresh.Version
			fresh.Values["replicas"] = nextRep
			if err := sharedStore.SaveIfVersion(ac, v1, fresh); err != nil {
				return err
			}
			appendEvent("Replica A", fresh.Version, "MERGED", fmt.Sprintf("Reloaded v%d, preserved canary=true, committed replicas=%d at v%d", v1, nextRep, fresh.Version))

			ac.RefreshAll()
			ac.Toast("is-success", fmt.Sprintf("Handled ErrVersionConflict cleanly! Version advanced %d → %d (Replica B) → %d (Replica A merged without losing canary=true).", v0, v1, fresh.Version))
			return nil
		},
	})

	return &demokit.Instance{
		App: a,
		Close: func() error {
			_ = replicaB.Close()
			err := a.Close()
			if tempCreated {
				_ = os.RemoveAll(storeDir)
			}
			return err
		},
	}, nil
}
