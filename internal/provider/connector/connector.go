package connector

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/dalton-hq/semper/internal/fact"
	"github.com/dalton-hq/semper/internal/provider"
	"github.com/dalton-hq/semper/internal/provider/grokofficial/normalize"
)

// MaxText is the longest message Semper holds for an agent, in characters:
// the composer's own cap, as for Grok Bot (grokofficial.MaxText).
const MaxText = 20000

// MaxAgents is how many agents one platform keeps. A connector serves every
// agent of the account, so one that invents names cannot fill Semper.
const MaxAgents = 100

// How the person's words reach an agent, for the composer's line.
const (
	RouteEvents = "events" // held, and an MCP Event wakes it (OpenAI dots)
	RoutePickup = "pickup" // held until it calls semper_answers
	// RouteListening: a program on this computer waits for them now (DECISIONS 353).
	RouteListening = "listening"
)

// WakeResult is how one wake-up ended. Sent: the platform took it.
// Words: why not, for Settings, when it did not.
type WakeResult struct {
	Sent  bool
	Words string
	At    time.Time
}

// Waker wakes an agent that subscribed to Semper's MCP Event (OpenAI dots,
// DECISIONS 201): one signed POST to the address the platform gave, never
// retried when the result is unclear.
type Waker interface {
	// Subscribed reports whether the agent has a live subscription.
	Subscribed(agent string) bool
	// Wake tells the agent that words wait for it in Semper.
	Wake(ctx context.Context, agent string) WakeResult
}

// Options configures an Adapter.
type Options struct {
	// Waker wakes a subscribed agent: OpenAI dots only. nil: nothing wakes.
	Waker Waker
	// Pacer paces wake-ups; default NewPacer(DefaultWakeGap, DefaultWakesPerHour).
	Pacer *Pacer
	// Bell tells the programs on this computer that listen for a bot's words
	// (DECISIONS 353): Local only. nil: nobody listens.
	Bell *Bell
	Now  func() time.Time
}

// Adapter is the way back to a platform's agents: the person's words wait
// in Semper until the agent calls semper_answers (provider.DeliveryHeld and
// provider.ErrHeld). For OpenAI dots a subscribed agent is also woken.
// It reads nothing: every report comes through Semper's MCP server.
type Adapter struct {
	p   Platform
	opt Options

	mu        sync.Mutex
	agents    map[string]bool
	attempts  map[string]provider.Delivery
	lastWake  map[string]WakeResult
	stopped   string
	onStopped func(why string)
}

var _ provider.Halter = (*Adapter)(nil)

// New returns an adapter for one platform over the agents Semper already
// knows (from its store), so a restart forgets nobody.
func New(p Platform, known []string, o Options) (*Adapter, error) {
	if p.Auth == AuthKey {
		return nil, fmt.Errorf("%s keeps its own adapter", p.Name)
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	if o.Pacer == nil {
		o.Pacer = NewPacer(0, 0, o.Now)
	}
	a := &Adapter{p: p, opt: o, agents: map[string]bool{}, attempts: map[string]provider.Delivery{}, lastWake: map[string]WakeResult{}}
	for _, k := range known {
		if key, err := normalize.AgentKey(k); err == nil && len(a.agents) < MaxAgents {
			a.agents[key] = true
		}
	}
	return a, nil
}

// Platform is the adapter's platform.
func (a *Adapter) Platform() Platform { return a.p }

func (a *Adapter) ID() provider.ID { return a.p.ID }

// RemoteSentence is what a send says while the Semper team has switched the
// platform off for every Semper (DECISIONS 181).
func (a *Adapter) RemoteSentence(reason string) string {
	reason = strings.TrimRight(strings.TrimSpace(reason), ".")
	if reason == "" {
		return fmt.Sprintf("The Semper team switched %s off for every Semper.", a.p.Name)
	}
	return fmt.Sprintf("The Semper team switched %s off for every Semper: %s.", a.p.Name, reason)
}

// OnRefused is part of provider.Halter: no platform refuses Semper here.
func (a *Adapter) OnRefused(func(provider.Stop)) {}

// SetStops replaces what is off: the remote switch (semper-provider-off:
// <id>) stops every send and wake, and the daemon closes the platform's door.
func (a *Adapter) SetStops(stops []provider.Stop) {
	why := ""
	for _, s := range stops {
		if s.All {
			why = a.RemoteSentence(s.Message)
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

// OnStopped sets what hears of the platform being switched off and back on ("").
func (a *Adapter) OnStopped(f func(why string)) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.onStopped = f
}

// StoppedWhy is why the platform is switched off, or "".
func (a *Adapter) StoppedWhy() string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.stopped
}

// Saw notes an agent that called Semper and reports whether it is new.
// Past MaxAgents it is refused.
func (a *Adapter) Saw(key string) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.agents[key] || len(a.agents) >= MaxAgents {
		return false
	}
	a.agents[key] = true
	return true
}

// Forget takes an agent off again: its first call was not saved.
func (a *Adapter) Forget(key string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	delete(a.agents, key)
}

// Knows reports whether Semper has room for an agent.
func (a *Adapter) Knows(key string) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.agents[key] || len(a.agents) < MaxAgents
}

// PickedUp notes that an agent took what waited for it: its next word
// wakes it again at once.
func (a *Adapter) PickedUp(key string) { a.opt.Pacer.Reset(key) }

// LastWake is how the last wake-up of an agent ended, for Settings.
func (a *Adapter) LastWake(key string) WakeResult {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.lastWake[key]
}

// Capabilities: a roster and a way back, in words. Asks are the agent's own
// choices; an answer waits like a message.
func (a *Adapter) Capabilities() provider.Capabilities {
	c := provider.Capabilities{ListBots: true, Send: true,
		Asks: map[string][]string{fact.AskChoice: {provider.AnswerChoose, provider.AnswerCustom}},
		Attach: provider.AttachLimits{Name: "An agent that reports to Semper",
			WhyNot: fmt.Sprintf("Semper holds words only for %s agents until they check in. Send the file in %s.", a.p.Name, a.appName())}}
	if a.p.Auth == AuthLocal {
		c.Attach = provider.AttachLimits{Name: "Your own bot", WhyNot: "Your own bot takes words only. It runs on this computer, so write where the file is."}
	}
	if a.StoppedWhy() != "" {
		c.Send, c.Asks = false, nil
	}
	return c
}

func (a *Adapter) appName() string {
	if a.p.App != "" {
		return a.p.App
	}
	return "the agent's own app"
}

// Connect checks nothing: Semper never calls the platform to read.
func (a *Adapter) Connect(context.Context) error { return nil }

func (a *Adapter) route(key string) string {
	if a.opt.Bell.Listening(key) {
		return RouteListening
	}
	if a.opt.Waker != nil && a.opt.Waker.Subscribed(key) {
		return RouteEvents
	}
	return RoutePickup
}

// Description is what Semper says about an agent, by how words reach it.
func (a *Adapter) Description(route string) string {
	if route == RouteEvents {
		return "Reports to Semper. Your answers and messages wait in Semper, and Semper wakes it with an MCP Event to pick them up."
	}
	if route == RouteListening {
		return "Runs on this computer. It listens now, so your words reach it at once."
	}
	if a.p.Auth == AuthLocal {
		return "Runs on this computer. Your answers and messages wait in Semper until it checks for them."
	}
	return "Reports to Semper. Your answers and messages wait in Semper until it checks for them."
}

// ListBots is every agent Semper knows on this platform.
func (a *Adapter) ListBots(context.Context) ([]provider.Bot, error) {
	a.mu.Lock()
	keys := make([]string, 0, len(a.agents))
	for k := range a.agents {
		keys = append(keys, k)
	}
	a.mu.Unlock()
	sort.Strings(keys)
	bots := make([]provider.Bot, 0, len(keys))
	for _, k := range keys {
		route := a.route(k)
		raw, _ := json.Marshal(map[string]string{"key": k, "route": route})
		bots = append(bots, provider.Bot{ID: k, Name: k, Title: a.p.Title, Description: a.Description(route), Raw: raw})
	}
	return bots, nil
}

// Fetch reads nothing: reports reach Semper through its MCP server.
func (a *Adapter) Fetch(_ context.Context, _ string, cur provider.Cursor, _ provider.FetchOptions) (provider.Page, error) {
	return provider.Page{Next: cur}, nil
}

func (a *Adapter) known(key string) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if !a.agents[key] {
		return fmt.Errorf("%w: Semper does not know an agent called %s on %s", provider.ErrRefused, key, a.p.Name)
	}
	return nil
}

func (a *Adapter) settle(nonce string, d provider.Delivery) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if nonce != "" {
		a.attempts[nonce] = d
	}
}

// Send keeps the message in Semper until the agent picks it up. The outbox
// then calls Held, which wakes a subscribed dot.
func (a *Adapter) Send(ctx context.Context, req provider.SendRequest) (provider.Delivery, error) {
	reject := func(err error) (provider.Delivery, error) {
		a.settle(req.Nonce, provider.DeliveryRejected)
		return provider.DeliveryRejected, err
	}
	if why := a.StoppedWhy(); why != "" {
		return reject(provider.Stopped(why))
	}
	if len(req.Attachments) > 0 {
		return reject(provider.Words(a.Capabilities().Attach.WhyNot))
	}
	if n := utf8.RuneCountInString(req.Text); n > MaxText {
		return reject(fmt.Errorf("a message takes at most %d characters. Shorten it, then send again", MaxText))
	}
	if err := a.known(req.BotID); err != nil {
		return reject(err)
	}
	a.settle(req.Nonce, provider.DeliveryHeld)
	return provider.DeliveryHeld, nil
}

var _ provider.HeldWaker = (*Adapter)(nil)

// Held wakes a subscribed dot once the outbox kept words for it: one MCP
// Event when the pace allows. A wake that fails leaves the words waiting.
// A program on this computer that listens hears of them at once.
func (a *Adapter) Held(ctx context.Context, key string) {
	a.opt.Bell.Ring(key)
	if a.StoppedWhy() != "" || a.opt.Waker == nil || !a.opt.Waker.Subscribed(key) || !a.opt.Pacer.Take(key) {
		return
	}
	res := a.opt.Waker.Wake(ctx, key)
	if res.At.IsZero() {
		res.At = a.opt.Now()
	}
	a.mu.Lock()
	a.lastWake[key] = res
	a.mu.Unlock()
}

// SendStatus: a held send stays held; nothing is ever sent again.
func (a *Adapter) SendStatus(_ context.Context, _, nonce string) (provider.Delivery, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if d, ok := a.attempts[nonce]; ok {
		return d, nil
	}
	return provider.DeliveryUnknown, nil
}

// AnswerAsk keeps the answer in Semper (provider.ErrHeld); the outbox then
// calls Held. The answer is words: an agent's options are its own words.
func (a *Adapter) AnswerAsk(_ context.Context, req provider.AnswerRequest) error {
	if why := a.StoppedWhy(); why != "" {
		return provider.Stopped(why)
	}
	if req.Action != provider.AnswerChoose && req.Action != provider.AnswerCustom {
		return fmt.Errorf("%w: an agent that reports to Semper takes answers in words", provider.ErrRefused)
	}
	if err := a.known(req.BotID); err != nil {
		return err
	}
	return provider.ErrHeld
}

// SettlesOnAccept: no read shows an answer, so Semper taking it closes the ask.
func (a *Adapter) SettlesOnAccept(_, action string) bool {
	return action == provider.AnswerChoose || action == provider.AnswerCustom
}

// Format prints the adapter by its platform and agents.
func (a *Adapter) Format(f fmt.State, _ rune) {
	a.mu.Lock()
	defer a.mu.Unlock()
	fmt.Fprintf(f, "connector.Adapter(%s, %d agents)", a.p.ID, len(a.agents))
}

// Pacer paces wake-ups: at most one per agent until it picks up or the gap
// passes, and at most perHour in all. It lives in memory.
type Pacer struct {
	mu      sync.Mutex
	gap     time.Duration
	perHour int
	now     func() time.Time
	last    map[string]time.Time
	all     []time.Time
}

// The pace of wake-ups (DECISIONS 201): at most one per agent in the gap,
// unless it picked up since, and at most so many an hour in all.
const (
	DefaultWakeGap      = 30 * time.Second
	DefaultWakesPerHour = 60
)

// NewPacer returns a pacer; zero values take the defaults.
func NewPacer(gap time.Duration, perHour int, now func() time.Time) *Pacer {
	if gap <= 0 {
		gap = DefaultWakeGap
	}
	if perHour <= 0 {
		perHour = DefaultWakesPerHour
	}
	if now == nil {
		now = time.Now
	}
	return &Pacer{gap: gap, perHour: perHour, now: now, last: map[string]time.Time{}}
}

// Take counts one wake of agent when the pace allows it.
func (p *Pacer) Take(agent string) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	now := p.now()
	if last, ok := p.last[agent]; ok && now.Sub(last) < p.gap {
		return false
	}
	i := 0
	for i < len(p.all) && !p.all[i].After(now.Add(-time.Hour)) {
		i++
	}
	p.all = p.all[i:]
	if len(p.all) >= p.perHour {
		return false
	}
	p.all = append(p.all, now)
	p.last[agent] = now
	return true
}

// Reset forgets an agent's last wake: it picked up.
func (p *Pacer) Reset(agent string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	delete(p.last, agent)
}
