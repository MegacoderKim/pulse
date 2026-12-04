package demo

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/MegacoderKim/pulse/examples/internal/demokit"
)

func TestInventoryInvoicingMathPrintAndCSV(t *testing.T) {
	inst, err := Build(demokit.Options{BasePath: "/demos/inventory-invoicing", DevMode: true})
	if err != nil {
		t.Fatalf("Build failed: %v", err)
	}
	defer func() { _ = inst.Shutdown() }()

	// Reactive invoice tax & discount math.
	ts, err := inst.App.NewTestSession(context.Background())
	if err != nil {
		t.Fatalf("NewTestSession: %v", err)
	}
	res, err := ts.SetInputs(context.Background(), map[string]string{
		"customer":     "Cobalt Aero",
		"tax_pct":      "10",
		"discount_pct": "10",
	})
	if err != nil {
		t.Fatalf("SetInputs: %v", err)
	}
	if !strings.Contains(res.Fragments["invoice_panel"], "Cobalt Aero") {
		t.Fatalf("expected updated customer in invoice panel")
	}

	// Printable invoice + CSV download.
	h := demokit.MountHandler("/demos/inventory-invoicing", inst.HTTPHandler())
	pRec := httptest.NewRecorder()
	h.ServeHTTP(pRec, httptest.NewRequest(http.MethodGet, "/demos/inventory-invoicing/invoice/print?customer=Cobalt", nil))
	if pRec.Code != http.StatusOK || !strings.Contains(pRec.Body.String(), "INVOICE") {
		t.Fatalf("printable invoice failed: %d", pRec.Code)
	}

	cRec := httptest.NewRecorder()
	h.ServeHTTP(cRec, httptest.NewRequest(http.MethodGet, "/demos/inventory-invoicing/inventory.csv", nil))
	if cRec.Code != http.StatusOK || !strings.Contains(cRec.Body.String(), "HW-EDGE-01") {
		t.Fatalf("inventory CSV failed: %d", cRec.Code)
	}
}
