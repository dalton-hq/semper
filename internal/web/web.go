// Package web embeds the built web app.
//
// `vite build` writes the app to internal/web/dist/app (ignored by git).
// A placeholder page is committed in dist/placeholder, so the binary builds
// and tests run on a clean clone without Node.
package web

import (
	"embed"
	"io/fs"
	"net/http"
	"path"
	"strings"
)

//go:embed all:dist
var distFS embed.FS

// Assets returns the web app's files, rooted at its index.html.
// built is false when only the placeholder page is embedded.
func Assets() (assets fs.FS, built bool) {
	return pick(distFS)
}

func pick(tree fs.FS) (fs.FS, bool) {
	if app, err := fs.Sub(tree, "dist/app"); err == nil {
		if _, err := fs.Stat(app, "index.html"); err == nil {
			return app, true
		}
	}
	ph, err := fs.Sub(tree, "dist/placeholder")
	if err != nil {
		// Only fails for an invalid path, which "dist/placeholder" is not.
		return tree, false
	}
	return ph, false
}

// SPA serves the app: files as they are, and index.html for any other path
// without a file extension, so client routes like /agent/x load the app.
// Hashed assets are cached for good; index.html never is.
func SPA(assets fs.FS) http.Handler {
	files := http.FileServer(http.FS(assets))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		name := strings.TrimPrefix(path.Clean(r.URL.Path), "/")
		if name != "" {
			if info, err := fs.Stat(assets, name); err == nil && !info.IsDir() {
				if strings.HasPrefix(name, "assets/") {
					w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
				}
				files.ServeHTTP(w, r)
				return
			}
			if path.Ext(name) != "" {
				http.NotFound(w, r)
				return
			}
		}
		index, err := fs.ReadFile(assets, "index.html")
		if err != nil {
			http.Error(w, "The web app is missing from this build.", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-cache")
		w.Write(index)
	})
}
