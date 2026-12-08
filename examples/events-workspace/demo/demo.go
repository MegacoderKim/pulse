// Package demo implements Event-Driven Modular Workspace showcasing three
// completely decoupled app.Module components (OrderIntakeModule,
// RiskScorerModule, LedgerAuditModule) communicating solely via
// events.MemoryBus topics and wildcard subscriptions.
package demo

import (
	"context"
	"embed"
	"fmt"
	"io/fs"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/MegacoderKim/pulse/app"
	"github.com/MegacoderKim/pulse/events"
	"github.com/MegacoderKim/pulse/examples/internal/demokit"
	"github.com/MegacoderKim/pulse/reactive"
)

//go:embed templates/*
var embeddedTemplates embed.FS

// Demo returns the gallery metadata and constructor for Event-Driven Workspace.
func Demo() demokit.Demo {
	return demokit.Demo{
		Slug:        "events-workspace",
		Title:       "Event-Driven Modular Workspace",
		Category:    demokit.CategoryExtensions,
		Tagline:     "3 decoupled app.Modules communicating solely through events.MemoryBus pub/sub.",
		Description: "Watch OrderIntakeModule publish order.created, RiskScorerModule reactively score risk and emit risk.cleared or risk.flagged, and LedgerAuditModule capture every wildcard (*) event with zero direct imports between modules.",
		DefaultPort: 8111,
		Badges:      []string{"events.MemoryBus", "Pub/Sub", "Wildcard *", "3 Modules"},
		SourcePath:  "examples/events-workspace",
		Build:       Build,
	}
}

type orderRecord struct {
	ID       string
	Customer string
	Amount   float64
	Corridor string
	Status   string
	Score    int
}

type busViewEvent struct {
	Topic   string
	Source  string
	Time    string
	Summary string
}

type workspaceLedger struct {
	mu          sync.RWMutex
	orders      []orderRecord
	feed        []busViewEvent
	cleared     int
	flagged     int
	totalVolume float64
}

func (l *workspaceLedger) recordEvent(e events.Event, summary string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.feed = append([]busViewEvent{{
		Topic:   e.Topic,
		Source:  e.Source,
		Time:    e.Timestamp.UTC().Format("15:04:05"),
		Summary: summary,
	}}, l.feed...)
	if len(l.feed) > 25 {
		l.feed = l.feed[:25]
	}
}

func (l *workspaceLedger) upsertOrder(rec orderRecord) {
	l.mu.Lock()
	defer l.mu.Unlock()
	for i := range l.orders {
		if l.orders[i].ID == rec.ID {
			l.orders[i] = rec
			if rec.Status == "cleared" {
				l.cleared++
				l.totalVolume += rec.Amount
			} else if rec.Status == "flagged" {
				l.flagged++
			}
			return
		}
	}
	l.orders = append([]orderRecord{rec}, l.orders...)
	if len(l.orders) > 20 {
		l.orders = l.orders[:20]
	}
}

func (l *workspaceLedger) snapshot(topicFilter string) (orders []orderRecord, feed []busViewEvent, cleared, flagged int, vol float64) {
	l.mu.RLock()
	defer l.mu.RUnlock()
	orders = append([]orderRecord(nil), l.orders...)
	for _, ev := range l.feed {
		if topicFilter == "all" || ev.Topic == topicFilter {
			feed = append(feed, ev)
		}
	}
	return orders, feed, l.cleared, l.flagged, l.totalVolume
}

// Module 1: OrderIntakeModule publishes order.created events on the Bus.
type orderIntakeModule struct {
	seq atomic.Int64
}

func (m *orderIntakeModule) Name() string { return "order-intake" }

func (m *orderIntakeModule) Mount(a *app.App) error {
	a.RegisterAction(app.ActionDef{
		Name:        "submit_order",
		Description: "Publish an order.created event onto events.Bus for downstream modules",
		Handler: func(ac *app.ActionContext) error {
			customer := strings.TrimSpace(ac.Params.Get("customer"))
			if customer == "" {
				return fmt.Errorf("customer name is required")
			}
			amount, err := strconv.ParseFloat(strings.TrimSpace(ac.Params.Get("amount")), 64)
			if err != nil || amount <= 0 {
				return fmt.Errorf("amount must be a positive number")
			}
			corridor := strings.TrimSpace(ac.Params.Get("corridor"))
			if corridor == "" {
				corridor = "domestic"
			}
			id := fmt.Sprintf("ORD-%04d", m.seq.Add(1))
			err = ac.Bus.Publish(ac, events.Event{
				Topic:  "order.created",
				Source: "order-intake",
				Payload: map[string]any{
					"id":       id,
					"customer": customer,
					"amount":   amount,
					"corridor": corridor,
				},
			})
			if err != nil {
				return err
			}
			ac.RefreshAll()
			ac.Toast("is-success", fmt.Sprintf("Published order.created for %s ($%.0f) — RiskScorer & LedgerAudit reacted via events.Bus!", id, amount))
			return nil
		},
	})
	return nil
}

// Module 2: RiskScorerModule listens ONLY to order.created and emits risk.cleared / risk.flagged.
type riskScorerModule struct {
	unsub func()
}

func (m *riskScorerModule) Name() string { return "risk-scorer" }

func (m *riskScorerModule) Mount(a *app.App) error {
	m.unsub = a.Bus().Subscribe("order.created", func(ctx context.Context, e events.Event) error {
		payload, _ := e.Payload.(map[string]any)
		amount, _ := payload["amount"].(float64)
		corridor, _ := payload["corridor"].(string)
		id, _ := payload["id"].(string)
		customer, _ := payload["customer"].(string)

		score := 15
		if amount >= 5000 {
			score += 40
		} else if amount >= 1500 {
			score += 20
		}
		if corridor == "cross-border" {
			score += 30
		} else if corridor == "high-risk" {
			score += 55
		}

		topic := "risk.cleared"
		status := "cleared"
		if score >= 65 {
			topic = "risk.flagged"
			status = "flagged"
		}
		return a.Bus().Publish(ctx, events.Event{
			Topic:  topic,
			Source: "risk-scorer",
			Payload: map[string]any{
				"id":       id,
				"customer": customer,
				"amount":   amount,
				"corridor": corridor,
				"score":    score,
				"status":   status,
			},
		})
	})
	return nil
}

// Module 3: LedgerAuditModule subscribes to wildcard "*" to audit every bus event.
type ledgerAuditModule struct {
	ledger *workspaceLedger
	unsub  func()
}

func (m *ledgerAuditModule) Name() string { return "ledger-audit" }

func (m *ledgerAuditModule) Mount(a *app.App) error {
	m.unsub = a.Bus().Subscribe("*", func(_ context.Context, e events.Event) error {
		payload, _ := e.Payload.(map[string]any)
		id, _ := payload["id"].(string)
		customer, _ := payload["customer"].(string)
		amount, _ := payload["amount"].(float64)
		corridor, _ := payload["corridor"].(string)
		score, _ := payload["score"].(int)
		status, _ := payload["status"].(string)

		switch e.Topic {
		case "order.created":
			m.ledger.upsertOrder(orderRecord{
				ID: id, Customer: customer, Amount: amount, Corridor: corridor, Status: "pending",
			})
			m.ledger.recordEvent(e, fmt.Sprintf("%s submitted by %s ($%.0f, %s)", id, customer, amount, corridor))
		case "risk.cleared", "risk.flagged":
			m.ledger.upsertOrder(orderRecord{
				ID: id, Customer: customer, Amount: amount, Corridor: corridor, Status: status, Score: score,
			})
			m.ledger.recordEvent(e, fmt.Sprintf("%s %s (risk score %d/100)", id, status, score))
		default:
			m.ledger.recordEvent(e, fmt.Sprintf("event on %s", e.Topic))
		}
		return nil
	})
	return nil
}

// Build constructs the Event-Driven Modular Workspace Pulse application.
func Build(opts demokit.Options) (*demokit.Instance, error) {
	sub, err := fs.Sub(embeddedTemplates, "templates")
	if err != nil {
		return nil, err
	}
	renderer, err := demokit.NewRenderer(sub, opts.DevMode, nil)
	if err != nil {
		return nil, err
	}

	bus := events.NewMemoryBus(60)
	ledger := &workspaceLedger{}
	intake := &orderIntakeModule{}
	scorer := &riskScorerModule{}
	auditor := &ledgerAuditModule{ledger: ledger}

	basePath := demokit.NormalizeBasePath(opts.BasePath)
	a := app.New(app.Config{
		Name:           "Event-Driven Modular Workspace",
		Version:        "0.7.0",
		Description:    "Three decoupled app.Modules collaborating strictly through events.MemoryBus pub/sub.",
		BasePath:       basePath,
		Renderer:       renderer,
		EventBus:       bus,
		CookieCodec:    demokit.CookieCodec("events-workspace", basePath),
		DevMode:        opts.DevMode,
		EnableManifest: true,
		BookmarkURL:    true,
	})

	for _, mod := range []app.Module{intake, scorer, auditor} {
		if err := a.Mount(mod); err != nil {
			return nil, err
		}
	}

	// Seed 2 realistic events through the real bus at startup.
	seedOrders := []map[string]any{
		{"id": "ORD-0001", "customer": "Northstar Logistics", "amount": 1250.0, "corridor": "domestic"},
		{"id": "ORD-0002", "customer": "Helios Trading", "amount": 8400.0, "corridor": "cross-border"},
	}
	intake.seq.Store(2)
	for _, s := range seedOrders {
		_ = bus.Publish(context.Background(), events.Event{
			Topic:     "order.created",
			Source:    "order-intake",
			Timestamp: time.Now().UTC(),
			Payload:   s,
		})
	}

	topicIn := app.SelectInput("topic", "Topic Filter", "all", []string{"all", "order.created", "risk.cleared", "risk.flagged"})
	a.RegisterInputs(topicIn)
	a.RegisterOutputs(
		app.OutputDef{ID: "bus_kpis", TargetID: "bus_kpis", Template: "bus_kpis"},
		app.OutputDef{ID: "orders_table", TargetID: "orders_table", Template: "orders_table"},
		app.OutputDef{ID: "event_feed", TargetID: "event_feed", Template: "event_feed", Deps: []string{"topic"}},
	)

	a.OnSession(func(rt *app.Runtime) {
		topic := app.Bind(rt, topicIn)

		rt.Output("bus_kpis", "bus_kpis", func(_ *reactive.ReadCtx) (any, error) {
			orders, _, cleared, flagged, vol := ledger.snapshot("all")
			return map[string]any{
				"Orders":     len(orders),
				"Cleared":    cleared,
				"Flagged":    flagged,
				"Volume":     vol,
				"BusHistory": len(bus.History(60)),
			}, nil
		})

		rt.Output("orders_table", "orders_table", func(_ *reactive.ReadCtx) (any, error) {
			orders, _, _, _, _ := ledger.snapshot("all")
			return map[string]any{"Orders": orders}, nil
		})

		rt.Output("event_feed", "event_feed", func(r *reactive.ReadCtx) (any, error) {
			tf := topic.Get(r)
			_, feed, _, _, _ := ledger.snapshot(tf)
			return map[string]any{
				"Topic":  tf,
				"Events": feed,
			}, nil
		}, app.WithInputDeps(topicIn))
	})

	return &demokit.Instance{
		App: a,
		Close: func() error {
			if scorer.unsub != nil {
				scorer.unsub()
			}
			if auditor.unsub != nil {
				auditor.unsub()
			}
			return a.Close()
		},
	}, nil
}
