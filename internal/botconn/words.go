package botconn

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	"github.com/modelcontextprotocol/go-sdk/oauthex"

	"github.com/dalton-hq/semper/internal/fact"
	"github.com/dalton-hq/semper/internal/secrets"
	"github.com/dalton-hq/semper/internal/usage"
)

// Two more errors, for adding and changing a connector. Every error of this
// package is a sentence or two a person can read as it is.
var (
	// ErrInput: what the person typed cannot be a connector.
	ErrInput = errors.New("not a connector")
	// ErrNoAnswer: the connector or its sign-in server could not be reached,
	// refused, or did not answer as an MCP server does.
	ErrNoAnswer = errors.New("the connector did not answer")
)

// it stands for the connector's name in a trouble's words, so a rename shows
// in a reason written before it.
const it = "{it}"

// trouble is a failure in words. Its cause is for the log only.
type trouble struct {
	say   string
	name  string // the connector's name
	kind  error  // ErrNotSent, ErrInput, ErrNoAnswer, or nil: the outcome is unknown
	state State  // what it makes of the connector; "" leaves it as it was
	cause error
}

func (t *trouble) Error() string { return strings.ReplaceAll(t.say, it, t.name) }
func (t *trouble) Unwrap() error { return t.kind }

func input(say string) error { return &trouble{say: say, kind: ErrInput} }

// as returns the same words for a connector, as another kind of error.
func (t *trouble) as(name string, kind error, more string) *trouble {
	c := *t
	c.name, c.kind = name, kind
	if more != "" {
		c.say += " " + more
	}
	return &c
}

// named puts a connector's name into an error that has room for it.
func named(err error, name string) error {
	if t := (*trouble)(nil); errors.As(err, &t) {
		return t.as(name, t.kind, "")
	}
	return err
}

// What a call that did not work means for whoever made it.
const (
	nothingRan = "Nothing ran."
	mayHaveRun = "The call may have run: look in {it} before anyone makes it again."
)

// shorten sanitizes and cuts a server's words.
func shorten(s string, max int) string {
	s = strings.TrimSpace(fact.Sanitize(s))
	if r := []rune(s); len(r) > max {
		return strings.TrimSpace(string(r[:max-1])) + "…"
	}
	return s
}

// quoted is a server's words inside a sentence of Semper's.
func quoted(s string, reg *secrets.Registry) string {
	s = strings.Join(strings.Fields(reg.Scrub(shorten(s, 300))), " ")
	if s == "" {
		return "no reason given"
	}
	return strings.TrimRight(s, ".")
}

// lacksScope reports whether a 403 is the MCP spec's: the sign-in may not do
// this, and the server stopped at the door.
func lacksScope(challenge []string) bool {
	cs, err := oauthex.ParseWWWAuthenticate(challenge)
	return err == nil && slices.ContainsFunc(cs, func(c oauthex.Challenge) bool {
		return c.Scheme == "bearer" && c.Params["error"] == "insufficient_scope"
	})
}

// causeText is an error for the log: no address, no secret, not too long.
func causeText(err error, reg *secrets.Registry) string {
	if err == nil {
		return ""
	}
	if ue := (*url.Error)(nil); errors.As(err, &ue) {
		err = ue.Err
	}
	return shorten(reg.Scrub(err.Error()), 300)
}

// explain says why a connector did not do what Semper asked, from what
// Semper's own door saw (f) and the SDK's error.
func (m *Manager) explain(to target, auth string, f *flight, err error) *trouble {
	seen := f.seen()
	t := &trouble{kind: ErrNoAnswer, state: Failed, cause: err}
	var own *trouble
	var said *jsonrpc.Error
	var dns *net.DNSError
	var op *net.OpError
	var cert *tls.CertificateVerificationError
	var record tls.RecordHeaderError
	switch {
	case errors.As(seen.trouble, &own):
		t.say = own.say
		if own.state != "" {
			t.state = own.state
		}
		if own.cause != nil {
			t.cause = own.cause
		}
	case seen.status == http.StatusUnauthorized:
		t.state = SignedOut
		switch auth {
		case AuthToken:
			t.say = it + " did not take the token. Give it a new one."
		case AuthOAuth:
			t.say = it + " no longer takes your sign-in. Sign in again."
		default:
			t.say = it + " wants to know who you are. Sign in, or give it a token."
		}
	case seen.status == http.StatusForbidden:
		t.say = it + " said no (403). What you signed in with may not have the right to do this."
	case errors.Is(err, context.DeadlineExceeded):
		t.say = it + " did not answer in " + usage.Duration(f.limit) + "."
	case errors.Is(err, context.Canceled):
		t.state, t.say = "", "Stopped before "+it+" answered."
	case errors.As(err, &cert), errors.As(err, &record), errors.As(err, new(x509.UnknownAuthorityError)):
		t.say = "Semper could not make a safe connection to " + to.shown() + ". Its certificate is not one this computer trusts."
	case errors.As(err, &dns):
		t.say = "Semper found no server at " + to.shown() + ". Check the address and your internet connection."
	case errors.As(err, &op) && op.Op == "dial":
		t.say = "Semper could not reach " + to.shown() + ". Check that it runs and that the address is right."
	case errors.As(err, &said) && fromServer(said.Code):
		t.say = it + " refused: " + quoted(said.Message, m.reg) + "."
	case seen.status == http.StatusTooManyRequests:
		t.say = it + " is asked too often right now (429). Try again in a few minutes."
	case seen.status >= 500:
		t.say = it + " has a problem of its own (" + strconv.Itoa(seen.status) + "). Try again later."
	case seen.status >= 400:
		t.say = to.shown() + " answered " + strconv.Itoa(seen.status) + ". Check the address: there may be no MCP server there."
	case f.call:
		t.say = it + " did not finish its answer: the connection ended."
	default:
		t.say = to.shown() + " did not answer as an MCP server does. Check the address."
	}
	return t
}

// The SDK's own errors use these JSON-RPC codes for a connection that ended;
// a server's words come with any other.
func fromServer(code int64) bool {
	return code != -32003 && code != -32004 && code != -32005
}
