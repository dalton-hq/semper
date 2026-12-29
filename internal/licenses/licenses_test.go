package licenses

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestTheFileIsEmbedded(t *testing.T) {
	text := string(Text())
	for _, want := range []string{
		"Third-party licenses in Semper",
		"Go standard library",
		"modernc.org/sqlite",
		"react",
		"Electron",
		"electron-updater",
		"LICENSES.chromium.html",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("THIRD_PARTY_LICENSES.txt lacks %q: run make notices", want)
		}
	}
}

func TestHandlerServesPlainText(t *testing.T) {
	for _, tc := range []struct {
		method   string
		wantCode int
		wantBody bool
	}{
		{http.MethodGet, http.StatusOK, true},
		{http.MethodHead, http.StatusOK, false},
		{http.MethodPost, http.StatusMethodNotAllowed, false},
		{http.MethodDelete, http.StatusMethodNotAllowed, false},
	} {
		t.Run(tc.method, func(t *testing.T) {
			w := httptest.NewRecorder()
			Handler().ServeHTTP(w, httptest.NewRequest(tc.method, Path, nil))
			if w.Code != tc.wantCode {
				t.Fatalf("%s %s = %d, want %d", tc.method, Path, w.Code, tc.wantCode)
			}
			if tc.wantCode != http.StatusOK {
				if got := w.Header().Get("Allow"); got != "GET, HEAD" {
					t.Errorf("Allow = %q", got)
				}
				return
			}
			if got := w.Header().Get("Content-Type"); got != "text/plain; charset=utf-8" {
				t.Errorf("Content-Type = %q", got)
			}
			if got := w.Body.String(); tc.wantBody != (got == string(Text())) {
				t.Errorf("body is %d bytes, want the file: %v", len(got), tc.wantBody)
			}
		})
	}
}

func TestPathIsAFileNotAnAppRoute(t *testing.T) {
	// The web app's routes have no extension (internal/web.SPA), so this never shadows one.
	if Path != "/licenses.txt" {
		t.Errorf("Path = %q: the Settings link (web/src/lib/version.ts) uses /licenses.txt", Path)
	}
}

func TestSummaryCountsEveryPart(t *testing.T) {
	groups, files := Summary()
	if len(groups) < 3 {
		t.Fatalf("groups = %+v, want the Go program, the web app and the desktop apps", groups)
	}
	total := 0
	for _, g := range groups {
		if g.Count == 0 || g.Where == "" {
			t.Errorf("empty group %+v", g)
		}
		total += g.Count
	}
	// Every listed package has its own block further down.
	if blocks := strings.Count(string(text), "\nLicense: "); blocks < total {
		t.Errorf("the list names %d packages and the file has %d license blocks", total, blocks)
	}
	if len(files) == 0 {
		t.Fatal("no files from others: want the notices table's rows")
	}
	for _, f := range files {
		if f.What == "" || f.License == "" || strings.ContainsAny(f.License, "`,") {
			t.Errorf("file %+v, want a name and the license's name alone", f)
		}
	}
}
