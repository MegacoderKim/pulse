// Package assets embeds Pulse's default browser assets (HTMX, Bulma, and the
// Pulse theme stylesheet) so applications compile into a single offline-capable
// executable.
package assets

import (
	"embed"
	"io/fs"
	"net/http"
)

//go:embed static/*
var raw embed.FS

// StaticFS returns the embedded static filesystem rooted at static/.
func StaticFS() fs.FS {
	sub, err := fs.Sub(raw, "static")
	if err != nil {
		panic("pulse/assets: " + err.Error())
	}
	return sub
}

// Handler returns an http.Handler serving /_pulse/assets/* with immutable cache
// headers in production or no-cache headers in dev mode.
func Handler(devMode bool) http.Handler {
	fileServer := http.FileServer(http.FS(StaticFS()))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if devMode {
			w.Header().Set("Cache-Control", "no-store")
		} else {
			w.Header().Set("Cache-Control", "public, max-age=86400")
		}
		fileServer.ServeHTTP(w, r)
	})
}
