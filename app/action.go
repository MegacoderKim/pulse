package app

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"html"
	"net/http"
	"net/url"
	"reflect"
	"time"

	"github.com/MegacoderKim/pulse/events"
	"github.com/MegacoderKim/pulse/htmx"
	"github.com/MegacoderKim/pulse/reactive"
	"github.com/MegacoderKim/pulse/session"
)

// ActionContext is passed to named server Actions invoked via
// POST /_pulse/action/{name}.
type ActionContext struct {
	context.Context
	Runtime   *Runtime
	Request   *http.Request
	Principal *Principal
	Params    url.Values
	Bus       events.Bus

	refreshAll bool
	refreshIDs map[string]struct{}
	toastLevel string
	toastMsg   string
}

// Refresh schedules specific output IDs to be re-evaluated and streamed back
// via HTMX OOB swaps after the action completes.
func (ac *ActionContext) Refresh(outputIDs ...string) {
	if ac.refreshIDs == nil {
		ac.refreshIDs = make(map[string]struct{}, len(outputIDs))
	}
	for _, id := range outputIDs {
		ac.refreshIDs[id] = struct{}{}
	}
}

// RefreshAll schedules every registered output in the session to be re-rendered
// after the action completes (useful after external domain store mutations).
func (ac *ActionContext) RefreshAll() {
	ac.refreshAll = true
}

// Toast schedules a Bulma notification banner swapped into #pulse-toast.
func (ac *ActionContext) Toast(level, message string) {
	if level == "" {
		level = "is-info"
	}
	ac.toastLevel = level
	ac.toastMsg = message
}

// ActionDef declares a named server-side callable action exposed at
// POST /_pulse/action/{name} and documented in AppManifest.
type ActionDef struct {
	Name         string
	Description  string
	RequiredRole string
	// MaxBodyBytes overrides App.Config.MaxBodyBytes for this action (for
	// example, allowing a 5 MiB CSV file upload while keeping normal inputs at 1 MiB).
	MaxBodyBytes int64
	Handler      func(ac *ActionContext) error
}

// ActionManifest describes a callable server action in AppManifest.
type ActionManifest struct {
	Name         string `json:"name"`
	Description  string `json:"description,omitempty"`
	RequiredRole string `json:"required_role,omitempty"`
	Endpoint     string `json:"endpoint"`
}

// RegisterAction registers a named server action on the App.
func (a *App) RegisterAction(def ActionDef) {
	if def.Name == "" || def.Handler == nil {
		return
	}
	if _, exists := a.actions[def.Name]; !exists {
		a.actionOrder = append(a.actionOrder, def.Name)
	}
	a.actions[def.Name] = def
}

func (a *App) handleAction(w http.ResponseWriter, r *http.Request) {
	start := time.Now()
	name := r.PathValue("name")
	def, ok := a.actions[name]
	if !ok {
		http.Error(w, fmt.Sprintf("unknown action %q", name), http.StatusNotFound)
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), a.cfg.RequestTimeout)
	defer cancel()

	principal := PrincipalFromContext(ctx)
	if def.RequiredRole != "" {
		if principal == nil {
			a.writeToastError(w, http.StatusUnauthorized, "Authentication required for action "+name)
			if a.cfg.Telemetry != nil {
				a.cfg.Telemetry.RecordAction(name, time.Since(start), fmt.Errorf("unauthorized"))
			}
			return
		}
		if !principal.HasRole(def.RequiredRole) {
			a.writeToastError(w, http.StatusForbidden, fmt.Sprintf("Role %q required to run %s", def.RequiredRole, name))
			if a.cfg.Telemetry != nil {
				a.cfg.Telemetry.RecordAction(name, time.Since(start), fmt.Errorf("forbidden"))
			}
			return
		}
	}

	maxBytes := a.cfg.MaxBodyBytes
	if def.MaxBodyBytes > 0 {
		maxBytes = def.MaxBodyBytes
	}
	if maxBytes > 0 && r.Body != nil {
		r.Body = http.MaxBytesReader(w, r.Body, maxBytes)
	}
	// Only parse URL-encoded form automatically; multipart uploads parse inside
	// their own handler so MaxBytesReader protects the raw multipart stream.
	if ct := r.Header.Get("Content-Type"); ct == "" || !isMultipart(ct) {
		if err := r.ParseForm(); err != nil {
			if isMaxBytesErr(err) {
				a.writeToastError(w, http.StatusRequestEntityTooLarge, "Request payload exceeds size limit")
				return
			}
			a.writeToastError(w, http.StatusBadRequest, "Malformed form payload")
			return
		}
	}
	rt, err := a.resolveSession(w, r.WithContext(ctx))
	if err != nil {
		a.writeServerError(w, r, err)
		return
	}

	var (
		beforeEpoch   uint64
		baseVersion   uint64
		beforeValues  map[string]any
		committedSnap *session.Snapshot
		ac            *ActionContext
		actErr        error
		afterValues   map[string]any
		changedInputs map[string]any
		oobBuf        bytes.Buffer
		refreshed     []string
		renderErr     error
	)

	renderActionOutputsLocked := func(mergeCS *reactive.ChangeSet, prevRefreshed map[string]struct{}) (bytes.Buffer, []string, error) {
		var buf bytes.Buffer
		var ids []string
		if ac.refreshAll {
			rt.Graph.InvalidateAll()
		}
		for _, out := range rt.orderedOutputs() {
			_, explicit := ac.refreshIDs[out.ID]
			_, wasRefreshed := prevRefreshed[out.ID]
			dirtyFromAction := mergeCS == nil && rt.Graph.Epoch() > beforeEpoch && out.computed.Dirty()
			dirtyFromMerge := mergeCS != nil && (mergeCS.HasInvalidated(out.nodeID()) || out.computed.Dirty())
			if !ac.refreshAll && !explicit && !wasRefreshed && !dirtyFromAction && !dirtyFromMerge {
				continue
			}
			ids = append(ids, out.ID)
			if explicit && !ac.refreshAll {
				out.computed.Invalidate()
			}
			val, err := out.computed.GetContext(ctx)
			if err != nil {
				return buf, nil, fmt.Errorf("action %q output %q: %w", name, out.ID, err)
			}
			if a.cfg.Renderer != nil {
				frag, err := a.cfg.Renderer.RenderFragment(ctx, out.Template, val)
				if err != nil {
					return buf, nil, fmt.Errorf("action %q render %q: %w", name, out.ID, err)
				}
				buf.WriteString(htmx.WrapOOB("div", out.TargetID, out.Swap, string(frag)))
			}
		}
		return buf, ids, nil
	}

	func() {
		rt.mu.Lock()
		defer func() {
			if pv := recover(); pv != nil {
				if committedSnap != nil && len(diffSessionValues(beforeValues, rt.Values())) > 0 {
					a.applySnapshotValuesLocked(ctx, rt, committedSnap)
				}
				rt.mu.Unlock()
				panic(pv)
			}
			rt.mu.Unlock()
		}()

		beforeEpoch = rt.Graph.Epoch()
		baseVersion = rt.version
		beforeValues = rt.Values()
		committedSnap = &session.Snapshot{
			ID:        rt.SessionID,
			Version:   rt.version,
			UpdatedAt: rt.updatedAt,
			Values:    beforeValues,
		}
		ac = &ActionContext{
			Context:   ctx,
			Runtime:   rt,
			Request:   r,
			Principal: principal,
			Params:    r.Form,
			Bus:       a.cfg.EventBus,
		}

		actErr = def.Handler(ac)
		if actErr != nil {
			if len(diffSessionValues(beforeValues, rt.Values())) > 0 {
				a.applySnapshotValuesLocked(ctx, rt, committedSnap)
			}
			return
		}

		afterValues = rt.Values()
		changedInputs = diffSessionValues(beforeValues, afterValues)

		oobBuf, refreshed, renderErr = renderActionOutputsLocked(nil, nil)
		if renderErr != nil {
			if len(changedInputs) > 0 {
				a.applySnapshotValuesLocked(ctx, rt, committedSnap)
			}
			return
		}
	}()

	if actErr != nil {
		if a.cfg.Telemetry != nil {
			a.cfg.Telemetry.RecordAction(name, time.Since(start), actErr)
		}
		if isMaxBytesErr(actErr) {
			a.writeToastError(w, http.StatusRequestEntityTooLarge, "Uploaded payload exceeds size limit")
			return
		}
		a.writeToastError(w, http.StatusUnprocessableEntity, actErr.Error())
		return
	}
	if renderErr != nil {
		if a.cfg.Telemetry != nil {
			a.cfg.Telemetry.RecordAction(name, time.Since(start), renderErr)
		}
		a.writeServerError(w, r, renderErr)
		return
	}

	// Read-only actions (no input signal mutations) skip snapshot persistence
	// entirely so they can never clobber concurrent edits committed on other replicas.
	if len(changedInputs) > 0 {
		curPID := principalID(principal)
		snap := &session.Snapshot{
			ID:          rt.SessionID,
			PrincipalID: curPID,
			Version:     baseVersion,
			Values:      afterValues,
		}

		const maxCASRetries = 6
		casStore, hasCAS := a.cfg.SessionStore.(session.CASStore)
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
					a.cfg.Telemetry.RecordAction(name, time.Since(start), err)
				}
				a.writeServerError(w, r, fmt.Errorf("action %q persist session: %w", name, err))
				return
			}
			rt.mu.Lock()
			rt.version = snap.Version
			rt.updatedAt = snap.UpdatedAt
			rt.mu.Unlock()
		} else {
			prevRefreshed := make(map[string]struct{}, len(refreshed))
			for _, id := range refreshed {
				prevRefreshed[id] = struct{}{}
			}
			for attempt := 0; attempt < maxCASRetries; attempt++ {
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
						a.cfg.Telemetry.RecordAction(name, time.Since(start), saveErr)
					}
					a.writeServerError(w, r, fmt.Errorf("action %q persist session: %w", name, saveErr))
					return
				}

				latest, loadErr := a.cfg.SessionStore.Load(ctx, rt.SessionID)
				if loadErr != nil || latest == nil {
					restoreCommitted()
					if loadErr == nil {
						loadErr = session.ErrNotFound
					}
					if a.cfg.Telemetry != nil {
						a.cfg.Telemetry.RecordAction(name, time.Since(start), loadErr)
					}
					a.writeServerError(w, r, fmt.Errorf("action %q reload session after conflict: %w", name, loadErr))
					return
				}
				if attempt == maxCASRetries-1 {
					a.forceSyncRuntimeFromSnapshot(ctx, rt, latest)
					if a.cfg.Telemetry != nil {
						a.cfg.Telemetry.RecordAction(name, time.Since(start), saveErr)
					}
					a.writeConflictError(w, r, "Session changed concurrently; please retry.")
					return
				}

				// Merge ONLY the inputs mutated by this action onto the latest committed
				// snapshot without replaying def.Handler(ac) side effects.
				var mergeErr error
				func() {
					rt.mu.Lock()
					defer func() {
						if pv := recover(); pv != nil {
							a.applySnapshotValuesLocked(ctx, rt, latest)
							rt.mu.Unlock()
							panic(pv)
						}
						rt.mu.Unlock()
					}()

					a.applySnapshotValuesLocked(ctx, rt, latest)
					baseVersion = rt.version
					mergeCS, batchErr := rt.Graph.Batch(ctx, func() error {
						for key, val := range changedInputs {
							setter, ok := rt.setters[key]
							if !ok {
								continue
							}
							if _, err := setter.setAny(ctx, val); err != nil {
								return err
							}
						}
						return nil
					})
					if batchErr != nil {
						a.applySnapshotValuesLocked(ctx, rt, latest)
						mergeErr = fmt.Errorf("action %q merge session: %w", name, batchErr)
						return
					}
					oobBuf, refreshed, renderErr = renderActionOutputsLocked(mergeCS, prevRefreshed)
					if renderErr != nil {
						a.applySnapshotValuesLocked(ctx, rt, latest)
						mergeErr = renderErr
						return
					}
					for _, id := range refreshed {
						prevRefreshed[id] = struct{}{}
					}
					snap = &session.Snapshot{
						ID:          rt.SessionID,
						PrincipalID: curPID,
						Version:     baseVersion,
						Values:      rt.Values(),
					}
				}()
				if mergeErr != nil {
					if a.cfg.Telemetry != nil {
						a.cfg.Telemetry.RecordAction(name, time.Since(start), mergeErr)
					}
					a.writeServerError(w, r, mergeErr)
					return
				}
			}
		}
	}

	if a.cfg.Telemetry != nil {
		a.cfg.Telemetry.RecordAction(name, time.Since(start), nil)
	}

	if ac.toastMsg != "" {
		toastHTML := fmt.Sprintf(`<div class="notification %s is-light py-2 px-4 mb-3">%s</div>`,
			html.EscapeString(ac.toastLevel), html.EscapeString(ac.toastMsg))
		oobBuf.WriteString(htmx.WrapOOB("div", "pulse-toast", "innerHTML", toastHTML))
	}

	if !htmx.IsHTMX(r) {
		http.Redirect(w, r, a.pathFor("/"), http.StatusSeeOther)
		return
	}
	_ = htmx.TriggerJSON(w, map[string]any{
		"pulse:action": map[string]any{
			"name":        name,
			"refreshed":   refreshed,
			"duration_us": time.Since(start).Microseconds(),
		},
	})
	htmx.WriteHTML(w, http.StatusOK, oobBuf.Bytes())
}

func diffSessionValues(before, after map[string]any) map[string]any {
	var changed map[string]any
	for k, v := range after {
		if prev, existed := before[k]; !existed || !reflect.DeepEqual(prev, v) {
			if changed == nil {
				changed = make(map[string]any)
			}
			changed[k] = v
		}
	}
	return changed
}

func (a *App) writeToastError(w http.ResponseWriter, status int, msg string) {
	inner := fmt.Sprintf(`<div class="notification is-danger is-light py-2 px-4 mb-3">%s</div>`, html.EscapeString(msg))
	htmx.WriteHTML(w, status, []byte(htmx.WrapOOB("div", "pulse-toast", "innerHTML", inner)))
}
