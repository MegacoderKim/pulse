# Bridging Client-Side JS Widgets (JS Islands)

Most Pulse interfaces need zero custom JavaScript — Go's server-rendered HTML, SVG charts (`charts/`), and HTMX `hx-swap-oob` handle dashboards, tables, forms, and workflows directly.

When a page genuinely needs a rich interactive browser widget — such as a pan/zoom **Leaflet** map, a **CodeMirror** SQL editor, or a custom canvas visualizer — Pulse's **JS-Island OOB Bridge** lets you wire it cleanly to your Go reactive DAG **without a JS bundler, without recreating the widget DOM on every update, and without relaxing nonce CSP for scripts**.

---

## The 4 Rules of JS Islands in Pulse

1. **Keep the widget's DOM container outside OOB targets:** Render `<div id="map-canvas"></div>` once on initial page load and never target it with `hx-swap-oob`.
2. **Stream state through a hidden OOB JSON carrier:** Register a reactive output using `htmx.NewIslandView("", payload)` + `ui_island_payload` (or `htmx.IslandPayload`) that swaps a hidden `<div id="map_payload" hidden>` element.
3. **Mount once with `window.PulseIsland.mount(...)`:** Embedded in `/_pulse/assets/pulse.js`, `PulseIsland.mount` parses the initial JSON payload, re-fires automatically on every `htmx:oobAfterSwap`, optionally reacts to Light/Dark theme toggles, and provides `ctx.postInput` / `ctx.postAction` helpers to push user clicks back into Pulse.
4. **Vendor JS/CSS in your binary and keep `script-src` strict:** Embed third-party widget files via `//go:embed assets/*` rather than relying on external script CDNs, keeping `script-src 'self' 'nonce-{NONCE}'` locked down and widening only `img-src` / `connect-src` if the widget fetches external tiles or media.

---

## Complete Example: Reactive Leaflet Map Island

### 1. Go Reactive Output (`htmx.NewIslandView` + `ui.WithTemplates`)

```go
// Keep strict nonce-based script-src while allowing OpenStreetMap tiles in img-src.
headersCfg := security.DefaultHeadersConfig()
headersCfg.CustomCSP = "default-src 'self'; script-src 'self' 'nonce-{NONCE}'; style-src 'self' 'unsafe-inline'; img-src 'self' data: https://tile.openstreetmap.org; font-src 'self'; connect-src 'self'; object-src 'none'; base-uri 'self'; form-action 'self'; frame-ancestors 'none'"

renderer, err := render.NewTemplateRenderer(render.Config{
    FS: ui.WithTemplates(templatesSubFS),
})

// Stream updated markers into #map_payload without touching #map-canvas.
rt.Output("map_payload", "ui_island_payload", func(r *reactive.ReadCtx) (any, error) {
    sc, err := scenario.Get(r)
    if err != nil {
        return nil, err
    }
    return htmx.NewIslandView("", map[string]any{
        "region":   sc.Region,
        "selected": selectedSig.Get(r),
        "markers":  sc.Markers,
    })
}, app.WithDeps("scenario"), app.WithInputDeps(selectedIn))
```

*(If you don't merge `ui.WithTemplates`, call `htmx.IslandPayload("", payload)` to return an auto-escaped `template.HTML` carrier or `htmx.WrapIslandOOB("map_payload", "", payload)` from a custom HTTP handler.)*

### 2. Page Template (`pages/index.tmpl`)

```html
{{define "head_extra"}}
<link rel="stylesheet" href="{{.BasePath}}/assets/leaflet.css">
<script src="{{.BasePath}}/assets/leaflet.js"></script>
{{end}}

{{define "content"}}
<!-- Stable container: never overwritten by HTMX OOB swaps -->
<div id="map-canvas" style="height: 420px;"></div>

<!-- Hidden OOB JSON carrier updated by Pulse on reactive changes -->
<div id="map_payload" hidden>{{template "ui_island_payload" .Outputs.map_payload}}</div>
{{end}}

{{define "scripts_extra"}}
<script nonce="{{.CSPNonce}}">
(function () {
  var basePath = {{.BasePath}};
  var map = L.map("map-canvas").setView([20, 12], 2);
  L.tileLayer("https://tile.openstreetmap.org/{z}/{x}/{y}.png", {
    attribution: "&copy; OpenStreetMap contributors"
  }).addTo(map);
  var layer = L.layerGroup().addTo(map);

  window.PulseIsland.mount("map_payload", function (data, ctx) {
    layer.clearLayers();
    (data.markers || []).forEach(function (m) {
      L.circleMarker([m.lat, m.lng], { radius: m.radius })
        .on("click", function () {
          // Send clicks back into Pulse's reactive graph for selective OOB drill-down
          ctx.postInput(basePath, "selected_market", m.id);
        })
        .addTo(layer);
    });
  }, { watchTheme: true });
})();
</script>
{{end}}
```

---

## `window.PulseIsland.mount` Reference

```js
var destroy = window.PulseIsland.mount(payloadID, function (data, ctx) {
  // data: parsed JSON object from the server
  // ctx.reason: "init" | "oob" | "theme"
  // ctx.isDark: boolean reflecting html[data-theme="dark"]
  // ctx.postInput(basePath, inputName, value)
  // ctx.postAction(basePath, actionName, { key: "val" })
}, {
  attr: "data-pulse-island", // optional custom data-* attribute
  watchTheme: true           // re-invoke callback when Light/Dark mode toggles
});
```

---

## Live Reference Implementation

Explore the complete working implementation in [`examples/regional-revenue-map`](https://github.com/MegacoderKim/pulse/tree/main/examples/regional-revenue-map) or try it live at **[https://pulse-gallery.fly.dev/demos/regional-revenue-map/](https://pulse-gallery.fly.dev/demos/regional-revenue-map/)**.
