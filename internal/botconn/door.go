package botconn

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net"
	"net/http"
	"net/http/httptrace"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/oauth2"

	"github.com/dalton-hq/semper/internal/secrets"
	"github.com/dalton-hq/semper/internal/usage"
)

// Every request of this package leaves through one of two doors. The
// connector's door carries the token and opens to one scheme, host and port.
// The sign-in door never carries the token. Neither follows a redirect.

const (
	maxBody       = 8 << 20 // the largest answer Semper reads from a connector
	maxSignInBody = 1 << 20 // and from a sign-in server
	callMethod    = "tools/call"
)

// newTransport is how both doors reach the network.
//
// It speaks HTTP/1.1 only. Go repeats an HTTP/1.1 POST by itself only when it
// had written nothing of it; with HTTP/2 it also repeats one whose stream the
// server reset, and a tool call that ran must never be sent again. An unused
// connection is kept a few seconds, less than servers keep theirs, so a call
// is seldom written to one that is just closing.
func newTransport() *http.Transport {
	dialer := &net.Dialer{Timeout: 10 * time.Second}
	var p http.Protocols
	p.SetHTTP1(true)
	return &http.Transport{
		Proxy: http.ProxyFromEnvironment, // never for this computer; an https request stays sealed inside a proxy
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			host, port, err := net.SplitHostPort(addr)
			if err != nil || !strings.EqualFold(host, "localhost") {
				return dialer.DialContext(ctx, network, addr)
			}
			// localhost is this computer, whatever a name server says.
			c, err := dialer.DialContext(ctx, network, net.JoinHostPort("127.0.0.1", port))
			if err != nil {
				if c6, err6 := dialer.DialContext(ctx, network, net.JoinHostPort("::1", port)); err6 == nil {
					return c6, nil
				}
			}
			return c, err
		},
		Protocols:              &p,
		TLSHandshakeTimeout:    10 * time.Second,
		IdleConnTimeout:        4 * time.Second,
		MaxIdleConnsPerHost:    4,
		MaxResponseHeaderBytes: 64 << 10,
	}
}

// noRedirect hands a redirect back. The doors have refused it before that.
func noRedirect(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }

// ---------- what one operation did ----------

// flight is what the connector's door saw of one operation: a connection, a
// list or a call. The SDK says "not sent" for any network error, which is not
// so; whether a call may have run is decided from this.
type flight struct {
	limit time.Duration // how long the operation may take
	call  bool          // it is a tool call, not a connection
	told  chan struct{} // closed when the server heard that the call was stopped; nil for a connection
	once  sync.Once

	mu sync.Mutex
	sight
	launched bool // the call was handed to the network
}

type sight struct {
	mayHaveRun bool     // the tool call got a connection, and was not refused with a 401
	status     int      // of the last answer to a POST
	session    bool     // that POST named a session
	challenge  []string // the WWW-Authenticate of the last 401 or 403
	trouble    error    // the first thing the door itself refused
}

type flightKey struct{}

func withFlight(ctx context.Context, f *flight) context.Context {
	return context.WithValue(ctx, flightKey{}, f)
}

func flightOf(ctx context.Context) *flight {
	if f, ok := ctx.Value(flightKey{}).(*flight); ok {
		return f
	}
	return &flight{}
}

func (f *flight) seen() sight {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.sight
}

// fail keeps the first trouble and returns err.
func (f *flight) fail(err error) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.trouble == nil {
		f.trouble = err
	}
	return err
}

// errSecondSend: something tried to send one tool call twice.
var errSecondSend = errors.New("a tool call is sent once")

// launch lets a tool call leave: the first time, and once more when the
// server answered the first with a 401, so it had not run it.
func (f *flight) launch() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.launched && (f.mayHaveRun || f.status != http.StatusUnauthorized) {
		return errSecondSend
	}
	f.launched = true
	return nil
}

// tell: the server was told that the call was stopped, or cannot be.
func (f *flight) tell() {
	if f.told != nil {
		f.once.Do(func() { close(f.told) })
	}
}

func (f *flight) connected() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.mayHaveRun = true
}

func (f *flight) answered(r *http.Request, resp *http.Response, call bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.status, f.session = resp.StatusCode, r.Header.Get("Mcp-Session-Id") != ""
	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		f.challenge = resp.Header.Values("WWW-Authenticate")
	}
	if call && resp.StatusCode == http.StatusUnauthorized {
		f.mayHaveRun = false
	}
}

// ---------- the connector's door ----------

// door sends a connector's requests, to its own address only.
type door struct {
	to    target
	next  http.RoundTripper
	max   int64
	count usage.Counter
}

func (d *door) RoundTrip(r *http.Request) (*http.Response, error) {
	f := flightOf(r.Context())
	if !d.to.is(r.URL) {
		closeBody(r)
		return nil, f.fail(&trouble{say: "Semper sends " + it + "'s token only to " + d.to.shown() + ", and something asked for another address."})
	}
	key, call := d.key(r)
	if key == "notifications/cancelled" {
		defer f.tell()
		f = &flight{} // sent after an operation ended: no part of how it went
	}
	if call {
		if err := f.launch(); err != nil {
			closeBody(r)
			return nil, f.fail(err)
		}
		// From the moment it has a connection, a call may have run.
		r = r.WithContext(httptrace.WithClientTrace(r.Context(), &httptrace.ClientTrace{GotConn: func(httptrace.GotConnInfo) { f.connected() }}))
	}
	d.count.Call(key)
	resp, err := d.next.RoundTrip(r)
	if err != nil {
		return nil, err
	}
	if r.Method == http.MethodPost {
		f.answered(r, resp, call)
	}
	if err := redirected(resp); err != nil {
		return nil, f.fail(err)
	}
	resp.Body = &capped{ReadCloser: resp.Body, left: d.max, over: func() error {
		return f.fail(&trouble{say: it + " answered with more than Semper reads (" + strconv.FormatInt(d.max>>20, 10) + " MB)."})
	}}
	return resp, nil
}

// key is what a request counts as in Settings, Usage, and whether it is a
// tool call.
func (d *door) key(r *http.Request) (string, bool) {
	switch r.Method {
	case http.MethodGet:
		return usageResume, false
	case http.MethodDelete:
		return usageEnd, false
	}
	var msg struct {
		Method string `json:"method"`
	}
	_ = json.Unmarshal(peek(r, 0), &msg)
	if msg.Method == "" {
		return usageReply, false
	}
	return msg.Method, msg.Method == callMethod
}

// peek returns a request's body and leaves it to be sent. 0 is all of it.
func peek(r *http.Request, max int64) []byte {
	if r.GetBody == nil {
		return nil
	}
	b, err := r.GetBody()
	if err != nil {
		return nil
	}
	defer b.Close()
	var rd io.Reader = b
	if max > 0 {
		rd = io.LimitReader(b, max)
	}
	data, _ := io.ReadAll(rd)
	return data
}

func closeBody(r *http.Request) {
	if r.Body != nil {
		r.Body.Close()
	}
}

// redirected refuses a redirect in words, and closes it.
func redirected(resp *http.Response) error {
	if resp.StatusCode < 300 || resp.StatusCode > 399 {
		return nil
	}
	resp.Body.Close()
	where := ""
	if u, err := resp.Location(); err == nil && u.Host != "" {
		where = " to " + shorten(u.Host, 100)
	}
	return &trouble{say: resp.Request.URL.Host + " answered with a redirect" + where +
		". Semper follows none, so nothing you signed in with goes anywhere else. If " + it + " moved, remove it and add its new address."}
}

// capped reads an answer up to a size.
type capped struct {
	io.ReadCloser
	left int64
	over func() error
	err  error
}

func (c *capped) Read(p []byte) (int, error) {
	if c.err != nil {
		return 0, c.err
	}
	if int64(len(p)) > c.left+1 {
		p = p[:c.left+1]
	}
	n, err := c.ReadCloser.Read(p)
	if int64(n) > c.left {
		c.err = c.over()
		return int(c.left), c.err
	}
	c.left -= int64(n)
	return n, err
}

// bearer gives the SDK the token for a connector's door, and what to do when
// the server does not take it. It is the SDK's OAuthHandler, but it never
// starts a sign-in: only a person's click does.
type bearer struct {
	token func() secret
	again func(ctx context.Context, used secret) error // gets a new token; nil when there is no way to
}

func (b *bearer) TokenSource(context.Context) (oauth2.TokenSource, error) {
	t := b.token()
	if t == "" {
		return nil, nil
	}
	return oauth2.StaticTokenSource(&oauth2.Token{AccessToken: string(t)}), nil
}

var errNoWay = errors.New("the server refused, and there is no other token to try")

// Authorize runs when the server answered 401 or 403. nil makes the SDK send
// the request once more, which is right only after a 401 and a new token.
func (b *bearer) Authorize(ctx context.Context, req *http.Request, resp *http.Response) error {
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized || b.again == nil {
		return errNoWay
	}
	used, _ := strings.CutPrefix(req.Header.Get("Authorization"), "Bearer ")
	if err := b.again(ctx, secret(used)); err != nil {
		return flightOf(ctx).fail(err)
	}
	return nil
}

// ---------- the sign-in door ----------

// signInDoor sends a sign-in's requests: over https to the hosts the
// connector names, or to one address only when that is known (a refresh).
// Whatever secret passes through it is registered before anything can print it.
type signInDoor struct {
	to    target
	only  string // the pinned token endpoint; "" while signing in
	next  http.RoundTripper
	reg   *secrets.Registry
	count usage.Counter
}

func (d *signInDoor) RoundTrip(r *http.Request) (*http.Response, error) {
	if !d.to.maySignInAt(r.URL) || d.only != "" && r.URL.String() != d.only {
		closeBody(r)
		return nil, &trouble{say: it + "'s sign-in uses an address Semper does not trust (" + shorten(r.URL.Host, 100) + "). A sign-in needs https.", state: SignedOut}
	}
	key := usageMetadata
	if r.Method == http.MethodPost {
		key = usageRegister
		if isForm(r.Header) {
			key = usageToken
			if form, err := url.ParseQuery(string(peek(r, maxSignInBody))); err == nil {
				for _, k := range []string{"code", "code_verifier", "refresh_token", "client_secret"} {
					register(d.reg, form.Get(k))
				}
			}
			_, pass, _ := r.BasicAuth()
			register(d.reg, pass)
			register(d.reg, strings.TrimPrefix(r.Header.Get("Authorization"), "Basic "))
		}
	}
	d.count.Call(key)
	resp, err := d.next.RoundTrip(r)
	if err != nil {
		return nil, err
	}
	if err := redirected(resp); err != nil {
		return nil, err
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxSignInBody+1))
	resp.Body.Close()
	if err != nil {
		return nil, err
	}
	if len(body) > maxSignInBody {
		return nil, &trouble{say: it + "'s sign-in server answered with more than Semper reads (1 MB)."}
	}
	d.keepOut(resp.Header, body)
	resp.Body, resp.ContentLength = io.NopCloser(bytes.NewReader(body)), int64(len(body))
	return resp, nil
}

// keepOut registers every secret in an answer.
func (d *signInDoor) keepOut(h http.Header, body []byte) {
	fields := map[string]any{}
	if json.Unmarshal(body, &fields) != nil {
		if form, err := url.ParseQuery(string(body)); err == nil && isForm(h) {
			for k := range form {
				fields[k] = form.Get(k)
			}
		}
	}
	for _, k := range []string{"access_token", "refresh_token", "id_token", "client_secret", "registration_access_token"} {
		if s, ok := fields[k].(string); ok {
			register(d.reg, s)
		}
	}
}

func isForm(h http.Header) bool {
	mt, _, _ := mime.ParseMediaType(h.Get("Content-Type"))
	return mt == "application/x-www-form-urlencoded"
}

// register hides a value from now on. A very short one is left out: hiding it
// would blank common words, and a server could use that to spoil the logs.
func register(reg *secrets.Registry, v string) {
	if len(v) >= minToken {
		reg.Add(v)
	}
}
