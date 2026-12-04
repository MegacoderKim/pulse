package demo

import (
	"embed"
	"fmt"
	"io/fs"

	"github.com/MegacoderKim/pulse/app"
	"github.com/MegacoderKim/pulse/examples/internal/demokit"
	"github.com/MegacoderKim/pulse/reactive"
	"github.com/MegacoderKim/pulse/render"
)

//go:embed templates/*
var embeddedTemplates embed.FS

var (
	InputSearch    = app.StringInput("search", "Search", "", nil)
	InputCategory  = app.SelectInput("category", "Category", "all", []string{"all", "Cloud", "Analytics", "Security", "Support"})
	InputMinAmount = app.FloatInput("min_amount", "Min Deal Size ($)", 0, app.FloatRange(0, 50000), app.FloatStep(1000))
	InputSortBy    = app.SelectInput("sort_by", "Sort Order", "amount_desc", []string{"amount_desc", "amount_asc", "date_desc"})
)

// Demo returns the gallery metadata and constructor for CSV Data Explorer.
func Demo() demokit.Demo {
	return demokit.Demo{
		Slug:        "csv-explorer",
		Title:       "CSV Data Explorer",
		Category:    demokit.CategoryAnalytics,
		Tagline:     "Multipart .csv upload Action with instant search, category, threshold, and sort filtering.",
		Description: "Upload a custom CSV dataset (bounded with MaxBodyBytes) or explore built-in revenue data with instant search, category filters, minimum deal threshold sliders, KPI cards, and shareable URL bookmarks.",
		DefaultPort: 8082,
		Badges:      []string{"Multipart Upload", "MaxBodyBytes", "Instant Filter", "BookmarkURL"},
		SourcePath:  "examples/csv-explorer",
		Build:       Build,
	}
}

type CSVExplorerModule struct {
	datasets *DatasetStore
}

func (m *CSVExplorerModule) Name() string { return "csv-explorer" }

func (m *CSVExplorerModule) Mount(a *app.App) error {
	a.RegisterInputs(InputSearch, InputCategory, InputMinAmount, InputSortBy)

	a.OnSession(func(rt *app.Runtime) {
		search := app.Bind(rt, InputSearch)
		cat := app.Bind(rt, InputCategory)
		minAmt := app.Bind(rt, InputMinAmount)
		sortBy := app.Bind(rt, InputSortBy)

		view := reactive.NewComputed(rt.Graph, "filtered_dataset", func(r *reactive.ReadCtx) (ExplorerView, error) {
			rows := m.datasets.Get(rt.SessionID)
			return QueryDataset(r, rows, search.Get(r), cat.Get(r), minAmt.Get(r), sortBy.Get(r)), nil
		})

		rt.Output("val_min_amount", "val_badge", func(r *reactive.ReadCtx) (any, error) {
			return fmt.Sprintf("$%.0f", minAmt.Get(r)), nil
		})
		rt.Output("csv_kpis", "csv_kpis", func(r *reactive.ReadCtx) (any, error) {
			return view.Get(r)
		})
		rt.Output("csv_bars", "csv_bars", func(r *reactive.ReadCtx) (any, error) {
			return view.Get(r)
		})
		rt.Output("csv_table", "csv_table", func(r *reactive.ReadCtx) (any, error) {
			return view.Get(r)
		})
	})

	a.RegisterAction(app.ActionDef{
		Name:         "upload_csv",
		Description:  "Parse an uploaded CSV file into this session's dataset and refresh all views",
		MaxBodyBytes: 2 << 20,
		Handler: func(ac *app.ActionContext) error {
			if err := ac.Request.ParseMultipartForm(2 << 20); err != nil {
				return fmt.Errorf("failed parsing upload: %w", err)
			}
			file, header, err := ac.Request.FormFile("csv_file")
			if err != nil {
				return fmt.Errorf("select a .csv file to upload")
			}
			defer file.Close()

			rows, err := ParseSalesCSV(file)
			if err != nil {
				return err
			}
			m.datasets.Set(ac.Runtime.SessionID, rows)
			ac.RefreshAll()
			ac.Toast("is-success", fmt.Sprintf("Loaded %d rows from %s", len(rows), header.Filename))
			return nil
		},
	})

	return nil
}

// BuildApp constructs the CSV Data Explorer Pulse application.
func BuildApp(opts demokit.Options) (*app.App, error) {
	sub, err := fs.Sub(embeddedTemplates, "templates")
	if err != nil {
		return nil, err
	}
	renderer, err := render.NewTemplateRenderer(render.Config{FS: sub, Reload: opts.DevMode})
	if err != nil {
		return nil, err
	}

	basePath := demokit.NormalizeBasePath(opts.BasePath)
	a := app.New(app.Config{
		Name:           "Pulse — CSV Data Explorer",
		Version:        "0.5.0",
		Description:    "Upload a CSV file or explore the sample revenue dataset with instant reactive search, filtering, sorting, and category bars.",
		BasePath:       basePath,
		Renderer:       renderer,
		CookieCodec:    demokit.CookieCodec("csv-explorer", basePath),
		DevMode:        opts.DevMode,
		EnableManifest: true,
		BookmarkURL:    true,
	})
	if err := a.Mount(&CSVExplorerModule{datasets: NewDatasetStore()}); err != nil {
		return nil, err
	}
	return a, nil
}

// Build returns a demokit.Instance for Gallery Hub mounting.
func Build(opts demokit.Options) (*demokit.Instance, error) {
	a, err := BuildApp(opts)
	if err != nil {
		return nil, err
	}
	return &demokit.Instance{App: a}, nil
}
