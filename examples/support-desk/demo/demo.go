// Package demo implements the Customer Support Helpdesk Portal showcasing a
// multi-role ticketing system (Customer / Support Agent / Admin), SLA badges,
// status workflow transitions, threaded comments, and live cross-session SSE
// ticket updates via sse.Broker.
package demo

import (
	"embed"
	"fmt"
	"io/fs"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/MegacoderKim/pulse/app"
	"github.com/MegacoderKim/pulse/examples/internal/demokit"
	"github.com/MegacoderKim/pulse/reactive"
	"github.com/MegacoderKim/pulse/sse"
)

//go:embed templates/*
var embeddedTemplates embed.FS

// Demo returns the gallery metadata and constructor for Support Helpdesk.
func Demo() demokit.Demo {
	return demokit.Demo{
		Slug:        "support-desk",
		Title:       "Customer Support Helpdesk",
		Category:    demokit.CategoryBusiness,
		Tagline:     "Multi-role ticketing portal (Customer/Agent/Admin), SLA badges, threaded comments, and live SSE.",
		Description: "An operational helpdesk portal built entirely in Go: file support tickets, filter by priority or search text, transition ticket statuses as an Agent, append threaded replies, and receive real-time SSE broadcasts across tabs.",
		DefaultPort: 8122,
		Badges:      []string{"Ticketing CRUD", "Multi-Role RBAC", "Threaded Comments", "Live SSE"},
		SourcePath:  "examples/support-desk",
		Build:       Build,
	}
}

type ticketComment struct {
	Author string
	Time   string
	Body   string
}

type supportTicket struct {
	ID       string
	Subject  string
	Customer string
	Priority string // "P1", "P2", "P3"
	Status   string // "open", "in_progress", "resolved"
	SLAText  string
	Comments []ticketComment
}

type ticketStore struct {
	mu      sync.RWMutex
	seq     atomic.Int64
	tickets []*supportTicket
}

func newTicketStore() *ticketStore {
	s := &ticketStore{
		tickets: []*supportTicket{
			{
				ID: "TKT-401", Subject: "SSO SAML assertion clock skew on EU tenant", Customer: "Acme Financial",
				Priority: "P1", Status: "in_progress", SLAText: "1h 15m left",
				Comments: []ticketComment{{Author: "Sam (Agent)", Time: "13:12 UTC", Body: "Confirmed NTP drift on IdP proxy; testing 60s skew window."}},
			},
			{
				ID: "TKT-402", Subject: "Bulk CSV export stops at 10,000 rows", Customer: "Kestrel Health",
				Priority: "P2", Status: "open", SLAText: "4h 40m left",
				Comments: []ticketComment{{Author: "Kestrel Ops", Time: "12:45 UTC", Body: "Happens on monthly billing ledger downloads."}},
			},
			{
				ID: "TKT-403", Subject: "Add custom Dark Mode logo slot", Customer: "Beacon Labs",
				Priority: "P3", Status: "resolved", SLAText: "Met SLA",
				Comments: []ticketComment{{Author: "Sam (Agent)", Time: "10:20 UTC", Body: "Shipped CSS custom property override snippet."}},
			},
		},
	}
	s.seq.Store(403)
	return s
}

func (s *ticketStore) create(subject, customer, priority string) supportTicket {
	id := fmt.Sprintf("TKT-%d", s.seq.Add(1))
	sla := "24h left"
	switch priority {
	case "P1":
		sla = "2h left"
	case "P2":
		sla = "8h left"
	}
	t := &supportTicket{
		ID: id, Subject: subject, Customer: customer, Priority: priority,
		Status: "open", SLAText: sla,
	}
	s.mu.Lock()
	s.tickets = append([]*supportTicket{t}, s.tickets...)
	s.mu.Unlock()
	return *t
}

func (s *ticketStore) setStatus(id, status string) (supportTicket, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, t := range s.tickets {
		if t.ID == id {
			t.Status = status
			if status == "resolved" {
				t.SLAText = "Met SLA"
			}
			return cloneTicket(t), true
		}
	}
	return supportTicket{}, false
}

func (s *ticketStore) addComment(id, author, body string) (supportTicket, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, t := range s.tickets {
		if t.ID == id {
			t.Comments = append(t.Comments, ticketComment{
				Author: author,
				Time:   time.Now().UTC().Format("15:04 UTC"),
				Body:   body,
			})
			return cloneTicket(t), true
		}
	}
	return supportTicket{}, false
}

func (s *ticketStore) list(status, priority, query string) []supportTicket {
	s.mu.RLock()
	defer s.mu.RUnlock()
	q := strings.ToLower(strings.TrimSpace(query))
	var out []supportTicket
	for _, t := range s.tickets {
		if status != "all" && t.Status != status {
			continue
		}
		if priority != "all" && t.Priority != priority {
			continue
		}
		if q != "" && !strings.Contains(strings.ToLower(t.Subject+" "+t.Customer+" "+t.ID), q) {
			continue
		}
		out = append(out, cloneTicket(t))
	}
	return out
}

func cloneTicket(t *supportTicket) supportTicket {
	cp := *t
	cp.Comments = append([]ticketComment(nil), t.Comments...)
	return cp
}

// Build constructs the Customer Support Helpdesk Pulse application.
func Build(opts demokit.Options) (*demokit.Instance, error) {
	sub, err := fs.Sub(embeddedTemplates, "templates")
	if err != nil {
		return nil, err
	}
	renderer, err := demokit.NewRenderer(sub, opts.DevMode, nil)
	if err != nil {
		return nil, err
	}

	store := newTicketStore()
	broker := sse.NewBroker(sse.WithHeartbeat(15 * time.Second))
	basePath := demokit.NormalizeBasePath(opts.BasePath)
	roleCookie := "pulse_desk_role"

	a := app.New(app.Config{
		Name:        "Customer Support Helpdesk",
		Version:     "0.6.0",
		Description: "Multi-role helpdesk portal with SLA tracking, threaded replies, and live SSE broadcasts.",
		BasePath:    basePath,
		Renderer:    renderer,
		CookieCodec: demokit.CookieCodec("support-desk", basePath),
		Authenticator: func(r *http.Request) (*app.Principal, error) {
			role := "agent"
			if c, err := r.Cookie(roleCookie); err == nil && (c.Value == "customer" || c.Value == "agent" || c.Value == "admin") {
				role = c.Value
			}
			switch role {
			case "customer":
				return &app.Principal{ID: "cust-1", Name: "Jordan (Customer)", Roles: []string{"customer"}}, nil
			case "admin":
				return &app.Principal{ID: "adm-1", Name: "Priya (Admin)", Roles: []string{"customer", "agent", "admin"}}, nil
			default:
				return &app.Principal{ID: "agt-1", Name: "Sam (Support Agent)", Roles: []string{"customer", "agent"}}, nil
			}
		},
		DevMode:        opts.DevMode,
		EnableManifest: true,
		BookmarkURL:    true,
	})

	a.Handle("POST", "/switch-role", "Switch between Customer, Agent, and Admin helpdesk personas", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		role := r.FormValue("role")
		if role != "customer" && role != "agent" && role != "admin" {
			role = "agent"
		}
		cookiePath := basePath
		if cookiePath == "" {
			cookiePath = "/"
		}
		http.SetCookie(w, &http.Cookie{
			Name: roleCookie, Value: role, Path: cookiePath, HttpOnly: true, SameSite: http.SameSiteLaxMode,
		})
		target := basePath + "/"
		if basePath == "" {
			target = "/"
		}
		http.Redirect(w, r, target, http.StatusSeeOther)
	}))

	a.Handle("GET", "/events", "SSE stream notifying all connected tabs on ticket changes", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		broker.ServeTopic(w, r, "tickets", &sse.Event{Name: "status", Data: "Helpdesk SSE connected"})
	}))

	statusIn := app.SelectInput("status", "Status", "all", []string{"all", "open", "in_progress", "resolved"})
	prioIn := app.SelectInput("priority", "Priority", "all", []string{"all", "P1", "P2", "P3"})
	searchIn := app.StringInput("q", "Search Tickets", "", nil)
	a.RegisterInputs(statusIn, prioIn, searchIn)
	a.RegisterOutputs(
		app.OutputDef{ID: "desk_kpis", TargetID: "desk_kpis", Template: "desk_kpis", Deps: []string{"status", "priority", "q"}},
		app.OutputDef{ID: "ticket_list", TargetID: "ticket_list", Template: "ticket_list", Deps: []string{"status", "priority", "q"}},
	)

	a.OnSession(func(rt *app.Runtime) {
		stSig := app.Bind(rt, statusIn)
		prSig := app.Bind(rt, prioIn)
		qSig := app.Bind(rt, searchIn)

		rt.Output("desk_kpis", "desk_kpis", func(r *reactive.ReadCtx) (any, error) {
			_ = stSig.Get(r)
			_ = prSig.Get(r)
			_ = qSig.Get(r)
			all := store.list("all", "all", "")
			open, inProg, p1, resolved := 0, 0, 0, 0
			for _, t := range all {
				switch t.Status {
				case "open":
					open++
				case "in_progress":
					inProg++
				case "resolved":
					resolved++
				}
				if t.Priority == "P1" && t.Status != "resolved" {
					p1++
				}
			}
			return map[string]any{"Open": open, "InProgress": inProg, "ActiveP1": p1, "Resolved": resolved}, nil
		}, app.WithInputDeps(statusIn, prioIn, searchIn))

		rt.Output("ticket_list", "ticket_list", func(r *reactive.ReadCtx) (any, error) {
			return map[string]any{
				"BasePath": basePath,
				"Tickets":  store.list(stSig.Get(r), prSig.Get(r), qSig.Get(r)),
			}, nil
		}, app.WithInputDeps(statusIn, prioIn, searchIn))
	})

	a.RegisterAction(app.ActionDef{
		Name:         "create_ticket",
		Description:  "Create a new customer support ticket",
		RequiredRole: "customer",
		Handler: func(ac *app.ActionContext) error {
			subj := strings.TrimSpace(ac.Params.Get("subject"))
			cust := strings.TrimSpace(ac.Params.Get("customer"))
			prio := strings.TrimSpace(ac.Params.Get("priority"))
			if subj == "" || cust == "" {
				return fmt.Errorf("subject and customer are required")
			}
			if prio != "P1" && prio != "P2" && prio != "P3" {
				prio = "P2"
			}
			t := store.create(subj, cust, prio)
			broker.Publish("tickets", sse.Event{Name: "ticket_changed", Data: t.ID})
			ac.RefreshAll()
			ac.Toast("is-success", fmt.Sprintf("Opened %s (%s) for %s.", t.ID, t.Priority, t.Customer))
			return nil
		},
	})

	a.RegisterAction(app.ActionDef{
		Name:         "transition_ticket",
		Description:  "Update ticket status (requires agent role)",
		RequiredRole: "agent",
		Handler: func(ac *app.ActionContext) error {
			id := strings.TrimSpace(ac.Params.Get("id"))
			next := strings.TrimSpace(ac.Params.Get("status"))
			if next != "open" && next != "in_progress" && next != "resolved" {
				return fmt.Errorf("invalid status %q", next)
			}
			t, ok := store.setStatus(id, next)
			if !ok {
				return fmt.Errorf("ticket %s not found", id)
			}
			broker.Publish("tickets", sse.Event{Name: "ticket_changed", Data: t.ID})
			ac.RefreshAll()
			ac.Toast("is-info", fmt.Sprintf("%s moved to %s by %s.", t.ID, next, ac.Principal.Name))
			return nil
		},
	})

	a.RegisterAction(app.ActionDef{
		Name:         "reply_ticket",
		Description:  "Append a threaded reply to a support ticket",
		RequiredRole: "customer",
		Handler: func(ac *app.ActionContext) error {
			id := strings.TrimSpace(ac.Params.Get("id"))
			body := strings.TrimSpace(ac.Params.Get("body"))
			if body == "" {
				return fmt.Errorf("comment body cannot be empty")
			}
			t, ok := store.addComment(id, ac.Principal.Name, body)
			if !ok {
				return fmt.Errorf("ticket %s not found", id)
			}
			broker.Publish("tickets", sse.Event{Name: "ticket_changed", Data: t.ID})
			ac.RefreshAll()
			ac.Toast("is-success", fmt.Sprintf("Added reply to %s.", t.ID))
			return nil
		},
	})

	a.RegisterAction(app.ActionDef{
		Name:        "sync_tickets",
		Description: "Refresh ticket list on live SSE broadcast",
		Handler: func(ac *app.ActionContext) error {
			ac.RefreshAll()
			return nil
		},
	})

	return &demokit.Instance{App: a}, nil
}
