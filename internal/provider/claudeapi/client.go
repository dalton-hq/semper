package claudeapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/dalton-hq/semper/internal/secrets"
	"github.com/dalton-hq/semper/internal/usage"
)

const (
	// DefaultTimeout bounds one call.
	DefaultTimeout = 30 * time.Second
	// MaxBody is the largest answer Semper reads.
	MaxBody = 4 << 20
)

var (
	// ErrRedirect means the API answered with a redirect. Semper never follows
	// one, so a key cannot be sent anywhere else.
	ErrRedirect = errors.New("the Claude API answered with a redirect, which Semper never follows")
	// ErrTooLarge means an answer was over MaxBody.
	ErrTooLarge = errors.New("the Claude API answer is larger than 4 MiB")
)

// Auth is how a credential is sent.
type Auth int

const (
	// APIKey sends a Claude API key in x-api-key (Managed Agents).
	APIKey Auth = iota
	// Bearer sends a routine token in Authorization: Bearer (routines).
	Bearer
)

// APIError is a non-2xx answer. Type and Message come from Anthropic's error
// envelope ({"type":"error","error":{"type","message"}}), scrubbed of every
// registered secret.
type APIError struct {
	Method, Path string
	Status       int
	Type         string
	Code         string // error.details.error_code, when Anthropic names one cause
	Message      string
	RequestID    string
	RetryAfter   string
}

func (e *APIError) Error() string {
	if e.Type != "" {
		return fmt.Sprintf("%s %s: HTTP %d %s: %s", e.Method, e.Path, e.Status, e.Type, e.Message)
	}
	return fmt.Sprintf("%s %s: HTTP %d: %s", e.Method, e.Path, e.Status, e.Message)
}

// Options configures a Client.
type Options struct {
	// BaseURL is where the API is. Empty means BaseURL; anything else must
	// pass Policy (tests and the demo point it at a mock on loopback).
	BaseURL string
	Policy  Policy
	// Registry is where the key is registered for redaction; default secrets.Default.
	Registry *secrets.Registry
	Auth     Auth
	// Beta is the anthropic-beta header, when set.
	Beta    string
	Timeout time.Duration
	// Usage counts every call that leaves, for Settings, Usage (DECISIONS
	// 183): the tool this client is and its declared routes. Without it the
	// calls count as unnamed, so they still show.
	Usage usage.Counter
}

// Client calls Anthropic's API with one key. It checks every request against
// the policy before sending, and never follows a redirect.
type Client struct {
	base string
	key  secretKey
	opt  Options
	hc   *http.Client
	reg  *secrets.Registry
}

// secretKey prints as [redacted], so a client printed by mistake hides it.
type secretKey string

func (secretKey) String() string   { return "[redacted]" }
func (secretKey) GoString() string { return "[redacted]" }
func (secretKey) Format(f fmt.State, _ rune) {
	io.WriteString(f, "[redacted]")
}

// NewClient returns a client for one key, registered for redaction at once.
// It refuses a base URL the policy does not allow.
func NewClient(key string, o Options) (*Client, error) {
	if o.Registry == nil {
		o.Registry = secrets.Default
	}
	o.Registry.Add(key)
	base := strings.TrimRight(strings.TrimSpace(o.BaseURL), "/")
	if base == "" {
		base = BaseURL
	}
	if err := o.Policy.Check(base); err != nil {
		return nil, err
	}
	if o.Timeout <= 0 {
		o.Timeout = DefaultTimeout
	}
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.ResponseHeaderTimeout = o.Timeout
	hc := &http.Client{
		Timeout:   o.Timeout,
		Transport: checked{policy: o.Policy, next: tr},
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	return &Client{base: base, key: secretKey(key), opt: o, hc: hc, reg: o.Registry}, nil
}

// BaseURL is where the client calls.
func (c *Client) BaseURL() string { return c.base }

// Format prints the client without its key, whatever the verb.
func (c *Client) Format(f fmt.State, _ rune) {
	fmt.Fprintf(f, "claudeapi.Client(%s, key [redacted])", c.base)
}

// checked refuses any request the policy does not allow, before connecting.
type checked struct {
	policy Policy
	next   http.RoundTripper
}

func (c checked) RoundTrip(r *http.Request) (*http.Response, error) {
	if err := c.policy.Check(r.URL.String()); err != nil {
		return nil, err
	}
	return c.next.RoundTrip(r)
}

// Do calls one route. body, when not nil, is sent as JSON; out, when not nil,
// receives the JSON answer. It returns the answer's headers.
func (c *Client) Do(ctx context.Context, method, path string, query url.Values, body, out any) (http.Header, error) {
	target := c.base + path
	if len(query) > 0 {
		target += "?" + query.Encode()
	}
	resp, err := c.send(ctx, method, path, target, body, "application/json")
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, MaxBody+1))
	if err != nil {
		return nil, fmt.Errorf("%s %s: read: %w", method, path, netErr{err})
	}
	if len(data) > MaxBody {
		return nil, fmt.Errorf("%s %s: %w", method, path, ErrTooLarge)
	}
	if err := c.check(method, path, resp, data); err != nil {
		return nil, err
	}
	if out != nil && len(bytes.TrimSpace(data)) > 0 {
		if err := json.Unmarshal(data, out); err != nil {
			return nil, fmt.Errorf("%s %s: decode: %w", method, path, err)
		}
	}
	return resp.Header, nil
}

// Stream POSTs body to a route that answers with server-sent events (the
// Messages API with "stream": true, docs/CLAUDE_API.md). On a 2xx it returns
// the open body for the caller to read and close. Any other answer is read
// and returned as an error, as Do returns it; a redirect is never followed.
func (c *Client) Stream(ctx context.Context, path string, body any) (io.ReadCloser, error) {
	resp, err := c.send(ctx, http.MethodPost, path, c.base+path, body, "text/event-stream")
	if err != nil {
		return nil, err
	}
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		return resp.Body, nil
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, MaxBody+1))
	if err != nil {
		return nil, fmt.Errorf("POST %s: read: %w", path, netErr{err})
	}
	return nil, c.check(http.MethodPost, path, resp, data)
}

// send builds one request with the key and Anthropic's headers and sends it.
func (c *Client) send(ctx context.Context, method, path, target string, body any, accept string) (*http.Response, error) {
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return nil, fmt.Errorf("%s %s: encode: %w", method, path, err)
		}
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, target, rd)
	if err != nil {
		return nil, fmt.Errorf("%s %s: %w", method, path, err)
	}
	if c.opt.Auth == Bearer {
		req.Header.Set("Authorization", "Bearer "+string(c.key))
	} else {
		req.Header.Set("X-Api-Key", string(c.key))
	}
	req.Header.Set("Anthropic-Version", Version)
	if c.opt.Beta != "" {
		req.Header.Set("Anthropic-Beta", c.opt.Beta)
	}
	req.Header.Set("Accept", accept)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if err := c.opt.Policy.Check(req.URL.String()); err != nil {
		return nil, err // refused before it leaves: not a call
	}
	c.opt.Usage.Route(method, path)
	resp, err := c.hc.Do(req)
	if err != nil {
		var ue *url.Error
		if errors.As(err, &ue) {
			err = ue.Err // the URL is ours; keep the cause
		}
		return nil, fmt.Errorf("%s %s: %s: %w", method, path, c.reg.Scrub(err.Error()), netErr{err})
	}
	return resp, nil
}

// check turns a redirect or a non-2xx answer into an error.
func (c *Client) check(method, path string, resp *http.Response, data []byte) error {
	if resp.StatusCode >= 300 && resp.StatusCode < 400 {
		return fmt.Errorf("%s %s: HTTP %d: %w", method, path, resp.StatusCode, ErrRedirect)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		typ, code, msg, rid := errorBody(data)
		return &APIError{Method: method, Path: path, Status: resp.StatusCode, Type: c.reg.Scrub(typ), Code: c.reg.Scrub(code), Message: c.reg.Scrub(msg),
			RequestID: rid, RetryAfter: resp.Header.Get("Retry-After")}
	}
	return nil
}

// netErr keeps the error chain for errors.Is and errors.As (timeouts, refused
// connections, ErrHostNotAllowed) without repeating its text.
type netErr struct{ err error }

func (e netErr) Error() string { return "network" }
func (e netErr) Unwrap() error { return e.err }

// errorBody reads Anthropic's error envelope, or plain text.
func errorBody(data []byte) (typ, code, msg, requestID string) {
	var env struct {
		Error struct {
			Type    string `json:"type"`
			Message string `json:"message"`
			Details struct {
				Code string `json:"error_code"`
			} `json:"details"`
		} `json:"error"`
		RequestID string `json:"request_id"`
	}
	// Details of another shape leave the rest as read.
	_ = json.Unmarshal(data, &env)
	if env.Error.Message != "" || env.Error.Type != "" {
		return env.Error.Type, env.Error.Details.Code, env.Error.Message, env.RequestID
	}
	s := string(bytes.TrimSpace(data))
	if len(s) > 300 {
		s = s[:300]
	}
	return "", "", s, ""
}
