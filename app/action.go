package app

import (
	"bytes"
	"context"
	"fmt"
	"html"
	"net/http"
	"net/url"
	"time"

	"github.com/MegacoderKim/pulse/events"
	"github.com/MegacoderKim/pulse/htmx"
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

	rt.mu.Lock()
	beforeEpoch := rt.Graph.Epoch()
	ac := &ActionContext{
		Context:   ctx,
		Runtime:   rt,
		Request:   r,
		Principal: principal,
		Params:    r.Form,
		Bus:       a.cfg.EventBus,
	}

	actErr := def.Handler(ac)
	if actErr != nil {
		rt.mu.Unlock()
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

	// Render outputs that either became dirty during the action or were explicitly refreshed.
	if ac.refreshAll {
		rt.Graph.InvalidateAll()
	}
	var oobBuf bytes.Buffer
	var refreshed []string
	for _, out := range rt.orderedOutputs() {
		_, explicit := ac.refreshIDs[out.ID]
		if !ac.refreshAll && !explicit && !(rt.Graph.Epoch() > beforeEpoch && out.computed.Dirty()) {
			continue
		}
		refreshed = append(refreshed, out.ID)
		if explicit && !ac.refreshAll {
			out.computed.Invalidate()
		}
		val, err := out.computed.GetContext(ctx)
		if err != nil {
			rt.mu.Unlock()
			if a.cfg.Telemetry != nil {
				a.cfg.Telemetry.RecordAction(name, time.Since(start), err)
			}
			a.writeServerError(w, r, fmt.Errorf("action %q output %q: %w", name, out.ID, err))
			return
		}
		if a.cfg.Renderer != nil {
			frag, err := a.cfg.Renderer.RenderFragment(ctx, out.Template, val)
			if err != nil {
				rt.mu.Unlock()
				a.writeServerError(w, r, fmt.Errorf("action %q render %q: %w", name, out.ID, err))
				return
			}
			oobBuf.WriteString(htmx.WrapOOB("div", out.TargetID, out.Swap, string(frag)))
		}
	}

	snap := &session.Snapshot{
		ID:          rt.SessionID,
		PrincipalID: principalID(principal),
		Version:     rt.version,
		Values:      rt.Values(),
	}
	rt.mu.Unlock()

	if err := a.cfg.SessionStore.Save(ctx, snap); err != nil {
		a.cfg.Logger.Warn("pulse: failed saving session after action", "action", name, "err", err)
	} else {
		rt.mu.Lock()
		rt.version = snap.Version
		rt.updatedAt = snap.UpdatedAt
		rt.mu.Unlock()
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

func (a *App) writeToastError(w http.ResponseWriter, status int, msg string) {
	inner := fmt.Sprintf(`<div class="notification is-danger is-light py-2 px-4 mb-3">%s</div>`, html.EscapeString(msg))
	htmx.WriteHTML(w, status, []byte(htmx.WrapOOB("div", "pulse-toast", "innerHTML", inner)))
}
