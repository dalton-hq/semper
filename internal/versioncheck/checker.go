package versioncheck

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"sync"
	"time"
)

// How often the checker asks.
const (
	// DefaultFirstDelay is how long after start the first check waits, so it
	// never slows the start.
	DefaultFirstDelay = 30 * time.Second
	// DefaultEvery is the least time between two checks, by the wall clock.
	DefaultEvery = 24 * time.Hour
	// DefaultTick is how often the checker looks at the wall clock. A laptop
	// that slept still checks within the hour once a day has passed, which a
	// 24 h timer would not: timers stop while the computer sleeps.
	DefaultTick = time.Hour
	// againAfter is how long an answer stands when a person asks for a check
	// (CheckNow): pressing twice sends one request.
	againAfter = time.Minute
)

// WhyNotDev is what a development build says instead of checking.
const WhyNotDev = "A development build does not check for new versions."

// whyNotOffline is what a checker with nothing to fetch with says.
const whyNotOffline = "This Semper does not check for new versions."

// Options configures a Checker.
type Options struct {
	// Running is the running version, as linked into the binary
	// (internal/cli.version): "0.1.0", "v0.1.0", "" or a git describe version.
	Running string
	// Enabled is the switch as config.toml has it: on unless turned off.
	Enabled bool
	// Fetch asks GitHub once (Client.Latest). nil: the checker never asks.
	Fetch func(ctx context.Context) (Release, error)
	// Save keeps the switch (config.toml). nil keeps it in memory only.
	Save func(enabled bool) error
	// NoCheck, when set, is why this Semper never checks, in one sentence
	// (the demo).
	NoCheck string
	// UpdateCommand is the one line that updates this Semper, by how it got
	// here (internal/install, DECISIONS 377). Empty when there is none.
	UpdateCommand string
	Now           func() time.Time
	Logger        *slog.Logger

	FirstDelay, Every, Tick time.Duration
}

// Status is what the checker knows, for Settings, the sidebar and doctor.
type Status struct {
	Version string // the running version as shown: "0.1.0", or "dev"
	Release bool   // a release build: only these check
	Enabled bool   // the switch
	// WhyNot is why this Semper never checks: a development build, or the
	// demo. Empty when it does.
	WhyNot string
	// Newer is the newest release when it is newer than this one. Nil when it
	// is not, when the switch is off, or before an answer.
	Newer *Release
	// CheckedAt is when GitHub last answered with a release. Zero before
	// that, and while the switch is off.
	CheckedAt time.Time
	// UpdateCommand is Options.UpdateCommand.
	UpdateCommand string
}

// Checker asks GitHub for the newest release shortly after start and then at
// most once a day, while its switch is on. It keeps what it learned in memory
// and never writes to the store. Every failure is "no news", logged once at
// debug level.
type Checker struct {
	o       Options
	release bool
	whyNot  string
	wake    chan struct{}

	asking sync.Mutex // held while a GET is on its way: one at a time

	mu        sync.Mutex
	enabled   bool
	newer     *Release
	checkedAt time.Time
	tried     time.Time // the last GET, by the wall clock
	busy      bool      // a GET is on its way
	logged    string    // the last failure logged, so each is logged once
	watch     func(off map[string]string)
}

// WatchProvidersOff sets what hears, after each answer from GitHub, which
// providers the latest release turns off (DECISIONS 181): the daemon. Call
// it before Run. A check that fails says nothing, so what was heard last
// stands.
func (c *Checker) WatchProvidersOff(f func(off map[string]string)) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.watch = f
}

// RemoteSwitchApplies reports whether the remote off switch can reach this
// Semper: only while it checks. A development build, the demo and a Semper
// whose check is off never hear it (DECISIONS 181).
func (c *Checker) RemoteSwitchApplies() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.enabled && c.whyNot == ""
}

// New returns a checker. Run starts it.
func New(o Options) *Checker {
	if o.Now == nil {
		o.Now = time.Now
	}
	if o.Logger == nil {
		o.Logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	if o.FirstDelay <= 0 {
		o.FirstDelay = DefaultFirstDelay
	}
	if o.Every <= 0 {
		o.Every = DefaultEvery
	}
	if o.Tick <= 0 {
		o.Tick = DefaultTick
	}
	c := &Checker{o: o, release: IsRelease(o.Running), enabled: o.Enabled, wake: make(chan struct{}, 1)}
	switch {
	case !c.release:
		c.whyNot = WhyNotDev
	case o.NoCheck != "":
		c.whyNot = o.NoCheck
	case o.Fetch == nil:
		c.whyNot = whyNotOffline
	}
	return c
}

// Status is what the checker knows now.
func (c *Checker) Status() Status {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.statusLocked()
}

func (c *Checker) statusLocked() Status {
	s := Status{Version: Shown(c.o.Running), Release: c.release, Enabled: c.enabled, WhyNot: c.whyNot, UpdateCommand: c.o.UpdateCommand}
	if c.enabled && c.whyNot == "" {
		s.CheckedAt = c.checkedAt
		if c.newer != nil {
			r := *c.newer
			s.Newer = &r
		}
	}
	return s
}

// SetEnabled turns the check on or off and keeps the choice. Off sends
// nothing from then on. On asks at once, unless it asked in the last day.
func (c *Checker) SetEnabled(on bool) (Status, error) {
	if c.o.Save != nil {
		if err := c.o.Save(on); err != nil {
			return c.Status(), fmt.Errorf("keep the setting: %w", err)
		}
	}
	c.mu.Lock()
	c.enabled = on
	s := c.statusLocked()
	c.mu.Unlock()
	if on {
		select {
		case c.wake <- struct{}{}:
		default:
		}
	}
	return s, nil
}

// Run checks until ctx ends. A checker that never checks returns at once.
func (c *Checker) Run(ctx context.Context) {
	if c.whyNot != "" {
		return
	}
	first := time.NewTimer(c.o.FirstDelay)
	defer first.Stop()
	select {
	case <-ctx.Done():
		return
	case <-first.C:
	}
	tick := time.NewTicker(c.o.Tick)
	defer tick.Stop()
	for {
		c.checkIfDue(ctx)
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		case <-c.wake:
		}
	}
}

// now is the wall clock, without Go's monotonic reading, which stops while
// the computer sleeps.
func (c *Checker) now() time.Time { return c.o.Now().Round(0) }

func (c *Checker) checkIfDue(ctx context.Context) {
	c.asking.Lock()
	defer c.asking.Unlock()
	c.mu.Lock()
	now := c.now()
	due := c.tried.IsZero() || now.Sub(c.tried) >= c.o.Every || now.Before(c.tried)
	due = due && c.enabled
	c.mu.Unlock()
	if due {
		_ = c.ask(ctx) // "no news": logged once, and shown nowhere
	}
}

// CheckNow asks GitHub at once, because a person pressed Check now (DECISIONS
// 406), and says what it learned. An answer from the last minute stands. It
// asks nothing while the switch is off, or when this Semper never checks. A
// failure is returned, and what was known before it stands.
func (c *Checker) CheckNow(ctx context.Context) (Status, error) {
	if c.whyNot != "" {
		return c.Status(), nil
	}
	c.asking.Lock()
	defer c.asking.Unlock()
	c.mu.Lock()
	since := c.now().Sub(c.checkedAt)
	stands := !c.checkedAt.IsZero() && since >= 0 && since < againAfter
	enabled := c.enabled
	c.mu.Unlock()
	if !enabled || stands {
		return c.Status(), nil
	}
	err := c.ask(ctx)
	return c.Status(), err
}

// ask makes the one GET and keeps what it says. The caller holds asking.
func (c *Checker) ask(ctx context.Context) error {
	c.mu.Lock()
	c.tried, c.busy = c.now(), true
	c.mu.Unlock()

	rel, err := c.o.Fetch(ctx)
	if err == nil {
		defer c.heard(rel.ProvidersOff())
	}

	c.mu.Lock()
	defer c.mu.Unlock()
	c.busy = false
	if err != nil {
		if ctx.Err() != nil {
			return err // Semper is stopping, or the page is gone
		}
		if why := reason(err); why != c.logged {
			c.logged = why
			c.o.Logger.Debug("no news about a newer Semper", "reason", why, "err", err)
		}
		return err
	}
	c.logged = ""
	c.checkedAt = c.now()
	if Newer(c.o.Running, rel.Tag) {
		if c.newer == nil || *c.newer != rel {
			c.o.Logger.Info("a newer Semper is out", "version", rel.Version, "running", Shown(c.o.Running), "page", ReleasePage)
		}
		c.newer = &rel
		return nil
	}
	c.newer = nil
	return nil
}

// heard tells the watcher what the latest release turns off, outside the lock.
func (c *Checker) heard(off map[string]string) {
	c.mu.Lock()
	watch := c.watch
	c.mu.Unlock()
	if watch != nil {
		watch(off)
	}
}

// reason names a failure, so the same one is logged once.
func reason(err error) string {
	var se *StatusError
	switch {
	case errors.Is(err, ErrNoRelease):
		return "no published release"
	case errors.Is(err, ErrRateLimited):
		return "rate limited"
	case errors.Is(err, ErrRedirect):
		return "redirect"
	case errors.Is(err, ErrBadAnswer):
		return "bad answer"
	case errors.Is(err, ErrNotAllowed):
		return "not allowed"
	case errors.As(err, &se):
		return fmt.Sprintf("HTTP %d", se.Status)
	}
	return "network"
}
