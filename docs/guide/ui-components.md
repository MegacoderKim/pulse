# Composable HTML-First UI Partials (`ui/`)

Pulse keeps your application **100% HTML-first** — you always own your templates and CSS. To eliminate repetitive Bulma + HTMX wiring when building internal dashboards, ops consoles, and data portals, the optional **`github.com/MegacoderKim/pulse/ui`** package ships inspectable, dark-mode-ready `html/template` partials and typed Go view models with zero external dependencies.

---

## Two Ways to Use `ui/`

### 1. Merge Embedded Partials Into `render.TemplateRenderer`

Wrap your template filesystem with `ui.WithTemplates(sub)` — your own files always take precedence, so you can override any partial whenever you need bespoke markup:

```go
sub, _ := fs.Sub(embeddedTemplates, "templates")
renderer, err := render.NewTemplateRenderer(render.Config{
    FS: ui.WithTemplates(sub),
})
```

Then register Pulse outputs pointing straight at `ui_kpi_strip` or `ui_data_table`:

```go
rt.Output("kpis", "ui_kpi_strip", func(r *reactive.ReadCtx) (any, error) {
    return ui.KPIStrip{
        Items: []ui.KPI{
            {Label: "Projected ARR", Value: "$18.4M", Subtext: "+28% YoY", Tone: "positive"},
            {Label: "Active Accounts", Value: "412", Tone: "accent"},
        },
    }, nil
})
```

And mount them inside `pages/index.tmpl`:

```html
<div id="kpis" class="mb-4">{{template "ui_kpi_strip" .Outputs.kpis}}</div>
<div id="accounts">{{template "ui_data_table" .Outputs.accounts}}</div>
```

### 2. Render Direct `template.HTML` Helpers From Go

Just like `charts.Donut(...)`, every component also exposes a direct Go render helper (`ui.RenderKPIStrip`, `ui.RenderSlider`, `ui.RenderSelect`, `ui.RenderFilterBar`, `ui.RenderDataTable`, `ui.RenderBadge`) returning auto-escaped `template.HTML`.

---

## Included Components

| Partial Name | Go Type & Helper | Purpose |
|---|---|---|
| `ui_kpi_strip` | `ui.KPIStrip` / `ui.RenderKPIStrip` | Responsive `.pulse-kpi-grid` metric cards with allowlisted `Tone` (`accent`, `positive`, `warning`, `danger`) |
| `ui_slider` | `ui.Slider` / `ui.RenderSlider` | Debounced range slider wired to `POST /_pulse/input/{Name}` with optional inline `#error-{Name}` slot |
| `ui_select` | `ui.SelectControl` / `ui.RenderSelect` | Dropdown control wired to `POST /_pulse/input/{Name}` on `change` |
| `ui_filter_bar` | `ui.FilterBar` / `ui.RenderFilterBar` | Horizontal search + dropdown filters + HTMX action / safe link buttons |
| `ui_data_table` | `ui.DataTable` / `ui.RenderDataTable` | Server-driven sortable headers (`ui.ParseSort`), clickable rows, status badges, row action buttons, pagination, and safe CSV export links |
| `ui_badge` | `ui.Badge` / `ui.RenderBadge` | Theme-aware Light/Dark status pill |

---

## Security & CSP Guarantees

- **Strict auto-escaping:** Every label, value, cell, and JSON `hx-vals` attribute passes through Go's `html/template`.
- **Zero inline JS handlers:** No `onclick`, `onchange`, or `oninput` attributes are emitted.
- **Safe URL & CSS allowlists:** `ExportURL` and `ActionButton.Href` validate with `htmx.IsSafeRedirectURL` (blocking `javascript:` and `//evil.com`), and CSS tones map strictly through allowlists.
- **Safe sort parsing:** `ui.ParseSort(raw, defaultCol, defaultDir, allowedCols...)` validates sort keys against an explicit allowlist before applying ordering or SQL queries.
