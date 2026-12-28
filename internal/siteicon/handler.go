package siteicon

import (
	"bytes"
	"context"
	"net/http"
	"strings"
	"time"
)

// csp keeps an icon inert even when it is opened on its own: no scripts, no
// requests, its own origin. The app shows icons only as <img>, which never
// runs an SVG's scripts either.
const csp = "default-src 'none'; style-src 'unsafe-inline'; frame-ancestors 'none'; sandbox"

// Handler serves icons at Path<host>, any host of the site, behind the daemon's guard (its session
// check), as an image route and not an RPC: the app shows each icon with
// <img src>, so the browser caches it and draws an SVG as an image, and
// markdown rendered to HTML can name it. A host with no icon, or any icon
// while the switch is off, is a 404, and the app keeps its glyph.
func (s *Service) Handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.Header().Set("Allow", "GET, HEAD")
			http.Error(w, "Only GET.", http.StatusMethodNotAllowed)
			return
		}
		h := w.Header()
		h.Set("Content-Security-Policy", csp)
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Cross-Origin-Resource-Policy", "same-origin")
		raw := strings.TrimPrefix(r.URL.Path, Path)
		if strings.Contains(raw, "/") {
			s.none(w, r)
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), time.Duration(maxCandidates+3)*s.o.Timeout)
		defer cancel()
		icon, err := s.Icon(ctx, raw)
		if err != nil {
			s.none(w, r)
			return
		}
		h.Set("Content-Type", icon.Type)
		h.Set("Content-Disposition", "inline")
		h.Set("Cache-Control", "private, max-age=86400")
		http.ServeContent(w, r, "", time.Time{}, bytes.NewReader(icon.Data))
	})
}

// none is a miss: the app's glyph stays. Kept a little, so a thread full of
// links to one site does not ask again on every render.
func (s *Service) none(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "private, max-age=600")
	http.NotFound(w, r)
}
