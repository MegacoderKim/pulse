// Command incident-console launches Pulse's Incident Ops Console backed by a
// PostgreSQL database (DATABASE_URL) using pgx/v5/stdlib.
//
// Security defaults:
//   - Listens on 127.0.0.1:8083 (loopback) by default.
//   - Requires a deployment-specific PULSE_COOKIE_SECRET (>= 32 bytes) and rejects
//     placeholder secrets.
//   - Disables demo role switching unless explicitly opted in via --allow-demo-auth
//     (or PULSE_ALLOW_DEMO_AUTH=1) for local loopback development. Shared
//     deployments must supply an identity-proxy header authenticator (or OIDC
//     in Milestone 11) and must not enable demo auth.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/MegacoderKim/pulse/adapters/postgres"
	"github.com/MegacoderKim/pulse/app"
	"github.com/MegacoderKim/pulse/auth/oidc"
	"github.com/MegacoderKim/pulse/examples/incident-console/console"
	"github.com/MegacoderKim/pulse/examples/incident-console/store"
	"github.com/MegacoderKim/pulse/session"
)

const minCookieSecretBytes = 32

type startupConfig struct {
	Addr             string
	DSN              string
	CookieSecret     string
	AllowDemoAuth    bool
	ProxyUserHeader  string
	ProxyRolesHeader string
	OIDCIssuer       string
	OIDCClientID     string
	OIDCClientSecret string
	OIDCRedirectURL  string
	OIDCGroupsClaim  string
	OIDCRoleMap      string
}

func isLoopbackAddr(addr string) bool {
	host, _, err := net.SplitHostPort(strings.TrimSpace(addr))
	if err != nil {
		return false
	}
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func validateStartupConfig(cfg startupConfig) error {
	if strings.TrimSpace(cfg.DSN) == "" {
		return errors.New("DATABASE_URL (or --dsn) is required")
	}
	secret := strings.TrimSpace(cfg.CookieSecret)
	if len(secret) < minCookieSecretBytes {
		return fmt.Errorf("PULSE_COOKIE_SECRET must be at least %d bytes (generate with: openssl rand -hex 32)", minCookieSecretBytes)
	}
	lowerSecret := strings.ToLower(secret)
	if strings.Contains(lowerSecret, "change-me") || strings.Contains(lowerSecret, "replace-with") {
		return errors.New("PULSE_COOKIE_SECRET must not use a placeholder value")
	}
	hasOIDC := strings.TrimSpace(cfg.OIDCIssuer) != ""
	hasProxyAuth := strings.TrimSpace(cfg.ProxyUserHeader) != ""
	if hasOIDC {
		if strings.TrimSpace(cfg.OIDCClientID) == "" {
			return errors.New("PULSE_OIDC_CLIENT_ID (or --oidc-client-id) is required when OIDC is enabled")
		}
		if strings.TrimSpace(cfg.OIDCRedirectURL) == "" {
			return errors.New("PULSE_OIDC_REDIRECT_URL (or --oidc-redirect-url) is required when OIDC is enabled")
		}
		roleMap, err := oidc.ParseGroupRoleMap(cfg.OIDCRoleMap)
		if err != nil {
			return err
		}
		if len(roleMap) == 0 {
			return errors.New("PULSE_OIDC_ROLE_MAP (or --oidc-role-map) must map at least one verified group to an application role")
		}
	}
	if !hasOIDC && !hasProxyAuth && !cfg.AllowDemoAuth {
		return errors.New("authentication is required: configure OIDC (--oidc-issuer), --auth-user-header (trusted SSO proxy), or explicitly pass --allow-demo-auth for local development")
	}
	if cfg.AllowDemoAuth && !hasOIDC && !hasProxyAuth && !isLoopbackAddr(cfg.Addr) && os.Getenv("PULSE_ALLOW_NON_LOOPBACK_DEMO") != "1" {
		return fmt.Errorf("refusing to enable demo auth on non-loopback address %q (bind to 127.0.0.1 or configure real authentication)", cfg.Addr)
	}
	return nil
}

func buildProxyAuthenticator(userHeader, rolesHeader string) app.Authenticator {
	return func(r *http.Request) (*app.Principal, error) {
		user := strings.TrimSpace(r.Header.Get(userHeader))
		if user == "" {
			return nil, nil
		}
		var roles []string
		if rolesHeader != "" {
			for _, raw := range strings.Split(r.Header.Get(rolesHeader), ",") {
				if role := strings.TrimSpace(raw); role != "" {
					roles = append(roles, role)
				}
			}
		}
		if len(roles) == 0 {
			roles = []string{"viewer"}
		}
		return &app.Principal{ID: user, Name: user, Roles: roles}, nil
	}
}

func buildConsoleApp(cfg startupConfig, repo store.Repository, sessStore session.Store, dev bool) (*app.App, error) {
	if err := validateStartupConfig(cfg); err != nil {
		return nil, err
	}
	var oidcProvider *oidc.Provider
	if strings.TrimSpace(cfg.OIDCIssuer) != "" {
		roleMap, err := oidc.ParseGroupRoleMap(cfg.OIDCRoleMap)
		if err != nil {
			return nil, err
		}
		oidcProvider, err = oidc.New(oidc.Config{
			Issuer:       cfg.OIDCIssuer,
			ClientID:     cfg.OIDCClientID,
			ClientSecret: cfg.OIDCClientSecret,
			RedirectURL:  cfg.OIDCRedirectURL,
			GroupsClaim:  cfg.OIDCGroupsClaim,
			GroupRoleMap: roleMap,
			CookieSecret: []byte(cfg.CookieSecret),
			SessionStore: sessStore,
		})
		if err != nil {
			return nil, err
		}
	}
	var auth app.Authenticator
	if oidcProvider == nil && strings.TrimSpace(cfg.ProxyUserHeader) != "" {
		auth = buildProxyAuthenticator(cfg.ProxyUserHeader, cfg.ProxyRolesHeader)
	}
	return console.BuildApp(console.Config{
		DevMode:       dev,
		AllowDemoAuth: cfg.AllowDemoAuth && oidcProvider == nil && auth == nil,
		Store:         repo,
		SessionStore:  sessStore,
		CookieCodec:   session.NewCookieCodec([]byte(cfg.CookieSecret)),
		Authenticator: auth,
		OIDC:          oidcProvider,
	})
}

func main() {
	addr := flag.String("addr", "127.0.0.1:8083", "HTTP listen address (loopback by default)")
	dsn := flag.String("dsn", os.Getenv("DATABASE_URL"), "PostgreSQL connection URL (defaults to DATABASE_URL)")
	initDB := flag.Bool("init-db", true, "Create schema and seed initial incidents when empty")
	dataDir := flag.String("data", os.Getenv("PULSE_DATA_DIR"), "Optional directory for durable session.FileStore")
	allowDemoAuth := flag.Bool("allow-demo-auth", os.Getenv("PULSE_ALLOW_DEMO_AUTH") == "1", "Explicitly allow demo role switching (local development only)")
	authUserHeader := flag.String("auth-user-header", os.Getenv("PULSE_AUTH_USER_HEADER"), "Trusted reverse-proxy user identity header (e.g. X-Forwarded-User)")
	authRolesHeader := flag.String("auth-roles-header", os.Getenv("PULSE_AUTH_ROLES_HEADER"), "Trusted reverse-proxy comma-separated roles header (e.g. X-Forwarded-Roles)")
	oidcIssuer := flag.String("oidc-issuer", os.Getenv("PULSE_OIDC_ISSUER"), "OIDC issuer URL (enables native login/callback/logout)")
	oidcClientID := flag.String("oidc-client-id", os.Getenv("PULSE_OIDC_CLIENT_ID"), "OIDC client ID")
	oidcClientSecret := flag.String("oidc-client-secret", os.Getenv("PULSE_OIDC_CLIENT_SECRET"), "Optional OIDC client secret")
	oidcRedirectURL := flag.String("oidc-redirect-url", os.Getenv("PULSE_OIDC_REDIRECT_URL"), "OIDC callback URL (e.g. https://ops.example.com/auth/callback)")
	oidcGroupsClaim := flag.String("oidc-groups-claim", os.Getenv("PULSE_OIDC_GROUPS_CLAIM"), "OIDC groups claim name or dot-path (defaults to groups)")
	oidcRoleMap := flag.String("oidc-role-map", os.Getenv("PULSE_OIDC_ROLE_MAP"), "Explicit group=role allowlist (e.g. sre-admins=admin,oncall=operator,eng=viewer)")
	dev := flag.Bool("dev", os.Getenv("PULSE_DEV") == "1", "Enable dev mode")
	flag.Parse()

	cfg := startupConfig{
		Addr:             *addr,
		DSN:              *dsn,
		CookieSecret:     os.Getenv("PULSE_COOKIE_SECRET"),
		AllowDemoAuth:    *allowDemoAuth,
		ProxyUserHeader:  *authUserHeader,
		ProxyRolesHeader: *authRolesHeader,
		OIDCIssuer:       *oidcIssuer,
		OIDCClientID:     *oidcClientID,
		OIDCClientSecret: *oidcClientSecret,
		OIDCRedirectURL:  *oidcRedirectURL,
		OIDCGroupsClaim:  *oidcGroupsClaim,
		OIDCRoleMap:      *oidcRoleMap,
	}
	if err := validateStartupConfig(cfg); err != nil {
		slog.Error("invalid startup configuration", "err", err)
		os.Exit(1)
	}

	initCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	repo, err := postgres.OpenIncidentStore(initCtx, cfg.DSN, *initDB)
	if err != nil {
		slog.Error("postgres init failed", "err", err)
		os.Exit(1)
	}
	defer func() { _ = repo.Close() }()

	var sessStore session.Store
	if *dataDir != "" {
		fs, err := session.NewFileStore(*dataDir, session.WithFileTTL(24*time.Hour))
		if err != nil {
			slog.Error("session file store init failed", "err", err)
			os.Exit(1)
		}
		sessStore = fs
	}

	a, err := buildConsoleApp(cfg, repo, sessStore, *dev)
	if err != nil {
		slog.Error("app build failed", "err", err)
		os.Exit(1)
	}

	if err := a.ListenAndServe(context.Background(), cfg.Addr); err != nil {
		slog.Error("server error", "err", err)
		os.Exit(1)
	}
}
