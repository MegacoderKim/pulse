package main

import (
	"context"
	"encoding/csv"
	"fmt"
	"io"
	"sort"
	"strconv"
	"strings"
	"sync"
)

// SaleRow represents one normalized record in the CSV explorer.
type SaleRow struct {
	Date     string
	Region   string
	Category string
	Product  string
	Amount   float64
	Units    int
}

// CategoryBar holds aggregated revenue share for server-rendered bars.
type CategoryBar struct {
	Category string
	Revenue  float64
	SharePct float64
}

// ExplorerView is the computed view model rendered across KPI, chart, and table outputs.
type ExplorerView struct {
	RowCount     int
	TotalRows    int
	TotalRevenue float64
	TotalUnits   int
	AvgOrder     float64
	Categories   []string
	Bars         []CategoryBar
	Rows         []SaleRow
}

const defaultSampleCSV = `date,region,category,product,amount,units
2026-01-05,East Africa,Cloud,Pulse Pro Seat,12400,25
2026-01-12,Europe,Analytics,Telemetry Add-on,8900,14
2026-01-19,North America,Cloud,Enterprise Cluster,34200,10
2026-02-02,East Africa,Support,Dedicated SLA,6500,5
2026-02-14,Asia Pacific,Cloud,Pulse Pro Seat,19800,40
2026-02-22,Europe,Security,Audit Vault,15400,12
2026-03-04,North America,Analytics,Telemetry Add-on,21600,34
2026-03-11,East Africa,Security,Audit Vault,11200,9
2026-03-18,Asia Pacific,Support,Dedicated SLA,9400,8
2026-03-27,Europe,Cloud,Enterprise Cluster,29500,8
2026-04-03,North America,Security,Audit Vault,18700,15
2026-04-15,East Africa,Analytics,Telemetry Add-on,14100,22
`

// DatasetStore holds per-session uploaded CSV datasets safely.
type DatasetStore struct {
	mu   sync.RWMutex
	rows map[string][]SaleRow
}

func NewDatasetStore() *DatasetStore {
	return &DatasetStore{rows: make(map[string][]SaleRow)}
}

func (s *DatasetStore) Get(sid string) []SaleRow {
	s.mu.RLock()
	list, ok := s.rows[sid]
	s.mu.RUnlock()
	if ok {
		return list
	}
	parsed, _ := ParseSalesCSV(strings.NewReader(defaultSampleCSV))
	return parsed
}

func (s *DatasetStore) Set(sid string, rows []SaleRow) {
	s.mu.Lock()
	s.rows[sid] = rows
	s.mu.Unlock()
}

// ParseSalesCSV parses a flexible CSV stream with headers
// (date, region, category, product, amount, units).
func ParseSalesCSV(r io.Reader) ([]SaleRow, error) {
	cr := csv.NewReader(r)
	cr.TrimLeadingSpace = true
	records, err := cr.ReadAll()
	if err != nil {
		return nil, fmt.Errorf("invalid CSV: %w", err)
	}
	if len(records) < 2 {
		return nil, fmt.Errorf("CSV must include a header row and at least one data row")
	}

	var rows []SaleRow
	for i := 1; i < len(records); i++ {
		rec := records[i]
		if len(rec) < 6 {
			continue
		}
		amt, err := strconv.ParseFloat(strings.TrimSpace(rec[4]), 64)
		if err != nil {
			continue
		}
		units, err := strconv.Atoi(strings.TrimSpace(rec[5]))
		if err != nil {
			units = 1
		}
		rows = append(rows, SaleRow{
			Date:     strings.TrimSpace(rec[0]),
			Region:   strings.TrimSpace(rec[1]),
			Category: strings.TrimSpace(rec[2]),
			Product:  strings.TrimSpace(rec[3]),
			Amount:   amt,
			Units:    units,
		})
	}
	if len(rows) == 0 {
		return nil, fmt.Errorf("no valid numeric rows found (expected columns: date,region,category,product,amount,units)")
	}
	return rows, nil
}

// QueryDataset filters, sorts, and aggregates rows purely in Go.
func QueryDataset(_ context.Context, all []SaleRow, query, category string, minAmount float64, sortBy string) ExplorerView {
	q := strings.ToLower(strings.TrimSpace(query))
	catSet := make(map[string]struct{})
	for _, r := range all {
		if r.Category != "" {
			catSet[r.Category] = struct{}{}
		}
	}
	cats := make([]string, 0, len(catSet))
	for c := range catSet {
		cats = append(cats, c)
	}
	sort.Strings(cats)

	var filtered []SaleRow
	byCat := make(map[string]float64)
	totalRev := 0.0
	totalUnits := 0

	for _, r := range all {
		if category != "" && category != "all" && !strings.EqualFold(r.Category, category) {
			continue
		}
		if r.Amount < minAmount {
			continue
		}
		if q != "" {
			hay := strings.ToLower(r.Date + " " + r.Region + " " + r.Category + " " + r.Product)
			if !strings.Contains(hay, q) {
				continue
			}
		}
		filtered = append(filtered, r)
		totalRev += r.Amount
		totalUnits += r.Units
		byCat[r.Category] += r.Amount
	}

	switch sortBy {
	case "amount_asc":
		sort.Slice(filtered, func(i, j int) bool { return filtered[i].Amount < filtered[j].Amount })
	case "date_desc":
		sort.Slice(filtered, func(i, j int) bool { return filtered[i].Date > filtered[j].Date })
	default:
		sort.Slice(filtered, func(i, j int) bool { return filtered[i].Amount > filtered[j].Amount })
	}

	bars := make([]CategoryBar, 0, len(byCat))
	for cat, rev := range byCat {
		share := 0.0
		if totalRev > 0 {
			share = (rev / totalRev) * 100.0
		}
		bars = append(bars, CategoryBar{Category: cat, Revenue: rev, SharePct: share})
	}
	sort.Slice(bars, func(i, j int) bool { return bars[i].Revenue > bars[j].Revenue })

	avg := 0.0
	if len(filtered) > 0 {
		avg = totalRev / float64(len(filtered))
	}

	return ExplorerView{
		RowCount:     len(filtered),
		TotalRows:    len(all),
		TotalRevenue: totalRev,
		TotalUnits:   totalUnits,
		AvgOrder:     avg,
		Categories:   cats,
		Bars:         bars,
		Rows:         filtered,
	}
}
