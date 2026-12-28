// Package licenses carries the licenses of the code from others that Semper
// ships (DECISIONS 161): the Go modules linked into semper, the web app's npm
// packages and Electron, each with its full license text.
//
// THIRD_PARTY_LICENSES.txt is made by tools/release/notices.py (make notices)
// and committed; make check and make release fail when it is stale. The
// release archives and the desktop apps carry the same file next to the
// program, and the daemon serves it at Path for Settings' "Open-source
// licenses" link.
package licenses

import (
	"bytes"
	_ "embed"
	"net/http"
	"strings"
	"time"
)

// Path is where the daemon serves the file. It holds nothing secret, so it
// needs no session (api.Guard), which lets the desktop app open it in the
// browser.
const Path = "/licenses.txt"

//go:embed THIRD_PARTY_LICENSES.txt
var text []byte

// Text returns the file.
func Text() []byte { return text }

// Handler serves the file as plain text, to GET and HEAD.
func Handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.Header().Set("Allow", "GET, HEAD")
			http.Error(w, "Only GET and HEAD.", http.StatusMethodNotAllowed)
			return
		}
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.Header().Set("Cache-Control", "no-cache")
		http.ServeContent(w, r, "", time.Time{}, bytes.NewReader(text))
	})
}

// Packages is one part of the build and how many packages from others it
// ships, as the file's "Every package" list counts them.
type Packages struct {
	Where string // "The semper program, Go"
	Count int
}

// OwnFile is a file from others in Semper's own code, as the file's first
// part (THIRD_PARTY_NOTICES.md) lists it.
type OwnFile struct{ What, License string }

// Summary reads the file's list of every package, by part of the build, and
// the files from others in Semper's own code, for Settings, Usage
// (DECISIONS 183). make notices keeps the file true of the build.
func Summary() ([]Packages, []OwnFile) {
	var groups []Packages
	var files []OwnFile
	lines := strings.Split(string(text), "\n")
	inList, inTable := false, false
	for _, l := range lines {
		switch {
		case l == "Every package":
			inList = true
			continue
		case inList && strings.HasPrefix(l, "===="):
			inList = false
		case inList && strings.HasSuffix(l, ":") && !strings.HasPrefix(l, " "):
			groups = append(groups, Packages{Where: strings.TrimSuffix(l, ":")})
		case inList && strings.HasPrefix(l, "  ") && strings.TrimSpace(l) != "" && len(groups) > 0:
			groups[len(groups)-1].Count++
		case strings.HasPrefix(l, "| What | Where | License |"):
			inTable = len(files) == 0 // the first part's table only
		case inTable && strings.HasPrefix(l, "| ---"):
		case inTable && strings.HasPrefix(l, "| "):
			cells := strings.Split(strings.Trim(l, "| "), " | ")
			if len(cells) == 3 {
				license, _, _ := strings.Cut(cells[2], ", ") // the license's name, without where its text is
				files = append(files, OwnFile{What: cells[0], License: strings.TrimSpace(license)})
			}
		case inTable:
			inTable = false
		}
	}
	return groups, files
}
