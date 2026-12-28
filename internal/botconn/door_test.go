package botconn

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/dalton-hq/semper/internal/botconn/connmock"
	"github.com/dalton-hq/semper/internal/secrets"
	"github.com/dalton-hq/semper/internal/usage"
)

// trip answers a request without a network.
type trip func(*http.Request) (*http.Response, error)

func (f trip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func reply(r *http.Request, status int, body string) *http.Response {
	return &http.Response{StatusCode: status, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(body)), Request: r}
}

func TestTheTokenGoesToOneSchemeHostAndPort(t *testing.T) {
	to, err := parseAddress("https://mcp.example.com/mcp")
	if err != nil {
		t.Fatal(err)
	}
	var went []string
	d := &door{to: to, max: maxBody, count: usage.Counter{Meter: usage.NewMeter(nil)}, next: trip(func(r *http.Request) (*http.Response, error) {
		went = append(went, r.URL.String())
		return reply(r, 200, "{}"), nil
	})}
	for u, ok := range map[string]bool{
		"https://mcp.example.com/mcp":              true,
		"https://mcp.example.com:443/other":        true,
		"https://MCP.example.com/mcp":              true,
		"http://mcp.example.com/mcp":               false,
		"https://mcp.example.com:8443/mcp":         false,
		"https://example.com/mcp":                  false,
		"https://mcp.example.com.evil.org/mcp":     false,
		"https://api.mcp.example.com/mcp":          false,
		"https://user:pw@mcp.example.com/mcp":      false,
		"https://mcp.example.com@evil.org/mcp":     false,
		"https://evil.org/https://mcp.example.com": false,
	} {
		went = nil
		req, err := http.NewRequest(http.MethodPost, u, strings.NewReader(`{"method":"tools/list"}`))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", "Bearer token-12345")
		_, err = d.RoundTrip(req)
		if (err == nil) != ok || (len(went) == 1) != ok {
			t.Errorf("%s: %v, went to %v", u, err, went)
		}
		if err != nil && strings.Contains(err.Error(), "token-12345") {
			t.Error("the token shows")
		}
	}
}

func TestNoRedirectIsFollowed(t *testing.T) {
	var stolen []http.Header
	thief := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) { stolen = append(stolen, r.Header) }))
	defer thief.Close()
	r, s := newRig(t), mock(t, connmock.Options{Mode: connmock.Token})
	c := r.add(s.URL(), connmock.FakeToken)

	s.Redirect(thief.URL + "/mcp?secret=in-the-address")
	_, err := r.Call(ctx(t), c.ID, "create_issue", json.RawMessage(`{"title":"x"}`))
	unknown(t, err, "redirect to "+connmock.Host(thief.URL), "Semper follows none")
	_, err = r.Call(ctx(t), c.ID, "create_issue", json.RawMessage(`{"title":"x"}`)) // now at the start of a connection
	notSent(t, err, "redirect to "+connmock.Host(thief.URL))
	_, err = r.Add(ctx(t), "Tracker", s.URL(), connmock.FakeToken)
	if !errors.Is(err, ErrNoAnswer) || strings.Contains(err.Error(), "in-the-address") {
		t.Error(err)
	}
	if len(stolen) != 0 {
		t.Errorf("it got %v", stolen)
	}
	if strings.Contains(r.log.String(), "in-the-address") {
		t.Error("the log has the whole address")
	}
	// The same server, reached by a sign-in.
	to, _ := parseAddress(s.URL())
	if resp, err := r.signInClient(to, "").Get(s.URL()); err == nil {
		resp.Body.Close()
		t.Error("the sign-in door took a redirect")
	}
	if len(stolen) != 0 {
		t.Errorf("it got %v", stolen)
	}
}

// The door itself lets a tool call leave once, whatever is above it.
func TestTheDoorSendsACallOnce(t *testing.T) {
	to, _ := parseAddress("https://mcp.example.com/mcp")
	for _, tt := range []struct {
		first int // the first answer; 0 is a broken connection
		again bool
	}{{0, false}, {200, false}, {400, false}, {403, false}, {404, false}, {500, false}, {503, false}, {401, true}} {
		sent := 0
		d := &door{to: to, max: maxBody, count: usage.Counter{Meter: usage.NewMeter(nil)}, next: trip(func(r *http.Request) (*http.Response, error) {
			sent++
			if tt.first == 0 {
				return nil, io.ErrUnexpectedEOF
			}
			return reply(r, tt.first, ""), nil
		})}
		f := &flight{}
		send := func(method string) error {
			req, _ := http.NewRequestWithContext(withFlight(context.Background(), f), http.MethodPost, to.url, strings.NewReader(`{"id":1,"method":"`+method+`"}`))
			_, err := d.RoundTrip(req)
			return err
		}
		_ = send(callMethod)
		if err := send(callMethod); errors.Is(err, errSecondSend) == tt.again || (sent == 2) != tt.again {
			t.Errorf("after %d: %v, sent %d", tt.first, err, sent)
		}
		if tt.again {
			if err := send(callMethod); err == nil && sent > 3 {
				t.Errorf("after two 401s: sent %d", sent)
			}
		}
		if err := send("tools/list"); errors.Is(err, errSecondSend) {
			t.Error("a list is not a call")
		}
	}
}

func TestHTTP1Only(t *testing.T) {
	var proto string
	s := httptest.NewUnstartedServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) { proto = r.Proto }))
	s.EnableHTTP2 = true
	s.StartTLS()
	defer s.Close()
	tr := newTransport()
	tr.TLSClientConfig = &tls.Config{RootCAs: s.Client().Transport.(*http.Transport).TLSClientConfig.RootCAs, MinVersion: tls.VersionTLS12}
	resp, err := (&http.Client{Transport: tr}).Get(s.URL)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if proto != "HTTP/1.1" {
		t.Errorf("spoke %s", proto)
	}
}

func TestACertificateNobodyTrusts(t *testing.T) {
	s := httptest.NewTLSServer(http.NotFoundHandler())
	defer s.Close()
	s.Config.ErrorLog = nil
	_, err := newRig(t).Add(ctx(t), "Tracker", s.URL, "token-12345")
	if !errors.Is(err, ErrNoAnswer) {
		t.Fatal(err)
	}
	contains(t, err.Error(), "could not make a safe connection", "certificate", "Nothing was added")
}

func TestABodyHasACap(t *testing.T) {
	over := errors.New("over")
	for size, want := range map[int]error{9: nil, 10: nil, 11: over, 5000: over} {
		c := &capped{ReadCloser: io.NopCloser(bytes.NewReader(make([]byte, size))), left: 10, over: func() error { return over }}
		b, err := io.ReadAll(c)
		if !errors.Is(err, want) || len(b) > 10 || want == nil && len(b) != size {
			t.Errorf("%d bytes: read %d, %v", size, len(b), err)
		}
	}
	to, _ := parseAddress("http://127.0.0.1:1/")
	d := &signInDoor{to: to, reg: secrets.NewRegistry(), count: usage.Counter{Meter: usage.NewMeter(nil)}, next: trip(func(r *http.Request) (*http.Response, error) {
		return reply(r, 200, strings.Repeat("x", maxSignInBody+1)), nil
	})}
	req, _ := http.NewRequest(http.MethodGet, "https://login.example.org/", nil)
	if _, err := d.RoundTrip(req); err == nil || !strings.Contains(err.Error(), "more than Semper reads") {
		t.Error(err)
	}
}

// What passes the sign-in door is hidden before anything can print it.
func TestTheSignInDoorHidesWhatPasses(t *testing.T) {
	to, _ := parseAddress("https://mcp.example.com/")
	reg := secrets.NewRegistry()
	d := &signInDoor{to: to, reg: reg, count: usage.Counter{Meter: usage.NewMeter(nil)}, next: trip(func(r *http.Request) (*http.Response, error) {
		return reply(r, 200, `{"access_token":"out-access-1","refresh_token":"out-refresh-1","client_secret":"out-secret-1","id_token":"out-id-token","scope":"issues-scope","token_type":"e"}`), nil
	})}
	form := url.Values{"code": {"in-code-0001"}, "code_verifier": {"in-verifier-1"}, "refresh_token": {"in-refresh-1"}, "client_secret": {"in-secret-01"}, "client_id": {"the-client-id"}}
	req, _ := http.NewRequest(http.MethodPost, "https://login.example.org/token", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.SetBasicAuth("the-client-id", "basic-secret-1")
	resp, err := d.RoundTrip(req)
	if err != nil {
		t.Fatal(err)
	}
	if b, _ := io.ReadAll(resp.Body); !strings.Contains(string(b), "out-access-1") {
		t.Error("the answer is passed on whole")
	}
	_, basic, _ := strings.Cut(req.Header.Get("Authorization"), " ")
	for _, v := range []string{"out-access-1", "out-refresh-1", "out-secret-1", "out-id-token", "in-code-0001", "in-verifier-1", "in-refresh-1", "in-secret-01", "basic-secret-1", basic} {
		if reg.Scrub(v) != secrets.Redacted {
			t.Errorf("%s shows", v)
		}
	}
	for _, v := range []string{"issues-scope", "the-client-id", "Semper"} {
		if reg.Scrub(v) != v {
			t.Errorf("%s is hidden", v)
		}
	}
}

func TestLocalhostIsThisComputer(t *testing.T) {
	s := mock(t, connmock.Options{})
	r := newRig(t)
	c := r.add(strings.Replace(s.URL(), "127.0.0.1", "localhost", 1), "")
	if _, err := r.Call(ctx(t), c.ID, "list_issues", nil); err != nil {
		t.Error(err)
	}
}

func TestEveryCallIsDeclared(t *testing.T) {
	tool := Usage()
	if err := tool.Check(); err != nil {
		t.Error(err)
	}
	r := newRig(t)
	r.lim.idle = 50 * time.Millisecond
	s, c := signedIn(t, r, connmock.Options{})
	r.lim.call = 300 * time.Millisecond
	s.Slow(5 * time.Second)
	_, _ = r.Call(ctx(t), c.ID, "list_issues", nil)
	seen := map[string]bool{}
	eventually(t, "a connection ends and a call is cancelled", func() bool {
		for _, k := range r.meter.Snapshot() {
			if k.Tool != UsageTool {
				t.Errorf("counted under %q", k.Tool)
			}
			seen[k.Key] = true
		}
		return seen[usageEnd] && seen["notifications/cancelled"]
	})
	for k := range seen {
		if !tool.Keys()[k] {
			t.Errorf("%q is not declared", k)
		}
	}
	for k := range tool.Keys() {
		if !seen[k] && k != usageReply && k != usageResume { // only some servers ask for these
			t.Errorf("%q is declared and was not seen", k)
		}
	}
	hosts := fmt.Sprint(tool.Hosts, tool.Inbound, tool.Keychain)
	contains(t, hosts, "127.0.0.1", backPath, "bot-connector-<id>")
}

// Any page can knock at the door. What it brings does not blank the logs.
func TestAStrangersCodeIsNotKept(t *testing.T) {
	r := newRig(t)
	s := mock(t, connmock.Options{Mode: connmock.SignIn})
	c := r.add(s.URL(), "")
	page, err := r.SignIn(ctx(t), c.ID)
	if err != nil {
		t.Fatal(err)
	}
	u, _ := url.Parse(page)
	resp, err := http.Get(u.Query().Get("redirect_uri") + "?code=connector&state=guess")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest || r.reg.Scrub("connector") != "connector" {
		t.Errorf("%d, and now %q", resp.StatusCode, r.reg.Scrub("connector"))
	}
}

// Only a 401 is a reason for a new token, and only a new token for a second try.
func TestWhenTheTokenIsRenewed(t *testing.T) {
	for _, tt := range []struct {
		status int
		renew  error
		asked  bool
		again  bool
	}{{401, nil, true, true}, {401, errNoWay, true, false}, {403, nil, false, false}} {
		asked := false
		b := &bearer{again: func(_ context.Context, used secret) error {
			asked = used == "used-token-1"
			return tt.renew
		}}
		req, _ := http.NewRequest(http.MethodPost, "https://mcp.example.com/", nil)
		req.Header.Set("Authorization", "Bearer used-token-1")
		if err := b.Authorize(context.Background(), req, reply(req, tt.status, "no")); (err == nil) != tt.again || asked != tt.asked {
			t.Errorf("%+v: asked %v, %v", tt, asked, err)
		}
	}
}
