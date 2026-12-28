// Package poller decides when to read each agent (ARCHITECTURE 9, DECISIONS
// 033). The roster is read every 15 s and is the change detector; an agent is
// fetched at once when its newest entry changed or its provider, following it
// live, says it changed (Wake), every 2 s while it is on screen, every 15 s
// while it has an open ask, an open run or recent activity, and at least
// every 10 minutes. Failures back off per target from 5 s to 5 min, and while
// the roster read fails the agents wait for it. An expired
// sign-in stops it until Retry.
//
// A provider that refused Semper itself, or that Semper was told to stop
// calling, answers with ErrStopped before anything leaves: the poller stops
// reading, with no backoff loop and no health input of its own (the stop is
// its own input), until Retry (DECISIONS 180, 181).
//
// Its reads are background reads: they never wake a provider's sleeping
// agents. One that finds them asleep stops the reads, and the
// poller asks every 5 minutes, in a way that does not wake them, whether they
// are up. For a minute after a person acts (Intent, Retry, an answer landing)
// reads may wake them. The poller never writes to the store: it hands what
// it reads to a Sink.
package poller

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"math/rand"
	"sort"
	"sync"
	"time"

	"github.com/dalton-hq/semper/internal/provider"
	"github.com/dalton-hq/semper/internal/usage"
)

// Intervals before jitter (ARCHITECTURE 9.1, DECISIONS 033).
const (
	RosterEvery  = 15 * time.Second
	HotEvery     = 2 * time.Second
	WarmEvery    = 15 * time.Second
	ColdEvery    = 10 * time.Minute
	EnsureEvery  = time.Minute
	ViewingTTL   = 30 * time.Second
	WarmWindow   = 15 * time.Minute
	BackoffStart = 5 * time.Second
	BackoffMax   = 5 * time.Minute
	FailLimit    = 3               // failures in a row before the provider counts as degraded
	VersionEvery = time.Minute     // how often a provider.Versioner is asked its tool's version (DECISIONS 149)
	AsleepEvery  = 5 * time.Minute // while the agents sleep, how often Semper asks whether they are up
	IntentWindow = time.Minute     // after a person acts, how long reads may wake sleeping agents
	PageSize     = 50
	BackfillSize = 200
	MaxWalk      = 1000
)

// Health is the provider's state as the poller sees it.
type Health string

const (
	HealthOK          Health = "ok"
	HealthDegraded    Health = "degraded"
	HealthAuthExpired Health = "auth_expired"
	// HealthAsleep: the provider's agents sleep and Semper leaves them so
	// until one runs or a person acts. Not a failure.
	HealthAsleep Health = "asleep"
)

// Sink receives what the poller reads. The engine implements it by turning
// each call into inputs for the writer.
type Sink interface {
	Roster(ctx context.Context, p provider.ID, bots []provider.Bot, at time.Time) error
	Page(ctx context.Context, p provider.ID, botID string, page provider.Page, at time.Time) error
	Health(ctx context.Context, p provider.ID, h Health, reason string, at time.Time) error
	// Version hands over the tool's version as a provider.Versioner said it.
	Version(ctx context.Context, p provider.ID, version string, at time.Time) error
}

// Options configures a Poller.
type Options struct {
	Provider provider.Provider
	Sink     Sink
	Cursors  map[string]provider.Cursor  // saved cursors by agent id, from the store
	OpenAsks func(botID string) []string // entry ids of open asks; nil means none
	OpenRun  func(botID string) bool     // whether the engine has an open run
	Backfill time.Duration               // first fetch reads this far back; default 7 days
	Jitter   func() float64              // 0 to 1; default math/rand
	Logger   *slog.Logger
}

// Poller schedules reads for one provider.
type Poller struct {
	opt Options

	// Owned by the loop.
	bots        map[string]*bot
	nextRoster  time.Time
	rosterFails int
	rosterUntil time.Time
	health      Health
	paused      bool
	versionAt   time.Time // when to ask a provider.Versioner next
	asleep      bool      // the agents sleep: no reads until they are up or a person acts
	stopped     bool      // the provider is stopped (DECISIONS 180, 181): no reads until Retry
	awakeAt     time.Time // while asleep: when to ask whether they are up
	intentUntil time.Time // until then, reads may wake sleeping agents: a person acted

	// Requests from other goroutines, applied at the start of each step.
	mu       sync.Mutex
	viewing  map[string]time.Time
	recheck  map[string]bool
	woken    map[string]bool
	roster   bool // read the roster on the next step
	retry    bool
	restart  bool // the stops changed: read again if stopped, without intent
	intent   bool // a person acted: the next reads may wake sleeping agents
	wake     chan struct{}
	lastPoll time.Time // the last roster read, for the provider status
}

// LastPoll is when the poller last read the provider's roster (zero before
// the first read).
func (p *Poller) LastPoll() time.Time {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.lastPoll
}

type bot struct {
	id           string
	cursor       provider.Cursor
	seenCursor   bool
	newest       string
	lastActivity time.Time
	running      bool
	next         time.Time
	fails        int
	backoffUntil time.Time
	lastEnsure   time.Time
	viewingUntil time.Time
}

// New returns a poller. Call Run to start it.
func New(o Options) *Poller {
	if o.Backfill == 0 {
		o.Backfill = 7 * 24 * time.Hour
	}
	if o.Jitter == nil {
		o.Jitter = rand.Float64
	}
	if o.Logger == nil {
		o.Logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	if o.OpenAsks == nil {
		o.OpenAsks = func(string) []string { return nil }
	}
	if o.OpenRun == nil {
		o.OpenRun = func(string) bool { return false }
	}
	return &Poller{opt: o, bots: map[string]*bot{}, viewing: map[string]time.Time{}, wake: make(chan struct{}, 1)}
}

// SetViewing marks agents as on screen for 30 s (ARCHITECTURE 12). The client
// calls it when the route changes and every 20 s. Being on screen is not
// intent: it never wakes sleeping agents. Opening one is, and the API says
// so with Intent.
func (p *Poller) SetViewing(botIDs []string, now time.Time) {
	p.mu.Lock()
	for _, id := range botIDs {
		p.viewing[id] = now.Add(ViewingTTL)
	}
	p.mu.Unlock()
	p.poke()
}

// Recheck makes the next step read an agent at once, re-reading its open asks
// even if they were read less than a minute ago: Semper just answered one and
// wants to see it land. The person answered, so it is intent too.
func (p *Poller) Recheck(botID string, now time.Time) {
	p.mu.Lock()
	if p.recheck == nil {
		p.recheck = map[string]bool{}
	}
	p.recheck[botID] = true
	p.viewing[botID] = now.Add(ViewingTTL) // keep it hot while the answer lands
	p.intent = true
	p.mu.Unlock()
	p.poke()
}

// Intent says a person acted: opened an agent, sent, or used a verb. For a
// minute (IntentWindow) reads may wake sleeping agents, and a poller whose
// agents sleep reads at once.
func (p *Poller) Intent(time.Time) {
	p.mu.Lock()
	p.intent = true
	p.mu.Unlock()
	p.poke()
}

// Wake makes the next step read an agent at once: its provider follows it
// live and says something changed, such as a Hermes approval (DECISIONS 099).
func (p *Poller) Wake(botID string) {
	p.mu.Lock()
	if p.woken == nil {
		p.woken = map[string]bool{}
	}
	p.woken[botID] = true
	p.mu.Unlock()
	p.poke()
}

// RefreshRoster makes the next step read the roster at once: a routine
// action just ended and its change should show. While the agents sleep it
// asks at once whether they are up instead; it never wakes them.
func (p *Poller) RefreshRoster() {
	p.mu.Lock()
	p.roster = true
	p.mu.Unlock()
	p.poke()
}

// Retry resumes after an expired sign-in or a degraded period, and wakes
// sleeping agents: clicking it is intent.
func (p *Poller) Retry(now time.Time) {
	p.mu.Lock()
	p.retry = true
	p.mu.Unlock()
	p.poke()
}

// Restart reads again after what is stopped changed (DECISIONS 180, 181),
// without a person's intent: it never wakes sleeping agents. A poller that is
// not stopped goes on as it was.
func (p *Poller) Restart() {
	p.mu.Lock()
	p.restart = true
	p.mu.Unlock()
	p.poke()
}

func (p *Poller) poke() {
	select {
	case p.wake <- struct{}{}:
	default:
	}
}

// Run polls until ctx ends.
func (p *Poller) Run(ctx context.Context) {
	for {
		next := p.step(ctx, time.Now())
		t := time.NewTimer(time.Until(next))
		select {
		case <-ctx.Done():
			t.Stop()
			return
		case <-p.wake:
			t.Stop()
		case <-t.C:
		}
	}
}

// step does everything due at now and returns when to come back.
func (p *Poller) step(ctx context.Context, now time.Time) time.Time {
	p.applyRequests(now)
	if p.stopped {
		return now.Add(time.Hour) // until Retry: the daemon calls it when the stops change
	}
	if p.paused {
		return pausedUntil(now)
	}
	if p.asleep {
		if now.Before(p.awakeAt) || !p.askAwake(ctx, now) {
			if p.paused {
				return pausedUntil(now)
			}
			return p.awakeAt
		}
	}
	ctx = p.readCtx(ctx, now)

	if !now.Before(p.nextRoster) && !now.Before(p.rosterUntil) {
		p.readRoster(ctx, now)
		p.mu.Lock()
		p.lastPoll = now
		p.mu.Unlock()
		if p.stopped {
			return now.Add(time.Hour)
		}
		if p.paused {
			return pausedUntil(now)
		}
		if p.asleep {
			return p.awakeAt
		}
	}
	// While the roster read fails, the provider is not answering as a whole:
	// the agents wait for it, so a provider that is down costs one call per
	// backoff, not one per agent.
	if p.rosterFails > 0 {
		return later(p.nextRoster, p.rosterUntil)
	}

	ids := make([]string, 0, len(p.bots))
	for id := range p.bots {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		b := p.bots[id]
		if now.Before(b.next) || now.Before(b.backoffUntil) {
			continue
		}
		p.fetch(ctx, b, now)
		if p.stopped {
			return now.Add(time.Hour)
		}
		if p.paused {
			return pausedUntil(now)
		}
		if p.asleep {
			return p.awakeAt
		}
	}

	next := later(p.nextRoster, p.rosterUntil)
	for _, b := range p.bots {
		if due := later(b.next, b.backoffUntil); due.Before(next) {
			next = due
		}
	}
	return next
}

func (p *Poller) applyRequests(now time.Time) {
	p.mu.Lock()
	defer p.mu.Unlock()
	for id, until := range p.viewing {
		if b := p.bots[id]; b != nil {
			b.viewingUntil = until
			b.next = now
		}
	}
	p.viewing = map[string]time.Time{}
	for id := range p.recheck {
		if b := p.bots[id]; b != nil {
			b.lastEnsure, b.next = time.Time{}, now
		}
	}
	p.recheck = nil
	for id := range p.woken {
		if b := p.bots[id]; b != nil {
			b.next = now
		}
	}
	p.woken = nil
	if p.roster {
		p.roster = false
		p.nextRoster = now
		p.awakeAt = now // asleep: ask at once, never wake
	}
	if p.intent {
		p.intent = false
		p.intentUntil = now.Add(IntentWindow)
		if p.asleep {
			p.wakeUp(now)
		}
	}
	if p.retry {
		p.retry = false
		p.resume(now, true)
	}
	if p.restart {
		p.restart = false
		if p.stopped {
			p.resume(now, false)
		}
	}
}

// readCtx marks the poller's reads as background reads, which never wake
// sleeping agents, except for a minute after a person acted.
func (p *Poller) readCtx(ctx context.Context, now time.Time) context.Context {
	if now.Before(p.intentUntil) {
		return ctx
	}
	return provider.Background(ctx)
}

// sleep stops the reads: a background read found the agents asleep. Nothing
// failed, so nothing backs off, and the health says asleep, quietly. The
// poller asks again in AsleepEvery.
func (p *Poller) sleep(ctx context.Context, now time.Time, err error) {
	if !p.asleep {
		p.opt.Logger.Info("the provider's agents are asleep; Semper leaves them so and asks again in 5 minutes", "provider", p.opt.Provider.ID(), "err", err)
	}
	p.asleep = true
	p.awakeAt = now.Add(AsleepEvery)
	p.setHealth(ctx, now, HealthAsleep, "asleep")
}

// halt stops the reads: the provider is stopped (DECISIONS 180, 181).
// Nothing is retried and nothing backs off; Retry starts again.
func (p *Poller) halt(now time.Time, err error) {
	if !p.stopped {
		p.opt.Logger.Warn("Semper stopped calling the provider and will not try another way", "provider", p.opt.Provider.ID(), "why", err)
	}
	p.stopped = true
}

// wakeUp reads again at once: the agents are up, or a person acted.
func (p *Poller) wakeUp(now time.Time) {
	p.asleep = false
	p.nextRoster = now
}

// askAwake asks a provider.Sleeper whether its agents are up, in a way that
// never wakes them; true wakes the poller up. A provider that cannot be asked
// gets one background roster read instead. A sign-in that is gone is a
// sign-out; a question that fails is asked again in AsleepEvery.
func (p *Poller) askAwake(ctx context.Context, now time.Time) bool {
	s, ok := p.opt.Provider.(provider.Sleeper)
	if !ok {
		p.wakeUp(now) // the roster read that follows is a background read
		return true
	}
	up, err := s.Awake(ctx)
	switch {
	case errors.Is(err, provider.ErrStopped):
		p.asleep = false
		p.halt(now, err)
		return false
	case errors.Is(err, provider.ErrAuthExpired):
		p.asleep = false
		p.failed(ctx, now, err, 1)
		return false
	case err != nil:
		p.opt.Logger.Info("could not ask whether the agents are up; asking again in 5 minutes", "provider", p.opt.Provider.ID(), "err", err)
		p.awakeAt = now.Add(AsleepEvery)
		return false
	case !up:
		p.awakeAt = now.Add(AsleepEvery)
		return false
	}
	p.opt.Logger.Info("the provider's agents are up", "provider", p.opt.Provider.ID())
	p.wakeUp(now)
	return true
}

// resume starts again at once, as if nothing had failed: after Retry, or
// after what is stopped changed. Retry is the person's intent and may wake
// sleeping agents.
func (p *Poller) resume(now time.Time, intent bool) {
	p.paused, p.asleep, p.stopped = false, false, false
	if intent {
		p.intentUntil = now.Add(IntentWindow)
	}
	p.nextRoster, p.rosterUntil, p.rosterFails = now, time.Time{}, 0
	for _, b := range p.bots {
		b.fails, b.backoffUntil, b.next = 0, time.Time{}, now
	}
}

// pausedUntil is when a paused poller looks again: an hour on, or sooner on
// Retry.
func pausedUntil(now time.Time) time.Time { return now.Add(time.Hour) }

func (p *Poller) readRoster(ctx context.Context, now time.Time) {
	bots, err := p.opt.Provider.ListBots(ctx)
	if errors.Is(err, provider.ErrStopped) {
		p.halt(now, err)
		return
	}
	if errors.Is(err, provider.ErrAsleep) {
		p.rosterFails, p.rosterUntil = 0, time.Time{} // an answer: no backoff left over
		p.sleep(ctx, now, err)
		return
	}
	if err != nil {
		p.rosterFails++
		p.rosterUntil = now.Add(backoff(p.rosterFails))
		p.failed(ctx, now, err, p.rosterFails)
		return
	}
	p.rosterFails, p.rosterUntil = 0, time.Time{}
	p.nextRoster = now.Add(jitter(RosterEvery, p.opt.Jitter()))
	if err := p.opt.Sink.Roster(ctx, p.opt.Provider.ID(), bots, now); err != nil {
		p.opt.Logger.Warn("could not record the roster", "err", err)
	}
	p.readVersion(ctx, now)
	for _, rb := range bots {
		b := p.bots[rb.ID]
		if b == nil {
			b = &bot{id: rb.ID, next: now, newest: rb.NewestEntryID}
			p.bots[rb.ID] = b
		} else if rb.NewestEntryID != b.newest {
			b.newest = rb.NewestEntryID
			b.next = now // something new: read it now
		}
		b.running = rb.Running
		if !rb.LastActivityAt.IsZero() {
			b.lastActivity = rb.LastActivityAt
		}
	}
	p.succeeded(ctx, now)
}

// readVersion asks a provider.Versioner its tool's version, at most every
// VersionEvery and only after a roster read worked. A failed or empty answer
// says nothing: the last version Semper saw stands.
func (p *Poller) readVersion(ctx context.Context, now time.Time) {
	v, ok := p.opt.Provider.(provider.Versioner)
	if !ok || now.Before(p.versionAt) {
		return
	}
	p.versionAt = now.Add(VersionEvery)
	version, err := v.ToolVersion(ctx)
	if err != nil {
		p.opt.Logger.Info("could not read the tool's version", "err", err)
		return
	}
	if version == "" {
		return
	}
	if err := p.opt.Sink.Version(ctx, p.opt.Provider.ID(), version, now); err != nil {
		p.opt.Logger.Warn("could not record the tool's version", "err", err)
	}
}

func (p *Poller) fetch(ctx context.Context, b *bot, now time.Time) {
	if !b.seenCursor {
		b.cursor, b.seenCursor = p.opt.Cursors[b.id], true
	}
	opt := provider.FetchOptions{PageSize: PageSize, MaxWalk: MaxWalk}
	if b.cursor.Empty() {
		opt.PageSize, opt.Since = BackfillSize, now.Add(-p.opt.Backfill)
	}
	if asks := p.opt.OpenAsks(b.id); len(asks) > 0 && !now.Before(b.lastEnsure.Add(EnsureEvery)) {
		opt.EnsureIDs = asks
		b.lastEnsure = now
	}
	page, err := p.opt.Provider.Fetch(ctx, b.id, b.cursor, opt)
	if errors.Is(err, provider.ErrStopped) {
		if opt.EnsureIDs != nil {
			b.lastEnsure = time.Time{}
		}
		p.halt(now, err)
		return
	}
	if errors.Is(err, provider.ErrAsleep) {
		if opt.EnsureIDs != nil {
			b.lastEnsure = time.Time{} // not read: re-read them once the agents are up
		}
		p.sleep(ctx, now, err)
		return
	}
	if err != nil {
		b.fails++
		b.backoffUntil = now.Add(backoff(b.fails))
		b.next = b.backoffUntil
		p.failed(ctx, now, err, b.fails)
		return
	}
	if err := p.opt.Sink.Page(ctx, p.opt.Provider.ID(), b.id, page, now); err != nil {
		p.opt.Logger.Warn("could not record a page", "bot", b.id, "err", err)
		b.next = now.Add(jitter(p.interval(b, now), p.opt.Jitter()))
		return // the cursor stays, so the same entries come back next time
	}
	b.cursor = page.Next
	b.fails, b.backoffUntil = 0, time.Time{}
	b.next = now.Add(jitter(p.interval(b, now), p.opt.Jitter()))
	p.succeeded(ctx, now)
}

// interval picks the tier for an agent. Only an agent on screen is read every
// 2 s: off screen, recent activity is warm, since nobody sees the difference
// and a notification waits a minute for others anyway.
func (p *Poller) interval(b *bot, now time.Time) time.Duration {
	switch {
	case now.Before(b.viewingUntil):
		return HotEvery
	case b.running || p.opt.OpenRun(b.id) || len(p.opt.OpenAsks(b.id)) > 0 ||
		(!b.lastActivity.IsZero() && now.Sub(b.lastActivity) < WarmWindow):
		return WarmEvery
	}
	return ColdEvery
}

func (p *Poller) failed(ctx context.Context, now time.Time, err error, inARow int) {
	if errors.Is(err, provider.ErrAuthExpired) {
		p.paused = true
		p.setHealth(ctx, now, HealthAuthExpired, "the sign-in expired")
		return
	}
	p.opt.Logger.Warn("provider call failed", "err", err, "in_a_row", inARow)
	if inARow >= FailLimit {
		reason := "the provider is not answering"
		var cert *provider.CertificateError
		switch {
		case errors.As(err, &cert):
			// A code the app turns into words (DECISIONS 109), as it does "gap".
			reason = "certificate: " + cert.Problem
		case errors.Is(err, provider.ErrRateLimited):
			reason = "the provider asked Semper to slow down"
		}
		p.setHealth(ctx, now, HealthDegraded, reason)
	}
}

func (p *Poller) succeeded(ctx context.Context, now time.Time) {
	if p.health == HealthOK || p.rosterFails > 0 {
		return
	}
	for _, b := range p.bots {
		if b.fails > 0 {
			return
		}
	}
	reason := "recovered"
	switch p.health {
	case "":
		reason = "connected" // the first read that worked: health was unknown until now
	case HealthAsleep:
		reason = "awake"
	}
	p.setHealth(ctx, now, HealthOK, reason)
}

func (p *Poller) setHealth(ctx context.Context, now time.Time, h Health, reason string) {
	if p.health == h {
		return
	}
	p.health = h
	if err := p.opt.Sink.Health(ctx, p.opt.Provider.ID(), h, reason, now); err != nil {
		p.opt.Logger.Warn("could not record the provider health", "err", err)
	}
}

// backoff is 5 s, 10 s, 20 s and so on, at most 5 min.
func backoff(fails int) time.Duration {
	d := BackoffStart
	for i := 1; i < fails && d < BackoffMax; i++ {
		d *= 2
	}
	if d > BackoffMax {
		d = BackoffMax
	}
	return d
}

// jitter spreads d by plus or minus 20%: r = 0 gives 0.8 d, r = 1 gives 1.2 d.
func jitter(d time.Duration, r float64) time.Duration {
	return time.Duration(float64(d) * (0.8 + 0.4*r))
}

func later(a, b time.Time) time.Time {
	if a.After(b) {
		return a
	}
	return b
}

// UsageCadence is the poller's numbers, for the declarations in Settings,
// Usage (DECISIONS 183).
func UsageCadence() usage.Cadence {
	return usage.Cadence{Roster: RosterEvery, Hot: HotEvery, Warm: WarmEvery, Cold: ColdEvery, Version: VersionEvery,
		Asleep: AsleepEvery, Intent: IntentWindow}
}
