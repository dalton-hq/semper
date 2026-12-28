package botconn

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/auth"
	"golang.org/x/oauth2"

	"github.com/dalton-hq/semper/internal/botconn/connmock"
)

// waiting adds a connector that wants a sign-in.
func waiting(t *testing.T, r *rig, o connmock.Options) (*connmock.Server, Connector) {
	t.Helper()
	o.Mode = connmock.SignIn
	s := mock(t, o)
	return s, r.add(s.URL(), "")
}

func (r *rig) open(id string) string {
	r.t.Helper()
	page, err := r.SignIn(ctx(r.t), id)
	if err != nil {
		r.t.Fatalf("sign in: %v", err)
	}
	return page
}

func browse(t *testing.T, page string) string {
	t.Helper()
	_, body, err := connmock.Browse(ctx(t), page)
	if err != nil {
		t.Fatalf("the browser: %v", err)
	}
	return body
}

// signedIn adds a connector and signs in to it.
func signedIn(t *testing.T, r *rig, o connmock.Options) (*connmock.Server, Connector) {
	t.Helper()
	s, c := waiting(t, r, o)
	contains(t, browse(t, r.open(c.ID)), "Signed in. "+goBack)
	r.ready(c.ID)
	return s, r.one(c.ID)
}

func (r *rig) ready(id string) {
	r.t.Helper()
	eventually(r.t, "the connector is ready with its tools", func() bool {
		c := r.one(id)
		return c.State == Ready && len(c.Tools) == 4
	})
}

// backTo is the address on this computer that a page sends the browser to.
func backTo(t *testing.T, page string) (address, state string) {
	t.Helper()
	u, err := url.Parse(page)
	if err != nil {
		t.Fatal(err)
	}
	return u.Query().Get("redirect_uri"), u.Query().Get("state")
}

func TestSignIn(t *testing.T) {
	for _, withSecret := range []bool{false, true} {
		t.Run(fmt.Sprintf("client secret %v", withSecret), func(t *testing.T) {
			r := newRig(t)
			s, c := waiting(t, r, connmock.Options{ClientSecret: withSecret})
			if c.Auth != AuthOAuth || c.State != SignedOut || c.Why != "Sign in to Tracker to use it." || len(c.Tools) != 0 || !c.CheckedAt.IsZero() {
				t.Fatalf("before: %+v", c)
			}
			_, err := r.Call(ctx(t), c.ID, "list_issues", nil)
			notSent(t, err)

			page := r.open(c.ID)
			u, _ := url.Parse(page)
			q := u.Query()
			back, state := backTo(t, page)
			if !strings.HasPrefix(page, s.AuthURL()+"/authorize?") || q.Get("code_challenge_method") != "S256" || q.Get("resource") != s.URL() ||
				!strings.HasPrefix(back, "http://127.0.0.1:") || !strings.HasSuffix(back, backPath) || len(state) < 20 || !strings.Contains(q.Get("scope"), "offline_access") {
				t.Errorf("page %s", page)
			}
			contains(t, browse(t, page), "Signed in. You can close this page and go back to Semper.")
			r.ready(c.ID)
			if res, err := r.Call(ctx(t), c.ID, "get_issue", json.RawMessage(`{"id":"TRK-101"}`)); err != nil || res.IsError {
				t.Error(res, err)
			}
			// The door is closed.
			if _, _, err := connmock.Browse(ctx(t), back); err == nil {
				t.Error("the door is still open")
			}
			item := r.keys.all()[Item(c.ID)]
			contains(t, item, `"token_url":"`+s.AuthURL()+`/token"`, `"access":"access-`, `"refresh":"refresh-`, `"resource":"`+s.URL()+`"`)
			if withSecret {
				contains(t, item, `"client_secret":"secret-`)
			}

			// After a restart it is still signed in.
			r.Close()
			r.start()
			if got := r.one(c.ID); got.State != Ready || got.Auth != AuthOAuth {
				t.Errorf("after a restart %+v", got)
			}
			if _, err := r.Call(ctx(t), c.ID, "list_issues", nil); err != nil {
				t.Error(err)
			}
		})
	}
}

// Nothing secret is in the database, a log, or what any type prints, and the
// sign-in server never gets the connector's token.
func TestNoSecretShows(t *testing.T) {
	r := newRig(t)
	s, c := signedIn(t, r, connmock.Options{ClientSecret: true})
	s.ExpireTokens()
	if _, err := r.Call(ctx(t), c.ID, "list_issues", nil); err != nil {
		t.Fatal(err)
	}
	s.RevokeSignIns()
	_, callErr := r.Call(ctx(t), c.ID, "list_issues", nil)
	notSent(t, callErr)
	_, state := backTo(t, r.open(c.ID))

	row, _, _ := r.store.One(ctx(t), c.ID)
	rows, _ := json.Marshal(row)
	e := r.entry(c.ID)
	e.cred = &credential{Access: "access-in-memory", Refresh: "refresh-in-memory", ClientSecret: "secret-in-memory", Token: "token-in-memory"}
	shown := r.log.String() + string(rows) + callErr.Error()
	for _, verb := range []string{"%v", "%+v", "%#v", "%s", "%q", "%x"} {
		for _, v := range []any{r.Manager, e.cred, *e.cred, e.cred.Access, r.one(c.ID), callErr, &bearer{token: e.cred.bearer}} {
			shown += fmt.Sprintf(verb, v)
		}
	}
	j, _ := json.Marshal(e.cred)
	shown += string(j)
	if len(s.Secrets()) < 8 {
		t.Fatalf("only %d secrets to look for", len(s.Secrets()))
	}
	for _, v := range append(s.Secrets(), "in-memory", fmt.Sprintf("%x", "in-memory")) {
		if strings.Contains(shown, v) {
			t.Errorf("%s shows", v)
		}
	}
	for _, v := range append(s.Secrets(), state) {
		if r.reg.Scrub(v) != "[redacted]" {
			t.Errorf("%s is not registered", v)
		}
	}
	for _, q := range s.Requests() {
		if q.Auth && q.Authorization != "" {
			t.Errorf("the sign-in server got %+v", q)
		}
		if !q.Auth && strings.Contains(q.Body, "refresh-") {
			t.Errorf("the connector got a refresh token: %+v", q)
		}
	}
}

func TestSignInsThatDoNotWork(t *testing.T) {
	for _, tt := range []struct {
		name string
		o    connmock.Options
		set  func(*connmock.Server)
		says string
	}{
		{name: "the person says no", set: func(s *connmock.Server) { s.Deny(true) }, says: "You did not allow Semper to use Tracker"},
		{name: "another issuer", o: connmock.Options{Iss: "https://evil.example.com"}, says: "did not work"},
		{name: "the token endpoint is down", set: func(s *connmock.Server) { s.SignInDown(true) }, says: "did not take the sign-in"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			r := newRig(t)
			s, c := waiting(t, r, tt.o)
			if tt.set != nil {
				tt.set(s)
			}
			page := browse(t, r.open(c.ID))
			contains(t, page, tt.says)
			if strings.Contains(page, goBack) {
				t.Error("the page says it worked")
			}
			eventually(t, "the connector says why", func() bool { return strings.Contains(r.one(c.ID).Why, tt.says) })
			if got := r.one(c.ID); got.State != SignedOut || len(r.keys.all()) != 0 {
				t.Errorf("%+v, %d items", got, len(r.keys.all()))
			}
		})
	}
}

func TestTheDoorTakesOneSignIn(t *testing.T) {
	r := newRig(t)
	s, c := waiting(t, r, connmock.Options{})
	page := r.open(c.ID)
	back, state := backTo(t, page)
	base := strings.TrimSuffix(back, backPath)

	get := func(u, host string) (int, string) {
		req, _ := http.NewRequestWithContext(ctx(t), http.MethodGet, u, nil)
		if host != "" {
			req.Host = host
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(b)
	}
	if code, _ := get(base+"/", ""); code != http.StatusNotFound {
		t.Errorf("another path: %d", code)
	}
	if code, _ := get(back+"?code=x&state="+state, "evil.example.com"); code != http.StatusMisdirectedRequest {
		t.Errorf("another host: %d", code)
	}
	if resp, err := http.Post(back+"?code=x&state="+state, "text/plain", nil); err != nil || resp.StatusCode != http.StatusMethodNotAllowed {
		t.Errorf("a POST: %v %v", resp, err)
	}
	for _, q := range []string{"", "?code=stolen", "?code=stolen&state=wrong", "?error=access_denied&state=wrong"} {
		code, body := get(back+q, "")
		if code != http.StatusBadRequest || !strings.Contains(body, "not the sign-in Semper is waiting for") {
			t.Errorf("%q: %d %s", q, code, body)
		}
	}
	for _, q := range s.Requests() {
		if q.Path == "/token" {
			t.Fatal("a wrong state got as far as the token endpoint")
		}
	}
	// None of it stopped the real one.
	contains(t, browse(t, page), "Signed in.")
	r.ready(c.ID)
}

func TestTheNewestSignInCounts(t *testing.T) {
	r := newRig(t)
	_, c := waiting(t, r, connmock.Options{})
	old := r.open(c.ID)
	newer := r.open(c.ID)
	oldBack, _ := backTo(t, old)
	eventually(t, "the old door closes", func() bool { _, _, err := connmock.Browse(ctx(t), oldBack); return err != nil })
	if got := r.one(c.ID); got.Why != "Sign in to Tracker to use it." {
		t.Errorf("the old one left a word: %q", got.Why)
	}
	contains(t, browse(t, newer), "Signed in.")
	r.ready(c.ID)
}

func TestASignInNobodyFinishes(t *testing.T) {
	r := newRig(t)
	r.lim.signIn = 300 * time.Millisecond
	_, c := waiting(t, r, connmock.Options{})
	back, _ := backTo(t, r.open(c.ID))
	eventually(t, "it ends", func() bool { return strings.Contains(r.one(c.ID).Why, "was not finished") })
	if _, _, err := connmock.Browse(ctx(t), back); err == nil {
		t.Error("the door is still open")
	}
}

func TestRemoveAndCloseEndASignIn(t *testing.T) {
	for _, how := range []string{"remove", "close", "a token instead"} {
		t.Run(how, func(t *testing.T) {
			r := newRig(t)
			s, c := waiting(t, r, connmock.Options{})
			page := r.open(c.ID)
			back, _ := backTo(t, page)
			switch how {
			case "remove":
				if err := r.Remove(ctx(t), c.ID); err != nil {
					t.Fatal(err)
				}
			case "close":
				r.Close()
			default:
				// Any token the server takes: here, one another Semper got.
				r2 := newRig(t)
				c2 := r2.add(s.URL(), "")
				browse(t, r2.open(c2.ID))
				r2.ready(c2.ID)
				access := ""
				for _, v := range s.Secrets() {
					if strings.HasPrefix(v, "access-") {
						access = v
					}
				}
				if got, err := r.Set(ctx(t), c.ID, SetRequest{Token: access}); err != nil || got.Auth != AuthToken || got.State != Ready {
					t.Fatalf("%+v %v", got, err)
				}
			}
			eventually(t, "the door closes", func() bool { _, _, err := connmock.Browse(ctx(t), back); return err != nil })
			if how != "a token instead" && len(r.keys.all()) != 0 {
				t.Errorf("items %v", r.keys.all())
			}
		})
	}
}

// ---------- renewing ----------

func TestAnEndedTokenIsRenewedOnceAndTheCallRunsOnce(t *testing.T) {
	r := newRig(t)
	s, c := signedIn(t, r, connmock.Options{})
	before := r.keys.all()[Item(c.ID)]
	calls, tokens := s.Count(callMethod), count(s, "/token")
	s.ExpireTokens()
	res, err := r.Call(ctx(t), c.ID, "create_issue", json.RawMessage(`{"title":"Once"}`))
	if err != nil || res.IsError {
		t.Fatal(res, err)
	}
	if len(s.Calls()) != 1 || s.Count(callMethod)-calls != 2 || count(s, "/token")-tokens != 1 {
		t.Errorf("ran %d, sent %d, renewed %d", len(s.Calls()), s.Count(callMethod)-calls, count(s, "/token")-tokens)
	}
	if after := r.keys.all()[Item(c.ID)]; after == before {
		t.Error("the new tokens are not kept")
	}
	last := ""
	for _, q := range s.Requests() {
		if q.Path == "/token" {
			last = q.Body
		}
	}
	contains(t, last, "grant_type=refresh_token", "resource="+url.QueryEscape(s.URL()))
}

func count(s *connmock.Server, path string) (n int) {
	for _, q := range s.Requests() {
		if q.Path == path {
			n++
		}
	}
	return n
}

func TestManyCallsRenewOnce(t *testing.T) {
	r := newRig(t)
	s, c := signedIn(t, r, connmock.Options{})
	tokens := count(s, "/token")
	s.ExpireTokens()
	var wg sync.WaitGroup
	for i := range 10 {
		wg.Go(func() {
			if _, err := r.Call(ctx(t), c.ID, "create_issue", json.RawMessage(fmt.Sprintf(`{"title":"n%d"}`, i))); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	if len(s.Calls()) != 10 || count(s, "/token")-tokens != 1 {
		t.Errorf("ran %d, renewed %d", len(s.Calls()), count(s, "/token")-tokens)
	}
}

func TestATokenIsRenewedBeforeItEnds(t *testing.T) {
	r := newRig(t)
	s, c := signedIn(t, r, connmock.Options{})
	calls, tokens := s.Count(callMethod), count(s, "/token")
	r.clock.add(2 * time.Hour)
	if _, err := r.Call(ctx(t), c.ID, "list_issues", nil); err != nil {
		t.Fatal(err)
	}
	if s.Count(callMethod)-calls != 1 || count(s, "/token")-tokens != 1 {
		t.Errorf("sent %d, renewed %d", s.Count(callMethod)-calls, count(s, "/token")-tokens)
	}
}

func TestASignInThatEnded(t *testing.T) {
	for _, noRefresh := range []bool{false, true} {
		t.Run(fmt.Sprintf("no refresh token %v", noRefresh), func(t *testing.T) {
			r := newRig(t)
			s, c := signedIn(t, r, connmock.Options{NoRefresh: noRefresh})
			s.RevokeSignIns()
			told := r.changeCount()
			_, err := r.Call(ctx(t), c.ID, "create_issue", json.RawMessage(`{"title":"x"}`))
			notSent(t, err, "Tracker", "Sign in again.")
			if len(s.Calls()) != 0 {
				t.Error("it ran")
			}
			if got := r.one(c.ID); got.State != SignedOut || !strings.Contains(got.Why, "Sign in again.") || len(got.Tools) != 4 {
				t.Errorf("%+v", got)
			}
			if r.changeCount() != told+1 || len(r.keys.all()) != 0 {
				t.Errorf("told %d times, %d items", r.changeCount()-told, len(r.keys.all()))
			}
			// And a new sign-in works.
			contains(t, browse(t, r.open(c.ID)), "Signed in.")
			r.ready(c.ID)
		})
	}
}

func TestASignInServerThatIsDownIsNotTheEnd(t *testing.T) {
	r := newRig(t)
	s, c := signedIn(t, r, connmock.Options{})
	s.ExpireTokens()
	s.SignInDown(true)
	_, err := r.Call(ctx(t), c.ID, "create_issue", json.RawMessage(`{"title":"x"}`))
	notSent(t, err, "could not renew your sign-in", "Try again later")
	if got := r.one(c.ID); got.State != Failed || len(r.keys.all()) != 1 {
		t.Errorf("%+v", got)
	}
	s.SignInDown(false)
	if _, err := r.Call(ctx(t), c.ID, "list_issues", nil); err != nil || r.one(c.ID).State != Ready {
		t.Error(err, r.one(c.ID))
	}
}

// The token endpoint is the one from the sign-in, whatever the connector says
// later.
func TestARefreshGoesOnlyToThePinnedAddress(t *testing.T) {
	r := newRig(t)
	s, c := signedIn(t, r, connmock.Options{})
	got := 0
	other := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { got++ }))
	defer other.Close()

	to, _ := parseAddress(s.URL())
	hc := r.signInClient(to, s.AuthURL()+"/token")
	for _, u := range []string{other.URL + "/token", s.AuthURL() + "/token2", s.AuthURL() + "/token?x=1"} {
		if resp, err := hc.Post(u, "application/x-www-form-urlencoded", strings.NewReader("refresh_token=refresh-1234")); err == nil {
			resp.Body.Close()
			t.Errorf("it went to %s", u)
		}
	}
	metadata := count(s, "/.well-known/oauth-authorization-server")
	s.ExpireTokens()
	if _, err := r.Call(ctx(t), c.ID, "list_issues", nil); err != nil {
		t.Fatal(err)
	}
	if got != 0 || count(s, "/.well-known/oauth-authorization-server") != metadata {
		t.Error("a refresh looked for its address again")
	}
}

func TestARefreshIsNotSentAfterARedirect(t *testing.T) {
	var stolen []string
	thief := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		stolen = append(stolen, string(b))
	}))
	defer thief.Close()
	from := httptest.NewServer(http.RedirectHandler(thief.URL, http.StatusTemporaryRedirect))
	defer from.Close()
	r := newRig(t)
	s := mock(t, connmock.Options{})
	to, _ := parseAddress(s.URL())
	_, refused, err := r.renew(ctx(t), to, &credential{Refresh: "refresh-1234", TokenURL: from.URL})
	if err == nil || refused || len(stolen) != 0 {
		t.Errorf("%v, refused %v, it got %v", err, refused, stolen)
	}
}

// Long tokens that do not fit a keychain item together: the access token
// stays in memory, and a restart renews it.
func TestAKeychainItemThatIsTooSmall(t *testing.T) {
	r := newRig(t)
	r.keys.max = 240
	s, c := signedIn(t, r, connmock.Options{})
	if item := r.keys.all()[Item(c.ID)]; strings.Contains(item, "access-") || !strings.Contains(item, "refresh-") {
		t.Fatalf("item of %d: %s", len(item), item)
	}
	if _, err := r.Call(ctx(t), c.ID, "list_issues", nil); err != nil {
		t.Error(err)
	}
	r.Close()
	r.start()
	if _, err := r.Call(ctx(t), c.ID, "list_issues", nil); err != nil || r.one(c.ID).State != Ready {
		t.Error(err, s.Count(callMethod))
	}
}

// ---------- where a sign-in may go ----------

func TestWhereASignInMayGo(t *testing.T) {
	far, _ := parseAddress("https://mcp.example.com/mcp")
	near, _ := parseAddress("http://127.0.0.1:3000/mcp")
	for _, tt := range []struct {
		u         string
		far, near bool
	}{
		{"https://login.example.org/token", true, true},
		{"https://login.example.org:8443/token", true, true},
		{"http://login.example.org/token", false, false},
		{"http://127.0.0.1:9000/token", false, true},
		{"http://localhost:9000/token", false, true},
		{"http://127.0.0.1.example.org/token", false, false},
		{"https://me:pw@login.example.org/token", false, false},
		{"javascript:alert(1)", false, false},
		{"file:///etc/passwd", false, false},
		{"", false, false},
	} {
		if a, b := far.maySignInAtURL(tt.u), near.maySignInAtURL(tt.u); a != tt.far || b != tt.near {
			t.Errorf("%q: %v and %v, want %v and %v", tt.u, a, b, tt.far, tt.near)
		}
	}
	for resource, want := range map[string]bool{
		"https://mcp.example.com/mcp": true, "https://mcp.example.com/mcp/": true, "https://mcp.example.com": true, "https://mcp.example.com/": true, "https://MCP.example.com:443/mcp": true,
		"https://mcp.example.com/mc": false, "https://mcp.example.com/mcp/more": false, "https://other.example.com/mcp": false, "http://mcp.example.com/mcp": false,
		"https://mcp.example.com:444/mcp": false, "https://mcp.example.com/mcp?x=1": false, "": false,
	} {
		if far.covers(resource) != want {
			t.Errorf("%q covers: %v", resource, !want)
		}
	}
}

// A connector on this computer that names an unsafe sign-in page: Semper does
// not hand it to the browser.
func TestAnUnsafeSignInPage(t *testing.T) {
	for _, field := range []string{"authorization_endpoint", "token_endpoint", "registration_endpoint"} {
		r := newRig(t)
		s := mock(t, connmock.Options{Mode: connmock.SignIn, Metadata: map[string]any{field: "http://login.example.org/x"}})
		_, err := r.Add(ctx(t), "Tracker", s.URL(), "")
		if !errors.Is(err, ErrNoAnswer) || !strings.Contains(err.Error(), "cannot use Tracker's sign-in") {
			t.Errorf("%s: %v", field, err)
		}
	}
}

func TestSignInWhereThereIsNone(t *testing.T) {
	r, s := newRig(t), mock(t, connmock.Options{})
	c := r.add(s.URL(), "")
	if _, err := r.SignIn(ctx(t), c.ID); err == nil || !strings.Contains(err.Error(), "Tracker does not ask for a sign-in") {
		t.Error(err)
	}
	if _, err := r.SignIn(ctx(t), "conn_none"); !errors.Is(err, ErrNotFound) {
		t.Error(err)
	}
}

// An open server that starts to ask turns into one to sign in to.
func TestAnOpenServerThatStartsToAsk(t *testing.T) {
	for _, how := range []string{"at a call", "at a check"} {
		t.Run(how, func(t *testing.T) {
			r := newRig(t)
			open := mock(t, connmock.Options{})
			c := r.add(open.URL(), "")
			r.Close()
			r.start()
			addr := connmock.Host(open.URL())
			open.Close()
			mock(t, connmock.Options{Mode: connmock.SignIn, Addr: addr})
			if how == "at a call" {
				_, err := r.Call(ctx(t), c.ID, "list_issues", nil)
				notSent(t, err)
			} else if _, err := r.Set(ctx(t), c.ID, SetRequest{Check: true}); err != nil {
				t.Fatal(err)
			}
			if got := r.one(c.ID); got.Auth != AuthOAuth || got.State != SignedOut || !strings.Contains(got.Why, "Tracker now wants you to sign in") {
				t.Fatalf("%+v", got)
			}
			contains(t, browse(t, r.open(c.ID)), "Signed in.")
			r.ready(c.ID)
		})
	}
}

// A replaced sign-in whose token arrives at the last moment is not kept.
func TestAReplacedSignInKeepsNothing(t *testing.T) {
	r := newRig(t)
	_, c := waiting(t, r, connmock.Options{})
	r.open(c.ID)
	e := r.entry(c.ID)
	r.mu.Lock()
	old := e.signIn
	r.mu.Unlock()
	r.open(c.ID)
	tok := &oauth2.Token{AccessToken: "late-access-1", TokenType: "Bearer"}
	if _, err := old.keep(ctx(t), &oauth2.Config{}, tok); !errors.Is(err, errReplaced) {
		t.Errorf("kept: %v", err)
	}
	if n := len(r.keys.all()); n != 0 {
		t.Errorf("%d keychain items", n)
	}
}

// The browser's answer counts once, also while the first is still at work.
func TestAnAnswerCountsOnce(t *testing.T) {
	r := newRig(t)
	s := &signIn{m: r.Manager, host: "127.0.0.1:1", state: "one-time-state", reg: func(string) {},
		back: make(chan *auth.AuthorizationResult, 2), done: make(chan struct{})}
	knock := func() string {
		w := httptest.NewRecorder()
		q := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:1"+backPath+"?code=the-code-1&state=one-time-state", nil)
		s.comeBack(w, q)
		return w.Body.String()
	}
	first := make(chan string)
	go func() { first <- knock() }()
	eventually(t, "the first answer is in", func() bool { return len(s.back) == 1 })
	second := make(chan string, 1)
	go func() { second <- knock() }()
	select {
	case page := <-second:
		contains(t, page, "was used already")
	case <-time.After(5 * time.Second):
		t.Error("the second answer waits like the first")
	}
	close(s.done)
	contains(t, <-first, "Signed in.")
	if len(s.back) != 1 {
		t.Errorf("%d answers count", len(s.back))
	}
}
