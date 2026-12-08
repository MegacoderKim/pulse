// Package demo implements the Inventory & Printable Invoice Portal showcasing
// SKU stock CRUD with low-stock threshold alerts, a reactive line-item invoice
// builder with tax/discount sliders, print-ready HTML invoice generation, and
// CSV inventory export.
package demo

import (
	"bytes"
	"embed"
	"encoding/csv"
	"fmt"
	"html"
	"io/fs"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/MegacoderKim/pulse/app"
	"github.com/MegacoderKim/pulse/examples/internal/demokit"
	"github.com/MegacoderKim/pulse/reactive"
)

//go:embed templates/*
var embeddedTemplates embed.FS

// Demo returns the gallery metadata and constructor for Inventory & Invoicing.
func Demo() demokit.Demo {
	return demokit.Demo{
		Slug:        "inventory-invoicing",
		Title:       "Inventory & Invoice Portal",
		Category:    demokit.CategoryBusiness,
		Tagline:     "Stock CRUD with low-stock alerts, reactive invoice builder, printable HTML invoice, and CSV export.",
		Description: "Manage product inventory with live low-stock alerts, assemble multi-line customer invoices with reactive tax and discount calculations, open a print-ready HTML invoice document, or download inventory as CSV.",
		DefaultPort: 8123,
		Badges:      []string{"Inventory CRUD", "Invoice Builder", "Print HTML", "CSV Export"},
		SourcePath:  "examples/inventory-invoicing",
		Build:       Build,
	}
}

type skuItem struct {
	SKU       string
	Name      string
	UnitPrice float64
	Stock     int
	ReorderAt int
}

type invoiceLine struct {
	SKU       string
	Name      string
	Qty       int
	UnitPrice float64
	LineTotal float64
}

type inventoryState struct {
	mu    sync.RWMutex
	skus  []*skuItem
	draft map[string]int // sku -> qty
}

func newInventoryState() *inventoryState {
	return &inventoryState{
		skus: []*skuItem{
			{SKU: "HW-EDGE-01", Name: "ARM64 Edge Gateway", UnitPrice: 249.00, Stock: 14, ReorderAt: 5},
			{SKU: "HW-SENS-09", Name: "Industrial Temp Probe", UnitPrice: 68.50, Stock: 3, ReorderAt: 6},
			{SKU: "SW-LIC-PRO", Name: "Fleet Telemetry Seat (Annual)", UnitPrice: 180.00, Stock: 42, ReorderAt: 10},
			{SKU: "ACC-POE-24", Name: "24-Port PoE+ Switch", UnitPrice: 315.00, Stock: 4, ReorderAt: 5},
		},
		draft: map[string]int{
			"HW-EDGE-01": 2,
			"SW-LIC-PRO": 4,
		},
	}
}

func (s *inventoryState) snapshot() (skus []skuItem, lines []invoiceLine, lowStock int) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	bySKU := make(map[string]skuItem, len(s.skus))
	for _, it := range s.skus {
		cp := *it
		skus = append(skus, cp)
		bySKU[cp.SKU] = cp
		if cp.Stock <= cp.ReorderAt {
			lowStock++
		}
	}
	for _, it := range s.skus {
		qty := s.draft[it.SKU]
		if qty > 0 {
			lines = append(lines, invoiceLine{
				SKU: it.SKU, Name: it.Name, Qty: qty, UnitPrice: it.UnitPrice,
				LineTotal: float64(qty) * it.UnitPrice,
			})
		}
	}
	return skus, lines, lowStock
}

func (s *inventoryState) adjustStock(sku string, delta int) (skuItem, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, it := range s.skus {
		if it.SKU == sku {
			it.Stock += delta
			if it.Stock < 0 {
				it.Stock = 0
			}
			return *it, true
		}
	}
	return skuItem{}, false
}

func (s *inventoryState) addToInvoice(sku string, delta int) (skuItem, int, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, it := range s.skus {
		if it.SKU == sku {
			next := s.draft[sku] + delta
			if next <= 0 {
				delete(s.draft, sku)
				next = 0
			} else {
				s.draft[sku] = next
			}
			return *it, next, true
		}
	}
	return skuItem{}, 0, false
}

func (s *inventoryState) addSKU(sku, name string, price float64, stock, reorder int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.skus = append(s.skus, &skuItem{SKU: sku, Name: name, UnitPrice: price, Stock: stock, ReorderAt: reorder})
}

// Build constructs the Inventory & Printable Invoice Portal Pulse application.
func Build(opts demokit.Options) (*demokit.Instance, error) {
	sub, err := fs.Sub(embeddedTemplates, "templates")
	if err != nil {
		return nil, err
	}
	renderer, err := demokit.NewRenderer(sub, opts.DevMode, nil)
	if err != nil {
		return nil, err
	}

	inv := newInventoryState()
	basePath := demokit.NormalizeBasePath(opts.BasePath)
	a := app.New(app.Config{
		Name:           "Inventory & Invoice Portal",
		Version:        "0.7.0",
		Description:    "Product stock CRUD, low-stock alerts, reactive invoice builder, printable HTML invoice, and CSV export.",
		BasePath:       basePath,
		Renderer:       renderer,
		CookieCodec:    demokit.CookieCodec("inventory-invoicing", basePath),
		DevMode:        opts.DevMode,
		EnableManifest: true,
		BookmarkURL:    true,
	})

	customerIn := app.StringInput("customer", "Bill-To Customer", "Meridian Manufacturing Ltd.", nil)
	taxIn := app.FloatInput("tax_pct", "Tax Rate (%)", 8.5, app.FloatRange(0, 25), app.FloatStep(0.5))
	discIn := app.IntInput("discount_pct", "Volume Discount (%)", 5, app.IntRange(0, 30))
	a.RegisterInputs(customerIn, taxIn, discIn)
	a.RegisterOutputs(
		app.OutputDef{ID: "catalog_panel", TargetID: "catalog_panel", Template: "catalog_panel"},
		app.OutputDef{ID: "invoice_panel", TargetID: "invoice_panel", Template: "invoice_panel", Deps: []string{"customer", "tax_pct", "discount_pct"}},
	)

	computeInvoice := func(customer string, taxPct float64, discPct int) map[string]any {
		_, lines, _ := inv.snapshot()
		subTotal := 0.0
		for _, l := range lines {
			subTotal += l.LineTotal
		}
		discount := subTotal * (float64(discPct) / 100.0)
		taxable := subTotal - discount
		tax := taxable * (taxPct / 100.0)
		grand := taxable + tax
		return map[string]any{
			"BasePath": basePath,
			"Customer": customer,
			"Lines":    lines,
			"Subtotal": subTotal,
			"DiscPct":  discPct,
			"Discount": discount,
			"TaxPct":   taxPct,
			"Tax":      tax,
			"Grand":    grand,
			"Date":     time.Now().UTC().Format("2006-01-02"),
		}
	}

	a.OnSession(func(rt *app.Runtime) {
		cust := app.Bind(rt, customerIn)
		tax := app.Bind(rt, taxIn)
		disc := app.Bind(rt, discIn)

		rt.Output("catalog_panel", "catalog_panel", func(_ *reactive.ReadCtx) (any, error) {
			skus, _, low := inv.snapshot()
			return map[string]any{
				"BasePath": basePath,
				"SKUs":     skus,
				"LowStock": low,
			}, nil
		})

		rt.Output("invoice_panel", "invoice_panel", func(r *reactive.ReadCtx) (any, error) {
			return computeInvoice(cust.Get(r), tax.Get(r), disc.Get(r)), nil
		}, app.WithInputDeps(customerIn, taxIn, discIn))
	})

	a.RegisterAction(app.ActionDef{
		Name:        "adjust_stock",
		Description: "Increment or decrement SKU stock quantity",
		Handler: func(ac *app.ActionContext) error {
			sku := ac.Params.Get("sku")
			delta, err := strconv.Atoi(ac.Params.Get("delta"))
			if err != nil {
				return fmt.Errorf("invalid stock delta")
			}
			it, ok := inv.adjustStock(sku, delta)
			if !ok {
				return fmt.Errorf("sku %s not found", sku)
			}
			ac.Refresh("catalog_panel")
			ac.Toast("is-info", fmt.Sprintf("Updated %s stock to %d units.", it.SKU, it.Stock))
			return nil
		},
	})

	a.RegisterAction(app.ActionDef{
		Name:        "invoice_qty",
		Description: "Add or remove SKU quantity on the active invoice draft",
		Handler: func(ac *app.ActionContext) error {
			sku := ac.Params.Get("sku")
			delta, err := strconv.Atoi(ac.Params.Get("delta"))
			if err != nil {
				return fmt.Errorf("invalid quantity delta")
			}
			it, qty, ok := inv.addToInvoice(sku, delta)
			if !ok {
				return fmt.Errorf("sku %s not found", sku)
			}
			ac.Refresh("invoice_panel")
			ac.Toast("is-success", fmt.Sprintf("Invoice line %s set to qty %d.", it.SKU, qty))
			return nil
		},
	})

	a.RegisterAction(app.ActionDef{
		Name:        "add_sku",
		Description: "Create a new product SKU in the inventory catalog",
		Handler: func(ac *app.ActionContext) error {
			sku := strings.ToUpper(strings.TrimSpace(ac.Params.Get("sku")))
			name := strings.TrimSpace(ac.Params.Get("name"))
			price, err := strconv.ParseFloat(strings.TrimSpace(ac.Params.Get("price")), 64)
			stock, err2 := strconv.Atoi(strings.TrimSpace(ac.Params.Get("stock")))
			if sku == "" || name == "" || err != nil || price <= 0 || err2 != nil || stock < 0 {
				return fmt.Errorf("valid SKU, name, positive price, and stock are required")
			}
			inv.addSKU(sku, name, price, stock, 5)
			ac.Refresh("catalog_panel")
			ac.Toast("is-success", fmt.Sprintf("Added SKU %s (%s, $%.2f).", sku, name, price))
			return nil
		},
	})

	// Print-ready standalone HTML invoice view (Ctrl/Cmd+P to save as PDF!).
	a.Handle("GET", "/invoice/print", "Render clean print/PDF-ready HTML invoice document", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		customer := q.Get("customer")
		if customer == "" {
			customer = "Meridian Manufacturing Ltd."
		}
		taxPct, _ := strconv.ParseFloat(q.Get("tax_pct"), 64)
		if q.Get("tax_pct") == "" {
			taxPct = 8.5
		}
		discPct, _ := strconv.Atoi(q.Get("discount_pct"))
		if q.Get("discount_pct") == "" {
			discPct = 5
		}
		d := computeInvoice(customer, taxPct, discPct)
		var sb strings.Builder
		sb.WriteString(`<!DOCTYPE html><html><head><meta charset="utf-8"><title>Invoice</title><style>body{font-family:system-ui,sans-serif;max-width:760px;margin:2rem auto;color:#0f172a}table{width:100%;border-collapse:collapse;margin:1.5rem 0}th,td{border-bottom:1px solid #e2e8f0;padding:0.6rem;text-align:left}.num{text-align:right}@media print{.noprint{display:none}}</style></head><body>`)
		fmt.Fprintf(&sb, `<div class="noprint" style="margin-bottom:1rem;"><a href="%s/">← Back to Portal</a> · Use browser Print → Save as PDF</div>`, html.EscapeString(basePath))
		fmt.Fprintf(&sb, `<h1>INVOICE</h1><p><strong>Bill To:</strong> %s<br><strong>Date:</strong> %s</p>`, html.EscapeString(d["Customer"].(string)), html.EscapeString(d["Date"].(string)))
		sb.WriteString(`<table><thead><tr><th>SKU</th><th>Item</th><th class="num">Qty</th><th class="num">Unit</th><th class="num">Total</th></tr></thead><tbody>`)
		for _, l := range d["Lines"].([]invoiceLine) {
			fmt.Fprintf(&sb, `<tr><td>%s</td><td>%s</td><td class="num">%d</td><td class="num">$%.2f</td><td class="num">$%.2f</td></tr>`,
				html.EscapeString(l.SKU), html.EscapeString(l.Name), l.Qty, l.UnitPrice, l.LineTotal)
		}
		sb.WriteString(`</tbody></table>`)
		fmt.Fprintf(&sb, `<p class="num">Subtotal: $%.2f<br>Discount (%d%%): -$%.2f<br>Tax (%.1f%%): $%.2f<br><strong>Grand Total: $%.2f</strong></p></body></html>`,
			d["Subtotal"].(float64), d["DiscPct"].(int), d["Discount"].(float64), d["TaxPct"].(float64), d["Tax"].(float64), d["Grand"].(float64))
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte(sb.String()))
	}))

	a.Handle("GET", "/inventory.csv", "Download current inventory catalog as CSV", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		skus, _, _ := inv.snapshot()
		var buf bytes.Buffer
		cw := csv.NewWriter(&buf)
		_ = cw.Write([]string{"SKU", "Name", "UnitPriceUSD", "Stock", "ReorderAt"})
		for _, s := range skus {
			_ = cw.Write([]string{s.SKU, s.Name, fmt.Sprintf("%.2f", s.UnitPrice), strconv.Itoa(s.Stock), strconv.Itoa(s.ReorderAt)})
		}
		cw.Flush()
		w.Header().Set("Content-Type", "text/csv; charset=utf-8")
		w.Header().Set("Content-Disposition", `attachment; filename="inventory.csv"`)
		_, _ = w.Write(buf.Bytes())
	}))

	return &demokit.Instance{App: a}, nil
}
