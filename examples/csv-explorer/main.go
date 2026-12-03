package main

import (
	"context"
	"embed"
	"flag"
	"fmt"
	"io/fs"
	"log/slog"
	"os"

	"github.com/MegacoderKim/pulse/app"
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

	// Multipart CSV file upload Action (hard 2 MiB MaxBytesReader body cap).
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

func buildApp(devMode bool) (*app.App, error) {
	sub, err := fs.Sub(embeddedTemplates, "templates")
	if err != nil {
		return nil, err
	}
	renderer, err := render.NewTemplateRenderer(render.Config{FS: sub, Reload: devMode})
	if err != nil {
		return nil, err
	}

	a := app.New(app.Config{
		Name:           "Pulse — CSV Data Explorer",
		Version:        "0.2.0",
		Description:    "Upload a CSV file or explore the sample revenue dataset with instant reactive search, filtering, sorting, and category bars.",
		Renderer:       renderer,
		DevMode:        devMode,
		EnableManifest: true,
		BookmarkURL:    true,
	})
	if err := a.Mount(&CSVExplorerModule{datasets: NewDatasetStore()}); err != nil {
		return nil, err
	}
	return a, nil
}

func main() {
	addr := flag.String("addr", ":8082", "HTTP listen address")
	dev := flag.Bool("dev", os.Getenv("PULSE_DEV") == "1", "Enable dev mode")
	flag.Parse()

	a, err := buildApp(*dev)
	if err != nil {
		slog.Error("init failed", "err", err)
		os.Exit(1)
	}
	if err := a.ListenAndServe(context.Background(), *addr); err != nil {
		slog.Error("server error", "err", err)
		os.Exit(1)
	}
}
