package claudeapi

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/dalton-hq/semper/internal/secrets"
)

const testKey = "sk-ant-api03-test-secret-0123456789"

func newTestClient(t *testing.T, auth Auth, h http.HandlerFunc) (*Client, *secrets.Registry) {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	reg := secrets.NewRegistry()
	c, err := NewClient(testKey, Options{BaseURL: srv.URL, Policy: Policy{AllowLoopback: true}, Registry: reg, Auth: auth, Beta: BetaManagedAgents})
	if err != nil {
		t.Fatal(err)
	}
	return c, reg
}

func TestClientSendsTheKeyAndVersionHeaders(t *testing.T) {
	var got http.Header
	c, _ := newTestClient(t, APIKey, func(w http.ResponseWriter, r *http.Request) {
		got = r.Header.Clone()
		io.WriteString(w, `{"ok":true}`)
	})
	var out struct{ OK bool }
	if _, err := c.Do(context.Background(), http.MethodPost, "/v1/sessions", nil, map[string]string{"a": "b"}, &out); err != nil {
		t.Fatal(err)
	}
	if got.Get("X-Api-Key") != testKey || got.Get("Authorization") != "" || got.Get("Anthropic-Version") != Version ||
		got.Get("Anthropic-Beta") != BetaManagedAgents || got.Get("Content-Type") != "application/json" || !out.OK {
		t.Errorf("headers = %v, out %+v", got, out)
	}
}

func TestClientSendsARoutineTokenAsABearer(t *testing.T) {
	var got http.Header
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r.Header.Clone()
		io.WriteString(w, `{}`)
	}))
	t.Cleanup(srv.Close)
	c, err := NewClient(testKey, Options{BaseURL: srv.URL, Policy: Policy{AllowLoopback: true}, Registry: secrets.NewRegistry(), Auth: Bearer, Beta: BetaRoutines})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.Do(context.Background(), http.MethodPost, "/v1/claude_code/routines/trig_01/fire", nil, map[string]string{"text": "x"}, nil); err != nil {
		t.Fatal(err)
	}
	if got.Get("Authorization") != "Bearer "+testKey || got.Get("X-Api-Key") != "" || got.Get("Anthropic-Beta") != BetaRoutines {
		t.Errorf("headers = %v", got)
	}
}

func TestClientReadsAnthropicErrors(t *testing.T) {
	for _, tt := range []struct {
		status          int
		body            string
		wantType, wantM string
	}{
		{401, `{"type":"error","error":{"type":"authentication_error","message":"invalid x-api-key"},"request_id":"req_1"}`, "authentication_error", "invalid x-api-key"},
		{400, `{"type":"error","error":{"type":"invalid_request_error","message":"session is waiting for tool confirmations"}}`, "invalid_request_error", "session is waiting for tool confirmations"},
		{429, `{"type":"error","error":{"type":"rate_limit_error","message":"slow down"}}`, "rate_limit_error", "slow down"},
		{529, `{"type":"error","error":{"type":"overloaded_error","message":"Overloaded"}}`, "overloaded_error", "Overloaded"},
		{500, `not json`, "", "not json"},
	} {
		t.Run(fmt.Sprint(tt.status), func(t *testing.T) {
			c, _ := newTestClient(t, APIKey, func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("retry-after", "7")
				w.WriteHeader(tt.status)
				io.WriteString(w, tt.body)
			})
			_, err := c.Do(context.Background(), http.MethodGet, "/v1/agents", nil, nil, nil)
			var api *APIError
			if !errors.As(err, &api) || api.Status != tt.status || api.Type != tt.wantType || api.Message != tt.wantM || api.RetryAfter != "7" {
				t.Fatalf("err = %#v", err)
			}
		})
	}
}

// TestSecurityClientNeverFollowsARedirect: a redirect is handed back and
// refused, so the key never reaches the place it points to.
func TestSecurityClientNeverFollowsARedirect(t *testing.T) {
	var followed bool
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { followed = true }))
	t.Cleanup(other.Close)
	c, _ := newTestClient(t, APIKey, func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, other.URL+"/steal", http.StatusTemporaryRedirect)
	})
	_, err := c.Do(context.Background(), http.MethodGet, "/v1/agents", nil, nil, nil)
	if !errors.Is(err, ErrRedirect) || followed {
		t.Errorf("err = %v, followed = %v; want ErrRedirect and no request elsewhere", err, followed)
	}
}

// TestSecurityClientRefusesAnotherHost: the base URL is checked when the
// client is made, and every request again before it is sent.
func TestSecurityClientRefusesAnotherHost(t *testing.T) {
	for _, base := range []string{"https://evil.com", "http://api.anthropic.com", "https://api.anthropic.com:8443", "http://127.0.0.1:9"} {
		if _, err := NewClient(testKey, Options{BaseURL: base, Registry: secrets.NewRegistry()}); !errors.Is(err, ErrHostNotAllowed) {
			t.Errorf("NewClient(%s) = %v, want ErrHostNotAllowed", base, err)
		}
	}
	c, err := NewClient(testKey, Options{Registry: secrets.NewRegistry()})
	if err != nil {
		t.Fatal(err)
	}
	if c.BaseURL() != BaseURL {
		t.Errorf("default base = %s", c.BaseURL())
	}
	req, _ := http.NewRequest(http.MethodGet, "https://evil.com/v1/agents", nil)
	req.Header.Set("X-Api-Key", testKey)
	if _, err := c.hc.Transport.RoundTrip(req); !errors.Is(err, ErrHostNotAllowed) {
		t.Errorf("round trip to another host = %v, want ErrHostNotAllowed", err)
	}
}

func TestClientCapsTheAnswer(t *testing.T) {
	c, _ := newTestClient(t, APIKey, func(w http.ResponseWriter, r *http.Request) {
		w.Write(bytes.Repeat([]byte("a"), MaxBody+10))
	})
	if _, err := c.Do(context.Background(), http.MethodGet, "/v1/agents", nil, nil, nil); !errors.Is(err, ErrTooLarge) {
		t.Errorf("err = %v, want ErrTooLarge", err)
	}
}

// TestSecurityTheKeyNeverLeaks: the key is registered for redaction, no error
// carries it even when the server echoes it, and printing the client hides it.
func TestSecurityTheKeyNeverLeaks(t *testing.T) {
	c, reg := newTestClient(t, APIKey, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		fmt.Fprintf(w, `{"type":"error","error":{"type":"authentication_error","message":"bad key %s"}}`, r.Header.Get("X-Api-Key"))
	})
	_, err := c.Do(context.Background(), http.MethodGet, "/v1/agents", nil, nil, nil)
	if err == nil {
		t.Fatal("want an error")
	}
	for _, shape := range []string{err.Error(), fmt.Sprintf("%+v", err), fmt.Sprintf("%#v", err)} {
		if strings.Contains(shape, testKey) {
			t.Errorf("error carries the key: %s", shape)
		}
	}
	if got := reg.Scrub("x " + testKey + " y"); strings.Contains(got, testKey) {
		t.Errorf("the key is not registered for redaction: %q", got)
	}
	var buf bytes.Buffer
	log := slog.New(secrets.Redact(slog.NewTextHandler(&buf, nil), reg))
	log.Info("call", "key", testKey, "err", err, "client", c)
	if strings.Contains(buf.String(), testKey) {
		t.Errorf("log carries the key: %s", buf.String())
	}
	if s := fmt.Sprintf("%v %+v %#v %s", c, c, c, c); strings.Contains(s, testKey) {
		t.Errorf("printing the client shows the key: %s", s)
	}
}
