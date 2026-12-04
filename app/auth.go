package app

import (
	"context"
	"net/http"
	"slices"
)

const principalKey ctxKey = "pulse_principal"

// Principal represents an authenticated user or service identity attached to a
// request, enabling built-in RBAC route and action guards without vendor lock-in.
type Principal struct {
	ID    string   `json:"id"`
	Name  string   `json:"name"`
	Email string   `json:"email,omitempty"`
	Roles []string `json:"roles,omitempty"`
}

// HasRole reports whether p carries role (or the wildcard "admin" role).
func (p *Principal) HasRole(role string) bool {
	if p == nil {
		return false
	}
	if role == "" {
		return true
	}
	return slices.Contains(p.Roles, role) || slices.Contains(p.Roles, "admin")
}

// Authenticator extracts an optional Principal from an incoming HTTP request.
// Returning (nil, nil) treats the request as anonymous.
type Authenticator func(r *http.Request) (*Principal, error)

// WithPrincipal attaches p to ctx.
func WithPrincipal(ctx context.Context, p *Principal) context.Context {
	return context.WithValue(ctx, principalKey, p)
}

// PrincipalFromContext retrieves the Principal associated with ctx, or nil.
func PrincipalFromContext(ctx context.Context) *Principal {
	if p, ok := ctx.Value(principalKey).(*Principal); ok {
		return p
	}
	return nil
}

// RequireAuthenticated wraps next so only requests carrying a verified
// Principal may proceed; unauthenticated callers receive 401 Unauthorized.
func RequireAuthenticated(next http.Handler) http.Handler {
	return RequireRole("", next)
}

// RequireRole wraps next so only requests whose Principal satisfies role may
// proceed; unauthenticated callers receive 401 and unauthorized callers receive 403.
func RequireRole(role string, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := PrincipalFromContext(r.Context())
		if p == nil {
			http.Error(w, "Unauthorized", http.StatusUnauthorized)
			return
		}
		if !p.HasRole(role) {
			http.Error(w, "Forbidden", http.StatusForbidden)
			return
		}
		next.ServeHTTP(w, r)
	})
}
