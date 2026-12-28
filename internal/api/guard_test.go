package api

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/dalton-hq/semper/internal/licenses"
)

type memSessions struct {
	mu   sync.Mutex
	rows map[string]time.Time // hash → expires
}

func (m *memSessions) Create(_ context.Context, hash string, created, expires time.Time, _ string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.rows == nil {
		m.rows = map[string]time.Time{}
	}
	m.rows[hash] = expires
	return nil
}

func (m *memSessions) Valid(_ context.Context, hash string, now time.Time) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	exp, ok := m.rows[hash]
	return ok && now.Before(exp), nil
}

func (m *memSessions) Delete(_ context.Context, hash string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.rows, hash)
	return nil
}

const port = 7724

const (
	apiCall  = "/semper.v1.SemperService/GetSnapshot"
	keptFile = "/attachments/abc"
)

// testKey stands for ~/.semper/session.key.
var testKey = []byte("0123456789abcdef0123456789abcdef")

// guardOn is a guard on its own sessions, or on those of an earlier run.
func guardOn(sess *memSessions, now *time.Time, port int) (*Guard, http.Handler) {
	g := NewGuard(GuardOptions{Port: port, Sessions: sess, Key: testKey, Now: func() time.Time { return *now }})
	say := func(words string) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write([]byte(words)) })
	}
	private := http.NewServeMux()
	private.Handle(apiPrefix, say("private"))
	private.Handle(AttachmentsPath, say("private"))
	private.Handle(licenses.Path, say("inner"))
	return g, g.Wrap(private, say("inner"))
}

func newGuard() (*Guard, *memSessions, *time.Time, http.Handler) {
	now := time.Date(2026, 11, 13, 9, 0, 0, 0, time.UTC)
	sess := &memSessions{}
	g, h := guardOn(sess, &now, port)
	return g, sess, &now, h
}

func do(h http.Handler, method, target string, set func(r *http.Request)) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, target, nil)
	r.Host = "127.0.0.1:7724"
	if set != nil {
		set(r)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

// aPage is what a signed-in page has: the cookie the browser sends everywhere
// on 127.0.0.1, and the key only this origin can read.
type aPage struct {
	cookie *http.Cookie
	key    string
}

var keyInPage = regexp.MustCompile(`data-key="([A-Za-z0-9_-]{43})"`)

// signIn swaps a fresh code for a cookie and a key, as a browser does.
func signIn(t *testing.T, g *Guard, h http.Handler) aPage {
	t.Helper()
	return follow(t, h, "/auth?code="+mustCode(t, g))
}

func follow(t *testing.T, h http.Handler, link string) aPage {
	t.Helper()
	w := do(h, "GET", link, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("auth = %d, want 200", w.Code)
	}
	m := keyInPage.FindStringSubmatch(w.Body.String())
	if m == nil {
		t.Fatal("the sign-in page gives no key")
	}
	for _, c := range w.Result().Cookies() {
		if c.Name == "semper_session_7724" {
			return aPage{cookie: c, key: m[1]}
		}
	}
	t.Fatal("no session cookie")
	return aPage{}
}

// call is the API call the page makes: from its origin, with what it has.
func (p aPage) call(run string) func(r *http.Request) {
	return func(r *http.Request) {
		r.Header.Set("Origin", "http://127.0.0.1:7724")
		r.AddCookie(p.cookie)
		r.Header.Set("Semper-Proof", Proof(p.key, run))
	}
}

func runOf(h http.Handler) string {
	return do(h, "GET", "/session", nil).Header().Get("Semper-Run")
}

func TestSecurityWrongHostIsRefused(t *testing.T) {
	_, _, _, h := newGuard()
	for _, host := range []string{"evil.example", "127.0.0.1:9999", "127.0.0.1.nip.io:7724", "localhost.evil:7724", ""} {
		w := do(h, "GET", "/", func(r *http.Request) { r.Host = host })
		if w.Code != http.StatusForbidden {
			t.Errorf("Host %q: %d, want 403", host, w.Code)
		}
	}
	if w := do(h, "GET", "/", nil); w.Code == http.StatusForbidden {
		t.Error("127.0.0.1 refused")
	}
}

// localhost can lead to [::1], where another program may listen, and a page's
// key belongs to one origin: Semper has one address, 127.0.0.1.
func TestSecurityLocalhostGoesToTheOneAddress(t *testing.T) {
	g, sess, _, h := newGuard()
	local := func(r *http.Request) { r.Host = "localhost:7724" }
	code := mustCode(t, g)
	for path, want := range map[string]string{
		"/":                       "http://127.0.0.1:7724/",
		"/agent/x?tab=1":          "http://127.0.0.1:7724/agent/x?tab=1",
		"//evil.example/a":        "http://127.0.0.1:7724//evil.example/a",
		"/auth?code=" + code:      "http://127.0.0.1:7724/auth?code=" + code,
		"/attachments/x?name=%2F": "http://127.0.0.1:7724/attachments/x?name=%2F",
	} {
		w := do(h, "GET", path, local)
		if w.Code != http.StatusTemporaryRedirect || w.Header().Get("Location") != want {
			t.Errorf("%s: %d to %q, want 307 to %q", path, w.Code, w.Header().Get("Location"), want)
		}
	}
	if len(sess.rows) != 0 {
		t.Error("the code was used up on localhost")
	}
	if w := do(h, "POST", apiCall, func(r *http.Request) { local(r); r.Header.Set("Origin", "http://localhost:7724") }); w.Code != http.StatusForbidden {
		t.Errorf("a call to localhost: %d, want 403", w.Code)
	}
}

// ---------- the cookie alone is worth nothing (DECISIONS 373) ----------

// A browser sends the cookie to every port on 127.0.0.1, so another program
// there has it. It writes its own requests, with any header it likes.
func TestSecurityTheCookieAloneIsWorthNothing(t *testing.T) {
	g, _, _, h := newGuard()
	me := signIn(t, g, h)
	run := runOf(h)
	forged := func(r *http.Request) {
		r.AddCookie(me.cookie)
		r.Header.Set("Origin", "http://127.0.0.1:7724")
		r.Header.Set("Sec-Fetch-Site", "same-origin")
	}
	for name, set := range map[string]func(r *http.Request){
		"the cookie alone":         forged,
		"the run as the proof":     func(r *http.Request) { forged(r); r.Header.Set("Semper-Proof", run) },
		"the cookie as the key":    func(r *http.Request) { forged(r); r.Header.Set("Semper-Proof", Proof(me.cookie.Value, run)) },
		"a proof for another run":  func(r *http.Request) { forged(r); r.Header.Set("Semper-Proof", Proof(me.key, "another")) },
		"an empty proof":           func(r *http.Request) { forged(r); r.Header.Set("Semper-Proof", "") },
		"the key itself":           func(r *http.Request) { forged(r); r.Header.Set("Semper-Proof", me.key) },
		"a file's pass as a proof": func(r *http.Request) { forged(r); r.Header.Set("Semper-Proof", FilePass(me.key, run)) },
		"the proof without a cookie": func(r *http.Request) {
			r.Header.Set("Origin", "http://127.0.0.1:7724")
			r.Header.Set("Semper-Proof", Proof(me.key, run))
		},
	} {
		for _, target := range []string{apiCall, keptFile, "/semper.v1.SemperService/../../attachments/abc", "//attachments//abc"} {
			for _, method := range []string{"GET", "POST"} {
				if w := do(h, method, target, set); strings.Contains(w.Body.String(), "private") || w.Code == http.StatusOK && strings.HasPrefix(target, "/semper") {
					t.Errorf("%s: %s %s = %d %q", name, method, target, w.Code, w.Body.String())
				}
			}
		}
	}
	if w := do(h, "POST", apiCall, me.call(run)); w.Code != http.StatusOK || w.Body.String() != "private" {
		t.Errorf("the page itself: %d %q, want 200", w.Code, w.Body.String())
	}
	if w := do(h, "GET", keptFile, me.call(run)); w.Code != http.StatusOK {
		t.Errorf("the page reads a file: %d, want 200", w.Code)
	}
}

// Whatever a later change adds beside the API is private until said otherwise.
func TestSecurityANewRouteNeedsTheKeyToo(t *testing.T) {
	now := time.Now()
	g := NewGuard(GuardOptions{Port: port, Sessions: &memSessions{}, Key: testKey, Now: func() time.Time { return now }})
	mux := http.NewServeMux()
	mux.HandleFunc("/export/all", func(w http.ResponseWriter, _ *http.Request) { w.Write([]byte("private")) })
	h := g.Wrap(mux, http.NotFoundHandler())
	me := signIn(t, g, h)
	if w := do(h, "GET", "/export/all", func(r *http.Request) { r.AddCookie(me.cookie) }); w.Code != http.StatusUnauthorized {
		t.Errorf("a new route with the cookie alone: %d, want 401", w.Code)
	}
	if w := do(h, "GET", "/export/all", me.call(runOf(h))); w.Code != http.StatusOK {
		t.Errorf("a new route from the page: %d, want 200", w.Code)
	}
}

// An <img>, an <a> and a new tab send no header, so a file's address carries
// a pass: good for files only, with the cookie, until Semper restarts.
func TestSecurityAFilesAddressCarriesAPass(t *testing.T) {
	g, _, _, h := newGuard()
	me := signIn(t, g, h)
	run := runOf(h)
	pass := FilePass(me.key, run)
	cookie := func(r *http.Request) { r.AddCookie(me.cookie) }
	if w := do(h, "GET", keptFile+"?name=a.png&pass="+pass, cookie); w.Code != http.StatusOK || w.Body.String() != "private" {
		t.Errorf("an image: %d, want 200", w.Code)
	}
	if w := do(h, "GET", keptFile+"?pass="+pass, nil); w.Code != http.StatusUnauthorized {
		t.Errorf("the pass without the cookie: %d, want 401", w.Code)
	}
	if w := do(h, "GET", keptFile+"?pass="+Proof(me.key, run), cookie); w.Code != http.StatusUnauthorized {
		t.Errorf("a proof as a pass: %d, want 401", w.Code)
	}
	w := do(h, "GET", keptFile+"?pass="+FilePass(me.key, "earlier"), cookie)
	if w.Code != http.StatusUnauthorized || !strings.Contains(w.Body.String(), "Open the file from Semper again") {
		t.Errorf("a pass from before a restart: %d %q, want 401 and what to do", w.Code, w.Body.String())
	}
	api := func(r *http.Request) { cookie(r); r.Header.Set("Origin", "http://127.0.0.1:7724") }
	if w := do(h, "POST", apiCall+"?pass="+pass, api); w.Code != http.StatusUnauthorized {
		t.Errorf("a file's pass on the API: %d, want 401", w.Code)
	}
}

// A page whose stream drops asks the port again at once, whoever has it by
// then. What it says there is good for that run of Semper only.
func TestSecurityAProofEndsWithTheRunAndThePageStaysSignedIn(t *testing.T) {
	g, sess, now, h := newGuard()
	me := signIn(t, g, h)
	first := runOf(h)
	_, again := guardOn(sess, now, port)
	second := runOf(again)
	if first == "" || first == second {
		t.Fatalf("runs %q and %q, want two", first, second)
	}
	w := do(again, "POST", apiCall, me.call(first))
	if w.Code != http.StatusUnauthorized || w.Header().Get("Semper-Run") != second {
		t.Errorf("the last run's proof: %d, run %q, want 401 and the new run", w.Code, w.Header().Get("Semper-Run"))
	}
	if w := do(again, "POST", apiCall, me.call(second)); w.Code != http.StatusOK {
		t.Errorf("the open page after a restart: %d, want 200", w.Code)
	}
}

// The page checks that Semper answers, not another program on its port. Only
// a call that proved the key is told: the cookie's holder must not learn it.
func TestSecuritySemperProvesItselfToThePageOnly(t *testing.T) {
	g, _, _, h := newGuard()
	me := signIn(t, g, h)
	run := runOf(h)
	want := Answer(me.key, run)
	for _, target := range []string{"/session", keptFile, apiCall} {
		if got := do(h, "GET", target, me.call(run)).Header().Get("Semper-Answer"); got != want {
			t.Errorf("%s answers %q to the page, want %q", target, got, want)
		}
	}
	cookie := func(r *http.Request) { r.AddCookie(me.cookie); r.Header.Set("Origin", "http://127.0.0.1:7724") }
	for _, target := range []string{"/", "/session", keptFile, apiCall, keptFile + "?pass=" + FilePass(me.key, run)} {
		if got := do(h, "GET", target, cookie).Header().Get("Semper-Answer"); got != "" {
			t.Errorf("%s gives the cookie's holder Semper's answer", target)
		}
	}
	if want == Proof(me.key, run) || want == FilePass(me.key, run) {
		t.Error("the answer is one of the page's own proofs: the page would say it for Semper")
	}
}

func TestTheSessionCallSaysWhetherThePageIsSignedIn(t *testing.T) {
	g, _, _, h := newGuard()
	me := signIn(t, g, h)
	for name, tt := range map[string]struct {
		set  func(*http.Request)
		want int
	}{
		"nothing":    {nil, http.StatusUnauthorized},
		"the cookie": {func(r *http.Request) { r.AddCookie(me.cookie) }, http.StatusUnauthorized},
		"both":       {me.call(runOf(h)), http.StatusNoContent},
	} {
		w := do(h, "GET", "/session", tt.set)
		if w.Code != tt.want || w.Header().Get("Semper-Run") == "" || w.Header().Get("Cache-Control") != "no-store" {
			t.Errorf("%s: %d, run %q, want %d and the run", name, w.Code, w.Header().Get("Semper-Run"), tt.want)
		}
	}
}

// Another program on 127.0.0.1 can set cookies for this host too.
func TestSecurityAPlantedCookieSignsNobodyInAndShadowsNothing(t *testing.T) {
	g, _, _, h := newGuard()
	me, other := signIn(t, g, h), signIn(t, g, h)
	run := runOf(h)
	planted := func(cookies ...*http.Cookie) func(*http.Request) {
		return func(r *http.Request) {
			r.Header.Set("Origin", "http://127.0.0.1:7724")
			r.Header.Set("Semper-Proof", Proof(me.key, run))
			for _, c := range cookies {
				r.AddCookie(c)
			}
		}
	}
	junk := &http.Cookie{Name: me.cookie.Name, Value: "planted"}
	if w := do(h, "POST", apiCall, planted(junk, me.cookie)); w.Code != http.StatusOK {
		t.Errorf("a planted cookie before the real one: %d, want 200", w.Code)
	}
	if w := do(h, "POST", apiCall, planted(junk)); w.Code != http.StatusUnauthorized {
		t.Errorf("the cookie overwritten: %d, want 401", w.Code)
	}
	if w := do(h, "POST", apiCall, planted(other.cookie)); w.Code != http.StatusUnauthorized {
		t.Errorf("another session's cookie: %d, want 401", w.Code)
	}
}

// Two Sempers in one browser keep a cookie each.
func TestTwoPortsKeepTheirOwnCookies(t *testing.T) {
	g, sess, now, h := newGuard()
	me := signIn(t, g, h)
	g2, h2 := guardOn(sess, now, 7999)
	w := do(h2, "GET", "/auth?code="+mustCode(t, g2), func(r *http.Request) { r.Host = "127.0.0.1:7999" })
	for _, c := range w.Result().Cookies() {
		if c.Name == me.cookie.Name {
			t.Errorf("the second Semper writes over the first one's cookie, %s", c.Name)
		}
	}
	if w.Code != http.StatusOK {
		t.Errorf("sign-in on the second: %d", w.Code)
	}
}

func TestSecurityAPINeedsTheDaemonsOrigin(t *testing.T) {
	g, _, _, h := newGuard()
	me := signIn(t, g, h)
	run := runOf(h)
	tests := []struct {
		name   string
		origin string
		want   int
	}{
		{"missing", "", http.StatusForbidden},
		{"another site", "https://evil.example", http.StatusForbidden},
		{"another port", "http://127.0.0.1:9999", http.StatusForbidden},
		{"the daemon", "http://127.0.0.1:7724", http.StatusOK},
	}
	for _, tt := range tests {
		w := do(h, "POST", apiCall, func(r *http.Request) {
			me.call(run)(r)
			r.Header.Del("Origin")
			if tt.origin != "" {
				r.Header.Set("Origin", tt.origin)
			}
		})
		if w.Code != tt.want {
			t.Errorf("origin %s: %d, want %d", tt.name, w.Code, tt.want)
		}
	}
}

func TestSecurityNoCookieIsUnauthorized(t *testing.T) {
	_, _, _, h := newGuard()
	w := do(h, "POST", apiCall, func(r *http.Request) { r.Header.Set("Origin", "http://127.0.0.1:7724") })
	if w.Code != http.StatusUnauthorized {
		t.Errorf("API without a cookie: %d, want 401", w.Code)
	}
	if w := do(h, "GET", "/", nil); w.Code != http.StatusUnauthorized || !strings.Contains(w.Body.String(), "semper open") {
		t.Errorf("page without a cookie: %d %q, want 401 and how to sign in", w.Code, w.Body.String())
	}
	bad := &http.Cookie{Name: "semper_session_7724", Value: "made-up"}
	if w := do(h, "GET", "/", func(r *http.Request) { r.AddCookie(bad) }); w.Code != http.StatusUnauthorized {
		t.Errorf("made-up cookie: %d, want 401", w.Code)
	}
}

func TestSecurityOneTimeCodeWorksOnceAndExpires(t *testing.T) {
	g, sess, now, h := newGuard()
	code := mustCode(t, g)
	if w := do(h, "GET", "/auth?code="+code, nil); w.Code != http.StatusOK {
		t.Fatalf("first use: %d, want 200", w.Code)
	}
	if w := do(h, "GET", "/auth?code="+code, nil); w.Code != http.StatusUnauthorized {
		t.Errorf("second use: %d, want 401", w.Code)
	}
	late := mustCode(t, g)
	*now = now.Add(61 * time.Second)
	if w := do(h, "GET", "/auth?code="+late, nil); w.Code != http.StatusUnauthorized {
		t.Errorf("after 61 s: %d, want 401", w.Code)
	}
	if len(sess.rows) != 0 {
		t.Errorf("sessions = %d, want 0: the code was used twice", len(sess.rows))
	}
}

// The link sits in a command line for a moment (open, xdg-open), where other
// users of the computer can read it. One of them may be first.
func TestSecurityALinkUsedTwiceEndsTheSignInItMade(t *testing.T) {
	g, sess, now, h := newGuard()
	run := runOf(h)
	link := "/auth?code=" + mustCode(t, g)
	thief := follow(t, h, link)
	if w := do(h, "POST", apiCall, thief.call(run)); w.Code != http.StatusOK {
		t.Fatalf("the first use signs in: %d, want 200", w.Code)
	}
	w := do(h, "GET", link, nil)
	if w.Code != http.StatusUnauthorized || !strings.Contains(w.Body.String(), "already used") || !strings.Contains(w.Body.String(), "semper open") {
		t.Errorf("the person's own browser: %d %q, want 401 and what happened", w.Code, w.Body.String())
	}
	if w := do(h, "POST", apiCall, thief.call(run)); w.Code != http.StatusUnauthorized {
		t.Errorf("the first user after that: %d, want 401", w.Code)
	}
	if len(sess.rows) != 0 {
		t.Errorf("sessions = %d, want 0", len(sess.rows))
	}

	// The same browser again (a second click on the printed link) stays signed in.
	link = "/auth?code=" + mustCode(t, g)
	me := follow(t, h, link)
	w = do(h, "GET", link, func(r *http.Request) { r.AddCookie(me.cookie) })
	if w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/" {
		t.Errorf("the link again in the same browser: %d to %q, want 303 to /", w.Code, w.Header().Get("Location"))
	}
	if w := do(h, "POST", apiCall, me.call(run)); w.Code != http.StatusOK {
		t.Errorf("the page after that: %d, want 200", w.Code)
	}
	// Long after, an old link in the history ends nothing.
	*now = now.Add(2 * time.Minute)
	if w := do(h, "GET", link, nil); w.Code != http.StatusUnauthorized {
		t.Errorf("an old link: %d, want 401", w.Code)
	}
	if w := do(h, "POST", apiCall, me.call(run)); w.Code != http.StatusOK {
		t.Errorf("the page after an old link: %d, want 200", w.Code)
	}
}

func TestSecuritySessionCookieAndStorage(t *testing.T) {
	g, sess, now, h := newGuard()
	me := signIn(t, g, h)
	c := me.cookie
	if !c.HttpOnly || c.SameSite != http.SameSiteStrictMode || c.Path != "/" || c.MaxAge != 30*24*3600 {
		t.Errorf("cookie = %+v, want HttpOnly, SameSite=Strict, Path=/, 30 days", c)
	}
	sum := sha256.Sum256([]byte(c.Value))
	for hash := range sess.rows {
		if hash == c.Value || hash == me.key || hash != hex.EncodeToString(sum[:]) {
			t.Errorf("stored %q, want the SHA-256 of the cookie, never the cookie or the key", hash)
		}
	}
	if w := do(h, "GET", "/agents", func(r *http.Request) { r.AddCookie(c) }); w.Code != http.StatusOK {
		t.Errorf("page with the cookie: %d, want 200", w.Code)
	}
	run := runOf(h)
	*now = now.Add(31 * 24 * time.Hour)
	if w := do(h, "GET", "/agents", func(r *http.Request) { r.AddCookie(c) }); w.Code != http.StatusUnauthorized {
		t.Errorf("after 31 days: %d, want 401", w.Code)
	}
	if w := do(h, "POST", apiCall, me.call(run)); w.Code != http.StatusUnauthorized {
		t.Errorf("a call after 31 days: %d, want 401", w.Code)
	}
}

// The key reaches the page in the page itself: not in an address, which the
// history keeps, nor in a header, a cookie or a redirect.
func TestSecurityTheKeyIsOnlyInTheSignInPage(t *testing.T) {
	g, _, _, h := newGuard()
	code := mustCode(t, g)
	w := do(h, "GET", "/auth?code="+code, nil)
	m := keyInPage.FindStringSubmatch(w.Body.String())
	if m == nil {
		t.Fatal("no key")
	}
	for name, vals := range w.Header() {
		if strings.Contains(strings.Join(vals, " "), m[1]) {
			t.Errorf("the key is in the header %s", name)
		}
	}
	if strings.Contains(w.Body.String(), code) {
		t.Error("the page repeats the code")
	}
	if got := w.Header().Get("Cache-Control"); got != "no-store" {
		t.Errorf("Cache-Control = %q, want no-store", got)
	}
	csp := w.Header().Get("Content-Security-Policy")
	for _, want := range []string{"default-src 'none'", "script-src 'sha256-", "frame-ancestors 'none'", "base-uri 'none'", "form-action 'none'"} {
		if !strings.Contains(csp, want) {
			t.Errorf("CSP lacks %q: %s", want, csp)
		}
	}
	if strings.Contains(csp, "unsafe") {
		t.Errorf("CSP = %s", csp)
	}
	if other := signIn(t, g, h); other.key == m[1] {
		t.Error("two sign-ins share a key")
	}
}

// Before DECISIONS 373 the cookie was enough, so one from then is worth
// nothing now: the page says why, and signing in clears it.
func TestSecurityASessionFromBeforeTheKeyMustSignInAgain(t *testing.T) {
	g, _, _, h := newGuard()
	token := signIn(t, g, h).cookie.Value                             // a live session of that time
	for _, name := range []string{"semper_session", "orus_session"} { // rename:keep
		old := func(r *http.Request) {
			r.AddCookie(&http.Cookie{Name: name, Value: token})
			r.Header.Set("Origin", "http://127.0.0.1:7724")
		}
		w := do(h, "GET", "/agents", old)
		if w.Code != http.StatusUnauthorized || !strings.Contains(w.Body.String(), "signs in a new way") || !strings.Contains(w.Body.String(), "semper open") {
			t.Errorf("%s: %d %q, want 401, why, and what to do", name, w.Code, w.Body.String())
		}
		if w := do(h, "POST", apiCall, old); w.Code != http.StatusUnauthorized {
			t.Errorf("a call with %s: %d, want 401", name, w.Code)
		}
	}
	cleared := map[string]bool{}
	both := func(r *http.Request) {
		r.AddCookie(&http.Cookie{Name: "semper_session", Value: token})
		r.AddCookie(&http.Cookie{Name: "orus_session", Value: token}) // rename:keep
	}
	for _, c := range do(h, "GET", "/auth?code="+mustCode(t, g), both).Result().Cookies() {
		if c.MaxAge < 0 {
			cleared[c.Name] = true
		}
	}
	if !cleared["semper_session"] || !cleared["orus_session"] { // rename:keep
		t.Errorf("signing in clears %v, want the cookies from before", cleared)
	}
	if w := do(h, "GET", "/", nil); strings.Contains(w.Body.String(), "signs in a new way") {
		t.Error("a browser that never signed in hears of an update")
	}
}

func TestSecurityHeadersOnEveryResponse(t *testing.T) {
	_, _, _, h := newGuard()
	for _, w := range []*httptest.ResponseRecorder{
		do(h, "GET", "/", nil),
		do(h, "GET", "/", func(r *http.Request) { r.Host = "evil.example" }),
		do(h, "GET", "/auth?code=nope", nil),
	} {
		csp := w.Header().Get("Content-Security-Policy")
		for _, want := range []string{"default-src 'none'", "frame-ancestors 'none'", "base-uri 'none'", "form-action 'none'"} {
			if want == "default-src 'none'" && strings.Contains(csp, "default-src 'self'") {
				continue // the app's own pages
			}
			if !strings.Contains(csp, want) {
				t.Errorf("CSP = %q, want %s", csp, want)
			}
		}
		for name, want := range map[string]string{
			"X-Content-Type-Options": "nosniff", "Referrer-Policy": "no-referrer",
			"Cross-Origin-Opener-Policy": "same-origin", "Cross-Origin-Resource-Policy": "same-origin",
		} {
			if got := w.Header().Get(name); got != want {
				t.Errorf("%s = %q, want %q", name, got, want)
			}
		}
	}
}

func mustCode(t *testing.T, g *Guard) string {
	t.Helper()
	c, err := g.NewCode()
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// The licenses file (DECISIONS 161) holds nothing secret: the desktop app
// opens it in the browser, which may have no session. The Host check stays.
func TestSecurityTheLicensesNeedNoSession(t *testing.T) {
	g, _, _, h := newGuard()
	for _, method := range []string{"GET", "HEAD"} {
		w := do(h, method, "/licenses.txt", nil)
		if w.Code != http.StatusOK || (method == "GET" && w.Body.String() != "inner") {
			t.Errorf("%s /licenses.txt = %d %q, want 200 without a session", method, w.Code, w.Body.String())
		}
		if got := w.Header().Get("Content-Security-Policy"); !strings.Contains(got, "frame-ancestors 'none'") {
			t.Errorf("%s /licenses.txt CSP = %s, want the app's", method, got)
		}
	}
	if w := do(h, "GET", "/licenses.txt", func(r *http.Request) { r.Host = "evil.example" }); w.Code != http.StatusForbidden {
		t.Errorf("the licenses on another host = %d, want 403", w.Code)
	}
	for _, path := range []string{"/licenses.txt/x", "/licenses", "/x/licenses.txt"} {
		if w := do(h, "GET", path, nil); w.Code != http.StatusUnauthorized {
			t.Errorf("%s = %d, want 401 without a session", path, w.Code)
		}
	}
	if w := do(h, "HEAD", "/auth?code="+mustCode(t, g), nil); w.Code != http.StatusMethodNotAllowed {
		t.Errorf("HEAD on a sign-in link = %d, want 405: it would use the code up", w.Code)
	}
	if w := do(h, "POST", "/licenses.txt", nil); w.Code != http.StatusUnauthorized {
		t.Errorf("POST /licenses.txt = %d, want 401", w.Code)
	}
}

func TestSecurityTheAppStillRefusesFraming(t *testing.T) {
	g, _, _, h := newGuard()
	me := signIn(t, g, h)
	w := do(h, "GET", "/", func(r *http.Request) { r.AddCookie(me.cookie) })
	if got := w.Header().Get("Content-Security-Policy"); !strings.Contains(got, "frame-ancestors 'none'") {
		t.Errorf("app CSP = %s", got)
	}
}

// Semper has no service worker. One left on its address, by another program
// that had the port, would stand between the browser and Semper for good: the
// browser asks for its script again, and this answer ends it.
func TestSecurityALeftServiceWorkerIsEnded(t *testing.T) {
	_, _, _, h := newGuard()
	w := do(h, "GET", "/sw.js", func(r *http.Request) { r.Header.Set("Service-Worker", "script") })
	if w.Code != http.StatusOK || !strings.HasPrefix(w.Header().Get("Content-Type"), "text/javascript") || !strings.Contains(w.Body.String(), "registration.unregister()") {
		t.Errorf("a service worker's script: %d %q %q", w.Code, w.Header().Get("Content-Type"), w.Body.String())
	}
	if w := do(h, "GET", "/sw.js", nil); w.Code != http.StatusUnauthorized {
		t.Errorf("the same path otherwise: %d, want 401", w.Code)
	}
}

func TestTheSessionKeyIsMadeOnceAndPrivate(t *testing.T) {
	path := filepath.Join(t.TempDir(), "session.key")
	first, err := LoadSessionKey(path)
	if err != nil || len(first) != 32 {
		t.Fatalf("made %d bytes, %v", len(first), err)
	}
	info, err := os.Stat(path)
	if err != nil || runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
		t.Errorf("mode %v, %v, want 0600", info.Mode().Perm(), err)
	}
	second, err := LoadSessionKey(path)
	if err != nil || !bytes.Equal(first, second) {
		t.Errorf("the second start reads another key (%v)", err)
	}
	// One others could read, or a damaged one, is replaced: people sign in again.
	if runtime.GOOS != "windows" {
		if err := os.Chmod(path, 0o644); err != nil {
			t.Fatal(err)
		}
		third, err := LoadSessionKey(path)
		if err != nil || bytes.Equal(first, third) {
			t.Errorf("a key others could read is kept (%v)", err)
		}
		if info, _ := os.Stat(path); info.Mode().Perm() != 0o600 {
			t.Errorf("mode %v, want 0600", info.Mode().Perm())
		}
	}
	if err := os.WriteFile(path, []byte("short"), 0o600); err != nil {
		t.Fatal(err)
	}
	if key, err := LoadSessionKey(path); err != nil || len(key) != 32 {
		t.Errorf("a damaged key: %d bytes, %v", len(key), err)
	}
}

// The page makes the same (web/src/lib/session.test.ts has these numbers too).
func TestThePagesProofsAreTheSameOnBothSides(t *testing.T) {
	key := strings.Repeat("k", 43)
	if got, want := Proof(key, "run-1"), "-wG40WsW8B7mlIiu6Yn--TiZAqGW4VZzsuHFHOONgu4"; got != want {
		t.Errorf("Proof = %q, want %q", got, want)
	}
	if got, want := Answer(key, "run-1"), "zWQSC1LtxavOYw2PA9ntzUdfpvKxr49q24VOE4YJU_c"; got != want {
		t.Errorf("Answer = %q, want %q", got, want)
	}
	if got, want := FilePass(key, "run-1"), "bQLnz0WpaifRue4Jg9KKbxSwBJfZJHxUvGrZwqJJzDk"; got != want {
		t.Errorf("FilePass = %q, want %q", got, want)
	}
}
