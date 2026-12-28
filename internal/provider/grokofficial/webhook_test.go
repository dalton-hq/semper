package grokofficial

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/dalton-hq/semper/internal/secrets"
)

// TestWebhookURLAllowlist: Semper takes the address the person pastes, as
// Grok Bot shows it to them, when it is https on one of Grok Bot's own hosts.
// It holds no path of its own: where a routine lives is Grok Bot's to say
// (DECISIONS 172, 175).
func TestWebhookURLAllowlist(t *testing.T) {
	tests := []struct {
		in   string
		ok   bool
		want string
	}{
		{"https://hooks.cursor.com/r/aut_123", true, "https://hooks.cursor.com/r/aut_123"},
		{"  https://hooks.cursor.com/r/aut_123 ", true, "https://hooks.cursor.com/r/aut_123"},
		{"https://hooks.cursor.com:443/r/aut_123", true, "https://hooks.cursor.com:443/r/aut_123"},
		{"https://cursor.com/any/path/the/person/pasted", true, "https://cursor.com/any/path/the/person/pasted"}, // the domain itself, any path
		{"https://api.cursor.sh/routines/aut_123/run", true, "https://api.cursor.sh/routines/aut_123/run"},
		{"https://bots.x.ai/webhooks/aut_123", false, ""}, // not Grok Bot's webhook domain: only cursor.sh and cursor.com
		{"https://x.ai/webhooks/aut_123", false, ""},
		{"https://HOOKS.Cursor.com/r/aut_123", true, "https://HOOKS.Cursor.com/r/aut_123"}, // a host's case does not matter
		{"http://hooks.cursor.com/r/aut_123", false, ""},                                   // https only
		{"https://evil.example/r/aut_123", false, ""},                                      // another host
		{"https://hooks.cursor.com.evil.example/r/aut_123", false, ""},                     // a look-alike
		{"https://evilcursor.com/r/aut_123", false, ""},                                    // not a subdomain
		{"https://notx.ai/r/aut_123", false, ""},                                           // not a subdomain
		{"https://hooks.cursor.com:8443/r/aut_123", false, ""},                             // another port
		{"https://hooks.cursor.com/r/aut_123?key=abc", false, ""},                          // never a key in the URL
		{"https://hooks.cursor.com/r/aut_123#frag", false, ""},
		{"https://user:pw@hooks.cursor.com/r/aut_123", false, ""}, // no user info
		{"https://hooks.cursor.com", false, ""},                   // no routine: a bare host
		{"https://hooks.cursor.com/", false, ""},
		{"https://hooks.cursor.com/r/../../x", false, ""}, // no climbing out
		{"https://hooks.cursor.com/r/%2e%2e/x", false, ""},
		{"https://127.0.0.1/r/aut_123", false, ""},
		{"", false, ""},
	}
	for _, tt := range tests {
		got, err := DefaultPolicy.WebhookURL(tt.in)
		if (err == nil) != tt.ok || got != tt.want {
			t.Errorf("WebhookURL(%q) = %q, %v; want %q ok=%v", tt.in, got, err, tt.want, tt.ok)
		}
	}
}

// TestTheAllowlistIsGrokBotsOwnDomainsOnly pins the list: a new host is a
// decision, not an edit.
func TestTheAllowlistIsGrokBotsOwnDomainsOnly(t *testing.T) {
	if got := strings.Join(DefaultPolicy.Domains, " "); got != "cursor.sh cursor.com" || DefaultPolicy.Port != "" {
		t.Errorf("DefaultPolicy = %+v, want cursor.sh and cursor.com on 443", DefaultPolicy)
	}
}

// routine is a fake Grok Bot webhook routine: never the real one.
type routine struct {
	srv    *httptest.Server
	mu     sync.Mutex
	got    []map[string]any
	auth   []string
	agent  []string
	status int
	body   string
}

func newRoutine(t *testing.T) *routine {
	t.Helper()
	r := &routine{status: http.StatusOK}
	r.srv = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		r.mu.Lock()
		defer r.mu.Unlock()
		var body map[string]any
		_ = json.NewDecoder(req.Body).Decode(&body)
		r.got = append(r.got, body)
		r.auth = append(r.auth, req.Header.Get("Authorization"))
		r.agent = append(r.agent, req.Header.Get("User-Agent"))
		if req.URL.Path == "/elsewhere" {
			http.Redirect(w, req, "/r/other", http.StatusTemporaryRedirect)
			return
		}
		w.WriteHeader(r.status)
		io.WriteString(w, r.body)
	}))
	t.Cleanup(r.srv.Close)
	return r
}

func (r *routine) policy() Policy {
	u, _ := url.Parse(r.srv.URL)
	return Policy{Domains: []string{u.Hostname()}, Port: u.Port()}
}

func (r *routine) url(path string) string { return r.srv.URL + path }

func (r *routine) calls() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.got)
}

func TestPostSendsTheBodyWithTheBearerKeyOnly(t *testing.T) {
	rt := newRoutine(t)
	var logs bytes.Buffer
	reg := secrets.NewRegistry()
	s := NewSender(SenderOptions{Policy: rt.policy(), Client: rt.srv.Client(), Registry: reg, Version: "0.2.0",
		Logger: slog.New(secrets.Redact(slog.NewTextHandler(&logs, nil), reg))})
	hook, err := s.Hook(rt.url("/r/aut_1"), "sk_secret_123")
	if err != nil {
		t.Fatal(err)
	}
	out := s.Post(context.Background(), hook, Body{Kind: "message", Text: "Use the site repo"})
	// Semper says who it is to every host of Grok Bot's, this one too (DECISIONS 180).
	if want := "Semper/0.2.0 (+https://github.com/dalton-hq/semper)"; len(rt.agent) != 1 || rt.agent[0] != want {
		t.Errorf("User-Agent = %q, want %q", rt.agent, want)
	}
	if out.Result != Accepted {
		t.Fatalf("outcome = %+v", out)
	}
	if rt.auth[0] != "Bearer sk_secret_123" || rt.got[0]["text"] != "Use the site repo" || rt.got[0]["from"] != "Semper" || rt.got[0]["kind"] != "message" {
		t.Errorf("routine got %v with %q", rt.got[0], rt.auth[0])
	}
	if strings.Contains(logs.String(), "sk_secret_123") || strings.Contains(hook.String(), "sk_secret_123") {
		t.Errorf("the key leaked: %s / %s", logs.String(), hook.String())
	}
}

func TestPostOutcomes(t *testing.T) {
	tests := []struct {
		status int
		body   string
		result Result
		words  string
	}{
		{http.StatusOK, "", Accepted, ""},
		{http.StatusUnauthorized, "", Refused, "key"},
		{http.StatusForbidden, "", Refused, "key"},
		{http.StatusNotFound, "", Refused, "routine"},
		{http.StatusTooManyRequests, "Automation run rate limit exceeded", Refused, "hour"},
		{http.StatusBadRequest, "Automation run rate limit exceeded", Refused, "hour"},
		{http.StatusConflict, "routine is paused", Refused, "paused"},
		{http.StatusInternalServerError, "", Unclear, ""},
		{http.StatusBadGateway, "", Unclear, ""},
	}
	for _, tt := range tests {
		rt := newRoutine(t)
		rt.status, rt.body = tt.status, tt.body
		s := NewSender(SenderOptions{Policy: rt.policy(), Client: rt.srv.Client()})
		hook, _ := s.Hook(rt.url("/r/aut_1"), "k")
		out := s.Post(context.Background(), hook, Body{Kind: "message", Text: "x"})
		if out.Result != tt.result || !strings.Contains(strings.ToLower(out.Words), tt.words) {
			t.Errorf("%d %q: outcome %+v, want %v with %q", tt.status, tt.body, out, tt.result, tt.words)
		}
	}
}

func TestPostNeverFollowsARedirect(t *testing.T) {
	rt := newRoutine(t)
	rt.srv.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		rt.mu.Lock()
		rt.got = append(rt.got, nil)
		rt.auth = append(rt.auth, req.Header.Get("Authorization"))
		rt.mu.Unlock()
		http.Redirect(w, req, "https://evil.example/steal", http.StatusTemporaryRedirect)
	})
	s := NewSender(SenderOptions{Policy: rt.policy(), Client: rt.srv.Client()})
	hook, _ := s.Hook(rt.url("/r/aut_1"), "k")
	out := s.Post(context.Background(), hook, Body{Kind: "message", Text: "x"})
	if out.Result != Refused || rt.calls() != 1 {
		t.Errorf("outcome %+v after %d calls, want refused after one", out, rt.calls())
	}
}

func TestPostChecksTheHostBeforeSending(t *testing.T) {
	rt := newRoutine(t)
	s := NewSender(SenderOptions{Policy: DefaultPolicy, Client: rt.srv.Client()})
	// A hook made against another policy is checked again before it goes.
	hook := Hook{url: rt.url("/r/aut_1"), key: "k"}
	out := s.Post(context.Background(), hook, Body{Kind: "message", Text: "x"})
	if out.Result != Refused || !out.NothingSent || rt.calls() != 0 {
		t.Errorf("outcome %+v, %d calls; want refused before any call", out, rt.calls())
	}
}

func TestPostUnreachableIsSafeToRetry(t *testing.T) {
	rt := newRoutine(t)
	p := rt.policy()
	rt.srv.Close()
	s := NewSender(SenderOptions{Policy: p, Client: &http.Client{Timeout: 2 * time.Second}})
	hook, _ := s.Hook(rt.url("/r/aut_1"), "k")
	out := s.Post(context.Background(), hook, Body{Kind: "message", Text: "x"})
	if out.Result != Unclear || !out.NothingSent {
		t.Errorf("outcome %+v, want unclear with nothing sent", out)
	}
	if !errors.Is(out.Err, errDial) {
		t.Errorf("err = %v", out.Err)
	}
}
