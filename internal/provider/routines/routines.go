// Package routines is the Claude Code routines provider: start only
// (docs/CLAUDE_API.md 6, DECISIONS 067). Each routine the person adds, by its
// fire URL and its own token, is one Semper agent. Sending to it starts the
// routine with the typed text, and Semper records the session Claude made with
// a link to follow it on claude.ai. Semper cannot list routines or read what
// they did: Claude Code offers no API for that, and the app says so.
package routines

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/dalton-hq/semper/internal/provider"
	"github.com/dalton-hq/semper/internal/provider/claudeapi"
	"github.com/dalton-hq/semper/internal/secrets"
	"github.com/dalton-hq/semper/internal/usage"
)

// ID is this provider's id.
const ID provider.ID = "claude-routines"

// MaxText is the longest text a start may carry, in characters.
const MaxText = 65536

// Routine is one routine Semper can start.
type Routine struct {
	ID    string // trig_..., from its fire URL
	Name  string // what the person called it in Semper
	Token string // its own bearer token: keychain only
}

// Options configures an Adapter.
type Options struct {
	// BaseURL and Policy point the clients at a mock in tests and the demo.
	BaseURL  string
	Policy   claudeapi.Policy
	Registry *secrets.Registry
	Now      func() time.Time // default time.Now: when Semper started a routine
}

// Adapter implements provider.Provider for Claude Code routines.
type Adapter struct {
	opt Options

	mu       sync.Mutex
	routines []*routine
}

type routine struct {
	Routine
	c        *claudeapi.Client
	fires    []fire
	sent     map[string]bool
	attempts map[string]*attempt
}

// fire is one start Semper made and what Claude answered.
type fire struct {
	nonce, text string
	at          time.Time
	answeredAt  time.Time
	response    json.RawMessage
}

type attempt struct {
	safe     bool // nothing went out: it may be sent again
	rejected bool
}

// New returns an adapter over the given routines. Each token is registered
// for redaction at once.
func New(rs []Routine, o Options) (*Adapter, error) {
	if o.Registry == nil {
		o.Registry = secrets.Default
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	a := &Adapter{opt: o}
	for _, r := range rs {
		if err := a.AddRoutine(r); err != nil {
			return nil, err
		}
	}
	return a, nil
}

// AddRoutine adds one routine. One with the same id is replaced.
func (a *Adapter) AddRoutine(r Routine) error {
	id, err := claudeapi.ParseRoutine(r.ID)
	if err != nil {
		return err
	}
	r.ID = id
	c, err := claudeapi.NewClient(r.Token, claudeapi.Options{BaseURL: a.opt.BaseURL, Policy: a.opt.Policy, Registry: a.opt.Registry,
		Auth: claudeapi.Bearer, Beta: claudeapi.BetaRoutines, Usage: usage.Counter{Tool: string(ID), Routes: Routes}})
	if err != nil {
		return err
	}
	nr := &routine{Routine: r, c: c, sent: map[string]bool{}, attempts: map[string]*attempt{}}
	a.mu.Lock()
	defer a.mu.Unlock()
	for i, old := range a.routines {
		if old.ID == r.ID {
			a.routines[i] = nr
			return nil
		}
	}
	a.routines = append(a.routines, nr)
	return nil
}

func (a *Adapter) routine(id string) (*routine, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	for _, r := range a.routines {
		if r.ID == id {
			return r, nil
		}
	}
	return nil, fmt.Errorf("no routine %q in Semper", id)
}

func (a *Adapter) ID() provider.ID { return ID }

// Capabilities: start only. No history to read, no live state, no asks.
func (a *Adapter) Capabilities() provider.Capabilities {
	return provider.Capabilities{ListBots: true, Send: true, Attach: provider.AttachLimits{Name: "A Claude Code routine",
		WhyNot: "A Claude Code routine takes text only: its start call carries one text field."}}
}

// Connect checks nothing over the network: the only call a routine token
// allows starts the routine. The first send says whether the token works.
func (a *Adapter) Connect(context.Context) error { return nil }

// Description is what Semper says about every routine agent.
const Description = "Semper starts this routine with what you type. Claude Code has no API to list routines or read what they did, " +
	"so Semper cannot read its output: each start links to its session in Claude."

// ListBots returns one agent per routine. A routine is never shown running
// or waiting: Semper cannot know.
func (a *Adapter) ListBots(context.Context) ([]provider.Bot, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	var bots []provider.Bot
	for _, r := range a.routines {
		raw, _ := json.Marshal(map[string]string{"id": r.ID, "name": r.Name})
		b := provider.Bot{ID: r.ID, Name: r.Name, Title: "Claude Code routine", Description: Description, Raw: raw,
			NewestEntryID: shortHash(r.ID + "|" + strconv.Itoa(len(r.fires)))}
		if b.Name == "" {
			b.Name = r.ID
		}
		if n := len(r.fires); n > 0 {
			b.LastActivityAt = r.fires[n-1].answeredAt.UTC()
		}
		bots = append(bots, b)
	}
	return bots, nil
}

// Fetch returns Semper's own record of the starts it made since the cursor:
// the text, then Claude's answer with the session (docs/CLAUDE_API.md 6.3).
func (a *Adapter) Fetch(_ context.Context, botID string, cur provider.Cursor, _ provider.FetchOptions) (provider.Page, error) {
	r, err := a.routine(botID)
	if err != nil {
		return provider.Page{}, err
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	out := provider.Page{Next: cur}
	for _, f := range r.fires {
		for _, e := range f.entries(botID) {
			if cur.LastSeq != nil && *e.Seq <= *cur.LastSeq {
				continue
			}
			out.Entries = append(out.Entries, e)
			out.Next = provider.Cursor{LastEntryID: e.EntryID, LastSeq: e.Seq}
		}
	}
	return out, nil
}

// entries are a start's two entries. Their seq is the time in ms times ten,
// plus one for the answer, so the text comes before it.
func (f fire) entries(botID string) []provider.RawEntry {
	prompt, _ := json.Marshal(map[string]any{"kind": "prompt", "id": f.nonce + ":prompt", "routine": botID, "at_ms": f.at.UnixMilli(), "text": f.text})
	fired, _ := json.Marshal(map[string]any{"kind": "fired", "id": f.nonce + ":fired", "routine": botID, "at_ms": f.answeredAt.UnixMilli(), "response": f.response})
	s1, s2 := f.at.UnixMilli()*10, f.answeredAt.UnixMilli()*10+1
	return []provider.RawEntry{
		{Provider: ID, BotID: botID, EntryID: f.nonce + ":prompt", Seq: &s1, JSON: prompt},
		{Provider: ID, BotID: botID, EntryID: f.nonce + ":fired", Seq: &s2, JSON: fired},
	}
}

// Send starts the routine with the text. The endpoint has no idempotency
// key: every accepted call is a new session. So a start whose outcome is
// unclear is never sent again (SendStatus), and a refusal says in plain
// words what to do.
func (a *Adapter) Send(ctx context.Context, req provider.SendRequest) (provider.Delivery, error) {
	if len(req.Attachments) > 0 { // the API refuses these first; nothing goes out without the files
		return provider.DeliveryRejected, provider.Words(a.Capabilities().Attach.WhyNot)
	}
	r, err := a.routine(req.BotID)
	if err != nil {
		return provider.DeliveryRejected, err
	}
	at := &attempt{}
	a.mu.Lock()
	r.attempts[req.Nonce] = at
	a.mu.Unlock()
	if utf8.RuneCountInString(req.Text) > MaxText {
		at.rejected = true
		return provider.DeliveryRejected, errors.New("a routine takes at most 65,536 characters. Shorten the text, then send again")
	}
	started := a.opt.Now()
	var body any
	if req.Text != "" {
		body = map[string]string{"text": req.Text}
	}
	var res json.RawMessage
	_, err = r.c.Do(ctx, http.MethodPost, claudeapi.FirePath(r.ID), nil, body, &res)
	if err == nil {
		a.mu.Lock()
		r.sent[req.Nonce] = true
		r.fires = append(r.fires, fire{nonce: req.Nonce, text: req.Text, at: started, answeredAt: a.opt.Now(), response: res})
		a.mu.Unlock()
		return provider.DeliveryAccepted, nil
	}
	var api *claudeapi.APIError
	var op *net.OpError
	if errors.As(err, &api) && api.Status < 500 {
		at.rejected = true
		return provider.DeliveryRejected, refusal(api)
	}
	if (errors.As(err, &op) && op.Op == "dial") || errors.Is(err, claudeapi.ErrHostNotAllowed) {
		at.safe = true
	}
	return provider.DeliveryUnknown, mapErr(err)
}

// refusal says why Claude did not start the routine, and what to do.
func refusal(api *claudeapi.APIError) error {
	switch api.Status {
	case http.StatusBadRequest:
		if strings.Contains(strings.ToLower(api.Message), "pause") {
			return errors.New("this routine is paused in Claude Code. Turn it back on at claude.ai/code/routines, then send again")
		}
		return fmt.Errorf("the routine did not start: %s", api.Message)
	case http.StatusUnauthorized:
		return errors.New("this routine's token was refused. Make a new token for it at claude.ai/code/routines, then add the routine again in Semper")
	case http.StatusForbidden:
		return errors.New("this Claude account cannot start routines through the API. Check your plan at claude.ai/code/routines")
	case http.StatusNotFound:
		return errors.New("this routine is gone: Claude Code does not know this routine any more. Remove it from Semper, or add it again with its new fire URL")
	case http.StatusTooManyRequests:
		wait := ""
		if s, err := strconv.Atoi(api.RetryAfter); err == nil && s > 0 {
			wait = fmt.Sprintf(" in about %d min", (s+59)/60)
		}
		return fmt.Errorf("this routine reached its hourly limit of starts. Claude takes more%s. Send it again then", wait)
	}
	return fmt.Errorf("the routine did not start: %s", api.Message)
}

// SendStatus says what happened to a start: accepted when Semper saw it
// accepted, not found (sent again) only when the connection never opened,
// rejected when Claude refused it, and unknown otherwise, never sent again.
func (a *Adapter) SendStatus(_ context.Context, botID, nonce string) (provider.Delivery, error) {
	r, err := a.routine(botID)
	if err != nil {
		return provider.DeliveryUnknown, err
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	at := r.attempts[nonce]
	switch {
	case r.sent[nonce]:
		return provider.DeliveryAccepted, nil
	case at == nil:
		return provider.DeliveryUnknown, nil
	case at.rejected:
		return provider.DeliveryRejected, nil
	case at.safe:
		return provider.DeliveryNotFound, nil
	}
	return provider.DeliveryUnknown, nil
}

// Format prints the adapter without its tokens.
func (a *Adapter) Format(f fmt.State, _ rune) {
	a.mu.Lock()
	defer a.mu.Unlock()
	ids := make([]string, len(a.routines))
	for i, r := range a.routines {
		ids[i] = r.ID
	}
	fmt.Fprintf(f, "routines.Adapter(%s, tokens [redacted])", strings.Join(ids, ", "))
}

func mapErr(err error) error {
	var api *claudeapi.APIError
	var netErr net.Error
	switch {
	case err == nil:
		return nil
	case errors.Is(err, context.Canceled):
		return err
	case errors.As(err, &api) && api.Status >= 500:
		return fmt.Errorf("%w: %w", provider.ErrUnavailable, err)
	case errors.As(err, &netErr), errors.Is(err, context.DeadlineExceeded), errors.Is(err, claudeapi.ErrRedirect), errors.Is(err, claudeapi.ErrTooLarge):
		return fmt.Errorf("%w: %w", provider.ErrUnavailable, err)
	}
	return err
}

func shortHash(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:8])
}
