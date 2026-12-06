package ui_test

import (
	"context"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/MegacoderKim/pulse/app"
	"github.com/MegacoderKim/pulse/reactive"
	"github.com/MegacoderKim/pulse/render"
	"github.com/MegacoderKim/pulse/ui"
)

func TestRenderDirectComponentsAndSecurity(t *testing.T) {
	// 1. KPIStrip with tone allowlisting and XSS escaping.
	kpiHTML, err := ui.RenderKPIStrip(ui.KPIStrip{
		Items: []ui.KPI{
			{Label: "ARR", Value: "$12.4M", Subtext: "+24% YoY", Tone: "positive"},
			{Label: "<script>alert(1)</script>", Value: "42", Tone: "bogus\" onclick=\"x"},
		},
	})
	if err != nil {
		t.Fatalf("RenderKPIStrip: %v", err)
	}
	ks := string(kpiHTML)
	if !strings.Contains(ks, "pulse-kpi-positive") || !strings.Contains(ks, "$12.4M") {
		t.Fatalf("expected positive KPI in output:\n%s", ks)
	}
	if strings.Contains(ks, "<script>") || strings.Contains(ks, "onclick=") {
		t.Fatalf("expected escaped script and rejected bogus tone:\n%s", ks)
	}

	// 2. Slider & SelectControl.
	sliderHTML, err := ui.RenderSlider(ui.Slider{
		Name:         "growth",
		Label:        "Growth Rate",
		Value:        "8.5",
		DisplayValue: "+8.5%",
		Min:          "0",
		Max:          "30",
		Step:         "0.5",
		BasePath:     "/ops",
		ShowError:    true,
	})
	if err != nil {
		t.Fatalf("RenderSlider: %v", err)
	}
	if !strings.Contains(string(sliderHTML), `hx-post="/ops/_pulse/input/growth"`) ||
		!strings.Contains(string(sliderHTML), `id="error-growth"`) {
		t.Fatalf("unexpected slider HTML:\n%s", sliderHTML)
	}

	selHTML, err := ui.RenderSelect(ui.SelectControl{
		Name:  "region",
		Label: "Region",
		Value: "EMEA",
		Options: []ui.SelectOption{
			{Value: "all", Label: "All"},
			{Value: "EMEA", Label: "EMEA"},
		},
	})
	if err != nil {
		t.Fatalf("RenderSelect: %v", err)
	}
	if !strings.Contains(string(selHTML), `value="EMEA" selected`) {
		t.Fatalf("expected EMEA selected:\n%s", selHTML)
	}

	// 3. FilterBar with safe vs unsafe action href.
	fbHTML, err := ui.RenderFilterBar(ui.FilterBar{
		SearchName:  "q",
		SearchValue: "checkout",
		BasePath:    "/console",
		Selects: []ui.SelectControl{
			{Name: "status", Label: "Status", Value: "open", Options: []ui.SelectOption{{Value: "open", Label: "Open"}}},
		},
		Actions: []ui.ActionButton{
			{Label: "Refresh", Action: "refresh_data", Tone: "info", BasePath: "/console"},
			{Label: "EvilLink", Href: "javascript:alert(1)"},
		},
	})
	if err != nil {
		t.Fatalf("RenderFilterBar: %v", err)
	}
	fbs := string(fbHTML)
	if !strings.Contains(fbs, `hx-post="/console/_pulse/action/refresh_data"`) {
		t.Fatalf("expected action button in FilterBar:\n%s", fbs)
	}
	if strings.Contains(fbs, "javascript:") || strings.Contains(fbs, "EvilLink") {
		t.Fatalf("unsafe javascript: href must not render:\n%s", fbs)
	}

	// 4. DataTable with sorting, pagination, row click, badges, safe export, and blocked unsafe export.
	dtHTML, err := ui.RenderDataTable(ui.DataTable{
		Title:      "Active Incidents",
		Subtitle:   "Sorted live in Go",
		SortBy:     "arr",
		SortDir:    "desc",
		Page:       2,
		TotalPages: 4,
		TotalRows:  38,
		ExportURL:  "/export.csv",
		BasePath:   "/ops",
		Columns: []ui.Column{
			{Key: "name", Label: "Account", Sortable: true},
			{Key: "status", Label: "Status"},
			{Key: "arr", Label: "ARR", Align: "right", Sortable: true},
			{Key: "action", Label: "Action", Align: "right"},
		},
		Rows: []ui.Row{
			{
				ID:          "acct-1",
				SelectInput: "selected_id",
				SelectValue: "acct-1",
				Cells: []ui.Cell{
					{Text: "Acme Corp", Subtext: "Enterprise", Bold: true},
					{Text: "Healthy", BadgeTone: "success"},
					{Text: "$1.4M", Align: "right"},
					{Align: "right", Action: &ui.ActionButton{
						Label:    "Ack",
						Action:   "ack_item",
						Values:   map[string]string{"id": "acct-1"},
						Tone:     "primary-light",
						BasePath: "/ops",
					}},
				},
			},
		},
	})
	if err != nil {
		t.Fatalf("RenderDataTable: %v", err)
	}
	dts := string(dtHTML)
	for _, want := range []string{
		`Active Incidents`,
		`38 rows`,
		`href="/export.csv"`,
		`hx-post="/ops/_pulse/input/sort"`,
		`arr:asc`, // toggling desc -> asc
		`hx-post="/ops/_pulse/input/selected_id"`,
		`hx-post="/ops/_pulse/action/ack_item"`,
		`tag is-success is-light`,
		`Page <strong>2</strong> of <strong>4</strong>`,
		`hx-post="/ops/_pulse/input/page"`,
	} {
		if !strings.Contains(dts, want) {
			t.Fatalf("DataTable missing %q:\n%s", want, dts)
		}
	}
	if strings.Contains(dts, "onclick=") || strings.Contains(dts, "onchange=") {
		t.Fatalf("DataTable must not emit inline JS handlers")
	}

	// Unsafe ExportURL is suppressed cleanly.
	unsafeDT, err := ui.RenderDataTable(ui.DataTable{
		ExportURL: "//evil.example/steal.csv",
	})
	if err != nil {
		t.Fatalf("RenderDataTable empty: %v", err)
	}
	if strings.Contains(string(unsafeDT), "evil.example") || !strings.Contains(string(unsafeDT), "No records match") {
		t.Fatalf("expected unsafe ExportURL suppressed and default empty text:\n%s", unsafeDT)
	}

	// 5. Standalone Badge.
	badgeHTML, err := ui.RenderBadge(ui.Badge{Text: "SEV-1", Tone: "danger"})
	if err != nil {
		t.Fatalf("RenderBadge: %v", err)
	}
	if string(badgeHTML) != `<span class="tag is-danger is-light">SEV-1</span>` {
		t.Fatalf("unexpected badge HTML: %q", badgeHTML)
	}
}

func TestWithTemplatesIntegratesWithRendererAndAppTestSession(t *testing.T) {
	appFS := fstest.MapFS{
		"base.tmpl": {Data: []byte(`{{define "base"}}<html><body>{{template "content" .}}</body></html>{{end}}`)},
		"pages/index.tmpl": {Data: []byte(`{{define "content"}}
<div id="kpis">{{template "ui_kpi_strip" .Outputs.kpis}}</div>
<div id="table">{{template "ui_data_table" .Outputs.table}}</div>
{{end}}`)},
	}

	renderer, err := render.NewTemplateRenderer(render.Config{
		FS: ui.WithTemplates(appFS),
	})
	if err != nil {
		t.Fatalf("NewTemplateRenderer with ui.WithTemplates failed: %v", err)
	}

	a := app.New(app.Config{Name: "UI Demo", Renderer: renderer})
	defer func() { _ = a.Close() }()

	sortIn := app.StringInput("sort", "Sort", "arr:desc", nil)
	a.RegisterInputs(sortIn)
	a.OnSession(func(rt *app.Runtime) {
		sortSig := app.Bind(rt, sortIn)
		rt.Output("kpis", "ui_kpi_strip", func(_ *reactive.ReadCtx) (any, error) {
			return ui.KPIStrip{Items: []ui.KPI{{Label: "Total", Value: "$9.0M", Tone: "accent"}}}, nil
		})
		rt.Output("table", "ui_data_table", func(r *reactive.ReadCtx) (any, error) {
			col, dir := ui.ParseSort(sortSig.Get(r), "arr", "desc", "name", "arr")
			return ui.DataTable{
				Title:   "Accounts",
				SortBy:  col,
				SortDir: dir,
				Columns: []ui.Column{{Key: "name", Label: "Name", Sortable: true}, {Key: "arr", Label: "ARR", Sortable: true}},
				Rows:    []ui.Row{{ID: "1", Cells: []ui.Cell{{Text: "Pulse Co"}, {Text: "$9.0M"}}}},
			}, nil
		})
	})

	ts, err := a.NewTestSession(context.Background())
	if err != nil {
		t.Fatalf("NewTestSession: %v", err)
	}
	res, err := ts.SetInput(context.Background(), "sort", "name:asc")
	if err != nil {
		t.Fatalf("SetInput sort: %v", err)
	}
	if !strings.Contains(res.Fragments["table"], "Name ↑") {
		t.Fatalf("expected sorted column indicator 'Name ↑', got:\n%s", res.Fragments["table"])
	}
}

func TestWithTemplatesAppOverridesBuiltInPartial(t *testing.T) {
	appFS := fstest.MapFS{
		"base.tmpl":                {Data: []byte(`{{define "base"}}{{template "content" .}}{{end}}`)},
		"partials/pulse_ui.tmpl":   {Data: []byte(`{{define "ui_badge"}}<em class="custom-badge">{{.Text}}</em>{{end}}`)},
		"pages/index.tmpl":         {Data: []byte(`{{define "content"}}{{template "ui_badge" .}}{{end}}`)},
	}
	renderer, err := render.NewTemplateRenderer(render.Config{
		FS: ui.WithTemplates(appFS),
	})
	if err != nil {
		t.Fatalf("NewTemplateRenderer override failed: %v", err)
	}
	out, err := renderer.RenderFragment(context.Background(), "ui_badge", ui.Badge{Text: "Custom"})
	if err != nil {
		t.Fatalf("RenderFragment: %v", err)
	}
	if string(out) != `<em class="custom-badge">Custom</em>` {
		t.Fatalf("expected app override to win, got %q", string(out))
	}
}

func TestParseSortAllowlist(t *testing.T) {
	col, dir := ui.ParseSort("revenue:asc", "created", "desc", "name", "revenue")
	if col != "revenue" || dir != "asc" {
		t.Fatalf("expected revenue/asc, got %s/%s", col, dir)
	}
	col, dir = ui.ParseSort("evil;DROP:sideways", "created", "desc", "name", "revenue")
	if col != "created" || dir != "desc" {
		t.Fatalf("expected fallback created/desc, got %s/%s", col, dir)
	}
}
