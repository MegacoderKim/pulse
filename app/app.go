package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"html/template"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"sort"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/MegacoderKim/pulse/assets"
	"github.com/MegacoderKim/pulse/events"
	"github.com/MegacoderKim/pulse/htmx"
	"github.com/MegacoderKim/pulse/reactive"
	"github.com/MegacoderKim/pulse/render"
	"github.com/MegacoderKim/pulse/security"
	"github.com/MegacoderKim/pulse/session"
	"github.com/MegacoderKim/pulse/telemetry"
)

// Config controls application-level behavior and infrastructure adapters.
type Config struct {
	Name              string
	Version           string
	Description       string
	BasePath          string
	IndexPage         string
	Renderer          render.Renderer
	SessionStore      session.Store
	CookieCodec       *session.CookieCodec
	EventBus          events.Bus
	Telemetry         telemetry.Observer
	Authenticator     Authenticator
	// RequireAuth rejects anonymous requests (PrincipalFromContext(ctx) == nil)
	// with HTTP 401 Unauthorized across all application data, input, action,
	// manifest, metrics, and custom routes while keeping /healthz, static
	// /_pulse/assets/, and HandlePublic routes (e.g. OIDC login/callback/logout)
	// reachable.
	RequireAuth bool
	// LoginPath is an optional local route (such as "/auth/login") that
	// unauthenticated browser GET / requests redirect to (302 Found) when
	// RequireAuth is enabled. Reactive /_pulse/* endpoints, APIs, and protected
	// custom routes (such as SSE streams) still return 401 Unauthorized (with
	// HX-Redirect set on HTMX requests).
	LoginPath       string
	SecurityHeaders *security.HeadersConfig
	RateLimiter       *security.RateLimiter
	OpsRole           string
	MaxBodyBytes      int64
	MaxActiveRuntimes int
	RuntimeIdleTTL    time.Duration
	Logger            *slog.Logger
	DevMode                 bool
	EnableManifest          bool
	ManifestEvaluateOutputs bool
	BookmarkURL             bool
	ShutdownTimeout   time.Duration
	RequestTimeout    time.Duration
}

// PageData is passed to the index page template on full-page renders.
type PageData struct {
	AppName     string
	Version     string
	Description string
	BasePath    string
	DevMode     bool
	SessionID   string
	RequestID   string
	CSPNonce    string
	Principal   *Principal
	Inputs      map[string]any
	Outputs     map[string]any
	Graph       reactive.GraphSnapshot
	GraphSVG    template.HTML
	Mermaid     string
}

// UpdateTrace captures structured diagnostics for a reactive HTMX update.
type UpdateTrace struct {
	Epoch              uint64   `json:"epoch"`
	ChangedSignals     []string `json:"changed_signals"`
	InvalidatedOutputs []string `json:"invalidated_outputs"`
	SkippedOutputs     []string `json:"skipped_outputs,omitempty"`
	DurationMicros     int64    `json:"duration_us"`
}

type cachedRuntime struct {
	rt       *Runtime
	lastUsed time.Time
}

// OutputDef declares the static structure and upstream dependencies of an
// output at the App level so App.Manifest and `pulse inspect` can describe the
// application graph without executing OnSession hooks or connector setup.
type OutputDef struct {
	ID       string
	TargetID string
	Template string
	Swap     string
	Deps     []string
}

type computedDecl struct {
	id   string
	deps []string
}

type registeredRoute struct {
	pattern string
	handler http.Handler
}

// App is the top-level Pulse application combining modules, typed inputs,
// per-session reactive runtimes, rendering, HTMX OOB updates, and HTTP ops.
type App struct {
	cfg                 Config
	startedAt           time.Time
	inputs              map[string]InputSpec
	inputOrder          []string
	declaredOutputs     map[string]OutputDef
	declaredOutputOrder []string
	declaredComputeds   []computedDecl
	actions             map[string]ActionDef
	actionOrder         []string
	sessionWiring       []func(rt *Runtime)
	sessionInit         []func(rt *Runtime)
	moduleNames         []string
	extraRoutes         []RouteManifest
	publicRoutes        []registeredRoute
	customMux           *http.ServeMux

	rtMu     sync.RWMutex
	runtimes map[string]*cachedRuntime
}

// New constructs a Pulse App with secure stdlib defaults.
func New(cfg Config) *App {
	if cfg.Name == "" {
		cfg.Name = "Pulse App"
	}
	if cfg.Version == "" {
		cfg.Version = "0.6.0"
	}
	if cfg.BasePath != "" {
		cfg.BasePath = "/" + strings.Trim(cfg.BasePath, "/")
		if cfg.BasePath == "/" {
			cfg.BasePath = ""
		}
	}
	if cfg.IndexPage == "" {
		cfg.IndexPage = "index"
	}
	if cfg.SessionStore == nil {
		cfg.SessionStore = session.NewMemoryStore()
	}
	if cfg.CookieCodec == nil {
		cfg.CookieCodec = session.NewCookieCodec(nil)
	}
	if cfg.EventBus == nil {
		cfg.EventBus = events.NewMemoryBus(100)
	}
	if cfg.SecurityHeaders == nil {
		def := security.DefaultHeadersConfig()
		cfg.SecurityHeaders = &def
	}
	if cfg.MaxBodyBytes <= 0 {
		cfg.MaxBodyBytes = 1 << 20 // 1 MiB safe default
	}
	if cfg.MaxActiveRuntimes <= 0 {
		cfg.MaxActiveRuntimes = 4096
	}
	if cfg.RuntimeIdleTTL <= 0 {
		cfg.RuntimeIdleTTL = 30 * time.Minute
	}
	if cfg.Logger == nil {
		cfg.Logger = slog.New(slog.NewTextHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelInfo}))
	}
	if cfg.ShutdownTimeout <= 0 {
		cfg.ShutdownTimeout = 10 * time.Second
	}
	if cfg.RequestTimeout <= 0 {
		cfg.RequestTimeout = 15 * time.Second
	}
	if cfg.DevMode {
		cfg.EnableManifest = true
	}

	return &App{
		cfg:             cfg,
		startedAt:       time.Now(),
		inputs:          make(map[string]InputSpec),
		declaredOutputs: make(map[string]OutputDef),
		actions:         make(map[string]ActionDef),
		customMux:       http.NewServeMux(),
		runtimes:        make(map[string]*cachedRuntime),
	}
}

// Bus returns the application's configured EventBus.
func (a *App) Bus() events.Bus { return a.cfg.EventBus }

// Telemetry returns the application's optional telemetry Observer.
func (a *App) Telemetry() telemetry.Observer { return a.cfg.Telemetry }

func (a *App) pathFor(rel string) string {
	if a.cfg.BasePath == "" {
		return rel
	}
	if rel == "/" {
		return a.cfg.BasePath + "/"
	}
	return a.cfg.BasePath + rel
}

// Mount attaches a Module to the application.
func (a *App) Mount(m Module) error {
	if m == nil {
		return fmt.Errorf("app: cannot mount nil module")
	}
	if err := m.Mount(a); err != nil {
		return fmt.Errorf("app: mount module %q: %w", m.Name(), err)
	}
	a.moduleNames = append(a.moduleNames, m.Name())
	return nil
}

// RegisterInputs registers one or more typed InputDefs on the application.
func (a *App) RegisterInputs(specs ...InputSpec) {
	for _, spec := range specs {
		if spec == nil {
			continue
		}
		if _, exists := a.inputs[spec.Name()]; !exists {
			a.inputOrder = append(a.inputOrder, spec.Name())
		}
		a.inputs[spec.Name()] = spec
	}
}

// RegisterOutputs statically declares output metadata and upstream dependencies
// on the App so cold App.Manifest and `pulse inspect` calls can describe the
// graph without executing live connector initialization. Pair with
// OnSessionInit to skip all session hooks during manifest inspection.
func (a *App) RegisterOutputs(defs ...OutputDef) {
	for _, def := range defs {
		if def.ID == "" {
			continue
		}
		if def.TargetID == "" {
			def.TargetID = def.ID
		}
		if def.Template == "" {
			def.Template = def.ID
		}
		if def.Swap == "" {
			def.Swap = "innerHTML"
		}
		if _, exists := a.declaredOutputs[def.ID]; !exists {
			a.declaredOutputOrder = append(a.declaredOutputOrder, def.ID)
		}
		a.declaredOutputs[def.ID] = def
	}
}

// RegisterComputed statically declares an intermediate reactive.Computed node
// and its upstream dependencies for cold manifest inspection. Pair with
// OnSessionInit to keep live connector setup out of inspection passes.
func (a *App) RegisterComputed(id string, deps ...string) {
	if id == "" {
		return
	}
	a.declaredComputeds = append(a.declaredComputeds, computedDecl{
		id:   id,
		deps: append([]string(nil), deps...),
	})
}

// OnSession registers a wiring callback invoked once per user session to build
// that session's isolated reactive graph and output bindings.
//
// For backwards compatibility with modules that do not call RegisterOutputs,
// OnSession callbacks also run during manifest discovery with rt.Inspecting()
// == true (output callbacks registered via rt.Output are still never evaluated
// by default). Avoid performing database or network I/O directly inside an
// OnSession body: move live setup into OnSessionInit (paired with
// RegisterOutputs / RegisterComputed) or guard with if !rt.Inspecting().
func (a *App) OnSession(fn func(rt *Runtime)) {
	if fn != nil {
		a.sessionWiring = append(a.sessionWiring, fn)
	}
}

// OnSessionInit registers a live-session-only initialization hook (such as
// connector setup, DB client wiring, or background worker registration). Unlike
// structural wiring, OnSessionInit hooks are NEVER invoked during App.Manifest
// or `pulse inspect`.
func (a *App) OnSessionInit(fn func(rt *Runtime)) {
	if fn != nil {
		a.sessionInit = append(a.sessionInit, fn)
	}
}

// Handle registers an additional application HTTP route (protected by
// Config.RequireAuth when enabled) and records it in the AppManifest.
func (a *App) Handle(method, pattern, description string, h http.Handler) {
	fullPattern := pattern
	if method != "" && !strings.Contains(pattern, " ") {
		fullPattern = method + " " + pattern
	}
	a.customMux.Handle(fullPattern, h)
	a.extraRoutes = append(a.extraRoutes, RouteManifest{
		Method:      method,
		Pattern:     pattern,
		Description: description,
	})
}

// HandlePublic registers an unauthenticated HTTP route (such as OIDC login,
// callback, or logout handlers) that bypasses Config.RequireAuth while still
// receiving CSRF protection, security headers, request IDs, and panic recovery.
func (a *App) HandlePublic(method, pattern, description string, h http.Handler) {
	fullPattern := pattern
	if method != "" && !strings.Contains(pattern, " ") {
		fullPattern = method + " " + pattern
	}
	a.publicRoutes = append(a.publicRoutes, registeredRoute{
		pattern: fullPattern,
		handler: h,
	})
	a.extraRoutes = append(a.extraRoutes, RouteManifest{
		Method:      method,
		Pattern:     pattern,
		Description: description,
	})
}

// ClearSession removes the caller's reactive session from the session store
// and in-memory runtime cache and expires the signed session cookie.
func (a *App) ClearSession(w http.ResponseWriter, r *http.Request) {
	if sid, err := a.cfg.CookieCodec.Read(r); err == nil && sid != "" {
		_ = a.cfg.SessionStore.Delete(r.Context(), sid)
		a.rtMu.Lock()
		delete(a.runtimes, sid)
		a.rtMu.Unlock()
	}
	a.cfg.CookieCodec.Clear(w)
}

// Close releases infrastructure resources (such as the session store reaper).
func (a *App) Close() error {
	if a.cfg.SessionStore != nil {
		return a.cfg.SessionStore.Close()
	}
	return nil
}

// newRuntime constructs and wires an isolated Runtime hydrated from snap.
func (a *App) newRuntime(snap *session.Snapshot) *Runtime {
	sid := ""
	var initialVals map[string]any
	var ver uint64
	var updatedAt time.Time
	if snap != nil {
		sid = snap.ID
		initialVals = snap.Values
		ver = snap.Version
		updatedAt = snap.UpdatedAt
	}
	rt := newRuntimeInstance(sid)
	rt.version = ver
	rt.updatedAt = updatedAt

	// Bind all declared inputs first using persisted values or defaults.
	for _, name := range a.inputOrder {
		spec := a.inputs[name]
		var initVal any
		if initialVals != nil {
			initVal = initialVals[name]
		}
		spec.bindSignal(rt, initVal)
	}

	// Wire module reactive graphs & outputs.
	for _, wire := range a.sessionWiring {
		wire(rt)
	}
	// Run live-session-only initialization hooks (skipped during inspection).
	for _, initFn := range a.sessionInit {
		initFn(rt)
	}
	return rt
}

// newManifestRuntime builds a structural inspection Runtime (with
// rt.Inspecting() == true) and skips all OnSessionInit hooks.
func (a *App) newManifestRuntime() *Runtime {
	rt := newRuntimeInstance("")
	rt.inspecting = true
	for _, name := range a.inputOrder {
		spec := a.inputs[name]
		spec.bindSignal(rt, nil)
	}
	for _, wire := range a.sessionWiring {
		wire(rt)
	}
	return rt
}

// VerifySession verifies the incoming request's HMAC-signed session cookie and
// returns its raw session ID. Use this in custom routes (such as SSE streams)
// to prevent cross-session IDOR.
func (a *App) VerifySession(r *http.Request) (string, error) {
	return a.cfg.CookieCodec.Read(r)
}

// RotateSession issues a fresh session ID, migrates existing input state only
// when the prior session is anonymous or owned by the same Principal.ID, binds
// any authenticated Principal from r.Context(), deletes the old session, and
// writes a newly signed cookie (defends against session fixation on login/role change).
func (a *App) RotateSession(w http.ResponseWriter, r *http.Request) (string, error) {
	ctx := r.Context()
	oldSID, _ := a.cfg.CookieCodec.Read(r)
	curPID := principalID(PrincipalFromContext(ctx))

	vals := make(map[string]any, len(a.inputs))
	for name, spec := range a.inputs {
		vals[name] = spec.DefaultAny()
	}
	if oldSID != "" {
		if oldSnap, err := a.cfg.SessionStore.Load(ctx, oldSID); err == nil && oldSnap != nil {
			if oldSnap.PrincipalID == "" || oldSnap.PrincipalID == curPID {
				for k, v := range oldSnap.Values {
					vals[k] = v
				}
			}
		}
		_ = a.cfg.SessionStore.Delete(ctx, oldSID)
		a.rtMu.Lock()
		delete(a.runtimes, oldSID)
		a.rtMu.Unlock()
	}

	newID, err := session.NewID()
	if err != nil {
		return "", err
	}
	snap := &session.Snapshot{
		ID:          newID,
		PrincipalID: curPID,
		Values:      vals,
	}
	if err := a.cfg.SessionStore.Save(ctx, snap); err != nil {
		return "", err
	}
	a.cfg.CookieCodec.WriteForRequest(w, r, newID)
	return newID, nil
}

// resolveSession loads or creates a session snapshot, enforces Principal
// ownership & fixation rotation, and returns a bounded-cache Runtime.
func (a *App) resolveSession(w http.ResponseWriter, r *http.Request) (*Runtime, error) {
	rt, _, err := a.resolveSessionState(w, r)
	return rt, err
}

func (a *App) resolveSessionState(w http.ResponseWriter, r *http.Request) (*Runtime, bool, error) {
	ctx := r.Context()
	principal := PrincipalFromContext(ctx)
	curPID := principalID(principal)

	sid, err := a.cfg.CookieCodec.Read(r)
	var snap *session.Snapshot

	if err == nil && sid != "" {
		snap, err = a.cfg.SessionStore.Load(ctx, sid)
		if err != nil && !errors.Is(err, session.ErrNotFound) {
			return nil, false, err
		}
		if snap != nil {
			switch {
			case snap.PrincipalID != "" && snap.PrincipalID != curPID:
				// Cross-user / logged-out session mismatch: discard and issue fresh session.
				a.rtMu.Lock()
				delete(a.runtimes, sid)
				a.rtMu.Unlock()
				snap = nil
			case snap.PrincipalID == "" && curPID != "":
				// Anonymous -> authenticated transition: rotate session ID to defeat fixation.
				newID, rotErr := session.NewID()
				if rotErr != nil {
					return nil, false, rotErr
				}
				_ = a.cfg.SessionStore.Delete(ctx, sid)
				a.rtMu.Lock()
				delete(a.runtimes, sid)
				a.rtMu.Unlock()
				snap.ID = newID
				snap.PrincipalID = curPID
				if err := a.cfg.SessionStore.Save(ctx, snap); err != nil {
					return nil, false, err
				}
				a.cfg.CookieCodec.WriteForRequest(w, r, snap.ID)
			}
		}
	}

	if snap == nil {
		newID, err := session.NewID()
		if err != nil {
			return nil, false, err
		}
		defaults := make(map[string]any, len(a.inputs))
		for name, spec := range a.inputs {
			defaults[name] = spec.DefaultAny()
		}
		snap = &session.Snapshot{
			ID:          newID,
			PrincipalID: curPID,
			Values:      defaults,
		}
		if err := a.cfg.SessionStore.Save(ctx, snap); err != nil {
			return nil, false, err
		}
		a.cfg.CookieCodec.WriteForRequest(w, r, snap.ID)
	}

	now := time.Now()
	a.rtMu.Lock()
	if entry, ok := a.runtimes[snap.ID]; ok {
		entry.lastUsed = now
		rt := entry.rt
		a.rtMu.Unlock()
		a.syncRuntimeFromSnapshot(ctx, rt, snap)
		return rt, true, nil
	}
	a.evictRuntimesLocked(now)
	a.rtMu.Unlock()

	rt := a.newRuntime(snap)
	// Prime outputs once so dynamic ReadCtx edges exist before first input POST.
	_, _ = rt.EvalOutputs(ctx)

	a.rtMu.Lock()
	if entry, ok := a.runtimes[snap.ID]; ok {
		entry.lastUsed = now
		existing := entry.rt
		a.rtMu.Unlock()
		a.syncRuntimeFromSnapshot(ctx, existing, snap)
		return existing, true, nil
	}
	a.evictRuntimesLocked(now)
	a.runtimes[snap.ID] = &cachedRuntime{rt: rt, lastUsed: now}
	a.rtMu.Unlock()
	return rt, false, nil
}

// syncRuntimeFromSnapshot reconciles a cached in-process Runtime with a newer
// Snapshot committed to a shared SessionStore by another warm replica.
func (a *App) syncRuntimeFromSnapshot(ctx context.Context, rt *Runtime, snap *session.Snapshot) {
	if rt == nil || snap == nil {
		return
	}
	rt.mu.Lock()
	defer rt.mu.Unlock()
	a.syncRuntimeFromSnapshotLocked(ctx, rt, snap)
}

// forceSyncRuntimeFromSnapshot unconditionally restores a Runtime's input
// signals and version metadata to snap, discarding any uncommitted speculative
// edits held in memory.
func (a *App) forceSyncRuntimeFromSnapshot(ctx context.Context, rt *Runtime, snap *session.Snapshot) {
	if rt == nil || snap == nil {
		return
	}
	rt.mu.Lock()
	defer rt.mu.Unlock()
	a.applySnapshotValuesLocked(ctx, rt, snap)
}

func (a *App) syncRuntimeFromSnapshotLocked(ctx context.Context, rt *Runtime, snap *session.Snapshot) {
	if snap == nil {
		return
	}
	if snap.Version > 0 {
		if rt.version == snap.Version {
			return
		}
	} else if !snap.UpdatedAt.IsZero() && rt.updatedAt.Equal(snap.UpdatedAt) {
		return
	}
	a.applySnapshotValuesLocked(ctx, rt, snap)
}

func (a *App) applySnapshotValuesLocked(ctx context.Context, rt *Runtime, snap *session.Snapshot) {
	if snap == nil {
		return
	}
	_, _ = rt.Graph.Batch(ctx, func() error {
		for _, name := range a.inputOrder {
			spec := a.inputs[name]
			setter, ok := rt.setters[name]
			if !ok {
				continue
			}
			var raw any
			if snap.Values != nil {
				raw = snap.Values[name]
			}
			coerced, err := spec.Coerce(raw)
			if err != nil {
				continue
			}
			_, _ = setter.setAny(ctx, coerced)
		}
		return nil
	})
	rt.version = snap.Version
	rt.updatedAt = snap.UpdatedAt
}

// evictRuntimesLocked enforces RuntimeIdleTTL and MaxActiveRuntimes LRU cap
// so anonymous traffic floods cannot exhaust process memory.
func (a *App) evictRuntimesLocked(now time.Time) {
	if a.cfg.RuntimeIdleTTL > 0 {
		for id, entry := range a.runtimes {
			if now.Sub(entry.lastUsed) > a.cfg.RuntimeIdleTTL {
				delete(a.runtimes, id)
			}
		}
	}
	for a.cfg.MaxActiveRuntimes > 0 && len(a.runtimes) >= a.cfg.MaxActiveRuntimes {
		var oldestID string
		var oldestTime time.Time
		first := true
		for id, entry := range a.runtimes {
			if first || entry.lastUsed.Before(oldestTime) {
				oldestID = id
				oldestTime = entry.lastUsed
				first = false
			}
		}
		if oldestID == "" {
			break
		}
		delete(a.runtimes, oldestID)
	}
}

// Handler returns the complete net/http.Handler for this Pulse application,
// including embedded assets, security headers & CSP nonces, optional rate
// limiting, CSRF protection, request IDs, panic recovery, /healthz, gated
// /_pulse/manifest & /metrics, and reactive HTMX endpoints.
func (a *App) Handler() http.Handler {
	mux := http.NewServeMux()

	guard := func(h http.Handler) http.Handler {
		if !a.cfg.RequireAuth {
			return h
		}
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if PrincipalFromContext(r.Context()) == nil {
				if a.cfg.LoginPath != "" && strings.EqualFold(r.Header.Get("HX-Request"), "true") {
					w.Header().Set("HX-Redirect", a.pathFor(a.cfg.LoginPath))
				}
				http.Error(w, "Unauthorized", http.StatusUnauthorized)
				return
			}
			h.ServeHTTP(w, r)
		})
	}
	guardPage := func(h http.Handler) http.Handler {
		if !a.cfg.RequireAuth {
			return h
		}
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if PrincipalFromContext(r.Context()) == nil {
				if a.cfg.LoginPath != "" &&
					!strings.EqualFold(r.Header.Get("HX-Request"), "true") &&
					!strings.Contains(r.Header.Get("Accept"), "application/json") {
					http.Redirect(w, r, a.pathFor(a.cfg.LoginPath), http.StatusFound)
					return
				}
				http.Error(w, "Unauthorized", http.StatusUnauthorized)
				return
			}
			h.ServeHTTP(w, r)
		})
	}

	// Embedded Pulse static assets (htmx.min.js, bulma.min.css, pulse.css, pulse.js).
	mux.Handle("GET /_pulse/assets/", http.StripPrefix("/_pulse/assets/", assets.Handler(a.cfg.DevMode)))

	// Operational health endpoint (intentionally reachable for liveness/readiness probes).
	mux.HandleFunc("GET /healthz", a.handleHealth)

	// Explicitly registered public routes (e.g. OIDC login, callback, logout).
	for _, pr := range a.publicRoutes {
		mux.Handle(pr.pattern, pr.handler)
	}

	// Optional Prometheus metrics endpoint (gated by OpsRole and/or RequireAuth).
	if a.cfg.Telemetry != nil {
		var metricsH http.Handler = a.cfg.Telemetry.MetricsHandler()
		if a.cfg.OpsRole != "" {
			metricsH = RequireRole(a.cfg.OpsRole, metricsH)
		} else {
			metricsH = guard(metricsH)
		}
		mux.Handle("GET /metrics", metricsH)
	}

	// Optional machine-readable AppManifest endpoint (gated by OpsRole and/or RequireAuth).
	if a.cfg.EnableManifest {
		var manifestH http.Handler = http.HandlerFunc(a.handleManifest)
		if a.cfg.OpsRole != "" {
			manifestH = RequireRole(a.cfg.OpsRole, manifestH)
		} else {
			manifestH = guard(manifestH)
		}
		mux.Handle("GET /_pulse/manifest", manifestH)
	}

	// Dev-mode live-reload SSE stream (reconnects when pulse dev restarts the server).
	if a.cfg.DevMode {
		mux.Handle("GET /_pulse/dev/reload", guard(http.HandlerFunc(a.handleDevReload)))
	}

	// Reactive HTMX input & action endpoints.
	mux.Handle("POST /_pulse/input/{name}", guard(http.HandlerFunc(a.handleSingleInput)))
	mux.Handle("POST /_pulse/inputs", guard(http.HandlerFunc(a.handleBatchInputs)))
	mux.Handle("POST /_pulse/action/{name}", guard(http.HandlerFunc(a.handleAction)))
	mux.Handle("POST /_pulse/reset", guard(http.HandlerFunc(a.handleReset)))

	// Main application page + fallback to custom routes.
	mux.Handle("GET /{$}", guardPage(http.HandlerFunc(a.handleIndex)))
	mux.Handle("/", guard(a.customMux))

	// Protect state-changing requests with Go stdlib CrossOriginProtection.
	csrf := http.NewCrossOriginProtection()
	var handler http.Handler = csrf.Handler(mux)

	if a.cfg.RateLimiter != nil {
		handler = a.cfg.RateLimiter.Middleware(handler)
	}
	if a.cfg.SecurityHeaders != nil {
		handler = security.HeadersMiddleware(*a.cfg.SecurityHeaders, handler)
	}
	return withOperationalMiddleware(a.cfg.Logger, a.cfg.Telemetry, a.cfg.Authenticator, a.cfg.DevMode, handler)
}

func (a *App) handleIndex(w http.ResponseWriter, r *http.Request) {
	if a.cfg.Renderer == nil {
		http.Error(w, "pulse: no Renderer configured", http.StatusInternalServerError)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), a.cfg.RequestTimeout)
	defer cancel()

	rt, reused, err := a.resolveSessionState(w, r.WithContext(ctx))
	if err != nil {
		a.writeServerError(w, r, err)
		return
	}

	var (
		outputs   map[string]any
		evalErr   error
		inputs    map[string]any
		graphSnap reactive.GraphSnapshot
		graphSVG  template.HTML
		mermaid   string
	)
	func() {
		rt.mu.Lock()
		defer rt.mu.Unlock()
		// Full-page reloads on an existing cached session invalidate memoized outputs
		// so external data stores (such as PostgreSQL) are re-read cleanly instead of
		// serving stale cached fragments.
		if reused {
			rt.Graph.InvalidateAll()
		}
		// Optional URL query-string bookmarking hydration (GET /?rate=3.5&horizon=40).
		if a.cfg.BookmarkURL && len(r.URL.Query()) > 0 {
			q := r.URL.Query()
			_, _ = rt.Graph.Batch(ctx, func() error {
				for name, spec := range a.inputs {
					if q.Has(name) {
						if parsed, err := spec.Parse(q.Get(name)); err == nil {
							if setter, ok := rt.setters[name]; ok {
								_, _ = setter.setAny(ctx, parsed)
							}
						}
					}
				}
				return nil
			})
		}
		outputs, evalErr = rt.EvalOutputs(ctx)
		inputs = rt.Values()
		graphSnap = rt.Graph.Inspect()
		// #nosec G203 -- reactive DAG SVG is generated internally with html.EscapeString on all node labels.
		graphSVG = template.HTML(rt.Graph.SVG())
		mermaid = rt.Graph.Mermaid()
	}()

	if evalErr != nil {
		a.writeServerError(w, r, evalErr)
		return
	}

	data := PageData{
		AppName:     a.cfg.Name,
		Version:     a.cfg.Version,
		Description: a.cfg.Description,
		BasePath:    a.cfg.BasePath,
		DevMode:     a.cfg.DevMode,
		SessionID:   rt.SessionID,
		RequestID:   RequestIDFromContext(ctx),
		CSPNonce:    security.NonceFromContext(ctx),
		Principal:   PrincipalFromContext(ctx),
		Inputs:      inputs,
		Outputs:     outputs,
		Graph:       graphSnap,
		GraphSVG:    graphSVG,
		Mermaid:     mermaid,
	}

	body, err := a.cfg.Renderer.RenderPage(ctx, a.cfg.IndexPage, data)
	if err != nil {
		a.writeServerError(w, r, err)
		return
	}
	htmx.WriteHTML(w, http.StatusOK, body)
}

func (a *App) handleSingleInput(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	if a.cfg.MaxBodyBytes > 0 && r.Body != nil {
		r.Body = http.MaxBytesReader(w, r.Body, a.cfg.MaxBodyBytes)
	}
	if err := r.ParseForm(); err != nil {
		if isMaxBytesErr(err) {
			htmx.WriteHTML(w, http.StatusRequestEntityTooLarge, a.renderInputError(name, "Payload exceeds size limit"))
			return
		}
		htmx.WriteValidationError(w, a.renderInputError(name, "Malformed form payload"))
		return
	}
	rawVal := r.FormValue(name)
	// Support checkbox inputs that omit value when unchecked.
	if spec, ok := a.inputs[name]; ok && spec.Kind() == InputKindBool && !r.Form.Has(name) {
		rawVal = "false"
	}
	a.applyInputMap(w, r, map[string]string{name: rawVal})
}

func (a *App) handleBatchInputs(w http.ResponseWriter, r *http.Request) {
	if a.cfg.MaxBodyBytes > 0 && r.Body != nil {
		r.Body = http.MaxBytesReader(w, r.Body, a.cfg.MaxBodyBytes)
	}
	if err := r.ParseForm(); err != nil {
		if isMaxBytesErr(err) {
			htmx.WriteHTML(w, http.StatusRequestEntityTooLarge, renderGlobalValidationError([]string{"Payload exceeds size limit"}))
			return
		}
		htmx.WriteValidationError(w, renderGlobalValidationError([]string{"Malformed form payload"}))
		return
	}
	updates := make(map[string]string, len(r.Form))
	for name := range r.Form {
		if _, known := a.inputs[name]; known {
			updates[name] = r.FormValue(name)
		}
	}
	a.applyInputMap(w, r, updates)
}

func (a *App) applyInputMap(w http.ResponseWriter, r *http.Request, rawUpdates map[string]string) {
	start := time.Now()
	ctx, cancel := context.WithTimeout(r.Context(), a.cfg.RequestTimeout)
	defer cancel()

	// Validate all submitted inputs before mutating the reactive graph.
	parsed := make(map[string]any, len(rawUpdates))
	validationErrors := make(map[string]string)
	for name, raw := range rawUpdates {
		spec, ok := a.inputs[name]
		if !ok {
			validationErrors[name] = fmt.Sprintf("unknown input %q", name)
			continue
		}
		val, err := spec.Parse(raw)
		if err != nil {
			validationErrors[name] = err.Error()
			continue
		}
		parsed[name] = val
	}

	if len(validationErrors) > 0 {
		var buf bytes.Buffer
		keys := make([]string, 0, len(validationErrors))
		for k := range validationErrors {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		var unknownMsgs []string
		for _, k := range keys {
			if _, known := a.inputs[k]; known {
				buf.Write(renderFieldError(k, validationErrors[k]))
			} else {
				unknownMsgs = append(unknownMsgs, validationErrors[k])
			}
		}
		if len(unknownMsgs) > 0 {
			buf.Write(renderGlobalValidationError(unknownMsgs))
		}
		htmx.WriteValidationError(w, buf.Bytes())
		return
	}

	rt, err := a.resolveSession(w, r.WithContext(ctx))
	if err != nil {
		a.writeServerError(w, r, err)
		return
	}

	const maxCASRetries = 6
	casStore, hasCAS := a.cfg.SessionStore.(session.CASStore)
	curPID := principalID(PrincipalFromContext(ctx))

	var (
		cs                 *reactive.ChangeSet
		oobBuf             bytes.Buffer
		invalidatedOutputs []string
		skippedOutputs     []string
		snap               *session.Snapshot
	)

	for attempt := 0; attempt < maxCASRetries; attempt++ {
		var (
			baseVersion   uint64
			committedSnap *session.Snapshot
			evalRenderErr error
		)
		func() {
			rt.mu.Lock()
			defer func() {
				if pv := recover(); pv != nil {
					if committedSnap != nil {
						a.applySnapshotValuesLocked(ctx, rt, committedSnap)
					}
					rt.mu.Unlock()
					panic(pv)
				}
				rt.mu.Unlock()
			}()

			baseVersion = rt.version
			committedSnap = &session.Snapshot{
				ID:        rt.SessionID,
				Version:   rt.version,
				UpdatedAt: rt.updatedAt,
				Values:    rt.Values(),
			}
			var batchErr error
			cs, batchErr = rt.Graph.Batch(ctx, func() error {
				for name, val := range parsed {
					setter, ok := rt.setters[name]
					if !ok {
						return fmt.Errorf("signal %q not bound in session", name)
					}
					if _, err := setter.setAny(ctx, val); err != nil {
						return err
					}
				}
				return nil
			})
			if batchErr != nil {
				a.applySnapshotValuesLocked(ctx, rt, committedSnap)
				evalRenderErr = batchErr
				return
			}

			// Render ONLY outputs that were actually invalidated by this change set
			// (or re-rendered after a CAS merge retry).
			oobBuf.Reset()
			for name := range parsed {
				oobBuf.WriteString(htmx.WrapOOB("div", "error-"+name, "innerHTML", ""))
			}

			invalidatedOutputs = invalidatedOutputs[:0]
			skippedOutputs = skippedOutputs[:0]
			for _, out := range rt.orderedOutputs() {
				if attempt == 0 && !cs.HasInvalidated(out.nodeID()) {
					skippedOutputs = append(skippedOutputs, out.ID)
					continue
				}
				invalidatedOutputs = append(invalidatedOutputs, out.ID)
				val, err := out.computed.GetContext(ctx)
				if err != nil {
					a.applySnapshotValuesLocked(ctx, rt, committedSnap)
					evalRenderErr = fmt.Errorf("output %q: %w", out.ID, err)
					return
				}
				if a.cfg.Renderer != nil {
					frag, err := a.cfg.Renderer.RenderFragment(ctx, out.Template, val)
					if err != nil {
						a.applySnapshotValuesLocked(ctx, rt, committedSnap)
						evalRenderErr = fmt.Errorf("render output %q: %w", out.ID, err)
						return
					}
					oobBuf.WriteString(htmx.WrapOOB("div", out.TargetID, out.Swap, string(frag)))
				}
			}

			snap = &session.Snapshot{
				ID:          rt.SessionID,
				PrincipalID: curPID,
				Version:     baseVersion,
				Values:      rt.Values(),
			}
		}()
		if evalRenderErr != nil {
			a.writeServerError(w, r, evalRenderErr)
			return
		}

		restoreCommitted := func() {
			if latest, loadErr := a.cfg.SessionStore.Load(ctx, rt.SessionID); loadErr == nil && latest != nil {
				a.forceSyncRuntimeFromSnapshot(ctx, rt, latest)
				return
			}
			a.forceSyncRuntimeFromSnapshot(ctx, rt, committedSnap)
		}

		if !hasCAS {
			if err := a.cfg.SessionStore.Save(ctx, snap); err != nil {
				restoreCommitted()
				if a.cfg.Telemetry != nil {
					a.cfg.Telemetry.RecordReactiveFlush(len(cs.ChangedSignals), len(invalidatedOutputs), time.Since(start), err)
				}
				a.writeServerError(w, r, fmt.Errorf("persist session snapshot: %w", err))
				return
			}
			rt.mu.Lock()
			rt.version = snap.Version
			rt.updatedAt = snap.UpdatedAt
			rt.mu.Unlock()
			break
		}

		saveErr := casStore.SaveIfVersion(ctx, baseVersion, snap)
		if saveErr == nil {
			rt.mu.Lock()
			rt.version = snap.Version
			rt.updatedAt = snap.UpdatedAt
			rt.mu.Unlock()
			break
		}
		if !errors.Is(saveErr, session.ErrVersionConflict) {
			restoreCommitted()
			if a.cfg.Telemetry != nil {
				a.cfg.Telemetry.RecordReactiveFlush(len(cs.ChangedSignals), len(invalidatedOutputs), time.Since(start), saveErr)
			}
			a.writeServerError(w, r, fmt.Errorf("persist session snapshot: %w", saveErr))
			return
		}

		// Optimistic CAS conflict: reload latest committed snapshot so we either merge
		// onto it for the next retry or leave memory synchronized with committed state.
		latest, loadErr := a.cfg.SessionStore.Load(ctx, rt.SessionID)
		if loadErr != nil || latest == nil {
			restoreCommitted()
			if loadErr == nil {
				loadErr = session.ErrNotFound
			}
			if a.cfg.Telemetry != nil {
				a.cfg.Telemetry.RecordReactiveFlush(len(cs.ChangedSignals), len(invalidatedOutputs), time.Since(start), loadErr)
			}
			a.writeServerError(w, r, fmt.Errorf("reload session snapshot after conflict: %w", loadErr))
			return
		}
		a.forceSyncRuntimeFromSnapshot(ctx, rt, latest)
		if attempt == maxCASRetries-1 {
			if a.cfg.Telemetry != nil {
				a.cfg.Telemetry.RecordReactiveFlush(len(cs.ChangedSignals), len(invalidatedOutputs), time.Since(start), saveErr)
			}
			a.writeConflictError(w, r, "Session changed concurrently; please retry.")
			return
		}
	}

	dur := time.Since(start)
	if a.cfg.Telemetry != nil {
		a.cfg.Telemetry.RecordReactiveFlush(len(cs.ChangedSignals), len(invalidatedOutputs), dur, nil)
	}

	if !htmx.IsHTMX(r) {
		http.Redirect(w, r, a.pathFor("/"), http.StatusSeeOther)
		return
	}

	if a.cfg.BookmarkURL {
		q := url.Values{}
		for _, name := range a.inputOrder {
			if v, ok := snap.Values[name]; ok {
				q.Set(name, fmt.Sprint(v))
			}
		}
		htmx.ReplaceURL(w, a.pathFor("/")+"?"+q.Encode())
	}

	trace := UpdateTrace{
		Epoch:              cs.Epoch,
		ChangedSignals:     cs.ChangedSignals,
		InvalidatedOutputs: invalidatedOutputs,
		SkippedOutputs:     skippedOutputs,
		DurationMicros:     dur.Microseconds(),
	}
	_ = htmx.TriggerJSON(w, map[string]any{"pulse:updated": trace})
	htmx.WriteHTML(w, http.StatusOK, oobBuf.Bytes())
}

func (a *App) handleReset(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	if sid, err := a.cfg.CookieCodec.Read(r); err == nil && sid != "" {
		_ = a.cfg.SessionStore.Delete(ctx, sid)
		a.rtMu.Lock()
		delete(a.runtimes, sid)
		a.rtMu.Unlock()
	}
	a.cfg.CookieCodec.Clear(w)
	htmx.Redirect(w, r, a.pathFor("/"), http.StatusSeeOther)
}

func (a *App) handleHealth(w http.ResponseWriter, r *http.Request) {
	a.rtMu.RLock()
	activeRuntimes := len(a.runtimes)
	a.rtMu.RUnlock()

	resp := map[string]any{
		"status":          "ok",
		"app":             a.cfg.Name,
		"version":         a.cfg.Version,
		"uptime_seconds":  int64(time.Since(a.startedAt).Seconds()),
		"active_sessions": activeRuntimes,
	}
	if ms, ok := a.cfg.SessionStore.(*session.MemoryStore); ok {
		resp["stored_sessions"] = ms.Count()
	}

	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_ = json.NewEncoder(w).Encode(resp)
}

func (a *App) handleManifest(w http.ResponseWriter, r *http.Request) {
	manifest := a.Manifest(r.Context())
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	_ = enc.Encode(manifest)
}

func (a *App) handleDevReload(w http.ResponseWriter, r *http.Request) {
	fl, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming unsupported", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	fmt.Fprintf(w, "event: ready\ndata: %d\n\n", a.startedAt.UnixNano())
	fl.Flush()

	ticker := time.NewTicker(15 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case <-ticker.C:
			fmt.Fprint(w, ": keepalive\n\n")
			fl.Flush()
		}
	}
}

func (a *App) writeServerError(w http.ResponseWriter, r *http.Request, err error) {
	reqID := RequestIDFromContext(r.Context())
	a.cfg.Logger.Error("pulse: request failed", "request_id", reqID, "path", r.URL.Path, "err", err)
	msg := fmt.Sprintf("Something went wrong (request %s).", reqID)
	if a.cfg.DevMode {
		msg = fmt.Sprintf("Pulse error (request %s): %s", reqID, err.Error())
	}
	body := fmt.Sprintf(`<div id="pulse-global-error" hx-swap-oob="innerHTML"><div class="notification is-danger is-light">%s</div></div>`, html.EscapeString(msg))
	htmx.WriteHTML(w, http.StatusInternalServerError, []byte(body))
}

func (a *App) writeConflictError(w http.ResponseWriter, r *http.Request, msg string) {
	reqID := RequestIDFromContext(r.Context())
	a.cfg.Logger.Warn("pulse: session version conflict", "request_id", reqID, "path", r.URL.Path, "msg", msg)
	body := fmt.Sprintf(`<div id="pulse-global-error" hx-swap-oob="innerHTML"><div class="notification is-warning is-light">%s</div></div>`, html.EscapeString(msg))
	htmx.WriteHTML(w, http.StatusConflict, []byte(body))
}

func (a *App) renderInputError(inputName, message string) []byte {
	if _, known := a.inputs[inputName]; known {
		return renderFieldError(inputName, message)
	}
	return renderGlobalValidationError([]string{message})
}

func renderFieldError(inputName, message string) []byte {
	inner := fmt.Sprintf(`<p class="pulse-field-error">%s</p>`, html.EscapeString(message))
	return []byte(htmx.WrapOOB("div", "error-"+inputName, "innerHTML", inner))
}

func renderGlobalValidationError(messages []string) []byte {
	var inner strings.Builder
	for _, msg := range messages {
		fmt.Fprintf(&inner, `<p class="pulse-field-error">%s</p>`, html.EscapeString(msg))
	}
	return []byte(htmx.WrapOOB("div", "pulse-global-error", "innerHTML", inner.String()))
}

func isMaxBytesErr(err error) bool {
	var maxErr *http.MaxBytesError
	return errors.As(err, &maxErr)
}

func isMultipart(contentType string) bool {
	return strings.HasPrefix(strings.ToLower(strings.TrimSpace(contentType)), "multipart/")
}

func principalID(p *Principal) string {
	if p == nil {
		return ""
	}
	return p.ID
}

// ListenAndServe starts the HTTP server on addr and shuts down gracefully when
// ctx is cancelled or SIGINT/SIGTERM is received.
func (a *App) ListenAndServe(ctx context.Context, addr string) error {
	if ctx == nil {
		ctx = context.Background()
	}
	sigCtx, stop := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
	defer stop()

	srv := &http.Server{
		Addr:              addr,
		Handler:           a.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       60 * time.Second,
	}

	errCh := make(chan error, 1)
	go func() {
		a.cfg.Logger.Info("pulse server listening",
			"app", a.cfg.Name,
			"addr", addr,
			"dev_mode", a.cfg.DevMode,
			"manifest_enabled", a.cfg.EnableManifest,
		)
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
			return
		}
		errCh <- nil
	}()

	select {
	case err := <-errCh:
		_ = a.Close()
		return err
	case <-sigCtx.Done():
		a.cfg.Logger.Info("pulse server shutting down gracefully")
		shutdownCtx, cancel := context.WithTimeout(context.Background(), a.cfg.ShutdownTimeout)
		defer cancel()
		shutdownErr := srv.Shutdown(shutdownCtx)
		closeErr := a.Close()
		if shutdownErr != nil {
			return shutdownErr
		}
		return closeErr
	}
}
