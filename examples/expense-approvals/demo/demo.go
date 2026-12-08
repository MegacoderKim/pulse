// Package demo implements the Expense Approval System showcasing internal CRUD
// workflows, role-gated manager approvals (RBAC 403 for employees), reactive
// filtering, server-rendered charts.Donut spend breakdown, events.Bus audit
// trail, and CSV export download.
package demo

import (
	"bytes"
	"context"
	"embed"
	"encoding/csv"
	"fmt"
	"html/template"
	"io/fs"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/MegacoderKim/pulse/app"
	"github.com/MegacoderKim/pulse/charts"
	"github.com/MegacoderKim/pulse/events"
	"github.com/MegacoderKim/pulse/examples/internal/demokit"
	"github.com/MegacoderKim/pulse/reactive"
)

//go:embed templates/*
var embeddedTemplates embed.FS

// Demo returns the gallery metadata and constructor for Expense Approvals.
func Demo() demokit.Demo {
	return demokit.Demo{
		Slug:        "expense-approvals",
		Title:       "Expense Approval Workflow",
		Category:    demokit.CategoryBusiness,
		Tagline:     "Submit itemized expenses, RBAC manager approve/reject, Donut spend chart, audit log, and CSV export.",
		Description: "A complete internal finance workflow: employees submit itemized expense claims with validation, managers filter and approve/reject via role-guarded Actions, a charts.Donut chart tracks spend by category, and approved ledgers export cleanly to CSV.",
		DefaultPort: 8121,
		Badges:      []string{"CRUD Workflow", "RBAC Manager", "charts.Donut", "CSV Export"},
		SourcePath:  "examples/expense-approvals",
		Build:       Build,
	}
}

type expenseItem struct {
	ID         string
	Submitter  string
	Title      string
	Category   string
	Amount     float64
	Status     string // "pending", "approved", "rejected"
	ReviewedBy string
	CreatedAt  string
}

type expenseStore struct {
	mu    sync.RWMutex
	seq   atomic.Int64
	items []*expenseItem
}

func newExpenseStore() *expenseStore {
	s := &expenseStore{
		items: []*expenseItem{
			{ID: "EXP-1001", Submitter: "Maya Lin", Title: "KubeCon Flight & Hotel", Category: "travel", Amount: 1480.00, Status: "pending", CreatedAt: "2026-12-03"},
			{ID: "EXP-1002", Submitter: "Liam Osei", Title: "Annual JetBrains License", Category: "software", Amount: 289.00, Status: "approved", ReviewedBy: "Elena (Manager)", CreatedAt: "2026-12-02"},
			{ID: "EXP-1003", Submitter: "Sofia Rossi", Title: "Client Architecture Lunch", Category: "meals", Amount: 164.50, Status: "pending", CreatedAt: "2026-12-04"},
			{ID: "EXP-1004", Submitter: "Noah Kim", Title: "USB-C Dock & Monitor Arm", Category: "hardware", Amount: 340.00, Status: "approved", ReviewedBy: "Elena (Manager)", CreatedAt: "2026-12-01"},
			{ID: "EXP-1005", Submitter: "Maya Lin", Title: "Unapproved Luxury Upgrade", Category: "travel", Amount: 920.00, Status: "rejected", ReviewedBy: "Elena (Manager)", CreatedAt: "2026-11-30"},
		},
	}
	s.seq.Store(1005)
	return s
}

func (s *expenseStore) add(submitter, title, category string, amount float64) expenseItem {
	id := fmt.Sprintf("EXP-%d", s.seq.Add(1))
	rec := &expenseItem{
		ID:        id,
		Submitter: submitter,
		Title:     title,
		Category:  category,
		Amount:    amount,
		Status:    "pending",
		CreatedAt: time.Now().UTC().Format("2006-01-02"),
	}
	s.mu.Lock()
	s.items = append([]*expenseItem{rec}, s.items...)
	s.mu.Unlock()
	return *rec
}

func (s *expenseStore) review(id, status, reviewer string) (expenseItem, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, it := range s.items {
		if it.ID == id {
			it.Status = status
			it.ReviewedBy = reviewer
			return *it, true
		}
	}
	return expenseItem{}, false
}

func (s *expenseStore) list(statusFilter, catFilter string) []expenseItem {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var out []expenseItem
	for _, it := range s.items {
		if statusFilter != "all" && it.Status != statusFilter {
			continue
		}
		if catFilter != "all" && it.Category != catFilter {
			continue
		}
		out = append(out, *it)
	}
	return out
}

func (s *expenseStore) all() []expenseItem {
	return s.list("all", "all")
}

// Build constructs the Expense Approval Workflow Pulse application.
func Build(opts demokit.Options) (*demokit.Instance, error) {
	sub, err := fs.Sub(embeddedTemplates, "templates")
	if err != nil {
		return nil, err
	}
	renderer, err := demokit.NewRenderer(sub, opts.DevMode, nil)
	if err != nil {
		return nil, err
	}

	store := newExpenseStore()
	bus := events.NewMemoryBus(40)
	basePath := demokit.NormalizeBasePath(opts.BasePath)
	roleCookie := "pulse_exp_role"

	a := app.New(app.Config{
		Name:        "Expense Approval Workflow",
		Version:     "0.7.0",
		Description: "Internal expense submission, RBAC manager approvals, Donut chart, audit feed, and CSV export.",
		BasePath:    basePath,
		Renderer:    renderer,
		EventBus:    bus,
		CookieCodec: demokit.CookieCodec("expense-approvals", basePath),
		Authenticator: func(r *http.Request) (*app.Principal, error) {
			role := "manager"
			if c, err := r.Cookie(roleCookie); err == nil && (c.Value == "employee" || c.Value == "manager") {
				role = c.Value
			}
			if role == "employee" {
				return &app.Principal{ID: "emp-maya", Name: "Maya Lin (Employee)", Roles: []string{"employee"}}, nil
			}
			return &app.Principal{ID: "mgr-elena", Name: "Elena Vance (Manager)", Roles: []string{"employee", "manager"}}, nil
		},
		DevMode:        opts.DevMode,
		EnableManifest: true,
		BookmarkURL:    true,
	})

	// Demo persona switcher (Employee vs Manager).
	a.Handle("POST", "/switch-role", "Switch between Employee and Manager demo personas", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		role := r.FormValue("role")
		if role != "employee" && role != "manager" {
			role = "manager"
		}
		cookiePath := basePath
		if cookiePath == "" {
			cookiePath = "/"
		}
		http.SetCookie(w, &http.Cookie{
			Name:     roleCookie,
			Value:    role,
			Path:     cookiePath,
			HttpOnly: true,
			SameSite: http.SameSiteLaxMode,
		})
		target := basePath + "/"
		if basePath == "" {
			target = "/"
		}
		http.Redirect(w, r, target, http.StatusSeeOther)
	}))

	// CSV export download route.
	a.Handle("GET", "/export.csv", "Download filtered or full expense ledger as CSV", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var buf bytes.Buffer
		cw := csv.NewWriter(&buf)
		_ = cw.Write([]string{"ID", "Date", "Submitter", "Title", "Category", "AmountUSD", "Status", "ReviewedBy"})
		for _, it := range store.all() {
			_ = cw.Write([]string{
				it.ID, it.CreatedAt, it.Submitter, it.Title, it.Category,
				fmt.Sprintf("%.2f", it.Amount), it.Status, it.ReviewedBy,
			})
		}
		cw.Flush()
		w.Header().Set("Content-Type", "text/csv; charset=utf-8")
		w.Header().Set("Content-Disposition", `attachment; filename="expenses.csv"`)
		_, _ = w.Write(buf.Bytes())
	}))

	statusIn := app.SelectInput("status", "Status", "all", []string{"all", "pending", "approved", "rejected"})
	catIn := app.SelectInput("category", "Category", "all", []string{"all", "travel", "software", "meals", "hardware"})
	a.RegisterInputs(statusIn, catIn)
	a.RegisterOutputs(
		app.OutputDef{ID: "expense_kpis", TargetID: "expense_kpis", Template: "expense_kpis", Deps: []string{"status", "category"}},
		app.OutputDef{ID: "expense_table", TargetID: "expense_table", Template: "expense_table", Deps: []string{"status", "category"}},
		app.OutputDef{ID: "spend_donut", TargetID: "spend_donut", Template: "spend_donut", Deps: []string{"status", "category"}},
		app.OutputDef{ID: "audit_feed", TargetID: "audit_feed", Template: "audit_feed"},
	)

	a.OnSession(func(rt *app.Runtime) {
		stSig := app.Bind(rt, statusIn)
		catSig := app.Bind(rt, catIn)

		rt.Output("expense_kpis", "expense_kpis", func(r *reactive.ReadCtx) (any, error) {
			_ = stSig.Get(r)
			_ = catSig.Get(r)
			all := store.all()
			var pendingSum, approvedSum float64
			var pendingCount, rejectedCount int
			for _, it := range all {
				switch it.Status {
				case "pending":
					pendingSum += it.Amount
					pendingCount++
				case "approved":
					approvedSum += it.Amount
				case "rejected":
					rejectedCount++
				}
			}
			return map[string]any{
				"TotalCount":    len(all),
				"PendingSum":    pendingSum,
				"PendingCount":  pendingCount,
				"ApprovedSum":   approvedSum,
				"RejectedCount": rejectedCount,
			}, nil
		}, app.WithInputDeps(statusIn, catIn))

		rt.Output("expense_table", "expense_table", func(r *reactive.ReadCtx) (any, error) {
			items := store.list(stSig.Get(r), catSig.Get(r))
			return map[string]any{
				"BasePath": basePath,
				"Items":    items,
			}, nil
		}, app.WithInputDeps(statusIn, catIn))

		rt.Output("spend_donut", "spend_donut", func(r *reactive.ReadCtx) (any, error) {
			items := store.list(stSig.Get(r), catSig.Get(r))
			totals := map[string]float64{"travel": 0, "software": 0, "meals": 0, "hardware": 0}
			grand := 0.0
			for _, it := range items {
				totals[it.Category] += it.Amount
				grand += it.Amount
			}
			slices := []charts.DonutSlice{
				{Label: "Travel", Value: totals["travel"], Color: "#4f46e5"},
				{Label: "Software", Value: totals["software"], Color: "#0d9488"},
				{Label: "Meals", Value: totals["meals"], Color: "#d97706"},
				{Label: "Hardware", Value: totals["hardware"], Color: "#e11d48"},
			}
			var svg template.HTML
			if grand > 0 {
				svg = charts.Donut(slices, "Filtered", fmt.Sprintf("$%.0f", grand))
			}
			return map[string]any{
				"SVG":   svg,
				"Grand": grand,
			}, nil
		}, app.WithInputDeps(statusIn, catIn))

		rt.Output("audit_feed", "audit_feed", func(_ *reactive.ReadCtx) (any, error) {
			hist := bus.History(10)
			var lines []string
			for i := len(hist) - 1; i >= 0; i-- {
				e := hist[i]
				lines = append(lines, fmt.Sprintf("[%s] %s — %v", e.Timestamp.UTC().Format("15:04:05"), e.Topic, e.Payload))
			}
			return map[string]any{"Lines": lines}, nil
		})
	})

	a.RegisterAction(app.ActionDef{
		Name:         "submit_expense",
		Description:  "Submit a new itemized expense claim",
		RequiredRole: "employee",
		Handler: func(ac *app.ActionContext) error {
			title := strings.TrimSpace(ac.Params.Get("title"))
			cat := strings.TrimSpace(ac.Params.Get("category"))
			amt, err := strconv.ParseFloat(strings.TrimSpace(ac.Params.Get("amount")), 64)
			if title == "" || err != nil || amt <= 0 || amt > 50000 {
				return fmt.Errorf("title is required and amount must be between $0.01 and $50,000")
			}
			if cat != "travel" && cat != "software" && cat != "meals" && cat != "hardware" {
				cat = "travel"
			}
			rec := store.add(ac.Principal.Name, title, cat, amt)
			_ = bus.Publish(ac, events.Event{
				Topic:   "expense.submitted",
				Source:  ac.Principal.ID,
				Payload: fmt.Sprintf("%s submitted %s ($%.2f, %s)", ac.Principal.Name, rec.ID, rec.Amount, rec.Category),
			})
			ac.RefreshAll()
			ac.Toast("is-success", fmt.Sprintf("Submitted %s ($%.2f) for manager approval.", rec.ID, rec.Amount))
			return nil
		},
	})

	a.RegisterAction(app.ActionDef{
		Name:         "review_expense",
		Description:  "Approve or reject a pending expense (requires manager role)",
		RequiredRole: "manager",
		Handler: func(ac *app.ActionContext) error {
			id := strings.TrimSpace(ac.Params.Get("id"))
			decision := strings.TrimSpace(ac.Params.Get("decision"))
			if decision != "approved" && decision != "rejected" {
				return fmt.Errorf("decision must be approved or rejected")
			}
			rec, ok := store.review(id, decision, ac.Principal.Name)
			if !ok {
				return fmt.Errorf("expense %s not found", id)
			}
			_ = bus.Publish(ac, events.Event{
				Topic:   "expense." + decision,
				Source:  ac.Principal.ID,
				Payload: fmt.Sprintf("%s marked %s (%s, $%.2f) as %s", ac.Principal.Name, rec.ID, rec.Title, rec.Amount, decision),
			})
			ac.RefreshAll()
			ac.Toast("is-info", fmt.Sprintf("%s marked %s by %s.", rec.ID, decision, ac.Principal.Name))
			return nil
		},
	})

	// Seed one audit entry so the feed is populated on first load.
	_ = bus.Publish(context.Background(), events.Event{
		Topic:   "expense.seeded",
		Source:  "system",
		Payload: "Loaded 5 sample expense claims ($3,193.50 total)",
	})

	return &demokit.Instance{App: a}, nil
}
