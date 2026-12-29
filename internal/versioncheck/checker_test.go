package versioncheck

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// clock is a wall clock the test moves.
type clock struct {
	mu  sync.Mutex
	now time.Time
}

func (c *clock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *clock) Add(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
}

// fetches counts the GETs a checker makes and answers each from answer.
type fetches struct {
	n      atomic.Int32
	done   chan struct{}
	mu     sync.Mutex
	answer func(n int) (Release, error)
}

func newFetches(answer func(n int) (Release, error)) *fetches {
	return &fetches{done: make(chan struct{}, 100), answer: answer}
}

func (f *fetches) Fetch(context.Context) (Release, error) {
	n := int(f.n.Add(1))
	f.mu.Lock()
	rel, err := f.answer(n)
	f.mu.Unlock()
	f.done <- struct{}{}
	return rel, err
}

// wait waits for the next GET.
func (f *fetches) wait(t *testing.T) {
	t.Helper()
	select {
	case <-f.done:
	case <-time.After(5 * time.Second):
		t.Fatalf("no check after 5 s (%d so far)", f.n.Load())
	}
}

// none waits a while and fails on any GET.
func (f *fetches) none(t *testing.T) {
	t.Helper()
	select {
	case <-f.done:
		t.Fatalf("an unexpected check (%d so far)", f.n.Load())
	case <-time.After(60 * time.Millisecond):
	}
}

var v011 = Release{Tag: "v0.1.1", Version: "0.1.1", Name: "Semper 0.1.1", PublishedAt: time.Date(2026, 12, 14, 9, 0, 0, 0, time.UTC)}

func always(rel Release, err error) func(int) (Release, error) {
	return func(int) (Release, error) { return rel, err }
}

type records struct {
	mu   sync.Mutex
	recs []slog.Record
}

func (r *records) Enabled(context.Context, slog.Level) bool { return true }
func (r *records) Handle(_ context.Context, rec slog.Record) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.recs = append(r.recs, rec)
	return nil
}
func (r *records) WithAttrs([]slog.Attr) slog.Handler { return r }
func (r *records) WithGroup(string) slog.Handler      { return r }
func (r *records) at(level slog.Level) []slog.Record {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []slog.Record
	for _, rec := range r.recs {
		if rec.Level == level {
			out = append(out, rec)
		}
	}
	return out
}

func start(t *testing.T, o Options) *Checker {
	t.Helper()
	if o.FirstDelay == 0 {
		o.FirstDelay = time.Millisecond
	}
	if o.Tick == 0 {
		o.Tick = time.Millisecond
	}
	c := New(o)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); c.Run(ctx) }()
	t.Cleanup(func() { cancel(); <-done })
	return c
}

func TestCheckerSaysANewerRelease(t *testing.T) {
	clk := &clock{now: time.Date(2026, 12, 15, 8, 0, 0, 0, time.UTC)}
	f := newFetches(always(v011, nil))
	c := start(t, Options{Running: "0.1.0", Enabled: true, Fetch: f.Fetch, Now: clk.Now})
	f.wait(t)
	s := waitStatus(t, c, func(s Status) bool { return s.Newer != nil })
	if *s.Newer != v011 || !s.CheckedAt.Equal(clk.Now()) || s.Version != "0.1.0" || !s.Release || !s.Enabled || s.WhyNot != "" {
		t.Errorf("Status = %+v", s)
	}
}

func TestCheckerSaysNothingWhenCurrent(t *testing.T) {
	clk := &clock{now: time.Date(2026, 12, 15, 8, 0, 0, 0, time.UTC)}
	f := newFetches(always(v011, nil))
	c := start(t, Options{Running: "v0.1.1", Enabled: true, Fetch: f.Fetch, Now: clk.Now})
	f.wait(t)
	s := waitStatus(t, c, func(s Status) bool { return !s.CheckedAt.IsZero() })
	if s.Newer != nil || s.Version != "0.1.1" {
		t.Errorf("Status = %+v, want no newer release", s)
	}
}

func TestCheckerAsksAtMostOnceADay(t *testing.T) {
	clk := &clock{now: time.Date(2026, 12, 15, 8, 0, 0, 0, time.UTC)}
	f := newFetches(always(v011, nil))
	start(t, Options{Running: "0.1.0", Enabled: true, Fetch: f.Fetch, Now: clk.Now})
	f.wait(t) // shortly after start
	f.none(t) // the ticks that follow ask nothing
	clk.Add(23 * time.Hour)
	f.none(t)
	clk.Add(time.Hour)
	f.wait(t) // a day after the last
	f.none(t)
	if n := f.n.Load(); n != 2 {
		t.Errorf("%d checks, want 2", n)
	}
}

func TestCheckerWaitsShortlyAfterStart(t *testing.T) {
	f := newFetches(always(v011, nil))
	start(t, Options{Running: "0.1.0", Enabled: true, Fetch: f.Fetch, FirstDelay: time.Hour, Now: time.Now})
	f.none(t)
}

func TestCheckerNeverAsksForADevBuild(t *testing.T) {
	for _, running := range []string{"", "dev", "0.0.0-412-g62e436d", "0.1.0-3-g62e436d-dirty"} {
		t.Run(running, func(t *testing.T) {
			f := newFetches(always(v011, nil))
			c := start(t, Options{Running: running, Enabled: true, Fetch: f.Fetch, Now: time.Now})
			f.none(t)
			if _, err := c.SetEnabled(true); err != nil {
				t.Fatal(err)
			}
			f.none(t)
			s := c.Status()
			if s.Release || s.Newer != nil || s.WhyNot != WhyNotDev {
				t.Errorf("Status = %+v", s)
			}
		})
	}
}

func TestCheckerNeverAsksInTheDemo(t *testing.T) {
	f := newFetches(always(v011, nil))
	c := start(t, Options{Running: "0.1.0", Enabled: true, Fetch: f.Fetch, NoCheck: "The demo does not check for new versions.", Now: time.Now})
	f.none(t)
	if s := c.Status(); s.WhyNot != "The demo does not check for new versions." || s.Newer != nil {
		t.Errorf("Status = %+v", s)
	}
	// No fetch at all is the same.
	c2 := start(t, Options{Running: "0.1.0", Enabled: true, Now: time.Now})
	if s := c2.Status(); s.WhyNot == "" {
		t.Errorf("a checker that cannot fetch says nothing about why: %+v", s)
	}
}

func TestCheckerSwitch(t *testing.T) {
	clk := &clock{now: time.Date(2026, 12, 15, 8, 0, 0, 0, time.UTC)}
	f := newFetches(always(v011, nil))
	var saved []bool
	var mu sync.Mutex
	save := func(on bool) error {
		mu.Lock()
		defer mu.Unlock()
		saved = append(saved, on)
		return nil
	}
	c := start(t, Options{Running: "0.1.0", Enabled: false, Fetch: f.Fetch, Save: save, Now: clk.Now})

	// Off: no request at all, however long it runs.
	f.none(t)
	clk.Add(72 * time.Hour)
	f.none(t)
	if s := c.Status(); s.Enabled || s.Newer != nil {
		t.Fatalf("Status = %+v, want off", s)
	}

	// On: it asks at once, then once a day.
	s, err := c.SetEnabled(true)
	if err != nil || !s.Enabled {
		t.Fatalf("SetEnabled(true) = %+v, %v", s, err)
	}
	f.wait(t)
	waitStatus(t, c, func(s Status) bool { return s.Newer != nil })

	// Off again: what it knew is not shown, and nothing more is asked.
	s, err = c.SetEnabled(false)
	if err != nil || s.Enabled || s.Newer != nil || !s.CheckedAt.IsZero() {
		t.Fatalf("SetEnabled(false) = %+v, %v", s, err)
	}
	clk.Add(48 * time.Hour)
	f.none(t)

	// On again: it asks, a day having passed.
	if _, err := c.SetEnabled(true); err != nil {
		t.Fatal(err)
	}
	f.wait(t)
	mu.Lock()
	defer mu.Unlock()
	if len(saved) != 3 || !saved[0] || saved[1] || !saved[2] {
		t.Errorf("saved = %v, want [true false true]", saved)
	}
}

func TestCheckerSwitchOnTwiceInADayAsksOnce(t *testing.T) {
	clk := &clock{now: time.Date(2026, 12, 15, 8, 0, 0, 0, time.UTC)}
	f := newFetches(always(v011, nil))
	c := start(t, Options{Running: "0.1.0", Enabled: true, Fetch: f.Fetch, Now: clk.Now})
	f.wait(t)
	for _, on := range []bool{false, true, false, true} {
		if _, err := c.SetEnabled(on); err != nil {
			t.Fatal(err)
		}
	}
	f.none(t)
	s := waitStatus(t, c, func(s Status) bool { return s.Newer != nil })
	if s.Newer == nil {
		t.Errorf("Status = %+v, want what it knew back", s)
	}
}

func TestCheckerSwitchNotSaved(t *testing.T) {
	f := newFetches(always(v011, nil))
	c := start(t, Options{Running: "0.1.0", Enabled: true, Fetch: f.Fetch, FirstDelay: time.Hour, Now: time.Now,
		Save: func(bool) error { return errors.New("disk full") }})
	if _, err := c.SetEnabled(false); err == nil {
		t.Fatal("SetEnabled answered nil, want the save's error")
	}
	if !c.Status().Enabled {
		t.Error("the switch moved although it was not saved")
	}
}

func TestCheckerFailsQuietly(t *testing.T) {
	clk := &clock{now: time.Date(2026, 12, 15, 8, 0, 0, 0, time.UTC)}
	answers := []error{ErrNoRelease, ErrNoRelease, ErrRateLimited, nil, errors.New("dial tcp: no route to host")}
	f := newFetches(func(n int) (Release, error) {
		if err := answers[n-1]; err != nil {
			return Release{}, err
		}
		return v011, nil
	})
	logs := &records{}
	c := start(t, Options{Running: "0.1.0", Enabled: true, Fetch: f.Fetch, Now: clk.Now, Logger: slog.New(logs)})
	for i := range answers {
		f.wait(t)
		if i < 3 {
			// No news: nothing to show, nothing in the UI's words, and checked stays unset.
			if s := waitStatus(t, c, func(Status) bool { return true }); s.Newer != nil || !s.CheckedAt.IsZero() {
				t.Errorf("after %v: Status = %+v", answers[i], s)
			}
		}
		if i == 3 {
			waitStatus(t, c, func(s Status) bool { return s.Newer != nil })
		}
		if i < len(answers)-1 {
			clk.Add(24 * time.Hour)
		}
	}
	// A failure after an answer keeps what Semper knew.
	f.none(t)
	if s := c.Status(); s.Newer == nil || *s.Newer != v011 {
		t.Errorf("Status after a failure = %+v, want 0.1.1 still", s)
	}
	// Each reason once, at debug: two 404s in a row are one line.
	debug := logs.at(slog.LevelDebug)
	if len(debug) != 3 {
		var msgs []string
		for _, r := range debug {
			msgs = append(msgs, r.Message)
		}
		t.Errorf("%d debug lines (%q), want 3: 404, rate limit, network", len(debug), msgs)
	}
	if n := len(logs.at(slog.LevelWarn)) + len(logs.at(slog.LevelError)); n != 0 {
		t.Errorf("%d warnings or errors, want none", n)
	}
}

// waitStatus waits until ok holds, after the check that just ran is kept.
func waitStatus(t *testing.T, c *Checker, ok func(Status) bool) Status {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		c.mu.Lock()
		busy := c.busy
		c.mu.Unlock()
		s := c.Status()
		if !busy && ok(s) {
			return s
		}
		if time.Now().After(deadline) {
			t.Fatalf("Status = %+v after 5 s", s)
		}
		time.Sleep(time.Millisecond)
	}
}

func TestCheckNowAsksAtOnce(t *testing.T) {
	clk := &clock{now: time.Date(2026, 12, 15, 8, 0, 0, 0, time.UTC)}
	f := newFetches(func(n int) (Release, error) {
		if n == 1 {
			return Release{Tag: "v0.1.0", Version: "0.1.0"}, nil
		}
		return v011, nil
	})
	c := start(t, Options{Running: "0.1.0", Enabled: true, Fetch: f.Fetch, Now: clk.Now})
	f.wait(t)
	waitStatus(t, c, func(s Status) bool { return !s.CheckedAt.IsZero() })

	// A check from the last minute stands: a second press asks nothing.
	if s, err := c.CheckNow(context.Background()); err != nil || s.Newer != nil {
		t.Fatalf("CheckNow right after a check = %+v, %v", s, err)
	}
	f.none(t)

	// Later the same day, the daily check is not due, and the person's is.
	clk.Add(2 * time.Hour)
	s, err := c.CheckNow(context.Background())
	if err != nil || s.Newer == nil || *s.Newer != v011 || !s.CheckedAt.Equal(clk.Now()) {
		t.Fatalf("CheckNow = %+v, %v, want 0.1.1", s, err)
	}
	f.wait(t)
	// It counts as the day's check.
	clk.Add(23 * time.Hour)
	f.none(t)
}

func TestCheckNowSaysWhatWentWrong(t *testing.T) {
	clk := &clock{now: time.Date(2026, 12, 15, 8, 0, 0, 0, time.UTC)}
	f := newFetches(func(n int) (Release, error) {
		if n == 2 {
			return Release{}, ErrRateLimited
		}
		return v011, nil
	})
	c := start(t, Options{Running: "0.1.0", Enabled: true, Fetch: f.Fetch, Now: clk.Now})
	f.wait(t)
	waitStatus(t, c, func(s Status) bool { return s.Newer != nil })
	clk.Add(time.Hour)
	s, err := c.CheckNow(context.Background())
	if !errors.Is(err, ErrRateLimited) {
		t.Errorf("err = %v, want the rate limit", err)
	}
	if s.Newer == nil {
		t.Errorf("Status = %+v: what was known stands", s)
	}
	// A failed check does not hold back the next press.
	if _, err := c.CheckNow(context.Background()); err != nil {
		t.Errorf("the next press = %v", err)
	}
}

func TestCheckNowKeepsTheSwitch(t *testing.T) {
	for _, tt := range []struct {
		name string
		o    Options
	}{
		{"off", Options{Running: "0.1.0"}},
		{"a development build", Options{Running: "0.0.0-239-gabc1234", Enabled: true}},
		{"the demo", Options{Running: "0.1.0", Enabled: true, NoCheck: "The demo does not check."}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			f := newFetches(always(v011, nil))
			tt.o.Fetch = f.Fetch
			s, err := New(tt.o).CheckNow(context.Background())
			if err != nil || s.Newer != nil {
				t.Errorf("CheckNow = %+v, %v, want nothing", s, err)
			}
			if n := f.n.Load(); n != 0 {
				t.Errorf("asked GitHub %d times", n)
			}
		})
	}
}
