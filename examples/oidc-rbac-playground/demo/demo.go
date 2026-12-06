// Package demo implements the OIDC Login & RBAC Playground backed by a
// self-contained loopback RSA-2048 OIDC Identity Provider wired directly into
// Pulse's zero-dependency auth/oidc package (Authorization Code + PKCE S256 +
// JWKS RS256 verification + GroupRoleMap + RotateSession + revocable logout).
package demo

import (
	"crypto/rand"
	"embed"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"strings"
	"sync"

	"github.com/MegacoderKim/pulse/app"
	"github.com/MegacoderKim/pulse/auth/oidc"
	"github.com/MegacoderKim/pulse/examples/internal/demokit"
	"github.com/MegacoderKim/pulse/reactive"
)

//go:embed templates/*
var embeddedTemplates embed.FS

// Demo returns the gallery metadata and constructor for OIDC & RBAC Playground.
func Demo() demokit.Demo {
	return demokit.Demo{
		Slug:        "oidc-rbac-playground",
		Title:       "OIDC & RBAC Playground",
		Category:    demokit.CategoryExtensions,
		Tagline:     "Live 3-legged auth/oidc (PKCE S256 + JWKS RS256), GroupRoleMap, role-gated Actions, and session rotation.",
		Description: "Run a complete zero-dependency OpenID Connect login flow locally with an embedded RSA-2048 loopback IdP: sign in as Viewer, Operator, Admin, or Unmapped personas, test GroupRoleMap rules live, exercise 403 RBAC guards, and rotate or revoke sessions.",
		DefaultPort: 8113,
		Badges:      []string{"auth/oidc", "PKCE S256", "JWKS RS256", "GroupRoleMap", "RBAC 403"},
		SourcePath:  "examples/oidc-rbac-playground",
		Build:       Build,
	}
}

const defaultRoleMapSpec = "pulse-viewers=viewer,pulse-ops=operator,pulse-admins=admin"

// defaultPublicOrigin resolves the browser-facing origin for OIDC redirects:
// explicit PULSE_PUBLIC_ORIGIN wins, followed by Fly.io's injected FLY_APP_NAME,
// falling back to local development defaults.
func defaultPublicOrigin(basePath string) string {
	if origin := strings.TrimRight(strings.TrimSpace(os.Getenv("PULSE_PUBLIC_ORIGIN")), "/"); origin != "" {
		return origin
	}
	if flyApp := strings.TrimSpace(os.Getenv("FLY_APP_NAME")); flyApp != "" && isSafeHostLabel(flyApp) {
		return "https://" + flyApp + ".fly.dev"
	}
	if demokit.NormalizeBasePath(basePath) != "" {
		return "http://localhost:8090"
	}
	return "http://localhost:8113"
}

func isSafeHostLabel(s string) bool {
	if len(s) == 0 || len(s) > 63 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		isAlphaNum := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9')
		if !isAlphaNum && c != '-' {
			return false
		}
	}
	return s[0] != '-' && s[len(s)-1] != '-'
}

// Build constructs the OIDC & RBAC Playground using default localhost origin
// (or PULSE_PUBLIC_ORIGIN / FLY_APP_NAME when deployed).
func Build(opts demokit.Options) (*demokit.Instance, error) {
	return BuildWithOrigin(opts, defaultPublicOrigin(opts.BasePath))
}

// BuildWithOrigin constructs the playground bound to a specific public origin
// (used by Build and by end-to-end httptest tests).
func BuildWithOrigin(opts demokit.Options, publicOrigin string) (*demokit.Instance, error) {
	sub, err := fs.Sub(embeddedTemplates, "templates")
	if err != nil {
		return nil, err
	}
	renderer, err := demokit.NewRenderer(sub, opts.DevMode, nil)
	if err != nil {
		return nil, err
	}

	basePath := demokit.NormalizeBasePath(opts.BasePath)
	postRedirect := basePath + "/"
	if basePath == "" {
		postRedirect = "/"
	}
	cleanOrigin := strings.TrimRight(strings.TrimSpace(publicOrigin), "/")
	callbackURL := cleanOrigin + basePath + "/auth/callback"
	authorizeURL := cleanOrigin + basePath + "/idp/authorize"

	idp, err := startLoopbackOIDCIdP(authorizeURL, callbackURL)
	if err != nil {
		return nil, err
	}

	cookieSecret := make([]byte, 32)
	if _, err := rand.Read(cookieSecret); err != nil {
		_ = idp.Close()
		return nil, err
	}

	baseRoleMap, err := oidc.ParseGroupRoleMap(defaultRoleMapSpec)
	if err != nil {
		_ = idp.Close()
		return nil, err
	}

	provider, err := oidc.New(oidc.Config{
		Issuer:             idp.issuer,
		ClientID:           "pulse-oidc-playground",
		RedirectURL:        callbackURL,
		GroupRoleMap:       baseRoleMap,
		CookieSecret:       cookieSecret,
		CookieName:         "pulse_oidc_playground_auth",
		PostLoginRedirect:  postRedirect,
		PostLogoutRedirect: postRedirect,
		AllowInsecureHTTP:  true,
	})
	if err != nil {
		_ = idp.Close()
		return nil, err
	}

	var mu sync.Mutex
	var actionLog []string
	recordAction := func(entry string) {
		mu.Lock()
		actionLog = append([]string{entry}, actionLog...)
		if len(actionLog) > 10 {
			actionLog = actionLog[:10]
		}
		mu.Unlock()
	}

	a := app.New(app.Config{
		Name:           "OIDC & RBAC Playground",
		Version:        "0.6.0",
		Description:    "Live 3-legged auth/oidc PKCE S256 + JWKS RS256 login flow with role-gated actions and GroupRoleMap tester.",
		BasePath:       basePath,
		Renderer:       renderer,
		CookieCodec:    demokit.CookieCodec("oidc-rbac-playground", basePath),
		Authenticator:  provider.Authenticator(),
		DevMode:        opts.DevMode,
		EnableManifest: true,
	})

	// Canonical one-line OIDC mount: registers GET /auth/login, GET /auth/callback, POST /auth/logout.
	provider.Mount(a)

	// Browser-facing authorize endpoint on the public origin so remote visitors
	// (e.g. Fly.io) complete the full 3-legged PKCE redirect flow without hitting 127.0.0.1.
	a.HandlePublic("GET", "/idp/authorize", "Embedded OIDC IdP authorization endpoint", http.HandlerFunc(idp.handleAuthorize))

	// Persona switcher picks which user the embedded loopback IdP will issue a
	// signed RS256 ID token for, then redirects immediately into /auth/login.
	a.HandlePublic("GET", "/login-as/{persona}", "Select embedded IdP persona and launch real OIDC PKCE login", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		persona := r.PathValue("persona")
		idp.SetPersona(persona)
		http.Redirect(w, r, basePath+"/auth/login", http.StatusFound)
	}))

	// Custom route protected by app.RequireRole("admin", ...).
	a.Handle("GET", "/admin/audit", "Admin-only route protected by app.RequireRole", app.RequireRole("admin", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := app.PrincipalFromContext(r.Context())
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		_, _ = fmt.Fprintf(w, "Admin audit stream granted to %s (%s)\n", p.Name, p.ID)
	})))

	// Interactive GroupRoleMap & CanonicalSubject tester inputs.
	mapSpecIn := app.StringInput("map_spec", "GroupRoleMap Spec", defaultRoleMapSpec, nil)
	groupsIn := app.StringInput("sample_groups", "Simulated IdP Groups (comma-separated)", "pulse-ops,billing-team", nil)
	a.RegisterInputs(mapSpecIn, groupsIn)
	a.RegisterOutputs(
		app.OutputDef{ID: "idp_stats", TargetID: "idp_stats", Template: "idp_stats"},
		app.OutputDef{ID: "rolemap_result", TargetID: "rolemap_result", Template: "rolemap_result", Deps: []string{"map_spec", "sample_groups"}},
		app.OutputDef{ID: "action_log", TargetID: "action_log", Template: "action_log"},
	)

	a.OnSession(func(rt *app.Runtime) {
		mapSpec := app.Bind(rt, mapSpecIn)
		sampleGroups := app.Bind(rt, groupsIn)

		rt.Output("idp_stats", "idp_stats", func(_ *reactive.ReadCtx) (any, error) {
			issued, pkce := idp.Stats()
			return map[string]any{
				"Issuer":       idp.issuer,
				"RedirectURL":  cleanOrigin + basePath + "/auth/callback",
				"TokensIssued": issued,
				"PKCEVerified": pkce,
			}, nil
		})

		rt.Output("rolemap_result", "rolemap_result", func(r *reactive.ReadCtx) (any, error) {
			spec := strings.TrimSpace(mapSpec.Get(r))
			rawGroups := strings.Split(sampleGroups.Get(r), ",")
			var cleaned []string
			for _, g := range rawGroups {
				if g = strings.TrimSpace(g); g != "" {
					cleaned = append(cleaned, g)
				}
			}
			parsed, parseErr := oidc.ParseGroupRoleMap(spec)
			var roles []string
			errMsg := ""
			if parseErr != nil {
				errMsg = parseErr.Error()
			} else {
				roles = oidc.MapGroupsToRoles(cleaned, parsed, nil)
			}
			return map[string]any{
				"Groups":    cleaned,
				"Roles":     roles,
				"Error":     errMsg,
				"Canonical": oidc.CanonicalSubject(idp.issuer, "user-bob-202"),
			}, nil
		}, app.WithInputDeps(mapSpecIn, groupsIn))

		rt.Output("action_log", "action_log", func(_ *reactive.ReadCtx) (any, error) {
			mu.Lock()
			cp := append([]string(nil), actionLog...)
			mu.Unlock()
			return map[string]any{"Entries": cp}, nil
		})
	})

	a.RegisterAction(app.ActionDef{
		Name:         "deploy_canary",
		Description:  "Role-gated operator action (requires operator role)",
		RequiredRole: "operator",
		Handler: func(ac *app.ActionContext) error {
			recordAction(fmt.Sprintf("deploy_canary executed by %s (%s)", ac.Principal.Name, strings.Join(ac.Principal.Roles, ",")))
			ac.Refresh("action_log", "idp_stats")
			ac.Toast("is-success", fmt.Sprintf("Canary rollout triggered by %s (role: operator).", ac.Principal.Name))
			return nil
		},
	})

	a.RegisterAction(app.ActionDef{
		Name:         "purge_keys",
		Description:  "Role-gated admin action (requires admin role)",
		RequiredRole: "admin",
		Handler: func(ac *app.ActionContext) error {
			recordAction(fmt.Sprintf("purge_keys executed by %s (%s)", ac.Principal.Name, strings.Join(ac.Principal.Roles, ",")))
			ac.Refresh("action_log", "idp_stats")
			ac.Toast("is-warning", fmt.Sprintf("Admin key rotation executed by %s (role: admin).", ac.Principal.Name))
			return nil
		},
	})

	a.Handle("POST", "/rotate-session", "Rotate the signed session ID while preserving session state", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		newSID, err := a.RotateSession(w, r)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		recordAction("Session rotated to " + newSID[:10] + "…")
		http.Redirect(w, r, postRedirect, http.StatusSeeOther)
	}))

	return &demokit.Instance{
		App: a,
		Close: func() error {
			_ = idp.Close()
			return a.Close()
		},
	}, nil
}
