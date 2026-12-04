# HTMX & Templates (`htmx/` & `render/`)

Pulse adopts the practical Go + HTMX rendering boundary from [Alex Edwards' HTMX with Go](https://www.alexedwards.net/blog/how-i-use-htmx-with-go): **the application owns its HTML templates**, and Pulse handles reactive invalidation, fragment assembly, and HTMX protocol conventions.

## Conventional Template Tree

```text
templates/
├── base.tmpl               # Shared HTML shell (Bulma, Pulse CSS, HTMX 2.0)
├── layouts/                # Optional layout overrides (*.tmpl)
├── partials/               # Reusable named {{define "..."}} fragments
└── pages/
    └── index.tmpl          # Page templates cloned cleanly onto base + partials
```

Templates are embedded with `//go:embed templates/*` for single-binary builds and can switch to `os.DirFS("templates")` with `Reload: true` in `--dev` mode for instant template edits.

!!! tip "Buffered writes prevent broken 200 responses"
    `TemplateRenderer` always executes templates into an in-memory `bytes.Buffer` before writing HTTP headers. If a template errors mid-execution, Pulse returns a clean HTTP 500 instead of half-rendered HTML.

## How Reactive OOB Swaps Work

1. On initial `GET /`, your page renders stable target containers using the exact same partials:

   ```html
   <div id="kpi_cards">{{template "kpi_cards" .Outputs.kpi_cards}}</div>
   <div id="projection_chart">{{template "projection_chart" .Outputs.projection_chart}}</div>
   ```

2. Inputs post to Pulse's unified input route with `hx-swap="none"`:

   ```html
   <input type="range" name="growth_rate"
          hx-post="/_pulse/input/growth_rate"
          hx-trigger="input changed delay:120ms"
          hx-swap="none">
   <div id="error-growth_rate"></div>
   ```

3. Pulse validates the value, runs a reactive `Batch`, renders **only invalidated outputs**, and returns them as out-of-band swaps in one HTTP response:

   ```html
   <div id="error-growth_rate" hx-swap-oob="innerHTML"></div>
   <div id="kpi_cards" hx-swap-oob="innerHTML">...</div>
   <div id="projection_chart" hx-swap-oob="innerHTML">...</div>
   ```

## Validation Errors (HTTP 422)

When an input fails parsing or range validation:

- The session signal stays safely at its **last valid value**.
- For registered inputs, Pulse responds with HTTP `422 Unprocessable Entity` containing `<div id="error-{name}" hx-swap-oob="innerHTML"><p class="pulse-field-error">...</p></div>`.
- For unknown input names (e.g., a crafted `/_pulse/input/<unknown>` request) or malformed batch payloads, Pulse routes the HTTP `422` error to the fixed `<div id="pulse-global-error" hx-swap-oob="innerHTML">...</div>` container instead of reflecting unvalidated names into DOM `id` attributes.
- `htmx.WrapOOB` HTML-escapes attribute values (`id`, `hx-swap-oob`) and sanitizes HTML tag names before emitting fragments.
- Include the 4-line `htmx:beforeSwap` listener in `base.tmpl` so HTMX swaps 422 validation fragments seamlessly:

```js
document.addEventListener("htmx:beforeSwap", function(evt) {
  if (evt.detail.xhr.status === 422) {
    evt.detail.shouldSwap = true;
    evt.detail.isError = false;
  }
});
```

## Included `htmx` Helpers

- **Request inspection:** `IsHTMX`, `IsBoosted`, `CurrentURL`, `Target`, `TriggerID`, `TriggerName`.
- **Response headers:** `Redirect` (`HX-Redirect` + `204` for HTMX, `3xx` fallback otherwise), `Refresh`, `PushURL`, `ReplaceURL`, `Retarget`, `Reswap`, `Trigger`, `TriggerJSON`, `NoContent`, `WriteHTML`, `WriteValidationError`, `WrapOOB`.
