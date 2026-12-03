// Package render implements Pulse's template rendering port and default
// html/template adapter. Templates are owned by the application and typically
// embedded via embed.FS, with optional reload-on-render in development mode.
//
// All renders write into an in-memory bytes.Buffer first so template execution
// errors never emit half-written HTTP 200 responses.
package render

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"html/template"
	"io/fs"
	"math"
	"path"
	"sort"
	"strings"
	"sync"
)

// Renderer is the rendering port decoupling the application plane from any
// particular template engine.
type Renderer interface {
	RenderPage(ctx context.Context, page string, data any) ([]byte, error)
	RenderFragment(ctx context.Context, name string, data any) ([]byte, error)
}

// Config configures a TemplateRenderer.
type Config struct {
	// FS contains the application's template files.
	FS fs.FS
	// BasePatterns are globs parsed into every page and fragment set
	// (default: ["base.tmpl", "layouts/*.tmpl", "partials/*.tmpl"]).
	BasePatterns []string
	// PagePattern is the glob locating page templates (default: "pages/*.tmpl").
	PagePattern string
	// BaseTemplateName is the entry template executed by RenderPage (default: "base").
	BaseTemplateName string
	// Funcs registers additional application template helpers.
	Funcs template.FuncMap
	// AllowUnsafeHTML opts into exposing the raw `safeHTML` template helper.
	// Disabled by default so templates cannot accidentally bypass Go's HTML
	// auto-escaping on untrusted input; typed template.HTML values (such as
	// charts.* SVG output and reactive.Graph.SVG()) render natively without it.
	AllowUnsafeHTML bool
	// Reload re-parses templates from FS on every render (ideal for pulse dev).
	Reload bool
}

// TemplateRenderer parses shared base/partial templates once at startup (or on
// each render when Reload is enabled) and renders full pages or named HTMX
// fragments safely into buffers.
type TemplateRenderer struct {
	cfg      Config
	mu       sync.RWMutex
	pages    map[string]*template.Template
	partials *template.Template
	funcMap  template.FuncMap
}

// NewTemplateRenderer builds a TemplateRenderer from cfg and eagerly parses
// templates so syntax errors surface at startup.
func NewTemplateRenderer(cfg Config) (*TemplateRenderer, error) {
	if cfg.FS == nil {
		return nil, fmt.Errorf("render: Config.FS is required")
	}
	if len(cfg.BasePatterns) == 0 {
		cfg.BasePatterns = []string{"base.tmpl", "layouts/*.tmpl", "partials/*.tmpl"}
	}
	if cfg.PagePattern == "" {
		cfg.PagePattern = "pages/*.tmpl"
	}
	if cfg.BaseTemplateName == "" {
		cfg.BaseTemplateName = "base"
	}

	fm := DefaultFuncMap()
	if cfg.AllowUnsafeHTML {
		fm["safeHTML"] = func(s string) template.HTML {
			// #nosec G203 -- safeHTML is disabled by default and explicitly opt-in via Config.AllowUnsafeHTML.
			return template.HTML(s)
		}
	}
	for k, v := range cfg.Funcs {
		fm[k] = v
	}

	r := &TemplateRenderer{
		cfg:     cfg,
		funcMap: fm,
	}
	if err := r.compile(); err != nil {
		return nil, err
	}
	return r, nil
}

func (r *TemplateRenderer) compile() error {
	var sharedFiles []string
	for _, pattern := range r.cfg.BasePatterns {
		matches, err := fs.Glob(r.cfg.FS, pattern)
		if err != nil {
			return fmt.Errorf("render: invalid glob %q: %w", pattern, err)
		}
		sort.Strings(matches)
		sharedFiles = append(sharedFiles, matches...)
	}
	if len(sharedFiles) == 0 {
		return fmt.Errorf("render: no shared templates matched patterns %v", r.cfg.BasePatterns)
	}

	shared, err := template.New("pulse").Funcs(r.funcMap).ParseFS(r.cfg.FS, sharedFiles...)
	if err != nil {
		return fmt.Errorf("render: parse shared templates: %w", err)
	}

	pageMatches, err := fs.Glob(r.cfg.FS, r.cfg.PagePattern)
	if err != nil {
		return fmt.Errorf("render: invalid page glob %q: %w", r.cfg.PagePattern, err)
	}
	sort.Strings(pageMatches)

	pages := make(map[string]*template.Template, len(pageMatches))
	for _, p := range pageMatches {
		clone, err := shared.Clone()
		if err != nil {
			return fmt.Errorf("render: clone shared template for %s: %w", p, err)
		}
		if _, err := clone.ParseFS(r.cfg.FS, p); err != nil {
			return fmt.Errorf("render: parse page template %s: %w", p, err)
		}
		name := strings.TrimSuffix(path.Base(p), path.Ext(p))
		pages[name] = clone
		pages[p] = clone
	}

	r.mu.Lock()
	r.partials = shared
	r.pages = pages
	r.mu.Unlock()
	return nil
}

// RenderPage renders a complete page (such as "home" matching pages/home.tmpl)
// by executing the configured BaseTemplateName.
func (r *TemplateRenderer) RenderPage(ctx context.Context, page string, data any) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if r.cfg.Reload {
		if err := r.compile(); err != nil {
			return nil, err
		}
	}

	r.mu.RLock()
	tmpl, ok := r.pages[page]
	r.mu.RUnlock()
	if !ok {
		return nil, fmt.Errorf("render: page %q not found", page)
	}

	var buf bytes.Buffer
	if err := tmpl.ExecuteTemplate(&buf, r.cfg.BaseTemplateName, data); err != nil {
		return nil, fmt.Errorf("render: execute page %q: %w", page, err)
	}
	return buf.Bytes(), nil
}

// RenderFragment renders a single named {{define "..."}} partial template into
// a buffered byte slice for HTMX partial or out-of-band swaps.
func (r *TemplateRenderer) RenderFragment(ctx context.Context, name string, data any) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if r.cfg.Reload {
		if err := r.compile(); err != nil {
			return nil, err
		}
	}

	r.mu.RLock()
	tmpl := r.partials
	r.mu.RUnlock()
	if tmpl == nil {
		return nil, fmt.Errorf("render: partials not initialized")
	}

	var buf bytes.Buffer
	if err := tmpl.ExecuteTemplate(&buf, name, data); err != nil {
		return nil, fmt.Errorf("render: execute fragment %q: %w", name, err)
	}
	return buf.Bytes(), nil
}

// DefaultFuncMap returns safe, general-purpose formatting helpers available in
// all Pulse templates.
func DefaultFuncMap() template.FuncMap {
	return template.FuncMap{
		"fmtFloat": func(prec int, v float64) string {
			return fmt.Sprintf("%.*f", prec, v)
		},
		"pct": func(v float64) string {
			return fmt.Sprintf("%.2f%%", v)
		},
		"commaInt": formatCommaInt,
		"compactNum": func(v float64) string {
			abs := math.Abs(v)
			switch {
			case abs >= 1_000_000_000:
				return fmt.Sprintf("%.2fB", v/1_000_000_000)
			case abs >= 1_000_000:
				return fmt.Sprintf("%.2fM", v/1_000_000)
			case abs >= 1_000:
				return fmt.Sprintf("%.1fK", v/1_000)
			default:
				return fmt.Sprintf("%.0f", v)
			}
		},
		"toJSON": func(v any) string {
			b, err := json.MarshalIndent(v, "", "  ")
			if err != nil {
				return "{}"
			}
			return string(b)
		},
	}
}

func formatCommaInt(n int64) string {
	neg := n < 0
	if neg {
		n = -n
	}
	s := fmt.Sprintf("%d", n)
	if len(s) <= 3 {
		if neg {
			return "-" + s
		}
		return s
	}
	var out strings.Builder
	if neg {
		out.WriteByte('-')
	}
	rem := len(s) % 3
	if rem > 0 {
		out.WriteString(s[:rem])
		if len(s) > rem {
			out.WriteByte(',')
		}
	}
	for i := rem; i < len(s); i += 3 {
		out.WriteString(s[i : i+3])
		if i+3 < len(s) {
			out.WriteByte(',')
		}
	}
	return out.String()
}
