// Package ui provides optional, zero-dependency, HTML-first UI partials and
// typed Go view models for building Pulse dashboards, internal tools, and
// interactive microsites with minimal template boilerplate.
//
// Components can be used in two ways without hiding HTML:
//  1. Merge embedded partials into your TemplateRenderer via ui.WithTemplates(appFS)
//     and invoke {{template "ui_kpi_strip" .}}, {{template "ui_slider" .}},
//     {{template "ui_select" .}}, {{template "ui_filter_bar" .}},
//     {{template "ui_data_table" .}}, or {{template "ui_badge" .}}.
//  2. Call ui.RenderKPIStrip, ui.RenderSlider, ui.RenderSelect, ui.RenderFilterBar,
//     ui.RenderDataTable, or ui.RenderBadge directly from Go to return
//     auto-escaped template.HTML fragments.
package ui

import (
	"bytes"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"io/fs"
	"sort"
	"strconv"
	"strings"

	"github.com/MegacoderKim/pulse/htmx"
)

//go:embed templates/partials/*.tmpl
var embeddedTemplates embed.FS

var parsedPartials = template.Must(
	template.New("pulse_ui").ParseFS(embeddedTemplates, "templates/partials/*.tmpl"),
)

// TemplatesFS returns the embedded filesystem containing Pulse's inspectable
// HTML partials rooted at "partials/pulse_ui.tmpl".
func TemplatesFS() fs.FS {
	sub, err := fs.Sub(embeddedTemplates, "templates")
	if err != nil {
		panic("ui: embedded templates missing: " + err.Error())
	}
	return sub
}

// WithTemplates overlays appFS on top of Pulse's embedded UI partials so an
// application can call {{template "ui_*" ...}} directly inside render.Config{FS: ...}
// while keeping full ownership to override any partial in its own templates/.
func WithTemplates(appFS fs.FS) fs.FS {
	if appFS == nil {
		return TemplatesFS()
	}
	return &overlayFS{primary: appFS, fallback: TemplatesFS()}
}

type overlayFS struct {
	primary  fs.FS
	fallback fs.FS
}

func (o *overlayFS) Open(name string) (fs.File, error) {
	if f, err := o.primary.Open(name); err == nil {
		return f, nil
	} else if !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	return o.fallback.Open(name)
}

func (o *overlayFS) Stat(name string) (fs.FileInfo, error) {
	if info, err := fs.Stat(o.primary, name); err == nil {
		return info, nil
	} else if !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	return fs.Stat(o.fallback, name)
}

func (o *overlayFS) ReadDir(name string) ([]fs.DirEntry, error) {
	seen := make(map[string]fs.DirEntry)
	var firstErr error
	foundAny := false

	for _, fsys := range []fs.FS{o.fallback, o.primary} {
		entries, err := fs.ReadDir(fsys, name)
		if err != nil {
			if !errors.Is(err, fs.ErrNotExist) && firstErr == nil {
				firstErr = err
			}
			continue
		}
		foundAny = true
		for _, e := range entries {
			seen[e.Name()] = e
		}
	}
	if !foundAny {
		if firstErr != nil {
			return nil, firstErr
		}
		return nil, &fs.PathError{Op: "readdir", Path: name, Err: fs.ErrNotExist}
	}

	out := make([]fs.DirEntry, 0, len(seen))
	for _, e := range seen {
		out = append(out, e)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name() < out[j].Name() })
	return out, nil
}

func normalizeBasePath(p string) string {
	p = strings.TrimSpace(p)
	if p == "" || p == "/" {
		return ""
	}
	return "/" + strings.Trim(p, "/")
}

func safeJSONObject(values map[string]string) string {
	if len(values) == 0 {
		return "{}"
	}
	b, err := json.Marshal(values)
	if err != nil {
		return "{}"
	}
	return string(b)
}

func safeRelativeURL(raw string) string {
	raw = strings.TrimSpace(raw)
	if !htmx.IsSafeRedirectURL(raw) {
		return ""
	}
	return raw
}

func safeToneTagClass(tone string) string {
	switch strings.ToLower(strings.TrimSpace(tone)) {
	case "primary":
		return "tag is-primary is-light"
	case "link":
		return "tag is-link is-light"
	case "info":
		return "tag is-info is-light"
	case "success", "positive":
		return "tag is-success is-light"
	case "warning":
		return "tag is-warning is-light"
	case "danger":
		return "tag is-danger is-light"
	default:
		return "tag is-light"
	}
}

func safeButtonToneClass(tone string) string {
	switch strings.ToLower(strings.TrimSpace(tone)) {
	case "primary":
		return "button is-small is-primary"
	case "primary-light":
		return "button is-small is-primary is-light"
	case "link":
		return "button is-small is-link is-light"
	case "info":
		return "button is-small is-info is-light"
	case "success", "positive":
		return "button is-small is-success is-light"
	case "warning":
		return "button is-small is-warning is-light"
	case "danger":
		return "button is-small is-danger is-light"
	default:
		return "button is-small is-light"
	}
}

// Badge renders a theme-aware status or category pill.
type Badge struct {
	Text string
	Tone string // "", "primary", "link", "info", "success", "warning", "danger"
}

// TagClass returns the allowlisted Bulma/Pulse tag CSS class for Badge.
func (b Badge) TagClass() string {
	return safeToneTagClass(b.Tone)
}

// KPI represents a single executive metric card inside a KPIStrip.
type KPI struct {
	Label   string
	Value   string
	Subtext string
	Tone    string // "", "accent", "positive", "warning", "danger"
}

// ValueClass returns the allowlisted Pulse KPI accent class.
func (k KPI) ValueClass() string {
	switch strings.ToLower(strings.TrimSpace(k.Tone)) {
	case "accent":
		return "pulse-kpi-value pulse-kpi-accent"
	case "positive", "success":
		return "pulse-kpi-value pulse-kpi-positive"
	case "warning":
		return "pulse-kpi-value pulse-kpi-warning"
	case "danger":
		return "pulse-kpi-value pulse-kpi-danger"
	default:
		return "pulse-kpi-value"
	}
}

// KPIStrip renders a responsive grid of KPI cards.
type KPIStrip struct {
	Items []KPI
}

// Slider represents a debounced reactive range control wired to
// POST /_pulse/input/{Name}.
type Slider struct {
	Name         string
	Label        string
	Value        string
	DisplayValue string
	Min          string
	Max          string
	Step         string
	DelayMS      int
	BasePath     string
	ShowError    bool
}

// CleanBasePath returns the normalized mount prefix.
func (s Slider) CleanBasePath() string { return normalizeBasePath(s.BasePath) }

// EffectiveDisplay returns DisplayValue when set, otherwise Value.
func (s Slider) EffectiveDisplay() string {
	if s.DisplayValue != "" {
		return s.DisplayValue
	}
	return s.Value
}

// EffectiveStep returns Step when set, otherwise "1".
func (s Slider) EffectiveStep() string {
	if strings.TrimSpace(s.Step) == "" {
		return "1"
	}
	return s.Step
}

// EffectiveDelayMS returns a bounded debounce delay in milliseconds (default 80ms).
func (s Slider) EffectiveDelayMS() int {
	if s.DelayMS <= 0 {
		return 80
	}
	return s.DelayMS
}

// SelectOption represents a single <option> inside a SelectControl.
type SelectOption struct {
	Value string
	Label string
}

// SelectControl represents a reactive dropdown wired to
// POST /_pulse/input/{Name}.
type SelectControl struct {
	Name      string
	Label     string
	Value     string
	Options   []SelectOption
	BasePath  string
	ShowError bool
}

// CleanBasePath returns the normalized mount prefix.
func (s SelectControl) CleanBasePath() string { return normalizeBasePath(s.BasePath) }

// ActionButton renders an HTMX POST action button or a safe same-origin link.
type ActionButton struct {
	Label    string
	Action   string            // Invokes POST {BasePath}/_pulse/action/{Action} when non-empty.
	Input    string            // Alternatively invokes POST {BasePath}/_pulse/input/{Input} when Action is empty.
	Href     string            // Safe relative GET link when Action and Input are empty.
	Values   map[string]string // Optional hx-vals payload for Action or Input.
	Tone     string            // "", "primary", "primary-light", "link", "info", "success", "warning", "danger"
	BasePath string
}

// CleanBasePath returns the normalized mount prefix.
func (a ActionButton) CleanBasePath() string { return normalizeBasePath(a.BasePath) }

// ButtonClass returns the allowlisted Bulma button class string.
func (a ActionButton) ButtonClass() string { return safeButtonToneClass(a.Tone) }

// SafeHref returns Href only when it passes htmx.IsSafeRedirectURL.
func (a ActionButton) SafeHref() string { return safeRelativeURL(a.Href) }

// PostEndpoint returns the target HTMX POST URL when Action or Input is configured.
func (a ActionButton) PostEndpoint() string {
	bp := a.CleanBasePath()
	if name := strings.TrimSpace(a.Action); name != "" {
		return bp + "/_pulse/action/" + name
	}
	if name := strings.TrimSpace(a.Input); name != "" {
		return bp + "/_pulse/input/" + name
	}
	return ""
}

// ValuesJSON encodes Values safely for an hx-vals HTML attribute.
func (a ActionButton) ValuesJSON() string { return safeJSONObject(a.Values) }

// FilterBar renders a responsive horizontal toolbar combining optional instant
// search, dropdown filters, and action/export buttons.
type FilterBar struct {
	SearchName        string
	SearchLabel       string
	SearchPlaceholder string
	SearchValue       string
	DelayMS           int
	Selects           []SelectControl
	Actions           []ActionButton
	BasePath          string
}

// CleanBasePath returns the normalized mount prefix.
func (f FilterBar) CleanBasePath() string { return normalizeBasePath(f.BasePath) }

// EffectiveDelayMS returns a bounded search debounce delay (default 150ms).
func (f FilterBar) EffectiveDelayMS() int {
	if f.DelayMS <= 0 {
		return 150
	}
	return f.DelayMS
}

// EffectiveSearchLabel returns SearchLabel or "Search".
func (f FilterBar) EffectiveSearchLabel() string {
	if strings.TrimSpace(f.SearchLabel) == "" {
		return "Search"
	}
	return f.SearchLabel
}

// EffectiveSearchPlaceholder returns SearchPlaceholder or "Filter records…".
func (f FilterBar) EffectiveSearchPlaceholder() string {
	if strings.TrimSpace(f.SearchPlaceholder) == "" {
		return "Filter records…"
	}
	return f.SearchPlaceholder
}

// Column defines a column header inside a DataTable.
type Column struct {
	Key      string
	Label    string
	Align    string // "", "left", "right"
	Sortable bool
}

// AlignClass returns the Bulma alignment helper class for Column.
func (c Column) AlignClass() string {
	if strings.EqualFold(strings.TrimSpace(c.Align), "right") {
		return "has-text-right"
	}
	return ""
}

// Cell represents a single table cell inside a DataTable Row.
type Cell struct {
	Text      string
	Subtext   string
	Align     string // "", "left", "right"
	Bold      bool
	BadgeTone string // When non-empty (or Badge is true), renders Text inside a status tag.
	Badge     bool
	Action    *ActionButton
}

// AlignClass returns the Bulma alignment helper class for Cell.
func (c Cell) AlignClass() string {
	if strings.EqualFold(strings.TrimSpace(c.Align), "right") {
		return "has-text-right"
	}
	return ""
}

// ShowBadge reports whether Cell should render as a styled tag pill.
func (c Cell) ShowBadge() bool {
	return c.Badge || strings.TrimSpace(c.BadgeTone) != ""
}

// TagClass returns the allowlisted Bulma/Pulse tag class for Cell.
func (c Cell) TagClass() string {
	return safeToneTagClass(c.BadgeTone)
}

// Row represents a single record row inside a DataTable.
type Row struct {
	ID          string
	Cells       []Cell
	SelectInput string // Optional input name posted when clicking the row.
	SelectValue string // Optional value posted when clicking the row.
}

// HasRowClick reports whether clicking the row triggers an HTMX input POST.
func (r Row) HasRowClick() bool {
	return strings.TrimSpace(r.SelectInput) != "" && strings.TrimSpace(r.SelectValue) != ""
}

// RowValsJSON encodes the row-click hx-vals payload safely.
func (r Row) RowValsJSON() string {
	return safeJSONObject(map[string]string{
		strings.TrimSpace(r.SelectInput): r.SelectValue,
	})
}

// DataTable renders a server-driven table card with optional sortable column
// headers, row actions, row selection, pagination, and a safe CSV export link.
type DataTable struct {
	Title       string
	Subtitle    string
	Columns     []Column
	Rows        []Row
	SortBy      string
	SortDir     string // "asc" or "desc"
	SortInput   string // Input name receiving "<key>:asc" / "<key>:desc" (default "sort").
	Page        int
	TotalPages  int
	TotalRows   int
	PageInput   string // Input name receiving 1-based page number (default "page").
	EmptyText   string
	ExportURL   string
	ExportLabel string
	BasePath    string
}

// CleanBasePath returns the normalized mount prefix.
func (dt DataTable) CleanBasePath() string { return normalizeBasePath(dt.BasePath) }

// EffectiveSortInput returns SortInput or "sort".
func (dt DataTable) EffectiveSortInput() string {
	if strings.TrimSpace(dt.SortInput) == "" {
		return "sort"
	}
	return strings.TrimSpace(dt.SortInput)
}

// EffectivePageInput returns PageInput or "page".
func (dt DataTable) EffectivePageInput() string {
	if strings.TrimSpace(dt.PageInput) == "" {
		return "page"
	}
	return strings.TrimSpace(dt.PageInput)
}

// EffectiveEmptyText returns EmptyText or a default empty-state prompt.
func (dt DataTable) EffectiveEmptyText() string {
	if strings.TrimSpace(dt.EmptyText) == "" {
		return "No records match the active filters."
	}
	return dt.EmptyText
}

// SafeExportURL returns ExportURL only when it passes htmx.IsSafeRedirectURL.
func (dt DataTable) SafeExportURL() string { return safeRelativeURL(dt.ExportURL) }

// EffectiveExportLabel returns ExportLabel or "Export CSV".
func (dt DataTable) EffectiveExportLabel() string {
	if strings.TrimSpace(dt.ExportLabel) == "" {
		return "Export CSV"
	}
	return dt.ExportLabel
}

// SortIndicator returns an up/down glyph when colKey matches the active sort.
func (dt DataTable) SortIndicator(colKey string) string {
	if dt.SortBy == "" || dt.SortBy != colKey {
		return "↕"
	}
	if strings.EqualFold(dt.SortDir, "asc") {
		return "↑"
	}
	return "↓"
}

// NextSortValsJSON returns the hx-vals JSON payload toggling colKey between
// descending and ascending order.
func (dt DataTable) NextSortValsJSON(colKey string) string {
	nextDir := "desc"
	if dt.SortBy == colKey && strings.EqualFold(dt.SortDir, "desc") {
		nextDir = "asc"
	}
	return safeJSONObject(map[string]string{
		dt.EffectiveSortInput(): colKey + ":" + nextDir,
	})
}

// HasPagination reports whether pagination controls should be rendered.
func (dt DataTable) HasPagination() bool { return dt.TotalPages > 1 }

// HasPrev reports whether a previous page exists.
func (dt DataTable) HasPrev() bool { return dt.Page > 1 }

// HasNext reports whether a next page exists.
func (dt DataTable) HasNext() bool { return dt.Page > 0 && dt.Page < dt.TotalPages }

// PrevPageValsJSON returns the hx-vals payload for the previous page.
func (dt DataTable) PrevPageValsJSON() string {
	prev := dt.Page - 1
	if prev < 1 {
		prev = 1
	}
	return safeJSONObject(map[string]string{
		dt.EffectivePageInput(): strconv.Itoa(prev),
	})
}

// NextPageValsJSON returns the hx-vals payload for the next page.
func (dt DataTable) NextPageValsJSON() string {
	next := dt.Page + 1
	if dt.TotalPages > 0 && next > dt.TotalPages {
		next = dt.TotalPages
	}
	return safeJSONObject(map[string]string{
		dt.EffectivePageInput(): strconv.Itoa(next),
	})
}

// ParseSort parses a DataTable sort input value ("<column>:asc" or "<column>:desc")
// against an allowlist of sortable column keys, returning safe fallback defaults.
func ParseSort(raw, defaultCol, defaultDir string, allowedCols ...string) (col, dir string) {
	dir = "desc"
	if strings.EqualFold(strings.TrimSpace(defaultDir), "asc") {
		dir = "asc"
	}
	col = defaultCol

	allowed := make(map[string]struct{}, len(allowedCols))
	for _, c := range allowedCols {
		allowed[c] = struct{}{}
	}

	raw = strings.TrimSpace(raw)
	if raw == "" {
		return col, dir
	}
	k, d, hasSep := strings.Cut(raw, ":")
	k = strings.TrimSpace(k)
	if len(allowed) == 0 {
		if k != "" {
			col = k
		}
	} else if _, ok := allowed[k]; ok {
		col = k
	}
	if hasSep {
		switch strings.ToLower(strings.TrimSpace(d)) {
		case "asc":
			dir = "asc"
		case "desc":
			dir = "desc"
		}
	}
	return col, dir
}

func renderPartial(name string, data any) (template.HTML, error) {
	var buf bytes.Buffer
	if err := parsedPartials.ExecuteTemplate(&buf, name, data); err != nil {
		return "", fmt.Errorf("ui: render %s: %w", name, err)
	}
	// #nosec G203 -- output is rendered exclusively through Go html/template with contextual auto-escaping.
	return template.HTML(buf.String()), nil
}

// RenderBadge renders a standalone auto-escaped Badge fragment.
func RenderBadge(b Badge) (template.HTML, error) { return renderPartial("ui_badge", b) }

// RenderKPIStrip renders a standalone auto-escaped KPIStrip fragment.
func RenderKPIStrip(k KPIStrip) (template.HTML, error) { return renderPartial("ui_kpi_strip", k) }

// RenderSlider renders a standalone auto-escaped Slider fragment.
func RenderSlider(s Slider) (template.HTML, error) { return renderPartial("ui_slider", s) }

// RenderSelect renders a standalone auto-escaped SelectControl fragment.
func RenderSelect(s SelectControl) (template.HTML, error) { return renderPartial("ui_select", s) }

// RenderFilterBar renders a standalone auto-escaped FilterBar fragment.
func RenderFilterBar(f FilterBar) (template.HTML, error) { return renderPartial("ui_filter_bar", f) }

// RenderDataTable renders a standalone auto-escaped DataTable fragment.
func RenderDataTable(dt DataTable) (template.HTML, error) { return renderPartial("ui_data_table", dt) }
