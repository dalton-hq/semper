package daemon

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"

	"connectrpc.com/connect"

	semperv1 "github.com/dalton-hq/semper/gen/semper/v1"
	"github.com/dalton-hq/semper/internal/siteicon"
)

// TestSecurityAServerOnAnotherPortCannotUseTheCookie: a browser sends
// Semper's cookie to every port on 127.0.0.1 (DECISIONS 373). This is such a
// server: it has the cookie from a visit, and tries every call there is.
func TestSecurityAServerOnAnotherPortCannotUseTheCookie(t *testing.T) {
	icons := siteicon.New(siteicon.Options{Enabled: true, NoFetch: "The demo shows no site icons."})
	r := start(t, shortDir(t), func(o *Options) { o.SiteIcons = icons })
	me := signIn(t, r)
	kept, err := apiClient(r, me).UploadAttachment(context.Background(), connect.NewRequest(&semperv1.UploadAttachmentRequest{Name: "a.txt", Data: []byte("private words")}))
	if err != nil {
		t.Fatal(err)
	}

	var stolen []*http.Cookie
	hostile := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, req *http.Request) { stolen = req.Cookies() }))
	defer hostile.Close()
	visit, _ := http.NewRequest("GET", hostile.URL, nil)
	for _, c := range me.Cookies() {
		visit.AddCookie(c) // as the browser does
	}
	if res, err := http.DefaultClient.Do(visit); err != nil || len(stolen) == 0 {
		t.Fatalf("the visit brought no cookie (%v)", err)
	} else {
		res.Body.Close()
	}

	try := func(method, path, body string) *http.Response {
		req, _ := http.NewRequest(method, r.url+path, strings.NewReader(body))
		for _, c := range stolen {
			req.AddCookie(c)
		}
		req.Header.Set("Origin", r.url)
		req.Header.Set("Referer", r.url+"/")
		req.Header.Set("Sec-Fetch-Site", "same-origin")
		req.Header.Set("Content-Type", "application/json")
		res, err := http.DefaultTransport.RoundTrip(req)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { res.Body.Close() })
		return res
	}
	methods := semperv1.File_semper_v1_semper_proto.Services().ByName("SemperService").Methods()
	if methods.Len() < 50 {
		t.Fatalf("only %d calls", methods.Len())
	}
	for i := range methods.Len() {
		path := "/semper.v1.SemperService/" + string(methods.Get(i).Name())
		if res := try("POST", path, "{}"); res.StatusCode != http.StatusUnauthorized {
			t.Errorf("%s with the cookie alone = %d, want 401", path, res.StatusCode)
		}
	}
	for _, path := range []string{"/attachments/" + kept.Msg.Attachment.Id, siteicon.Path + "example.com"} {
		if res := try("GET", path, ""); res.StatusCode != http.StatusUnauthorized {
			t.Errorf("%s with the cookie alone = %d, want 401", path, res.StatusCode)
		}
	}
	// What the cookie does open is the app itself, the same for everyone.
	page := try("GET", "/", "")
	var b bytes.Buffer
	b.ReadFrom(page.Body)
	if strings.Contains(b.String(), "data-key") || strings.Contains(b.String(), "private words") {
		t.Error("the app's page gives the cookie's holder something of the person's")
	}
}

// TestAPageStaysSignedInWhenSemperRestarts: an update restarts Semper under
// an open page. The page goes on with the sign-in it has.
func TestAPageStaysSignedInWhenSemperRestarts(t *testing.T) {
	dir := shortDir(t)
	r := start(t, dir, nil)
	me := signIn(t, r)
	u, err := url.Parse(r.url)
	if err != nil {
		t.Fatal(err)
	}
	port, err := strconv.Atoi(u.Port())
	if err != nil {
		t.Fatal(err)
	}
	r.cancel()
	<-r.errc
	r.errc <- nil // the cleanup reads it once more

	r2 := start(t, dir, func(o *Options) { o.Port = port })
	if _, err := apiClient(r2, me).GetSnapshot(context.Background(), connect.NewRequest(&semperv1.GetSnapshotRequest{})); err != nil {
		t.Errorf("the open page after a restart: %v", err)
	}
}
