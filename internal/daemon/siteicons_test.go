package daemon

import (
	"net/http"
	"testing"

	"github.com/dalton-hq/semper/internal/siteicon"
)

// TestSiteIconsAreBehindTheSession: the icon route answers only a signed-in
// page, and the demo's fetcher asks no site (DECISIONS 195).
func TestSiteIconsAreBehindTheSession(t *testing.T) {
	icons := siteicon.New(siteicon.Options{Enabled: true, NoFetch: "The demo shows no site icons."})
	r := start(t, shortDir(t), func(o *Options) { o.SiteIcons = icons })
	if res := get(t, r.url+siteicon.Path+"example.com", nil); res.StatusCode != http.StatusUnauthorized {
		t.Fatalf("without a session = %d", res.StatusCode)
	}
	cookie := signIn(t, r)
	res := get(t, r.url+siteicon.Path+"example.com", cookie)
	if res.StatusCode != http.StatusNotFound {
		t.Fatalf("the demo served an icon: %d", res.StatusCode)
	}
	if csp := res.Header.Get("Content-Security-Policy"); csp == "" || res.Header.Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("headers %v", res.Header)
	}
}
