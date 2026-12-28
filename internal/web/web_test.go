package web

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io/fs"
	"net/http/httptest"
	"os"
	"path"
	"regexp"
	"strings"
	"testing"
	"testing/fstest"
)

func TestPickServesTheBuiltAppWhenPresent(t *testing.T) {
	tree := fstest.MapFS{
		"dist/app/index.html":         {Data: []byte("app")},
		"dist/app/assets/main.js":     {Data: []byte("js")},
		"dist/placeholder/index.html": {Data: []byte("placeholder")},
	}
	assets, built := pick(tree)
	if !built {
		t.Fatal("built = false, want true when dist/app/index.html exists")
	}
	assertFile(t, assets, "index.html", "app")
	assertFile(t, assets, "assets/main.js", "js")
}

func TestPickFallsBackToThePlaceholder(t *testing.T) {
	tests := map[string]fstest.MapFS{
		"no app folder": {
			"dist/placeholder/index.html": {Data: []byte("placeholder")},
		},
		"app folder without index": {
			"dist/app/assets/main.js":     {Data: []byte("js")},
			"dist/placeholder/index.html": {Data: []byte("placeholder")},
		},
	}
	for name, tree := range tests {
		t.Run(name, func(t *testing.T) {
			assets, built := pick(tree)
			if built {
				t.Fatal("built = true, want false")
			}
			assertFile(t, assets, "index.html", "placeholder")
		})
	}
}

func TestEmbeddedTreeAlwaysHasAnIndex(t *testing.T) {
	assets, _ := Assets()
	if _, err := fs.Stat(assets, "index.html"); err != nil {
		t.Fatalf("embedded assets have no index.html: %v", err)
	}
}

func assertFile(t *testing.T, fsys fs.FS, name, want string) {
	t.Helper()
	b, err := fs.ReadFile(fsys, name)
	if err != nil {
		t.Fatalf("read %s: %v", name, err)
	}
	if string(b) != want {
		t.Errorf("%s = %q, want %q", name, b, want)
	}
}

func TestSPAServesFilesAndTheIndexForRoutes(t *testing.T) {
	app := fstest.MapFS{
		"index.html":       {Data: []byte("<!doctype html>index")},
		"assets/app-1.js":  {Data: []byte("js")},
		"favicon.svg":      {Data: []byte("<svg/>")},
		"assets/sub/x.css": {Data: []byte("css")},
	}
	h := SPA(app)
	tests := []struct {
		path, body, cache string
		code              int
	}{
		{"/", "<!doctype html>index", "no-cache", 200},
		{"/agent/hermes:a", "<!doctype html>index", "no-cache", 200},
		{"/run/run_1", "<!doctype html>index", "no-cache", 200},
		{"/assets/app-1.js", "js", "public, max-age=31536000, immutable", 200},
		{"/favicon.svg", "<svg/>", "", 200},
		{"/assets/missing.js", "", "", 404},
		{"/../../etc/passwd", "<!doctype html>index", "no-cache", 200}, // never leaves the app
	}
	for _, tt := range tests {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest("GET", tt.path, nil))
		if w.Code != tt.code {
			t.Errorf("%s: %d, want %d", tt.path, w.Code, tt.code)
			continue
		}
		if tt.code == 200 && w.Body.String() != tt.body {
			t.Errorf("%s: body %q, want %q", tt.path, w.Body.String(), tt.body)
		}
		if tt.cache != "" && w.Header().Get("Cache-Control") != tt.cache {
			t.Errorf("%s: Cache-Control %q, want %q", tt.path, w.Header().Get("Cache-Control"), tt.cache)
		}
	}
}

// TestTheBuiltAppHasItsIcons: the page the daemon serves links its favicon,
// its PNG fallback and its touch icon, and each is in the build (DECISIONS
// 115). Skipped on a clean clone, where only the placeholder is embedded.
func TestTheBuiltAppHasItsIcons(t *testing.T) {
	assets, built := Assets()
	if !built {
		t.Skip("the web app is not built (make build)")
	}
	index, err := fs.ReadFile(assets, "index.html")
	if err != nil {
		t.Fatal(err)
	}
	links := regexp.MustCompile(`<link rel="(icon|apple-touch-icon)"[^>]*href="([^"]+)"`).FindAllStringSubmatch(string(index), -1)
	kinds := map[string]bool{}
	for _, l := range links {
		href := l[2]
		if !strings.HasPrefix(href, "/assets/") {
			t.Errorf("%s points outside the app's assets: %s", l[1], href)
			continue
		}
		if _, err := fs.Stat(assets, strings.TrimPrefix(href, "/")); err != nil {
			t.Errorf("%s %s is not in the build: %v", l[1], href, err)
		}
		kinds[l[1]+path.Ext(href)] = true
	}
	for _, want := range []string{"icon.svg", "icon.png", "apple-touch-icon.png"} {
		if !kinds[want] {
			t.Errorf("index.html has no %s link; found %v", want, kinds)
		}
	}
}

// removedLogos is testdata/logos/removed.json: the third-party logos Semper took
// out (DECISIONS 173), by file name and by the start of each one's path.
type removedLogos struct {
	Files []string `json:"files"`
	Paths []string `json:"paths"`
}

func readRemovedLogos(t *testing.T) removedLogos {
	t.Helper()
	raw, err := os.ReadFile("../../testdata/logos/removed.json")
	if err != nil {
		t.Fatal(err)
	}
	var r removedLogos
	if err := json.Unmarshal(raw, &r); err != nil {
		t.Fatalf("testdata/logos/removed.json: %v", err)
	}
	if len(r.Files) == 0 || len(r.Paths) == 0 {
		t.Fatal("testdata/logos/removed.json lists nothing")
	}
	return r
}

// permittedMark is one logo of another's that the app may ship: a file as it
// was fetched, from its owner or from an icon set (testdata/logos/permitted.json,
// DECISIONS 185, 187).
type permittedMark struct {
	Owner  string `json:"owner"`
	Shows  string `json:"shows"`
	File   string `json:"file"`
	SHA256 string `json:"sha256"`
	Source string `json:"source"`
	Rule   string `json:"rule"`
	Read   string `json:"read"`
	// Basis is why it shows: "owner's guideline <url>" or "common use, not approved by its owner".
	Basis string `json:"basis"`
	// From is whose file it is: "owner", or the free set it comes from.
	From string `json:"from"`
	// Draw is how it shows: "as-is", the file emitted into the build and
	// shown as an image in its own colors (DECISIONS 188).
	Draw string `json:"draw"`
	// Path is the start of its first path, for an SVG.
	Path string `json:"path"`
}

// markBasis matches the two reasons a mark may show.
var markBasis = regexp.MustCompile(`^(owner's guideline https://\S+|common use, not approved by its owner)$`)

func readPermittedMarks(t *testing.T) []permittedMark {
	t.Helper()
	raw, err := os.ReadFile("../../testdata/logos/permitted.json")
	if err != nil {
		t.Fatal(err)
	}
	var p struct {
		Marks []permittedMark `json:"marks"`
	}
	if err := json.Unmarshal(raw, &p); err != nil {
		t.Fatalf("testdata/logos/permitted.json: %v", err)
	}
	if len(p.Marks) == 0 {
		t.Fatal("testdata/logos/permitted.json lists nothing")
	}
	return p.Marks
}

// permittedAs reports whether a built file is a permitted mark shown as it
// is: named as Vite names that file (name-hash.ext) and holding the same
// bytes.
func permittedAs(name string, data []byte, permitted []permittedMark) bool {
	sum := sha256.Sum256(data)
	got := hex.EncodeToString(sum[:])
	base := path.Base(name)
	for _, m := range permitted {
		if m.Draw != "as-is" {
			continue
		}
		file := path.Base(m.File)
		stem := strings.TrimSuffix(file, path.Ext(file))
		if strings.HasPrefix(base, stem+"-") && path.Ext(base) == path.Ext(file) && got == m.SHA256 {
			return true
		}
	}
	return false
}

// brandImage matches the only images of Semper's own the app may ship, from
// assets/brand, as Vite names them (name-hash.ext).
var brandImage = regexp.MustCompile(`^assets/(favicon|favicon-32|apple-touch-icon|semper-wordmark|semper-wordmark-white|semper-bot)-[A-Za-z0-9_-]+\.(svg|png)$`)

var imageFile = regexp.MustCompile(`(?i)\.(svg|png|jpe?g|gif|webp|ico|avif)$`)

// thirdPartyLogos lists what in a built app is neither Semper's own nor a
// permitted mark as its owner made it: an image that is not from assets/brand
// and not a permitted file with its bytes unchanged, a file named like a
// removed logo, or a removed logo's path inside the code or the styles.
func thirdPartyLogos(assets fs.FS, removed removedLogos, permitted []permittedMark) ([]string, error) {
	var found []string
	err := fs.WalkDir(assets, ".", func(name string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		base := path.Base(name)
		// A permitted mark, its bytes unchanged, is not a removed logo even when
		// its name starts like one (slack-icon.svg and the removed slack.svg).
		isPermitted := false
		if imageFile.MatchString(name) && !brandImage.MatchString(name) {
			data, err := fs.ReadFile(assets, name)
			if err != nil {
				return err
			}
			isPermitted = permittedAs(name, data, permitted)
			if !isPermitted {
				found = append(found, fmt.Sprintf("%s is not one of Semper's own images, nor a permitted mark as its owner made it", name))
			}
		}
		for _, f := range removed.Files {
			stem := strings.TrimSuffix(f, path.Ext(f))
			if !isPermitted && (base == f || strings.HasPrefix(base, stem+"-") && path.Ext(base) == path.Ext(f)) {
				found = append(found, fmt.Sprintf("%s is a removed logo (%s)", name, f))
			}
		}
		if ext := path.Ext(name); ext == ".js" || ext == ".css" || ext == ".html" || ext == ".svg" {
			data, err := fs.ReadFile(assets, name)
			if err != nil {
				return err
			}
			for _, p := range removed.Paths {
				if strings.Contains(string(data), p) {
					found = append(found, fmt.Sprintf("%s draws a removed logo (%s)", name, p))
				}
			}
		}
		return nil
	})
	return found, err
}

func TestThirdPartyLogosFindsWhatWasTakenOut(t *testing.T) {
	removed := readRemovedLogos(t)
	permitted := readPermittedMarks(t)
	// The owners' files, as the app holds them.
	own := func(file string) []byte {
		t.Helper()
		data, err := os.ReadFile("../../" + file)
		if err != nil {
			t.Fatal(err)
		}
		return data
	}
	github, hermes := own("web/src/assets/marks/github/GitHub_Invertocat_Black.svg"), own("web/src/assets/marks/hermes-agent/icon-master.svg")
	linkedin, gmail := own("web/src/assets/marks/linkedin/LI-In-Bug.png"), own("web/src/assets/marks/google/gmail_2020q4/192px.svg")
	xWhite := own("web/src/assets/marks/wikimedia/X_logo_2023_(white).svg")
	slack := own("web/src/assets/marks/gilbarbara/slack-icon.svg")
	tests := []struct {
		name string
		tree fstest.MapFS
		want int
	}{
		{"Semper's own", fstest.MapFS{
			"index.html":                         {Data: []byte("<html>")},
			"assets/index-abc.js":                {Data: []byte(`const g="M4.25 3.25h7.5"`)},
			"assets/favicon-DNA1qVDP.svg":        {Data: []byte("<svg/>")},
			"assets/favicon-32-BhPQOs15.png":     {Data: []byte("png")},
			"assets/semper-wordmark-CSHA.svg":    {Data: []byte("<svg/>")},
			"assets/semper-wordmark-white-C.svg": {Data: []byte("<svg/>")},
			"assets/semper-bot-B7q.svg":          {Data: []byte("<svg/>")},
		}, 0},
		{"a provider logo file", fstest.MapFS{"assets/hermesagent-Bx1.svg": {Data: []byte("<svg/>")}}, 2},
		{"a logo inlined in the code", fstest.MapFS{"assets/index-abc.js": {Data: []byte(`x="data:image/svg+xml,<path d='` + removed.Paths[0] + `'/>"`)}}, 1},
		{"a service mark in the code", fstest.MapFS{"assets/index-abc.js": {Data: []byte(`slack:"` + removed.Paths[len(removed.Paths)-5] + `"`)}}, 1},
		{"any other image", fstest.MapFS{"assets/someone-else-1a2.png": {Data: []byte("png")}}, 1},
		// DECISIONS 185: a mark's own file, unchanged, passes. Nothing else does.
		{"permitted marks as their owners made them", fstest.MapFS{
			"assets/GitHub_Invertocat_Black-Ab12Cd34.svg": {Data: github},
			"assets/icon-master-Zz99Yy88.svg":             {Data: hermes},
		}, 0},
		{"a permitted mark that was changed", fstest.MapFS{"assets/GitHub_Invertocat_Black-Ab12Cd34.svg": {Data: append([]byte("<!-- recolored -->"), github...)}}, 1},
		{"another file under a permitted mark's name", fstest.MapFS{"assets/icon-master-Zz99Yy88.svg": {Data: []byte("<svg/>")}}, 1},
		{"a permitted mark's bytes under another name", fstest.MapFS{"assets/claude-Zz99Yy88.svg": {Data: github}}, 2},
		{"an icon set's GitHub drawing, by its path", fstest.MapFS{"assets/index-abc.js": {Data: []byte(`github:"M12 .297c-6.63 0-12 5.3"`)}}, 1},
		// DECISIONS 188: every link mark is a file in its own colors, as it was fetched.
		{"full-color files as they were fetched", fstest.MapFS{
			"assets/LI-In-Bug-Qq11Ww22.png":           {Data: linkedin},
			"assets/192px-Rr22Tt33.svg":               {Data: gmail},
			"assets/X_logo_2023_(white)-Uu44Vv55.svg": {Data: xWhite},
		}, 0},
		// gilbarbara's slack-icon.svg, as Vite names it, starts like the removed slack.svg: its bytes say it is the permitted file.
		{"Slack's permitted file, named like a removed one", fstest.MapFS{"assets/slack-icon-DXaIYxxr.svg": {Data: slack}}, 0},
		{"another file named like the removed slack.svg", fstest.MapFS{"assets/slack-icon-DXaIYxxr.svg": {Data: []byte("<svg/>")}}, 2},
		{"a full-color file under another name", fstest.MapFS{"assets/gmail-Qq11Ww22.svg": {Data: gmail}}, 1},
		{"the one-color drawings that came out, inside the code", fstest.MapFS{"assets/index-abc.js": {Data: []byte(`gmail:"M24 5.457v13.909c0 .904",x:"M14.234 10.162 22.977 0"`)}}, 2},
		{"LinkedIn's black file, no longer listed", fstest.MapFS{"assets/InBug-Black-Qq11Ww22.png": {Data: []byte("png")}}, 1},
		{"a drawing no one permitted, inside the code", fstest.MapFS{"assets/index-abc.js": {Data: []byte(`discord:"M20.317 4.3698a19.7913 19.7913 0 00-4.8851"`)}}, 1},
		{"Claude's mark, by its file", fstest.MapFS{"assets/claude-Ab12Cd34.svg": {Data: []byte("<svg/>")}}, 2},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			found, err := thirdPartyLogos(tt.tree, removed, permitted)
			if err != nil {
				t.Fatal(err)
			}
			if len(found) != tt.want {
				t.Errorf("found %d, want %d: %v", len(found), tt.want, found)
			}
		})
	}
}

// TestPermittedMarksNameTheirBasis: every mark in the list says why it shows,
// whose file it is and how it is drawn, and its file holds the bytes on record.
func TestPermittedMarksNameTheirBasis(t *testing.T) {
	guideline := map[string]bool{"GitHub": true, "Linear": true, "SpaceXSI": true}
	from := map[string]bool{"owner": true, "gilbarbara/logos": true, "Wikimedia Commons": true}
	grokSource := regexp.MustCompile(`^https://([a-z0-9-]+\.)*x\.ai/`)
	for _, m := range readPermittedMarks(t) {
		if !markBasis.MatchString(m.Basis) {
			t.Errorf("%s: basis %q is neither its owner's guideline nor common use", m.File, m.Basis)
		}
		if got := strings.HasPrefix(m.Basis, "owner's guideline "); got != guideline[m.Owner] {
			t.Errorf("%s: basis %q for %s", m.File, m.Basis, m.Owner)
		}
		// Every mark is a file shown as it is, in its own colors (DECISIONS 188).
		if m.Draw != "as-is" {
			t.Errorf("%s: shows %q, want the file as-is", m.File, m.Draw)
		}
		dots := m.Shows == "provider:dots"
		if !from[m.From] && !(dots && m.From == "svgl") {
			t.Errorf("%s: from %q, want the owner or a free set", m.File, m.From)
		}
		if low := strings.ToLower(m.Source); m.From != "owner" && !dots && !strings.Contains(low, "cc0") && !strings.Contains(low, "public domain") {
			t.Errorf("%s: a file from %s must be CC0 or public domain, and say so", m.File, m.From)
		}
		if !strings.HasPrefix(m.Source, "https://") || m.Read == "" || m.Rule == "" {
			t.Errorf("%s: source, rule and the day it was read must be on record", m.File)
		}
		low := strings.ToLower(m.Owner + " " + m.File)
		claude := m.Shows == "provider:claude"
		if claude || strings.Contains(low, "claude") || strings.Contains(low, "anthropic") {
			if !claude || m.Owner != "Anthropic" || m.From != "gilbarbara/logos" || m.File != "web/src/assets/marks/gilbarbara/claude-icon.svg" {
				t.Errorf("%s: unexpected Claude mark", m.File)
			}
		}
		if dots || strings.Contains(low, "openai") {
			if !dots || m.Owner != "OpenAI" || m.From != "svgl" || !strings.Contains(m.Source, "MIT") ||
				(m.File != "web/src/assets/marks/svgl/openai-light.svg" && m.File != "web/src/assets/marks/svgl/openai-dark.svg") {
				t.Errorf("%s: unexpected OpenAI mark", m.File)
			}
		}
		if (claude || dots) && m.Basis != "common use, not approved by its owner" {
			t.Errorf("%s: its basis is common use (DECISIONS 401)", m.File)
		}
		// Grok's mark only as Grok Bot's tile, and only SpaceXSI's own file from its kit (DECISIONS 188).
		if strings.Contains(low, "grok") || strings.Contains(low, "spacex") || strings.Contains(low, "x.ai") || m.Shows == "provider:grokbot" {
			if m.Shows != "provider:grokbot" || m.From != "owner" || !strings.HasPrefix(m.File, "web/src/assets/marks/grok/") || !grokSource.MatchString(m.Source) {
				t.Errorf("%s: a Grok mark is SpaceXSI's own kit file, under assets/marks/grok, as Grok Bot's tile", m.File)
			}
		}
		data, err := os.ReadFile("../../" + m.File)
		if err != nil {
			t.Errorf("%s: %v", m.File, err)
			continue
		}
		sum := sha256.Sum256(data)
		if got := hex.EncodeToString(sum[:]); got != m.SHA256 {
			t.Errorf("%s: sha256 %s, the list says %s", m.File, got, m.SHA256)
		}
		if strings.HasSuffix(m.File, ".svg") && (m.Path == "" || !strings.Contains(string(data), m.Path)) {
			t.Errorf("%s: the list's path %q is not in the file", m.File, m.Path)
		}
	}
}

// TestTheBuiltAppShowsNoThirdPartyLogo: the app the daemon serves carries no
// one else's logo (DECISIONS 173) but the permitted marks: each a file byte
// for byte (DECISIONS 185, 187, 188). Skipped on a clean clone, where only
// the placeholder is embedded; make check builds the app first.
func TestTheBuiltAppShowsNoThirdPartyLogo(t *testing.T) {
	assets, built := Assets()
	if !built {
		t.Skip("the web app is not built (make build)")
	}
	found, err := thirdPartyLogos(assets, readRemovedLogos(t), readPermittedMarks(t))
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range found {
		t.Error(f)
	}
}

// siteIcons is testdata/logos/site-icons.json (DECISIONS 195): site icons
// arrive at runtime from the daemon's route, and no favicon service is named.
type siteIcons struct {
	Route string   `json:"route"`
	Never []string `json:"never"`
}

func readSiteIcons(t *testing.T) siteIcons {
	t.Helper()
	raw, err := os.ReadFile("../../testdata/logos/site-icons.json")
	if err != nil {
		t.Fatal(err)
	}
	var s siteIcons
	if err := json.Unmarshal(raw, &s); err != nil {
		t.Fatalf("testdata/logos/site-icons.json: %v", err)
	}
	if s.Route != "/siteicons/" || len(s.Never) < 5 {
		t.Fatalf("testdata/logos/site-icons.json: %+v", s)
	}
	return s
}

// faviconServices is every place a built app asks a favicon service for an
// icon, or ships a file under the icons' route: a site icon only ever comes
// from the daemon, at runtime.
func faviconServices(assets fs.FS, s siteIcons) ([]string, error) {
	var found []string
	err := fs.WalkDir(assets, ".", func(name string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		if strings.Contains("/"+name, s.Route) {
			found = append(found, fmt.Sprintf("%s: a site icon in the build; icons come from the daemon at runtime", name))
		}
		if ext := path.Ext(name); ext == ".js" || ext == ".css" || ext == ".html" {
			data, err := fs.ReadFile(assets, name)
			if err != nil {
				return err
			}
			for _, n := range s.Never {
				if strings.Contains(string(data), n) {
					found = append(found, fmt.Sprintf("%s asks a favicon service (%s): it would learn every link", name, n))
				}
			}
		}
		return nil
	})
	return found, err
}

func TestFaviconServicesFindsWhatItMust(t *testing.T) {
	s := readSiteIcons(t)
	fake := fstest.MapFS{
		"index.html":            {Data: []byte("<html></html>")},
		"assets/app.js":         {Data: []byte(`img.src = "https://www.google.com/s2/favicons?domain=" + host`)},
		"assets/ok.js":          {Data: []byte(`img.src = "/siteicons/" + host`)},
		"siteicons/example.com": {Data: []byte("png")},
	}
	found, err := faviconServices(fake, s)
	if err != nil {
		t.Fatal(err)
	}
	if len(found) != 2 {
		t.Fatalf("found %v, want the service and the shipped icon", found)
	}
}

func TestTheBuiltAppAsksNoFaviconService(t *testing.T) {
	assets, built := Assets()
	if !built {
		t.Skip("the web app is not built (make build)")
	}
	found, err := faviconServices(assets, readSiteIcons(t))
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range found {
		t.Error(f)
	}
}
