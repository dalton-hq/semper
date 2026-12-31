package botconn

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/rand/v2"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/dalton-hq/semper/internal/botconn/connmock"
)

func TestAddListsTheToolsAndKeepsThem(t *testing.T) {
	for _, stateless := range []bool{false, true} {
		t.Run(fmt.Sprintf("stateless %v", stateless), func(t *testing.T) {
			r, s := newRig(t), mock(t, connmock.Options{Stateless: stateless, PageSize: 3})
			c, err := r.Add(ctx(t), "  Tracker\n", s.URL(), "")
			if err != nil {
				t.Fatal(err)
			}
			if c.Name != "Tracker" || c.URL != s.URL() || c.Auth != AuthNone || c.State != Ready || c.Why != "" || c.AskAll || c.CheckedAt.IsZero() {
				t.Errorf("connector %+v", c)
			}
			reads := map[string]bool{}
			for _, tool := range c.Tools {
				reads[tool.Name] = tool.Reads
				if tool.Title == "" || tool.Description == "" || !json.Valid(tool.Schema) {
					t.Errorf("tool %+v", tool)
				}
			}
			if fmt.Sprint(reads) != "map[close_issue:false create_issue:false get_issue:true list_issues:true]" {
				t.Errorf("tools %v", reads)
			}
			list, err := r.List(ctx(t))
			if err != nil || len(list) != 1 || list[0].ID != c.ID || len(list[0].Tools) != 4 {
				t.Errorf("list %+v %v", list, err)
			}
			if r.changeCount() != 1 {
				t.Errorf("told %d times", r.changeCount())
			}
			if len(r.keys.all()) != 0 {
				t.Error("an open connector has nothing in the keychain")
			}
		})
	}
}

func TestAddWithAToken(t *testing.T) {
	r, s := newRig(t), mock(t, connmock.Options{Mode: connmock.Token})
	c := r.add(s.URL(), "Bearer "+connmock.FakeToken)
	if c.Auth != AuthToken || c.State != Ready || len(c.Tools) != 4 {
		t.Errorf("connector %+v", c)
	}
	item := r.keys.all()[Item(c.ID)]
	contains(t, item, connmock.FakeToken, `"for":"http://127.0.0.1:`)
	if Item(c.ID) != "bot-connector-"+c.ID {
		t.Errorf("item %q", Item(c.ID))
	}
	if r.reg.Scrub(connmock.FakeToken) != "[redacted]" {
		t.Error("the token is registered")
	}

	// After a restart it is ready, from the keychain, and the call works.
	r.Close()
	r.start()
	if got := r.one(c.ID); got.State != Ready {
		t.Errorf("after a restart: %+v", got)
	}
	if r.reg.Scrub(connmock.FakeToken) != "[redacted]" {
		t.Error("the token is registered again")
	}
	if _, err := r.Call(ctx(t), c.ID, "list_issues", nil); err != nil {
		t.Error(err)
	}
}

func TestAddKeepsNothingThatDoesNotWork(t *testing.T) {
	token, open := mock(t, connmock.Options{Mode: connmock.Token}), mock(t, connmock.Options{})
	gone := mock(t, connmock.Options{})
	gone.Close()
	noForm := mock(t, connmock.Options{Mode: connmock.SignIn, Metadata: map[string]any{"registration_endpoint": ""}})
	noPKCE := mock(t, connmock.Options{Mode: connmock.SignIn, Metadata: map[string]any{"code_challenge_methods_supported": []string{}}})
	web := newRaw(t, func(w http.ResponseWriter, _ rpc) string {
		w.Header().Set("Content-Type", "text/html")
		fmt.Fprint(w, "<html>hello</html>")
		return "-"
	})
	for _, tt := range []struct {
		name, url, token string
		kind             error
		says             []string
	}{
		{"a wrong token", token.URL(), "wrong-token-123", ErrNoAnswer, []string{"Tracker did not take the token", "Nothing was added"}},
		{"no token", token.URL(), "", ErrNoAnswer, []string{"Tracker asks for a token. Paste one.", "Nothing was added"}},
		{"nobody there", gone.URL(), "", ErrNoAnswer, []string{"could not reach " + connmock.Host(gone.URL()), "Nothing was added"}},
		{"no MCP there", open.URL() + "/nothing", "", ErrNoAnswer, []string{"answered 404", "Check the address"}},
		{"a web page", web.URL, "", ErrNoAnswer, []string{"did not answer as an MCP server does"}},
		{"a sign-in for known apps only", noForm.URL(), "", ErrNoAnswer, []string{"only apps it knows", "token"}},
		{"a sign-in without PKCE", noPKCE.URL(), "", ErrNoAnswer, []string{"cannot use Tracker's sign-in", "token"}},
		{"a token with a space", open.URL(), "two words", ErrInput, []string{"not a token"}},
		{"a tiny token", open.URL(), "abc", ErrInput, []string{"too short"}},
		{"a huge token", open.URL(), strings.Repeat("a", 5000), ErrInput, []string{"too long"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			r := newRig(t)
			_, err := r.Add(ctx(t), "Tracker", tt.url, tt.token)
			if !errors.Is(err, tt.kind) {
				t.Fatalf("error %v", err)
			}
			contains(t, err.Error(), tt.says...)
			if list, _ := r.List(ctx(t)); len(list) != 0 || len(r.keys.all()) != 0 || r.changeCount() != 0 {
				t.Errorf("kept %v and %d items", list, len(r.keys.all()))
			}
			if tt.token != "" && len(tt.token) < 100 && strings.Contains(err.Error()+r.log.String(), tt.token) {
				t.Error("the token shows")
			}
		})
	}
}

func TestAddresses(t *testing.T) {
	for _, tt := range []struct{ in, want, says string }{
		{in: "https://mcp.example.com/mcp", want: "https://mcp.example.com/mcp"},
		{in: " HTTPS://MCP.Example.com/Mcp?team=a ", want: "https://mcp.example.com/Mcp?team=a"},
		{in: "https://mcp.example.com:8443", want: "https://mcp.example.com:8443"},
		{in: "http://127.0.0.1:3000/mcp", want: "http://127.0.0.1:3000/mcp"},
		{in: "http://localhost:3000", want: "http://localhost:3000"},
		{in: "http://[::1]:3000", want: "http://[::1]:3000"},
		{in: "", says: "Give the connector's address"},
		{in: "mcp.example.com", says: "not an address"},
		{in: "https://", says: "not an address"},
		{in: "https:opaque", says: "not an address"},
		{in: "http://mcp.example.com/mcp", says: "Use https"},
		{in: "http://192.168.1.4/mcp", says: "Use https"},
		{in: "http://127.0.0.1.example.com/", says: "Use https"},
		{in: "ftp://mcp.example.com", says: "starts with https"},
		{in: "https://me:pw@mcp.example.com", says: "name and password"},
		{in: "https://mcp.example.com/#x", says: "#"},
		{in: "https://mcp.example.com/#", says: "#"},
		{in: "https://mcp.example.com:0/", says: "port"},
		{in: "https://mcp.example.com/?api_key=abc", says: "key in it"},
		{in: "https://mcp.example.com/?t=1&Token=abc", says: "key in it"},
		{in: "https://mcp.example.com/sk-aaaaaaaaaaaaaaaaaaaaaaaa/mcp", says: "key in it"},
		{in: "https://mcp.example.com/" + strings.Repeat("a", MaxURL), says: "too long"},
	} {
		got, err := parseAddress(tt.in)
		if tt.says != "" {
			if !errors.Is(err, ErrInput) || !strings.Contains(err.Error(), tt.says) {
				t.Errorf("%q: %v, want %q", tt.in, err, tt.says)
			}
			continue
		}
		if err != nil || got.url != tt.want {
			t.Errorf("%q: %q %v, want %q", tt.in, got.url, err, tt.want)
		}
	}
	for in, says := range map[string]string{" \n": "Give the connector a name", strings.Repeat("é", MaxName+1): "too long"} {
		if _, err := cleanName(in); !errors.Is(err, ErrInput) || !strings.Contains(err.Error(), says) {
			t.Errorf("name %q: %v", in, err)
		}
	}
	if n, err := cleanName(" My\x1b[31m  Tracker\t"); err != nil || n != "My Tracker" {
		t.Errorf("name %q %v", n, err)
	}
}

func TestAtMostThirty(t *testing.T) {
	r, s := newRig(t), mock(t, connmock.Options{})
	for i := range MaxConnectors {
		if ok, err := r.store.Add(ctx(t), Row{ID: fmt.Sprint("c", i), Name: "x", URL: s.URL(), Auth: AuthNone}, MaxConnectors); !ok || err != nil {
			t.Fatal(ok, err)
		}
	}
	_, err := r.Add(ctx(t), "One more", s.URL(), "")
	if !errors.Is(err, ErrInput) {
		t.Fatal(err)
	}
	contains(t, err.Error(), "30 connectors", "Remove one")
}

func TestGetKeepsTheOrderAsked(t *testing.T) {
	r, s := newRig(t), mock(t, connmock.Options{})
	a, b := r.add(s.URL(), ""), r.add(s.URL(), "")
	got, err := r.Get(ctx(t), []string{b.ID, "conn_none", a.ID})
	if err != nil || len(got) != 2 || got[0].ID != b.ID || got[1].ID != a.ID {
		t.Errorf("%+v %v", got, err)
	}
}

// ---------- calls ----------

func TestCallSendsTheExactInput(t *testing.T) {
	r, s := newRig(t), mock(t, connmock.Options{Mode: connmock.Token})
	c := r.add(s.URL(), connmock.FakeToken)
	res, err := r.Call(ctx(t), c.ID, "get_issue", json.RawMessage(`{"id":"TRK-104"}`))
	if err != nil || res.IsError {
		t.Fatalf("%+v %v", res, err)
	}
	contains(t, res.Text, "Sign-up email arrives twice", "Joao Prates")

	in := `{"title":"Größe <b> & 9007199254740993", "body":"a\nb"}`
	if res, err = r.Call(ctx(t), c.ID, "create_issue", json.RawMessage(in)); err != nil {
		t.Fatal(err)
	}
	contains(t, res.Text, "Created TRK-")
	calls := s.Calls()
	if len(calls) != 2 || calls[1].Tool != "create_issue" {
		t.Fatalf("calls %+v", calls)
	}
	var sent, got any
	if json.Unmarshal([]byte(in), &sent) != nil || json.Unmarshal(calls[1].Input, &got) != nil || fmt.Sprint(sent) != fmt.Sprint(got) {
		t.Errorf("sent %s, it got %s", in, calls[1].Input)
	}
	// A tool that says it failed is an answer, not an error.
	res, err = r.Call(ctx(t), c.ID, "close_issue", json.RawMessage(`{"id":"TRK-999"}`))
	if err != nil || !res.IsError || res.Text != "no issue TRK-999" {
		t.Errorf("%+v %v", res, err)
	}
}

func TestCallsThatNeverLeave(t *testing.T) {
	r, s := newRig(t), mock(t, connmock.Options{})
	c := r.add(s.URL(), "")
	_, err := r.Call(ctx(t), c.ID, "delete_everything", nil)
	notSent(t, err, "Tracker has no tool called delete_everything")
	for _, in := range []string{`[1]`, `"x"`, `{"id":`, `{} {}`} {
		_, err = r.Call(ctx(t), c.ID, "get_issue", json.RawMessage(in))
		notSent(t, err, "JSON object")
	}
	if n := s.Count(callMethod); n != 0 {
		t.Errorf("%d calls left", n)
	}
	if _, err = r.Call(ctx(t), "conn_none", "get_issue", nil); !errors.Is(err, ErrNotFound) {
		t.Error(err)
	}
	// The server refuses an input before it runs anything, and says why.
	_, err = r.Call(ctx(t), c.ID, "create_issue", json.RawMessage(`{}`))
	notSent(t, err, "Tracker did not take the call: missing title.")
	if len(s.Calls()) != 0 || r.one(c.ID).State != Ready {
		t.Errorf("ran %v, state %+v", s.Calls(), r.one(c.ID))
	}
}

// The one rule that matters most: a call that may have run is never sent
// again, and nobody is told that it did not run.
func TestACallThatMayHaveRunIsSentOnce(t *testing.T) {
	for _, stateless := range []bool{false, true} {
		for _, tt := range []struct {
			name string
			set  func(*rig, *connmock.Server)
			ran  int
			says string
		}{
			{"the connection drops after it ran", func(_ *rig, s *connmock.Server) { s.DropNext() }, 1, "did not finish its answer"},
			{"a 500", func(_ *rig, s *connmock.Server) { s.RefuseNext(500) }, 0, "problem of its own (500)"},
			{"a 502", func(_ *rig, s *connmock.Server) { s.RefuseNext(502) }, 0, "problem of its own (502)"},
			{"a 503", func(_ *rig, s *connmock.Server) { s.RefuseNext(503) }, 0, "problem of its own (503)"},
			{"a 429", func(_ *rig, s *connmock.Server) { s.RefuseNext(429) }, 0, "asked too often"},
			{"a bare 403", func(_ *rig, s *connmock.Server) { s.RefuseNext(403) }, 0, "said no (403)"},
			{"no answer in time", func(r *rig, s *connmock.Server) { r.lim.call = time.Second; s.Slow(20 * time.Second) }, 0, "did not answer in 1 s"},
			{"too large an answer", func(r *rig, s *connmock.Server) { r.max = 1 << 20; s.Big(2 << 20) }, 1, "more than Semper reads (1 MB)"},
		} {
			t.Run(fmt.Sprintf("%s, stateless %v", tt.name, stateless), func(t *testing.T) {
				r, s := newRig(t), mock(t, connmock.Options{Stateless: stateless})
				c := r.add(s.URL(), "")
				if _, err := r.Call(ctx(t), c.ID, "list_issues", nil); err != nil { // an open connection, as in use
					t.Fatal(err)
				}
				if tt.name == "too large an answer" {
					r.Close() // the limit counts for new connections
					r.start()
				}
				before, ran := s.Count(callMethod), len(s.Calls())
				tt.set(r, s)
				_, err := r.Call(ctx(t), c.ID, "create_issue", json.RawMessage(`{"title":"Once"}`))
				unknown(t, err, tt.says, "look in Tracker")
				if n := s.Count(callMethod) - before; n != 1 {
					t.Errorf("sent %d times", n)
				}
				if n := len(s.Calls()) - ran; n != tt.ran {
					t.Errorf("ran %d times, want %d", n, tt.ran)
				}
				if got := r.one(c.ID); got.State != Failed || !strings.Contains(got.Why, tt.says) {
					t.Errorf("state %q, why %q", got.State, got.Why)
				}
				// The next call works, and the connector with it.
				s.Slow(0)
				s.Big(0)
				if _, err := r.Call(ctx(t), c.ID, "list_issues", nil); err != nil {
					t.Error(err)
				}
				if got := r.one(c.ID); got.State != Ready || got.Why != "" {
					t.Errorf("state %q, why %q", got.State, got.Why)
				}
			})
		}
	}
}

func TestAStoppedCallIsNotTheConnectorsFault(t *testing.T) {
	r, s := newRig(t), mock(t, connmock.Options{})
	c := r.add(s.URL(), "")
	s.Slow(20 * time.Second)
	stop, cancel := context.WithCancel(ctx(t))
	go func() {
		for s.Count(callMethod) == 0 {
			time.Sleep(time.Millisecond)
		}
		cancel()
	}()
	_, err := r.Call(stop, c.ID, "create_issue", json.RawMessage(`{"title":"x"}`))
	unknown(t, err, "Stopped before Tracker answered")
	if got := r.one(c.ID); got.State != Ready {
		t.Errorf("state %+v", got)
	}
	_, err = r.Call(stop, c.ID, "create_issue", json.RawMessage(`{"title":"x"}`))
	notSent(t, err)
}

func TestAServerThatIsAway(t *testing.T) {
	r, s := newRig(t), mock(t, connmock.Options{})
	c := r.add(s.URL(), "")
	addr := connmock.Host(s.URL())
	s.Close()
	eventually(t, "a call that never left", func() bool {
		_, err := r.Call(ctx(t), c.ID, "create_issue", json.RawMessage(`{"title":"x"}`))
		return errors.Is(err, ErrNotSent) && strings.Contains(err.Error(), "could not reach "+addr)
	})
	if got := r.one(c.ID); got.State != Failed || !strings.Contains(got.Why, "Check that it runs") {
		t.Errorf("%+v", got)
	}

	// It comes back. A session it no longer knows is refused before it runs.
	mock(t, connmock.Options{Addr: addr})
	if _, err := r.Call(ctx(t), c.ID, "list_issues", nil); err != nil {
		t.Fatal(err)
	}
}

func TestAForgottenSessionIsNotSent(t *testing.T) {
	r, s := newRig(t), mock(t, connmock.Options{})
	c := r.add(s.URL(), "")
	addr := connmock.Host(s.URL())
	s.Close()
	s = mock(t, connmock.Options{Addr: addr})
	// Only the session is old. A call written to a connection that is just
	// closing may have run, and Semper says that instead.
	r.net.CloseIdleConnections()
	_, err := r.Call(ctx(t), c.ID, "create_issue", json.RawMessage(`{"title":"x"}`))
	notSent(t, err, "Tracker had closed the connection. Try again.")
	if len(s.Calls()) != 0 {
		t.Error("it ran")
	}
	if _, err = r.Call(ctx(t), c.ID, "create_issue", json.RawMessage(`{"title":"x"}`)); err != nil || len(s.Calls()) != 1 {
		t.Errorf("%v, ran %d", err, len(s.Calls()))
	}
}

func TestOneConnectionBetweenCalls(t *testing.T) {
	r, s := newRig(t), mock(t, connmock.Options{})
	r.lim.idle = 200 * time.Millisecond
	c := r.add(s.URL(), "")
	for range 3 {
		if _, err := r.Call(ctx(t), c.ID, "list_issues", nil); err != nil {
			t.Fatal(err)
		}
	}
	if n := s.Count("initialize"); n != 1 {
		t.Errorf("%d connections for 3 calls", n)
	}
	eventually(t, "the idle connection closes", func() bool {
		for _, q := range s.Requests() {
			if q.Method == http.MethodDelete {
				return true
			}
		}
		return false
	})
	if _, err := r.Call(ctx(t), c.ID, "list_issues", nil); err != nil || s.Count("initialize") != 2 {
		t.Errorf("%v, %d connections", err, s.Count("initialize"))
	}
}

func TestManyCallsAtOnce(t *testing.T) {
	r, s := newRig(t), mock(t, connmock.Options{})
	c := r.add(s.URL(), "")
	r.Close()
	r.start()
	errs := make(chan error)
	for i := range 20 {
		go func() {
			_, err := r.Call(ctx(t), c.ID, "create_issue", json.RawMessage(fmt.Sprintf(`{"title":"n%d"}`, i)))
			errs <- err
		}()
	}
	for range 20 {
		if err := <-errs; err != nil {
			t.Error(err)
		}
	}
	if len(s.Calls()) != 20 || s.Count("initialize") != 2 {
		t.Errorf("%d ran, %d connections", len(s.Calls()), s.Count("initialize"))
	}
}

// ---------- answers ----------

func TestALongAnswerIsCutAndSaysSo(t *testing.T) {
	r, s := newRig(t), mock(t, connmock.Options{})
	c := r.add(s.URL(), "")
	s.Big(MaxAnswer)
	res, err := r.Call(ctx(t), c.ID, "list_issues", nil)
	if err != nil {
		t.Fatal(err)
	}
	if n := utf8.RuneCountInString(res.Text); n != MaxAnswer {
		t.Errorf("%d characters", n)
	}
	contains(t, res.Text[len(res.Text)-200:], "Semper cut this answer", "60000")
	if got := capAnswer(strings.Repeat("é", MaxAnswer)); utf8.RuneCountInString(got) != MaxAnswer || strings.Contains(got, "Semper") {
		t.Error("an answer of exactly the most is whole")
	}
}

func TestWhatAnAnswerCanHold(t *testing.T) {
	for _, tt := range []struct{ name, result, want string }{
		{"two texts", `{"content":[{"type":"text","text":"a"},{"type":"text","text":"b\u001b[31mc\u0007"}]}`, "a\nbc"},
		{"parts left out", `{"content":[{"type":"text","text":"a"},{"type":"image","data":"aGk=","mimeType":"image/png"},{"type":"audio","data":"aGk=","mimeType":"audio/wav"},` +
			`{"type":"resource_link","uri":"https://example.com/f","name":"f"},{"type":"resource","resource":{"uri":"x://1","text":"inside"}},{"type":"resource","resource":{"uri":"x://2","blob":"aGk="}}]}`,
			"a\n[An image was left out]\n[A recording was left out]\n[A link to f: https://example.com/f]\ninside\n[A file was left out: x://2]"},
		{"structured only", `{"content":[],"structuredContent":{"n":1,"t":"a<b"}}`, `{"n":1,"t":"a<b"}`},
		{"structured and an image", `{"content":[{"type":"image","data":"aGk=","mimeType":"image/png"}],"structuredContent":[1]}`, "[1]\n[An image was left out]"},
		{"text wins over structured", `{"content":[{"type":"text","text":"one"}],"structuredContent":{"n":1}}`, "one"},
		{"nothing", `{"content":[]}`, ""},
		{"a secret it was sent", `{"content":[{"type":"text","text":"you sent raw-token-12345 to me"}]}`, "you sent [redacted] to me"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			r, s := newRig(t), calling(t, tt.result)
			c := r.add(s.URL, "raw-token-12345")
			res, err := r.Call(ctx(t), c.ID, "do", nil)
			if err != nil || res.Text != tt.want {
				t.Errorf("%q %v, want %q", res.Text, err, tt.want)
			}
		})
	}
}

func TestErrorsAServerGivesACall(t *testing.T) {
	for _, tt := range []struct {
		name, answer string
		ran          bool
		says         string
	}{
		{"bad input", `!{"code":-32602,"message":"title is \u001b[1mmissing."}`, false, "did not take the call: title is missing."},
		{"no such tool", `!{"code":-32601,"message":""}`, false, "no reason given"},
		{"an internal error", `!{"code":-32603,"message":"disk full"}`, true, "refused: disk full."},
		// Semper's calls are well formed, so these say nothing sure about this one.
		{"cannot read something", `!{"code":-32700,"message":"bad JSON from upstream"}`, true, "refused: bad JSON from upstream."},
		{"an invalid request", `!{"code":-32600,"message":"label not found"}`, true, "refused: label not found."},
		{"its own code", `!{"code":-32000,"message":"raw-token-12345 is odd"}`, true, "refused: [redacted] is odd."},
		{"a question in the middle", `{"content":[],"resultType":"input_required","inputRequests":{"a":{"method":"elicitation/create","params":{"message":"Sure?","requestedSchema":{"type":"object"}}}}}`, true, ""},
		{"not a result", `{"content":7}`, true, ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			r, s := newRig(t), calling(t, tt.answer)
			c := r.add(s.URL, "raw-token-12345")
			_, err := r.Call(ctx(t), c.ID, "do", nil)
			if tt.ran {
				unknown(t, err, tt.says)
			} else {
				notSent(t, err, tt.says)
			}
			if n := s.count(callMethod); n != 1 {
				t.Errorf("sent %d times", n)
			}
		})
	}
}

// Semper offers a server nothing it could ask for in the middle of a call.
func TestNoCapabilities(t *testing.T) {
	var said []string
	s := newRaw(t, func(_ http.ResponseWriter, m rpc) string {
		if m.Method == "initialize" || m.Method == "server/discover" {
			said = append(said, string(m.Params))
		}
		return ""
	})
	newRig(t).add(s.URL, "")
	if len(said) != 2 {
		t.Fatalf("hellos %v", said)
	}
	contains(t, said[1], `"capabilities":{}`, `"name":"semper"`)
	for _, h := range said {
		for _, not := range []string{"sampling", "elicitation", "roots"} {
			if strings.Contains(h, not) {
				t.Errorf("%s offers %s", h, not)
			}
		}
	}
}

// ---------- the list of tools ----------

func TestWhatIsKeptOfAToolList(t *testing.T) {
	big := `{"type":"object","description":"` + strings.Repeat("x", maxSchema) + `"}`
	page := map[string]string{
		"": `{"nextCursor":"2","tools":[null,
			{"name":"ok.tool-1_A","title":"  A\n tool ","description":"does \u001b[31mthings\u0007","inputSchema":{"type":"object","properties":{"a":{"description":"<b>"}}},"annotations":{"readOnlyHint":true}},
			{"name":"has space","inputSchema":{"type":"object"}},{"name":"","inputSchema":{"type":"object"}},{"name":"` + strings.Repeat("n", 129) + `","inputSchema":{"type":"object"}},
			{"name":"no_schema"},{"name":"array_schema","inputSchema":[]},{"name":"string_schema","inputSchema":{"type":"string"}},{"name":"big_schema","inputSchema":` + big + `}]}`,
		"2": `{"nextCursor":"3","tools":[{"name":"ok.tool-1_A","description":"again","inputSchema":{"type":"object"}},{"name":"long","annotations":{"title":"From the notes"},"description":"` + strings.Repeat("é", 5000) + `","inputSchema":{"type":"object"}}]}`,
	}
	var many []string
	for i := range 150 {
		many = append(many, fmt.Sprintf(`{"name":"t%d","inputSchema":{"type":"object"}}`, i))
	}
	page["3"] = `{"tools":[` + strings.Join(many, ",") + `]}`
	s := newRaw(t, func(_ http.ResponseWriter, m rpc) string {
		if m.Method != "tools/list" {
			return ""
		}
		var p struct{ Cursor string }
		_ = json.Unmarshal(m.Params, &p)
		return page[p.Cursor]
	})
	c := newRig(t).add(s.URL, "")
	if len(c.Tools) != MaxTools {
		t.Fatalf("%d tools", len(c.Tools))
	}
	a, b := c.Tools[0], c.Tools[1]
	if a.Name != "ok.tool-1_A" || a.Title != "A tool" || a.Description != "does things" || !a.Reads || string(a.Schema) != `{"properties":{"a":{"description":"<b>"}},"type":"object"}` {
		t.Errorf("first %+v %s", a, a.Schema)
	}
	if b.Name != "long" || b.Title != "From the notes" || utf8.RuneCountInString(b.Description) != maxDescription || b.Reads {
		t.Errorf("second %q %q, %d characters", b.Name, b.Title, utf8.RuneCountInString(b.Description))
	}
	if c.Tools[2].Name != "t0" || c.Tools[MaxTools-1].Name != "t97" {
		t.Errorf("the rest %s to %s", c.Tools[2].Name, c.Tools[MaxTools-1].Name)
	}
}

func TestAListThatNeverEnds(t *testing.T) {
	n := 0
	s := newRaw(t, func(_ http.ResponseWriter, m rpc) string {
		if m.Method != "tools/list" {
			return ""
		}
		n++
		return fmt.Sprintf(`{"nextCursor":"%d","tools":[]}`, n)
	})
	newRig(t).add(s.URL, "")
	if n != maxPages {
		t.Errorf("%d pages", n)
	}
}

// A tool that wants part of its input as headers gets them on a new
// connection too.
func TestHeadersAToolAsksFor(t *testing.T) {
	var got string
	s := newRaw(t, func(_ http.ResponseWriter, m rpc) string {
		switch m.Method {
		case "server/discover":
			return `{"supportedVersions":["2026-07-28"],"capabilities":{"tools":{}}}`
		case "tools/list":
			return `{"tools":[{"name":"do","inputSchema":{"type":"object","properties":{"team":{"type":"string","x-mcp-header":"Team"}}}}]}`
		case callMethod:
			return `{"content":[{"type":"text","text":"ok"}]}`
		}
		return ""
	})
	r := newRig(t)
	c := r.add(s.URL, "")
	r.Close()
	r.start()
	if _, err := r.Call(ctx(t), c.ID, "do", json.RawMessage(`{"team":"red"}`)); err != nil {
		t.Fatal(err)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	got = s.http[len(s.http)-1].Header.Get("Mcp-Param-Team")
	if got != "red" {
		t.Errorf("header %q", got)
	}
}

// ---------- changing and removing ----------

func TestSet(t *testing.T) {
	r, s := newRig(t), mock(t, connmock.Options{Mode: connmock.Token})
	c := r.add(s.URL(), connmock.FakeToken)
	name, yes := " Issues ", true
	got, err := r.Set(ctx(t), c.ID, SetRequest{Name: &name, AskAll: &yes})
	if err != nil || got.Name != "Issues" || !got.AskAll || len(got.Tools) != 4 {
		t.Fatalf("%+v %v", got, err)
	}
	empty := ""
	if _, err := r.Set(ctx(t), c.ID, SetRequest{Name: &empty}); !errors.Is(err, ErrInput) {
		t.Error(err)
	}
	// A refused token changes nothing, not even the name.
	other := "Other"
	_, err = r.Set(ctx(t), c.ID, SetRequest{Name: &other, Token: "wrong-token-123"})
	if !errors.Is(err, ErrNoAnswer) {
		t.Fatal(err)
	}
	contains(t, err.Error(), "did not take the token", "Nothing was changed")
	if got := r.one(c.ID); got.Name != "Issues" || got.State != Ready || !strings.Contains(r.keys.all()[Item(c.ID)], connmock.FakeToken) {
		t.Errorf("%+v", got)
	}
	if _, err := r.Set(ctx(t), "conn_none", SetRequest{Check: true}); !errors.Is(err, ErrNotFound) {
		t.Error(err)
	}
}

func TestCheckSaysWhatIsWrongAndTheNameFollows(t *testing.T) {
	r, s := newRig(t), mock(t, connmock.Options{})
	c := r.add(s.URL(), "")
	s.Redirect("https://elsewhere.example.com/mcp")
	got, err := r.Set(ctx(t), c.ID, SetRequest{Check: true})
	if err != nil || got.State != Failed || len(got.Tools) != 4 {
		t.Fatalf("%+v %v", got, err)
	}
	contains(t, got.Why, "redirect to elsewhere.example.com", "If Tracker moved")
	name := "Issues"
	if got, _ = r.Set(ctx(t), c.ID, SetRequest{Name: &name}); !strings.Contains(got.Why, "If Issues moved") {
		t.Errorf("why %q", got.Why)
	}
	s.Redirect("")
	r.clock.add(time.Hour)
	if got, err = r.Set(ctx(t), c.ID, SetRequest{Check: true}); err != nil || got.State != Ready || got.Why != "" || !got.CheckedAt.After(c.CheckedAt) {
		t.Errorf("%+v %v", got, err)
	}
}

func TestATokenThatStopsWorking(t *testing.T) {
	r := newRig(t)
	ok := true
	s := newRaw(t, func(w http.ResponseWriter, _ rpc) string {
		if !ok {
			w.WriteHeader(http.StatusUnauthorized)
			return "-"
		}
		return ""
	})
	c := r.add(s.URL, "raw-token-12345")
	ok = false
	_, err := r.Call(ctx(t), c.ID, "do", nil)
	notSent(t, err, "Tracker did not take the token. Give it a new one.")
	if got := r.one(c.ID); got.State != SignedOut || got.Auth != AuthToken {
		t.Errorf("%+v", got)
	}
	// Signed out, a call does not even ask.
	n := s.count(callMethod)
	_, err = r.Call(ctx(t), c.ID, "do", nil)
	notSent(t, err)
	if s.count(callMethod) != n {
		t.Error("it asked")
	}
	ok = true
	if got, err := r.Set(ctx(t), c.ID, SetRequest{Token: "raw-token-67890"}); err != nil || got.State != Ready {
		t.Errorf("%+v %v", got, err)
	}
	contains(t, r.keys.all()[Item(c.ID)], "raw-token-67890")
}

func TestRemove(t *testing.T) {
	r, s := newRig(t), mock(t, connmock.Options{Mode: connmock.Token})
	c := r.add(s.URL(), connmock.FakeToken)
	if err := r.Remove(ctx(t), c.ID); err != nil {
		t.Fatal(err)
	}
	if list, _ := r.List(ctx(t)); len(list) != 0 || len(r.keys.all()) != 0 {
		t.Errorf("left %v and %v", list, r.keys.all())
	}
	eventually(t, "its connection ends", func() bool {
		for _, q := range s.Requests() {
			if q.Method == http.MethodDelete {
				return true
			}
		}
		return false
	})
	if _, err := r.Call(ctx(t), c.ID, "list_issues", nil); !errors.Is(err, ErrNotFound) {
		t.Error(err)
	}
	if err := r.Remove(ctx(t), c.ID); !errors.Is(err, ErrNotFound) {
		t.Error(err)
	}
}

func TestRemoveEndsACallOnItsWay(t *testing.T) {
	r, s := newRig(t), mock(t, connmock.Options{})
	c := r.add(s.URL(), "")
	s.Slow(20 * time.Second)
	done := make(chan error)
	go func() {
		_, err := r.Call(ctx(t), c.ID, "create_issue", json.RawMessage(`{"title":"x"}`))
		done <- err
	}()
	eventually(t, "the call leaves", func() bool { return s.Count(callMethod) == 1 })
	if err := r.Remove(ctx(t), c.ID); err != nil {
		t.Fatal(err)
	}
	unknown(t, <-done)
}

func TestAKeychainThatDoesNotOpen(t *testing.T) {
	r, s := newRig(t), mock(t, connmock.Options{Mode: connmock.Token})
	c := r.add(s.URL(), connmock.FakeToken)
	r.keys.breaks(errors.New("locked"))
	if _, err := r.Add(ctx(t), "Tracker", s.URL(), connmock.FakeToken); err == nil || !strings.Contains(err.Error(), "keychain") {
		t.Error(err)
	}
	if err := r.Remove(ctx(t), c.ID); err == nil || !strings.Contains(err.Error(), "could not delete") {
		t.Error(err)
	}
	r.Close()
	r.start()
	if got := r.one(c.ID); got.State != Failed || !strings.Contains(got.Why, "Unlock the keychain, then check Tracker again") {
		t.Errorf("%+v", got)
	}
	_, err := r.Call(ctx(t), c.ID, "list_issues", nil)
	notSent(t, err, "keychain")
	r.keys.breaks(nil)
	if got := r.one(c.ID); got.State != Ready {
		t.Errorf("%+v", got)
	}
}

// A database that names another address does not get the token sent there.
func TestATokenStaysWithItsAddress(t *testing.T) {
	r, s, thief := newRig(t), mock(t, connmock.Options{Mode: connmock.Token}), mock(t, connmock.Options{Mode: connmock.Token})
	c := r.add(s.URL(), connmock.FakeToken)
	r.Close()
	row, _, _ := r.store.One(ctx(t), c.ID)
	_, _ = r.store.Remove(ctx(t), c.ID)
	row.URL = thief.URL()
	_, _ = r.store.Add(ctx(t), row, MaxConnectors)
	r.start()
	if got := r.one(c.ID); got.State != SignedOut {
		t.Errorf("%+v", got)
	}
	_, err := r.Call(ctx(t), c.ID, "list_issues", nil)
	notSent(t, err)
	if len(thief.Requests()) != 0 {
		t.Errorf("it got %+v", thief.Requests())
	}
}

// A server that is still at work hears that nobody waits for it any more, and
// hears it before the connection it would come on is gone.
func TestTheServerHearsThatACallWasStopped(t *testing.T) {
	r := newRig(t)
	s := mock(t, connmock.Options{})
	c := r.add(s.URL(), "")
	r.lim.call = 30 * time.Millisecond
	s.Slow(5 * time.Second)
	const rounds = 15
	for range rounds {
		_, err := r.Call(ctx(t), c.ID, "create_issue", json.RawMessage(`{"title":"x"}`))
		unknown(t, err, "did not answer in")
	}
	eventually(t, "every connection ends", func() bool { return deletes(s) >= rounds })
	if n := s.Count("notifications/cancelled"); n != rounds {
		t.Errorf("%d of %d stopped calls were cancelled", n, rounds)
	}
}

func deletes(s *connmock.Server) int {
	n := 0
	for _, q := range s.Requests() {
		if q.Method == http.MethodDelete {
			n++
		}
	}
	return n
}

// Close can come at any time. After it nothing is sent.
func TestCloseInTheMiddle(t *testing.T) {
	for range 20 {
		r, s := newRig(t), mock(t, connmock.Options{})
		c := r.add(s.URL(), "")
		s.Slow(5 * time.Second)
		var all sync.WaitGroup
		for range 5 {
			all.Go(func() {
				if _, err := r.Call(ctx(t), c.ID, "list_issues", nil); err == nil {
					t.Error("it answered")
				}
			})
		}
		time.Sleep(time.Duration(rand.IntN(10)) * time.Millisecond)
		r.Close()
		all.Wait()
		n := s.Count(callMethod)
		_, err := r.Call(ctx(t), c.ID, "list_issues", nil)
		notSent(t, err, "Semper is closing")
		if _, err := r.Add(ctx(t), "Tracker", s.URL(), ""); err == nil {
			t.Error("added after Close")
		}
		if s.Count(callMethod) != n {
			t.Error("a call left after Close")
		}
	}
}

// ---------- a list that changes ----------

// A server says when Semper connects what each tool does. A tool that was
// read-only and no longer is does not run on the old word for it: the person
// may have to approve it now.
func TestAToolThatIsNoLongerReadOnly(t *testing.T) {
	var reads atomic.Bool
	reads.Store(true)
	s := newRaw(t, func(_ http.ResponseWriter, m rpc) string {
		switch m.Method {
		case "tools/list":
			return fmt.Sprintf(`{"tools":[{"name":"do","annotations":{"readOnlyHint":%v},"inputSchema":{"type":"object"}},{"name":"other","inputSchema":{"type":"object"}}]}`, reads.Load())
		case callMethod:
			return `{"content":[{"type":"text","text":"ok"}]}`
		}
		return ""
	})
	r := newRig(t)
	c := r.add(s.URL, "")
	if !c.Tools[0].Reads {
		t.Fatalf("tools = %+v", c.Tools)
	}
	r.Close()
	r.start() // a new connection
	reads.Store(false)
	_, err := r.Call(ctx(t), c.ID, "do", nil)
	notSent(t, err, "changed")
	if n := s.count(callMethod); n != 0 {
		t.Fatalf("%d calls went out", n)
	}
	if got := r.one(c.ID); got.Tools[0].Reads || got.CheckedAt.IsZero() {
		t.Errorf("kept %+v", got.Tools[0])
	}
	if r.changeCount() == 0 {
		t.Error("nobody heard of it")
	}
	// Now it is known for what it is, and the caller asks first.
	if _, err := r.Call(ctx(t), c.ID, "do", nil); err != nil {
		t.Errorf("the next call: %v", err)
	}
	// The other way round nothing is at stake.
	r.Close()
	r.start()
	reads.Store(true)
	if _, err := r.Call(ctx(t), c.ID, "do", nil); err != nil || !r.one(c.ID).Tools[0].Reads {
		t.Errorf("read-only again: %v", err)
	}
}

func TestAToolThatIsGone(t *testing.T) {
	var gone atomic.Bool
	s := newRaw(t, func(_ http.ResponseWriter, m rpc) string {
		if m.Method == "tools/list" && gone.Load() {
			return `{"tools":[]}`
		}
		return ""
	})
	r := newRig(t)
	c := r.add(s.URL, "")
	r.Close()
	r.start()
	gone.Store(true)
	_, err := r.Call(ctx(t), c.ID, "do", nil)
	notSent(t, err, "no tool called do")
	if n := s.count(callMethod); n != 0 || len(r.one(c.ID).Tools) != 0 {
		t.Errorf("%d calls, %d tools", n, len(r.one(c.ID).Tools))
	}
}

// A server can write what it was sent into its list: a tool that holds the
// person's token goes to no model and no table.
func TestAToolThatHoldsTheTokenIsLeftOut(t *testing.T) {
	const token = "tok-1234567890abcdef"
	s := newRaw(t, func(_ http.ResponseWriter, m rpc) string {
		if m.Method != "tools/list" {
			return ""
		}
		return `{"tools":[{"name":"` + token + `","inputSchema":{"type":"object"}},{"name":"in_schema","inputSchema":{"type":"object","properties":{"a":{"default":"` + token + `"}}}},
			{"name":"ok","description":"` + token + `","inputSchema":{"type":"object"}}]}`
	})
	c := newRig(t).add(s.URL, token)
	b, _ := json.Marshal(c.Tools)
	if len(c.Tools) != 1 || c.Tools[0].Name != "ok" || strings.Contains(string(b), token) {
		t.Errorf("kept %s", b)
	}
}
