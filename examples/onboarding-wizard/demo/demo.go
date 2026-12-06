// Package demo implements a 4-Step Validated Onboarding Wizard showcasing
// multi-step server-driven form progression, per-step Go validation, back/next
// session-persisted navigation, progress indicator, and final workspace
// provisioning receipt.
package demo

import (
	"embed"
	"fmt"
	"io/fs"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/MegacoderKim/pulse/app"
	"github.com/MegacoderKim/pulse/examples/internal/demokit"
	"github.com/MegacoderKim/pulse/reactive"
)

//go:embed templates/*
var embeddedTemplates embed.FS

// Demo returns the gallery metadata and constructor for Multi-Step Onboarding Wizard.
func Demo() demokit.Demo {
	return demokit.Demo{
		Slug:        "onboarding-wizard",
		Title:       "Multi-Step Onboarding Wizard",
		Category:    demokit.CategoryBusiness,
		Tagline:     "4-step server-validated form wizard with session survival, stepper progress, and receipt.",
		Description: "Build multi-step workflows without client form state libraries: each step validates on the server before advancing, preserves answers in the Pulse session across Back/Next and page reloads, and provisions a confirmation receipt on Step 4.",
		DefaultPort: 8124,
		Badges:      []string{"Multi-Step Wizard", "Server Validation", "Session State", "Actions"},
		SourcePath:  "examples/onboarding-wizard",
		Build:       Build,
	}
}

type wizardSession struct {
	mu           sync.Mutex
	step         int
	fullName     string
	workEmail    string
	orgName      string
	teamBand     string
	industry     string
	plan         string
	region       string
	enableSSO    bool
	provisioned  string
	provisionedT string
	stepError    string
}

func newWizardSession() *wizardSession {
	return &wizardSession{
		step:      1,
		fullName:  "Amina Osei",
		workEmail: "amina@northstar.io",
		orgName:   "Northstar Telemetry",
		teamBand:  "25-100",
		industry:  "Fintech & Payments",
		plan:      "growth",
		region:    "eu-central",
		enableSSO: true,
	}
}

// Build constructs the Multi-Step Onboarding Wizard Pulse application.
func Build(opts demokit.Options) (*demokit.Instance, error) {
	sub, err := fs.Sub(embeddedTemplates, "templates")
	if err != nil {
		return nil, err
	}
	renderer, err := demokit.NewRenderer(sub, opts.DevMode, nil)
	if err != nil {
		return nil, err
	}

	var sessions sync.Map // sessionID -> *wizardSession
	var wsSeq atomic.Int64
	wsSeq.Store(7400)

	getState := func(sid string) *wizardSession {
		if v, ok := sessions.Load(sid); ok {
			return v.(*wizardSession)
		}
		st := newWizardSession()
		actual, _ := sessions.LoadOrStore(sid, st)
		return actual.(*wizardSession)
	}

	basePath := demokit.NormalizeBasePath(opts.BasePath)
	a := app.New(app.Config{
		Name:           "Multi-Step Onboarding Wizard",
		Version:        "0.6.0",
		Description:    "4-step server-validated workspace onboarding flow with session survival.",
		BasePath:       basePath,
		Renderer:       renderer,
		CookieCodec:    demokit.CookieCodec("onboarding-wizard", basePath),
		DevMode:        opts.DevMode,
		EnableManifest: true,
	})

	a.RegisterOutputs(
		app.OutputDef{ID: "wizard_panel", TargetID: "wizard_panel", Template: "wizard_panel"},
	)

	a.OnSession(func(rt *app.Runtime) {
		st := getState(rt.SessionID)

		rt.Output("wizard_panel", "wizard_panel", func(_ *reactive.ReadCtx) (any, error) {
			st.mu.Lock()
			defer st.mu.Unlock()
			price := "$49/mo"
			switch st.plan {
			case "growth":
				price = "$199/mo"
			case "enterprise":
				price = "$699/mo"
			}
			return map[string]any{
				"BasePath":     basePath,
				"Step":         st.step,
				"ProgressPct":  st.step * 25,
				"FullName":     st.fullName,
				"WorkEmail":    st.workEmail,
				"OrgName":      st.orgName,
				"TeamBand":     st.teamBand,
				"Industry":     st.industry,
				"Plan":         st.plan,
				"PlanPrice":    price,
				"Region":       st.region,
				"EnableSSO":    st.enableSSO,
				"Provisioned":  st.provisioned,
				"ProvisionedT": st.provisionedT,
				"StepError":    st.stepError,
			}, nil
		})
	})

	a.RegisterAction(app.ActionDef{
		Name:        "wizard_step",
		Description: "Validate current step fields and advance or navigate back in the onboarding wizard",
		Handler: func(ac *app.ActionContext) error {
			st := getState(ac.Runtime.SessionID)
			dir := ac.Params.Get("direction")

			st.mu.Lock()
			st.stepError = ""
			if dir == "back" {
				if st.step > 1 {
					st.step--
				}
				st.mu.Unlock()
				ac.Refresh("wizard_panel")
				return nil
			}
			if dir == "restart" {
				*st = *newWizardSession()
				st.mu.Unlock()
				ac.Refresh("wizard_panel")
				ac.Toast("is-info", "Wizard reset to Step 1.")
				return nil
			}

			switch st.step {
			case 1:
				name := strings.TrimSpace(ac.Params.Get("full_name"))
				email := strings.TrimSpace(ac.Params.Get("work_email"))
				if len(name) < 2 {
					st.stepError = "Full name must be at least 2 characters."
					st.mu.Unlock()
					ac.Refresh("wizard_panel")
					return nil
				}
				if !strings.Contains(email, "@") || !strings.Contains(strings.SplitN(email, "@", 2)[1], ".") {
					st.stepError = "Please enter a valid work email address (e.g. name@company.com)."
					st.mu.Unlock()
					ac.Refresh("wizard_panel")
					return nil
				}
				st.fullName = name
				st.workEmail = email
				st.step = 2

			case 2:
				org := strings.TrimSpace(ac.Params.Get("org_name"))
				if len(org) < 2 {
					st.stepError = "Organization name is required."
					st.mu.Unlock()
					ac.Refresh("wizard_panel")
					return nil
				}
				st.orgName = org
				if tb := strings.TrimSpace(ac.Params.Get("team_band")); tb != "" {
					st.teamBand = tb
				}
				if ind := strings.TrimSpace(ac.Params.Get("industry")); ind != "" {
					st.industry = ind
				}
				st.step = 3

			case 3:
				if pl := strings.TrimSpace(ac.Params.Get("plan")); pl != "" {
					st.plan = pl
				}
				if reg := strings.TrimSpace(ac.Params.Get("region")); reg != "" {
					st.region = reg
				}
				st.enableSSO = ac.Params.Get("enable_sso") == "true"
				st.step = 4

			case 4:
				st.provisioned = fmt.Sprintf("ws_%d", wsSeq.Add(1))
				st.provisionedT = time.Now().UTC().Format(time.RFC3339)
				wsID := st.provisioned
				st.mu.Unlock()
				ac.Refresh("wizard_panel")
				ac.Toast("is-success", fmt.Sprintf("Workspace %s provisioned cleanly!", wsID))
				return nil
			}
			st.mu.Unlock()
			ac.Refresh("wizard_panel")
			return nil
		},
	})

	return &demokit.Instance{App: a}, nil
}
