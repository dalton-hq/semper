package hermes

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/dalton-hq/semper/internal/provider/endpoint"
	"github.com/dalton-hq/semper/internal/secrets"
	"github.com/dalton-hq/semper/internal/usage"
)

const (
	// DefaultTimeout bounds one call to a Hermes on this computer: a slow
	// answer means it is busy, not far away.
	DefaultTimeout = 20 * time.Second
	// RemoteTimeout bounds one call to a Hermes on another machine (DECISIONS
	// 109): the same work plus DNS, TCP and TLS round trips across the
	// internet, a reverse proxy, or a Tailscale relay. It stays well under
	// the shortest approval window seen (60 s), so a slow read is noticed in
	// time to read again.
	RemoteTimeout = 30 * time.Second
	// MaxBody is the largest answer Semper reads.
	MaxBody = 4 << 20
)

var (
	// ErrRedirect means Hermes answered with a redirect. Semper never follows
	// one, so the key cannot be sent anywhere else.
	ErrRedirect = errors.New("hermes answered with a redirect, which Semper never follows")
	// ErrTooLarge means an answer was over MaxBody.
	ErrTooLarge = errors.New("hermes answer is larger than 4 MiB")
	// errStreamEnded: a run's stream ended without ": stream closed", so the
	// connection dropped; the run may still be going.
	errStreamEnded = errors.New("the run's stream ended before the run did")
	// errStreamIdle: a run's stream said nothing, not even a keepalive, for
	// longer than the client's idle limit.
	errStreamIdle = errors.New("the run's stream went silent")
)

const (
	// StreamIdle is how long a run's stream may say nothing. Hermes writes a
	// keepalive comment every 10 s (HERMES_API 4.12).
	StreamIdle = 45 * time.Second
	// maxFrameLine is the longest line Semper reads from a stream.
	maxFrameLine = 1 << 20
)

// APIError is a non-2xx answer from Hermes. Message and Code come from its
// error body ({"error": {"message", "code"}} or {"error": "..."}), scrubbed of
// every registered secret.
type APIError struct {
	Method, Path string
	Status       int
	Code         string
	Message      string
	RetryAfter   string
}

func (e *APIError) Error() string {
	if e.Code != "" {
		return fmt.Sprintf("%s %s: HTTP %d %s: %s", e.Method, e.Path, e.Status, e.Code, e.Message)
	}
	return fmt.Sprintf("%s %s: HTTP %d: %s", e.Method, e.Path, e.Status, e.Message)
}

// Client calls one Hermes profile's API server: one endpoint, on this computer
// or on another machine over https (endpoint.Endpoint), and that profile's
// API_SERVER_KEY.
type Client struct {
	ep   endpoint.Endpoint
	key  secretKey
	hc   *http.Client
	sc   *http.Client // for run streams: no overall timeout, an idle limit instead
	idle time.Duration
	reg  *secrets.Registry
	// count counts every call that leaves, for Settings, Usage (DECISIONS 183).
	count usage.Counter
}

// secretKey prints as [redacted], so a client printed by mistake hides it.
type secretKey string

func (secretKey) String() string   { return "[redacted]" }
func (secretKey) GoString() string { return "[redacted]" }
func (k secretKey) Format(f fmt.State, _ rune) {
	io.WriteString(f, "[redacted]")
}

// NewClient returns a client for one profile. The key is registered for
// redaction at once. A call to another machine gets RemoteTimeout.
func NewClient(ep endpoint.Endpoint, key string, reg *secrets.Registry) *Client {
	if reg == nil {
		reg = secrets.Default
	}
	reg.Add(key)
	timeout := DefaultTimeout
	if ep.Remote() {
		timeout = RemoteTimeout
	}
	return &Client{ep: ep, key: secretKey(key), hc: ep.Client(timeout), sc: ep.Client(0), idle: StreamIdle, reg: reg,
		count: usage.Counter{Tool: string(ID), Routes: Routes}}
}

// Format prints the client without its key, whatever the verb.
func (c *Client) Format(f fmt.State, _ rune) {
	fmt.Fprintf(f, "hermes.Client(%s, key [redacted])", c.ep)
}

// Endpoint is where the client calls.
func (c *Client) Endpoint() endpoint.Endpoint { return c.ep }

// do calls one route. body, when not nil, is sent as JSON; out, when not nil,
// receives the JSON answer. idem is the Idempotency-Key header, when set.
func (c *Client) do(ctx context.Context, method, path string, query url.Values, body any, idem string, out any) error {
	_, err := c.call(ctx, method, path, query, body, idem, out)
	return err
}

// call is do that also returns the answer's headers.
func (c *Client) call(ctx context.Context, method, path string, query url.Values, body any, idem string, out any) (http.Header, error) {
	target := c.ep.URL(path)
	if len(query) > 0 {
		target += "?" + query.Encode()
	}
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
	req.Header.Set("Authorization", "Bearer "+string(c.key))
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if idem != "" {
		req.Header.Set("Idempotency-Key", idem)
	}
	c.count.Route(method, path)
	resp, err := c.hc.Do(req)
	if err != nil {
		var ue *url.Error
		if errors.As(err, &ue) {
			err = ue.Err // the URL is ours; keep the cause
		}
		return nil, fmt.Errorf("%s %s: %s: %w", method, path, c.reg.Scrub(err.Error()), unwrapNet(err))
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, MaxBody+1))
	if err != nil {
		return nil, fmt.Errorf("%s %s: read: %w", method, path, err)
	}
	if len(data) > MaxBody {
		return nil, fmt.Errorf("%s %s: %w", method, path, ErrTooLarge)
	}
	if resp.StatusCode >= 300 && resp.StatusCode < 400 {
		return nil, fmt.Errorf("%s %s: HTTP %d: %w", method, path, resp.StatusCode, ErrRedirect)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		code, msg := errorBody(data)
		return nil, &APIError{Method: method, Path: path, Status: resp.StatusCode, Code: c.reg.Scrub(code),
			Message: c.reg.Scrub(msg), RetryAfter: resp.Header.Get("Retry-After")}
	}
	if out != nil && len(bytes.TrimSpace(data)) > 0 {
		if err := json.Unmarshal(data, out); err != nil {
			return nil, fmt.Errorf("%s %s: decode: %w", method, path, err)
		}
	}
	return resp.Header, nil
}

// unwrapNet keeps the error chain for errors.Is and errors.As (timeouts,
// refused connections) without its text, which is already in the message.
func unwrapNet(err error) error { return netErr{err} }

type netErr struct{ err error }

func (e netErr) Error() string { return "network" }
func (e netErr) Unwrap() error { return e.err }

// errorBody reads Hermes's error shapes: {"error": {"message", "code"}},
// {"error": "text"}, {"message": "text"}, or plain text.
func errorBody(data []byte) (code, msg string) {
	var withObj struct {
		Error struct {
			Message string `json:"message"`
			Code    any    `json:"code"`
		} `json:"error"`
	}
	if json.Unmarshal(data, &withObj) == nil && withObj.Error.Message != "" {
		if s, ok := withObj.Error.Code.(string); ok {
			code = s
		}
		return code, withObj.Error.Message
	}
	var withText struct {
		Error   string `json:"error"`
		Message string `json:"message"`
		Code    string `json:"code"`
	}
	if json.Unmarshal(data, &withText) == nil && (withText.Error != "" || withText.Message != "") {
		if withText.Message != "" {
			return withText.Code, withText.Message
		}
		return withText.Code, withText.Error
	}
	s := string(bytes.TrimSpace(data))
	if len(s) > 300 {
		s = s[:300]
	}
	return "", s
}

// stream reads a run's live events (GET /v1/runs/{id}/events, HERMES_API 4.12)
// and hands each frame's seq and data to fn, in order; a frame without an id
// has seq -1. last, when 0 or more, is sent as Last-Event-ID so Hermes
// replays only what came after it. It returns closed when Hermes said
// ": stream closed" (the run ended) or fn asked to stop; any other end is an
// error: a drop, silence past the idle limit, or Hermes's refusal. The same
// key, endpoint and redirect rules as every other call apply.
func (c *Client) stream(ctx context.Context, path string, last int64, fn func(seq int64, data []byte) (stop bool)) (bool, error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.ep.URL(path), nil)
	if err != nil {
		return false, fmt.Errorf("GET %s: %w", path, err)
	}
	req.Header.Set("Authorization", "Bearer "+string(c.key))
	req.Header.Set("Accept", "text/event-stream")
	if last >= 0 {
		req.Header.Set("Last-Event-ID", strconv.FormatInt(last, 10))
	}
	var silent atomic.Bool
	timer := time.AfterFunc(c.idle, func() { silent.Store(true); cancel() })
	defer timer.Stop()
	fail := func(err error) error {
		if silent.Load() {
			return fmt.Errorf("GET %s: %w", path, errStreamIdle)
		}
		var ue *url.Error
		if errors.As(err, &ue) {
			err = ue.Err
		}
		return fmt.Errorf("GET %s: %s: %w", path, c.reg.Scrub(err.Error()), unwrapNet(err))
	}

	c.count.Route(http.MethodGet, path)
	resp, err := c.sc.Do(req)
	if err != nil {
		return false, fail(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 && resp.StatusCode < 400 {
		return false, fmt.Errorf("GET %s: HTTP %d: %w", path, resp.StatusCode, ErrRedirect)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		data, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
		code, msg := errorBody(data)
		return false, &APIError{Method: http.MethodGet, Path: path, Status: resp.StatusCode, Code: c.reg.Scrub(code),
			Message: c.reg.Scrub(msg), RetryAfter: resp.Header.Get("Retry-After")}
	}

	br := bufio.NewReaderSize(resp.Body, 64<<10)
	seq, data, has := int64(-1), []byte(nil), false
	for {
		line, err := readLine(br)
		if errors.Is(err, io.EOF) && !silent.Load() {
			return false, fmt.Errorf("GET %s: %w", path, errStreamEnded)
		}
		if err != nil {
			return false, fail(err)
		}
		timer.Reset(c.idle)
		switch {
		case line == "":
			if has && fn(seq, data) {
				return true, nil
			}
			seq, data, has = -1, nil, false
		case strings.HasPrefix(line, ":"):
			if strings.TrimSpace(line[1:]) == "stream closed" {
				return true, nil
			}
		case strings.HasPrefix(line, "id:"):
			if n, err := strconv.ParseInt(strings.TrimSpace(line[3:]), 10, 64); err == nil {
				seq = n
			}
		case strings.HasPrefix(line, "data:"):
			if has {
				data = append(data, '\n')
			}
			data, has = append(data, strings.TrimPrefix(line[5:], " ")...), true
		}
	}
}

// readLine reads one line of a stream without its line ending, at most
// maxFrameLine bytes.
func readLine(br *bufio.Reader) (string, error) {
	var buf []byte
	for {
		part, err := br.ReadSlice('\n')
		buf = append(buf, part...)
		if len(buf) > maxFrameLine {
			return "", ErrTooLarge
		}
		if err == bufio.ErrBufferFull {
			continue
		}
		if err != nil {
			return "", err
		}
		return strings.TrimRight(string(buf), "\r\n"), nil
	}
}
