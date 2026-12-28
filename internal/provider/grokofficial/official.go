// Package grokofficial is Grok Bot's official mode, the default since
// DECISIONS 175: Semper never reads Grok Bot. Its agents call Semper's MCP
// server (internal/official) to check in, report and ask, and each call is
// an input the reducer turns into runs, asks and states. This adapter is the
// way back: the person's answers and messages go to the agent's own "Semper
// inbox" webhook routine, one POST that starts one run, or wait in Semper
// until the agent calls semper_answers. It sends nothing on its own.
package grokofficial

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/dalton-hq/semper/internal/fact"
	"github.com/dalton-hq/semper/internal/provider"
	"github.com/dalton-hq/semper/internal/provider/grokofficial/normalize"
	"github.com/dalton-hq/semper/internal/secrets"
)

// ID is this provider's id.
const ID provider.ID = "grokbot-official"

// MaxText is the longest message Semper sends to an agent, in characters:
// the composer's own cap.
const MaxText = 20000

// MaxAgents is how many agents official mode keeps. A connector serves every
// agent of the account, so one that invents names cannot fill Semper.
const MaxAgents = 100

// How the person's words reach an agent.
const (
	RouteWebhook = "webhook" // its Semper inbox routine: each one starts a run
	RoutePickup  = "pickup"  // they wait in Semper until it calls semper_answers
)

// Agent is one agent the person set up: its Semper id, its id in Grok Bot
// from its share link (for deep links), and its webhook routine.
type Agent struct {
	Key        string
	AppID      string
	WebhookURL string
	WebhookKey string // keychain only
}

// Options configures an Adapter.
type Options struct {
	Policy   Policy       // default DefaultPolicy; tests point it at a fake routine
	Client   *http.Client // tests pass a TLS test server's
	Registry *secrets.Registry
	Now      func() time.Time
	Version  string
	Limiter  *Limiter
}

// Adapter implements provider.Provider for official mode.
type Adapter struct {
	opt     Options
	sender  *Sender
	limiter *Limiter

	mu       sync.Mutex
	agents   map[string]*agent
	attempts map[string]*attempt
	// stopped is why official mode is switched off, one sentence for the
	// person; "" while it runs (DECISIONS 181).
	stopped   string
	onStopped func(why string)
}

var _ provider.Halter = (*Adapter)(nil)

// RemoteSentence is what a send says while the Semper team has switched
// official mode off for every Semper (DECISIONS 181).
func RemoteSentence(reason string) string {
	reason = strings.TrimRight(strings.TrimSpace(reason), ".")
	if reason == "" {
		return "The Semper team switched Grok Bot's official mode off for every Semper."
	}
	return "The Semper team switched Grok Bot's official mode off for every Semper: " + reason + "."
}

// OnRefused is part of provider.Halter. Official mode reports no refusal
// of its own: a routine that refuses one answer is told to the person, and
// that answer is not sent again.
func (a *Adapter) OnRefused(func(provider.Stop)) {}

// SetStops replaces what is off with the stops on record: the remote switch
// (semper-provider-off: grokbot-official) stops every send to a routine.
// OnStopped hears of each change, so the daemon stops or starts the MCP
// server with it.
func (a *Adapter) SetStops(stops []provider.Stop) {
	why := ""
	for _, s := range stops {
		if s.All {
			why = RemoteSentence(s.Message)
			break
		}
	}
	a.mu.Lock()
	changed := a.stopped != why
	a.stopped = why
	hear := a.onStopped
	a.mu.Unlock()
	if changed && hear != nil {
		hear(why)
	}
}

// OnStopped sets what hears of official mode being switched off (why, one
// sentence) and back on ("").
func (a *Adapter) OnStopped(f func(why string)) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.onStopped = f
}

// StoppedWhy is why official mode is switched off, or "" while it runs.
func (a *Adapter) StoppedWhy() string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.stopped
}

type agent struct {
	key, appID string
	hook       *Hook
}

type attempt struct {
	sent, safe, rejected bool
}

// New returns an adapter over the agents the person set up and the ones
// Semper already knows (from its store), so a restart forgets nobody.
func New(agents []Agent, known []string, o Options) (*Adapter, error) {
	if o.Registry == nil {
		o.Registry = secrets.Default
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	if o.Limiter == nil {
		o.Limiter = NewLimiter(0, 0)
	}
	a := &Adapter{opt: o, limiter: o.Limiter, agents: map[string]*agent{}, attempts: map[string]*attempt{},
		sender: NewSender(SenderOptions{Policy: o.Policy, Client: o.Client, Registry: o.Registry, Version: o.Version})}
	for _, k := range known {
		if key, err := normalize.AgentKey(k); err == nil {
			a.agents[key] = &agent{key: key}
		}
	}
	for _, ag := range agents {
		if err := a.SetAgent(ag); err != nil {
			return nil, fmt.Errorf("agent %s: %w", ag.Key, err)
		}
	}
	return a, nil
}

// SetAgent sets up one agent: its share link id and its webhook routine. An
// empty WebhookURL means none: answers wait for semper_answers.
func (a *Adapter) SetAgent(ag Agent) error {
	key, err := normalize.AgentKey(ag.Key)
	if err != nil {
		return err
	}
	next := &agent{key: key}
	if ag.AppID != "" {
		if next.appID, err = ShareLinkID(ag.AppID); err != nil {
			return err
		}
	}
	if strings.TrimSpace(ag.WebhookURL) != "" {
		h, err := a.sender.Hook(ag.WebhookURL, ag.WebhookKey)
		if err != nil {
			return err
		}
		next.hook = &h
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if _, ok := a.agents[key]; !ok && len(a.agents) >= MaxAgents {
		return provider.Words(fmt.Sprintf("Semper keeps at most %d agents in official mode", MaxAgents))
	}
	a.agents[key] = next
	return nil
}

// Saw notes an agent that called Semper. It reports whether it is new, so
// the caller can read the roster at once. Past MaxAgents it is refused.
func (a *Adapter) Saw(key string) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	if _, ok := a.agents[key]; ok || len(a.agents) >= MaxAgents {
		return false
	}
	a.agents[key] = &agent{key: key}
	return true
}

// Forget takes an agent off again: its first call was not saved.
func (a *Adapter) Forget(key string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	delete(a.agents, key)
}

// Knows reports whether Semper has room for an agent: it knows it, or has
// room for one more.
func (a *Adapter) Knows(key string) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	_, ok := a.agents[key]
	return ok || len(a.agents) < MaxAgents
}

func (a *Adapter) ID() provider.ID { return ID }

// Capabilities: a roster and a way back. No history to read (reports come
// through the MCP server), no live state, no verbs. Asks are choices the
// agent made; an answer goes back as words.
func (a *Adapter) Capabilities() provider.Capabilities {
	c := provider.Capabilities{ListBots: true, Send: true, DeepLinks: true,
		Asks: map[string][]string{fact.AskChoice: {provider.AnswerChoose, provider.AnswerCustom}},
		Attach: provider.AttachLimits{Name: "A Grok Bot agent that reports to Semper",
			WhyNot: "In official mode Semper sends Grok Bot words only, through the agent's webhook routine or when it checks in. Send the file in Grok Bot."}}
	if a.StoppedWhy() != "" { // switched off: no way back is offered (DECISIONS 181)
		c.Send, c.Asks = false, nil
	}
	return c
}

// Connect checks nothing over the network: Semper never calls Grok Bot to
// read, and a webhook is tried only when the person sends.
func (a *Adapter) Connect(context.Context) error { return nil }

// Description is what Semper says about an agent, by how words reach it.
func Description(route string) string {
	if route == RouteWebhook {
		return "Reports to Semper. Your answers and messages go to its Semper inbox routine: each one starts a run and uses some of your Grok Bot usage."
	}
	return "Reports to Semper. Your answers and messages wait in Semper until it checks for them. Add its webhook routine to send them at once."
}

// ListBots is every agent Semper knows in official mode. It never says one
// runs: only the agent's own reports do.
func (a *Adapter) ListBots(context.Context) ([]provider.Bot, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	keys := make([]string, 0, len(a.agents))
	for k := range a.agents {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	bots := make([]provider.Bot, 0, len(keys))
	for _, k := range keys {
		ag := a.agents[k]
		route := RoutePickup
		if ag.hook != nil {
			route = RouteWebhook
		}
		raw, _ := json.Marshal(map[string]string{"key": k, "app_id": ag.appID, "route": route})
		bots = append(bots, provider.Bot{ID: k, Name: k, Title: "Grok Bot agent", Description: Description(route), Raw: raw})
	}
	return bots, nil
}

// Fetch reads nothing: an official agent's reports reach Semper through its
// MCP server, already recorded.
func (a *Adapter) Fetch(_ context.Context, _ string, cur provider.Cursor, _ provider.FetchOptions) (provider.Page, error) {
	return provider.Page{Next: cur}, nil
}

func (a *Adapter) agent(key string) (*agent, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	ag, ok := a.agents[key]
	if !ok {
		return nil, fmt.Errorf("%w: Semper does not know an agent called %s in official mode", provider.ErrRefused, key)
	}
	cp := *ag
	return &cp, nil
}

// Send posts a message to the agent's webhook routine, or keeps it in Semper
// until the agent picks it up (provider.DeliveryHeld).
func (a *Adapter) Send(ctx context.Context, req provider.SendRequest) (provider.Delivery, error) {
	at := &attempt{}
	a.mu.Lock()
	a.attempts[req.Nonce] = at
	a.mu.Unlock()
	reject := func(err error) (provider.Delivery, error) {
		at.rejected = true
		return provider.DeliveryRejected, err
	}
	// Switched off: nothing goes to a routine and nothing is kept for a
	// pickup that cannot come (DECISIONS 181).
	if why := a.StoppedWhy(); why != "" {
		return reject(provider.Stopped(why))
	}
	if len(req.Attachments) > 0 { // the API refuses these first
		return reject(provider.Words(a.Capabilities().Attach.WhyNot))
	}
	if n := utf8.RuneCountInString(req.Text); n > MaxText {
		return reject(fmt.Errorf("a message takes at most %d characters. Shorten it, then send again", MaxText))
	}
	ag, err := a.agent(req.BotID)
	if err != nil {
		return reject(err)
	}
	if ag.hook == nil {
		return provider.DeliveryHeld, nil
	}
	out := a.post(ctx, ag, Body{Kind: "message", Text: req.Text})
	switch out.Result {
	case Accepted:
		at.sent = true
		return provider.DeliveryAccepted, nil
	case Refused:
		return reject(errors.New(out.Words))
	}
	at.safe = out.NothingSent
	return provider.DeliveryUnknown, fmt.Errorf("%w: %s", provider.ErrUnavailable, out.Words)
}

// post takes one run from the limiter, then calls the routine once.
func (a *Adapter) post(ctx context.Context, ag *agent, b Body) Outcome {
	now := a.opt.Now()
	if ok, again := a.limiter.Take(ag.hook.URL(), now); !ok {
		mins := int(again.Sub(now).Round(time.Minute) / time.Minute)
		return Outcome{Result: Refused, NothingSent: true, Words: fmt.Sprintf(
			"Grok Bot starts at most %d runs an hour for one routine and %d for all of them. Semper waits: send it again in %d min, or in Grok Bot",
			PerRoutinePerHour, AccountPerHour, max(mins, 1))}
	}
	b.SentAt = now.UTC().Format(time.RFC3339)
	return a.sender.Post(ctx, *ag.hook, b)
}

// SendStatus: accepted when Grok Bot answered 200, rejected when it refused,
// not found only when the request never left this computer, and unknown
// otherwise: Grok Bot takes no idempotency key, so it is never sent again.
func (a *Adapter) SendStatus(_ context.Context, _, nonce string) (provider.Delivery, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	at := a.attempts[nonce]
	switch {
	case at == nil:
		return provider.DeliveryUnknown, nil
	case at.sent:
		return provider.DeliveryAccepted, nil
	case at.rejected:
		return provider.DeliveryRejected, nil
	case at.safe:
		return provider.DeliveryNotFound, nil
	}
	return provider.DeliveryUnknown, nil
}

// AnswerAsk sends the person's answer to the agent's webhook routine, or
// keeps it in Semper (provider.ErrHeld). The answer is words: the options an
// agent offers are its own words.
func (a *Adapter) AnswerAsk(ctx context.Context, req provider.AnswerRequest) error {
	if why := a.StoppedWhy(); why != "" {
		return provider.Stopped(why)
	}
	if req.Action != provider.AnswerChoose && req.Action != provider.AnswerCustom {
		return fmt.Errorf("%w: an agent that reports to Semper takes answers in words", provider.ErrRefused)
	}
	ag, err := a.agent(req.BotID)
	if err != nil {
		return err
	}
	if ag.hook == nil {
		return provider.ErrHeld
	}
	text := req.Text
	if req.Action == provider.AnswerChoose {
		text = strings.Join(req.Values, ", ")
	}
	out := a.post(ctx, ag, Body{Kind: "answer", Text: text, AskID: req.EntryID})
	switch out.Result {
	case Accepted:
		return nil
	case Refused:
		return fmt.Errorf("%w: %s", provider.ErrRefused, out.Words)
	}
	return errors.New(out.Words)
}

// SettlesOnAccept: no read shows an answer, so Semper taking it closes the ask.
func (a *Adapter) SettlesOnAccept(_, action string) bool {
	return action == provider.AnswerChoose || action == provider.AnswerCustom
}

// Format prints the adapter without its keys.
func (a *Adapter) Format(f fmt.State, _ rune) {
	a.mu.Lock()
	defer a.mu.Unlock()
	keys := make([]string, 0, len(a.agents))
	for k := range a.agents {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	fmt.Fprintf(f, "grokofficial.Adapter(%s, webhook keys [redacted])", strings.Join(keys, ", "))
}

var appIDRe = regexp.MustCompile(`^[A-Za-z0-9_-]{4,128}$`)

// ShareLinkID is an agent's id in Grok Bot from its share link ("click the
// Bot's name, choose Share, then Copy link": the id is the end of the link),
// from a grokbot:// link's id, or as it is. Deep links use it.
func ShareLinkID(raw string) (string, error) {
	s := strings.TrimSpace(raw)
	bad := errors.New("that is not an agent's share link. In Grok Bot, click the agent's name, choose Share, then Copy link")
	if s == "" {
		return "", bad
	}
	if appIDRe.MatchString(s) {
		return s, nil
	}
	u, err := url.Parse(s)
	if err != nil {
		return "", bad
	}
	var id string
	switch u.Scheme {
	case "https", "http":
		parts := strings.Split(strings.Trim(u.EscapedPath(), "/"), "/")
		id = parts[len(parts)-1]
	case "grokbot":
		id = u.Query().Get("id")
	default:
		return "", bad
	}
	if !appIDRe.MatchString(id) {
		return "", bad
	}
	return id, nil
}
