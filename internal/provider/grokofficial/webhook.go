package grokofficial

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"path"
	"strings"
	"time"

	"github.com/dalton-hq/semper/internal/fact"
	"github.com/dalton-hq/semper/internal/ident"
	"github.com/dalton-hq/semper/internal/secrets"
	"github.com/dalton-hq/semper/internal/usage"
)

// Policy says where a webhook routine may live: https, on one port, on a
// host that is one of Domains or under one. A webhook's key goes nowhere
// else, and never in the URL (CLAUDE.md: credentials only to allowlisted
// hosts). Semper holds no path of its own: the address is the one Grok Bot
// shows the person when the routine is made, and the person pastes it
// (DECISIONS 172, 175).
type Policy struct {
	Domains []string // lower case, without a dot in front
	Port    string   // "" is 443
}

// WebhookCall is what each post to a webhook routine counts under in
// Settings, Usage (DECISIONS 183).
const WebhookCall = "POST <the agent's webhook routine>"

// DefaultPolicy is Grok Bot's own domains: cursor.sh, cursor.com and their
// subdomains. A new one is a decision (DECISIONS 175), not an edit: if a real
// routine's address is elsewhere, the live test shows it and it is added then.
var DefaultPolicy = Policy{Domains: []string{"cursor.sh", "cursor.com"}}

// WebhookURL checks a webhook address the person pasted and returns it
// trimmed, or says in one sentence why Semper will not send to it.
func (p Policy) WebhookURL(raw string) (string, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", errors.New("paste the routine's webhook address, from POST to in its Webhook settings")
	}
	u, err := url.Parse(s)
	if err != nil {
		return "", errors.New("that is not a web address. Copy POST to from the routine's Webhook settings")
	}
	if err := p.check(u); err != nil {
		return "", err
	}
	return s, nil
}

// allows reports whether host is one of the policy's domains or under one.
func (p Policy) allows(host string) bool {
	host = strings.ToLower(host)
	for _, d := range p.Domains {
		if host == d || strings.HasSuffix(host, "."+d) {
			return true
		}
	}
	return false
}

// hosts is the allowlist in words, for a refusal.
func (p Policy) hosts() string {
	if len(p.Domains) == 1 {
		return p.Domains[0]
	}
	return strings.Join(p.Domains[:len(p.Domains)-1], ", ") + " and " + p.Domains[len(p.Domains)-1]
}

// check is the rule every request is held to, before it is sent.
func (p Policy) check(u *url.URL) error {
	port := u.Port()
	switch {
	case u.Scheme != "https":
		return errors.New("answers go only over https. Copy POST to from the routine's Webhook settings")
	case !p.allows(u.Hostname()) || (port != "" && port != p.port()) || (port == "" && p.port() != "443"):
		return fmt.Errorf("answers go only to Grok Bot's own hosts (%s, and names under them). This one is on %s", p.hosts(), u.Host)
	case u.User != nil:
		return errors.New("the address must not hold a name or password. Copy POST to again")
	case u.RawQuery != "" || u.ForceQuery || u.Fragment != "":
		return errors.New("the address must not hold a query: Grok Bot takes the key only as a header. Copy POST to again")
	}
	// A routine's own address, as it was pasted: some path, and none that
	// climbs out of itself.
	esc := u.EscapedPath()
	if dec, err := url.PathUnescape(esc); err != nil || esc == "" || esc == "/" || path.Clean(esc) != esc || path.Clean(dec) != dec {
		return errors.New("that is not a routine's address. Copy POST to from the routine's Webhook settings")
	}
	return nil
}

func (p Policy) port() string {
	if p.Port == "" {
		return "443"
	}
	return p.Port
}

// Hook is one routine's webhook: its address and its key. It never prints the key.
type Hook struct {
	url, key string
}

func (h Hook) String() string { return "Hook{" + h.url + ", key " + secrets.Redacted + "}" }

// GoString is String.
func (h Hook) GoString() string { return h.String() }

// URL is the routine's address.
func (h Hook) URL() string { return h.url }

// Body is what Semper posts: the person's words, as the routine's run gets
// them with its instruction.
type Body struct {
	From  string `json:"from"`
	Kind  string `json:"kind"` // message | answer
	Text  string `json:"text"`
	AskID string `json:"ask_id,omitempty"`
	// Question is what the agent asked, or the one thing an approval is for.
	Question string `json:"question,omitempty"`
	// Decision and Details are an approval's: Approved or Denied, and what
	// exactly the person read (DECISIONS 408).
	Decision string `json:"decision,omitempty"`
	Details  string `json:"details,omitempty"`
	SentAt   string `json:"sent_at,omitempty"`
}

// Result is how a call to a routine ended.
type Result int

const (
	// Accepted: Grok Bot answered 200, so a run started (not finished).
	Accepted Result = iota + 1
	// Refused: Grok Bot answered and did not start a run; Words says why.
	Refused
	// Unclear: no answer Semper can read. A run may have started.
	Unclear
)

// Outcome is one call's end. NothingSent: the request never left this
// computer, so it is safe to try again.
type Outcome struct {
	Result      Result
	Words       string
	NothingSent bool
	Err         error
}

// SenderOptions configures a Sender.
type SenderOptions struct {
	Policy   Policy
	Client   *http.Client // tests pass a TLS test server's; its redirects are turned off here
	Registry *secrets.Registry
	Logger   *slog.Logger
	Version  string // Semper's, for the User-Agent
	Timeout  time.Duration
}

// Sender posts to webhook routines: https to an allowlisted host only, the
// key as a Bearer header only, no redirects, a bounded answer.
type Sender struct {
	opt    SenderOptions
	client *http.Client
}

var errDial = errors.New("could not connect")

// maxAnswer is how much of Grok Bot's answer Semper reads, for its words.
const maxAnswer = 4 << 10

// NewSender returns a sender.
func NewSender(o SenderOptions) *Sender {
	if len(o.Policy.Domains) == 0 {
		o.Policy = DefaultPolicy
	}
	if o.Registry == nil {
		o.Registry = secrets.Default
	}
	if o.Logger == nil {
		o.Logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	if o.Timeout == 0 {
		o.Timeout = 30 * time.Second
	}
	c := &http.Client{Timeout: o.Timeout}
	if o.Client != nil {
		cp := *o.Client
		c = &cp
		if c.Timeout == 0 {
			c.Timeout = o.Timeout
		}
	}
	c.Jar = nil
	c.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return &Sender{opt: o, client: c}
}

// Hook checks a routine's address and pairs it with its key, which is
// registered for redaction at once.
func (s *Sender) Hook(rawURL, key string) (Hook, error) {
	u, err := s.opt.Policy.WebhookURL(rawURL)
	if err != nil {
		return Hook{}, err
	}
	key = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(key), "Bearer "))
	if key == "" {
		return Hook{}, errors.New("paste the routine's key too, from its Webhook settings")
	}
	if strings.ContainsAny(key, " \t\r\n") || len(key) > 512 {
		return Hook{}, errors.New("that does not look like a routine's key. Copy key from its Webhook settings")
	}
	s.opt.Registry.Add(key)
	return Hook{url: u, key: key}, nil
}

// Post sends one body to one routine, once. It never retries: Grok Bot takes
// no idempotency key, so a second call could start a second run.
func (s *Sender) Post(ctx context.Context, h Hook, b Body) Outcome {
	u, err := url.Parse(h.url)
	if err == nil {
		err = s.opt.Policy.check(u)
	}
	if err != nil {
		return Outcome{Result: Refused, Words: err.Error(), NothingSent: true, Err: err}
	}
	b.From = "Semper"
	payload, err := json.Marshal(b)
	if err != nil {
		return Outcome{Result: Refused, Words: "Semper could not write this message.", NothingSent: true, Err: err}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, h.url, bytes.NewReader(payload))
	if err != nil {
		return Outcome{Result: Refused, Words: "Semper could not write this message.", NothingSent: true, Err: err}
	}
	req.Header.Set("Authorization", "Bearer "+h.key)
	req.Header.Set("Content-Type", "application/json")
	// Semper says who it is to every host of Grok Bot's (DECISIONS 180).
	req.Header.Set("User-Agent", ident.UserAgent(s.opt.Version))

	usage.Counter{Tool: string(ID)}.Call(WebhookCall)
	res, err := s.client.Do(req)
	if err != nil {
		var op *net.OpError
		if errors.As(err, &op) && op.Op == "dial" {
			return Outcome{Result: Unclear, Words: "Semper could not reach Grok Bot. Nothing was sent.", NothingSent: true, Err: fmt.Errorf("%w: %w", errDial, err)}
		}
		s.opt.Logger.Warn("webhook call ended without an answer", "routine", routineOf(h.url), "err", s.opt.Registry.Scrub(err.Error()))
		return Outcome{Result: Unclear, Words: "Grok Bot did not answer, so Semper cannot tell if a run started. Look in Grok Bot before sending again.", Err: err}
	}
	defer res.Body.Close()
	data, _ := io.ReadAll(io.LimitReader(res.Body, maxAnswer))
	said := strings.TrimSpace(fact.Sanitize(s.opt.Registry.Scrub(string(data))))
	s.opt.Logger.Info("webhook call", "routine", routineOf(h.url), "status", res.StatusCode)
	return outcome(res.StatusCode, said)
}

// outcome turns Grok Bot's answer into words a person can act on.
func outcome(status int, said string) Outcome {
	lower := strings.ToLower(said)
	switch {
	case status == http.StatusOK:
		return Outcome{Result: Accepted}
	case status >= 300 && status < 400:
		return Outcome{Result: Refused, Words: "Grok Bot sent Semper elsewhere, and Semper does not follow. Copy the routine's address again."}
	case strings.Contains(lower, "rate limit") || status == http.StatusTooManyRequests:
		return Outcome{Result: Refused, Words: "Grok Bot's routines reached their hourly limit of runs. Send it again later, or in Grok Bot."}
	case status == http.StatusUnauthorized || status == http.StatusForbidden:
		return Outcome{Result: Refused, Words: "Grok Bot refused the routine's key. Copy the key from the routine's Webhook settings into Semper again."}
	case status == http.StatusNotFound:
		return Outcome{Result: Refused, Words: "Grok Bot does not know this routine any more. Paste its new webhook address in Semper."}
	case strings.Contains(lower, "pause"):
		return Outcome{Result: Refused, Words: "The routine is paused in Grok Bot. Turn it on, then send again."}
	case status >= 400 && status < 500:
		words := "Grok Bot did not start a run"
		if said != "" {
			words += ": " + truncate(said, 200)
		}
		return Outcome{Result: Refused, Words: words + "."}
	}
	return Outcome{Result: Unclear, Words: "Grok Bot answered with an error, so Semper cannot tell if a run started. Look in Grok Bot before sending again."}
}

func truncate(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + "…"
}

// routineOf is the routine's id from its address, for logs.
func routineOf(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	return path.Base(u.Path)
}
