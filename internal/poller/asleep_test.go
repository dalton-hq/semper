package poller

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/dalton-hq/semper/internal/provider"
)

// sleepyProvider is a fakeProvider whose agents sleep when nothing
// uses them: a background read finds them asleep, a read a person
// asked for wakes them, and Awake says whether they are up without waking
// them.
type sleepyProvider struct {
	*fakeProvider
	smu        sync.Mutex
	asleep     bool
	wakes      int
	asked      []time.Time // Awake calls
	awakeErr   error
	background []bool // per read: whether it came with provider.Background
}

func (s *sleepyProvider) read(ctx context.Context) error {
	s.smu.Lock()
	defer s.smu.Unlock()
	bg := provider.IsBackground(ctx)
	s.background = append(s.background, bg)
	if !s.asleep {
		return nil
	}
	if bg {
		return fmt.Errorf("%w: the agents are asleep", provider.ErrAsleep)
	}
	s.asleep = false
	s.wakes++
	return nil
}

func (s *sleepyProvider) ListBots(ctx context.Context) ([]provider.Bot, error) {
	if err := s.read(ctx); err != nil {
		s.fakeProvider.mu.Lock()
		s.rosters = append(s.rosters, *s.now)
		s.fakeProvider.mu.Unlock()
		return nil, err
	}
	return s.fakeProvider.ListBots(ctx)
}

func (s *sleepyProvider) Fetch(ctx context.Context, bot string, cur provider.Cursor, opt provider.FetchOptions) (provider.Page, error) {
	if err := s.read(ctx); err != nil {
		s.fakeProvider.mu.Lock()
		s.fetches = append(s.fetches, fetchCall{*s.now, bot, cur, opt})
		s.fakeProvider.mu.Unlock()
		return provider.Page{}, err
	}
	return s.fakeProvider.Fetch(ctx, bot, cur, opt)
}

func (s *sleepyProvider) Awake(context.Context) (bool, error) {
	s.smu.Lock()
	defer s.smu.Unlock()
	s.asked = append(s.asked, *s.now)
	return !s.asleep, s.awakeErr
}

func (s *sleepyProvider) sleep() {
	s.smu.Lock()
	defer s.smu.Unlock()
	s.asleep = true
}

// wakeOnItsOwn is an agent's scheduled run: the provider wakes them itself.
func (s *sleepyProvider) wakeOnItsOwn() {
	s.smu.Lock()
	defer s.smu.Unlock()
	s.asleep = false
}

func newSleepyWorld(bots ...string) (*world, *sleepyProvider) {
	w := newWorld(bots...)
	sp := &sleepyProvider{fakeProvider: w.prov}
	w.p = New(Options{
		Provider: sp,
		Sink:     w.sink,
		OpenAsks: func(bot string) []string { return w.asks[bot] },
		OpenRun:  func(bot string) bool { return w.runs[bot] },
		Jitter:   func() float64 { return 0.5 },
	})
	return w, sp
}

func lastHealth(w *world) healthEvent {
	if len(w.sink.health) == 0 {
		return healthEvent{}
	}
	return w.sink.health[len(w.sink.health)-1]
}

// asleepAfterAMinute is a world whose agents fell asleep after a minute of
// normal reads, and whose poller has noticed.
func asleepAfterAMinute(t *testing.T, bots ...string) (*world, *sleepyProvider) {
	t.Helper()
	w, sp := newSleepyWorld(bots...)
	w.runFor(time.Minute)
	sp.sleep()
	w.runFor(16 * time.Second) // the next roster read finds them asleep
	if got := lastHealth(w); got != (healthEvent{HealthAsleep, "asleep"}) {
		t.Fatalf("health = %+v, want asleep", got)
	}
	return w, sp
}

// The poller's own reads never wake sleeping agents: the first that finds
// them asleep says so, quietly, and Semper stops reading. Not degraded, no
// backoff, no warning to the person.
func TestABackgroundReadOnSleepingAgentsIsAsleepNotDegraded(t *testing.T) {
	w, sp := asleepAfterAMinute(t, "b1", "b2")
	for i, bg := range sp.background {
		if !bg {
			t.Errorf("read %d was not a background read", i)
		}
	}
	rosters, fetches := len(w.prov.rosters), len(w.prov.fetches)
	w.runFor(time.Hour)
	if n := len(w.prov.rosters) - rosters; n != 0 {
		t.Errorf("roster reads while asleep = %d, want none", n)
	}
	if n := len(w.prov.fetches) - fetches; n != 0 {
		t.Errorf("agent reads while asleep = %d, want none", n)
	}
	if sp.wakes != 0 {
		t.Errorf("wakes = %d, want none", sp.wakes)
	}
	for _, h := range w.sink.health {
		if h.health == HealthDegraded {
			t.Errorf("health = %+v: sleeping agents are not degraded", w.sink.health)
		}
	}
}

// While they sleep, Semper asks whether they are up every 5 minutes, through
// a call that never wakes them.
func TestWhileAsleepSemperAsksEveryFiveMinutes(t *testing.T) {
	w, sp := asleepAfterAMinute(t, "b1")
	fell := w.prov.rosters[len(w.prov.rosters)-1] // the read that found them asleep
	w.runFor(time.Hour)
	near(t, "questions in an hour", len(sp.asked), 12, 1)
	for i, at := range sp.asked {
		if want := fell.Add(time.Duration(i+1) * AsleepEvery); at.Sub(want) > time.Second || want.Sub(at) > time.Second {
			t.Errorf("question %d at %v, want about %v", i, at.Sub(t0), want.Sub(t0))
		}
	}
	if sp.wakes != 0 {
		t.Errorf("wakes = %d, want none", sp.wakes)
	}
}

// An agent's run wakes them on the provider's side; the next question sees it
// and the normal cadence comes back, roster every 15 s.
func TestTheSlowCheckResumesTheNormalCadence(t *testing.T) {
	w, sp := asleepAfterAMinute(t, "b1")
	w.runFor(time.Minute)
	sp.wakeOnItsOwn()
	w.runFor(AsleepEvery)
	if got := lastHealth(w); got != (healthEvent{HealthOK, "awake"}) {
		t.Fatalf("health = %+v, want ok, awake", got)
	}
	rosters := len(w.prov.rosters)
	w.runFor(time.Hour)
	near(t, "roster reads in the hour after", len(w.prov.rosters)-rosters, 240, 2)
	if sp.wakes != 0 {
		t.Errorf("wakes = %d, want none: the provider woke them, not Semper", sp.wakes)
	}
}

// What a person does wakes them, once: opening an agent, sending, answering,
// Retry.
func TestAPersonsIntentWakesThemOnce(t *testing.T) {
	for _, tt := range []struct {
		name string
		act  func(w *world)
	}{
		{"intent", func(w *world) { w.p.Intent(w.now) }},
		{"retry", func(w *world) { w.p.Retry(w.now) }},
		{"an answer landing", func(w *world) { w.p.Recheck("b1", w.now) }},
	} {
		t.Run(tt.name, func(t *testing.T) {
			w, sp := asleepAfterAMinute(t, "b1")
			w.runFor(time.Minute)
			tt.act(w)
			w.runFor(time.Second)
			if sp.wakes != 1 {
				t.Fatalf("wakes = %d, want 1", sp.wakes)
			}
			if got := lastHealth(w); got.health != HealthOK {
				t.Errorf("health = %+v, want ok", got)
			}
			if n := len(sp.asked); n != 0 {
				t.Errorf("questions = %d, want none: the person's read woke them", n)
			}
		})
	}
}

// The person's intent lasts a minute. After that, reads are background again,
// and agents that fall asleep later stay asleep.
func TestTheIntentLastsAMinute(t *testing.T) {
	w, sp := asleepAfterAMinute(t, "b1")
	w.p.Intent(w.now)
	w.runFor(IntentWindow + 15*time.Second)
	sp.smu.Lock()
	n := len(sp.background)
	last := sp.background[n-1]
	sp.smu.Unlock()
	if !last {
		t.Errorf("the read a minute after the intent was not a background read")
	}
	sp.sleep()
	w.runFor(time.Minute)
	if sp.wakes != 1 {
		t.Errorf("wakes = %d, want only the one the person asked for", sp.wakes)
	}
	if got := lastHealth(w); got.health != HealthAsleep {
		t.Errorf("health = %+v, want asleep again", got)
	}
}

// An agent left open on screen is not intent: the screen's heartbeat keeps it
// on screen, but sleeping agents stay asleep. Opening it is the intent; the
// API says which is which (SetViewing with opened).
func TestAnAgentOnScreenDoesNotKeepThemAwake(t *testing.T) {
	w, sp := asleepAfterAMinute(t, "b1")
	for range 30 { // ten minutes of the screen's heartbeat, every 20 s
		w.p.SetViewing([]string{"b1"}, w.now)
		w.runFor(20 * time.Second)
	}
	if sp.wakes != 0 {
		t.Errorf("wakes = %d, want none", sp.wakes)
	}
	if got := lastHealth(w); got.health != HealthAsleep {
		t.Errorf("health = %+v, want asleep", got)
	}
}

// An agent read that finds them asleep counts the same as the roster's: no
// failure, no backoff for that agent once they are up.
func TestAnAgentReadThatFindsThemAsleep(t *testing.T) {
	w, sp := newSleepyWorld("b1")
	w.runFor(time.Second)
	w.p.SetViewing([]string{"b1"}, w.now) // on screen: read every 2 s
	w.runFor(time.Second)
	sp.sleep()
	w.runFor(3 * time.Second) // the agent's read comes before the next roster read
	if got := lastHealth(w); got != (healthEvent{HealthAsleep, "asleep"}) {
		t.Fatalf("health = %+v, want asleep", got)
	}
	if b := w.p.bots["b1"]; b.fails != 0 || !b.backoffUntil.IsZero() {
		t.Errorf("agent fails = %d, backoff until %v: sleeping is not a failure", b.fails, b.backoffUntil)
	}
	fetches := len(w.prov.fetchesOf("b1"))
	sp.wakeOnItsOwn()
	w.runFor(AsleepEvery)
	if len(w.prov.fetchesOf("b1")) == fetches {
		t.Errorf("the agent was not read again once they were up")
	}
}

// A routine action asks at once whether they are up, instead of in five
// minutes: a run wakes them. It never wakes it.
func TestRefreshRosterAsksAtOnceWhileAsleep(t *testing.T) {
	w, sp := asleepAfterAMinute(t, "b1")
	w.runFor(time.Minute)
	w.p.RefreshRoster()
	w.runFor(time.Second)
	if len(sp.asked) != 1 {
		t.Fatalf("questions = %d, want 1 at once", len(sp.asked))
	}
	if sp.wakes != 0 {
		t.Errorf("wakes = %d, want none", sp.wakes)
	}
}

// A sign-in that is gone while they sleep is a sign-out, as anywhere else.
func TestASignInLostWhileAsleepIsASignOut(t *testing.T) {
	w, sp := asleepAfterAMinute(t, "b1")
	sp.awakeErr = fmt.Errorf("%w: refused", provider.ErrAuthExpired)
	w.runFor(AsleepEvery)
	if got := lastHealth(w); got.health != HealthAuthExpired {
		t.Fatalf("health = %+v, want the sign-in expired", got)
	}
}

// A question that fails is asked again later; the agents still sleep.
func TestAQuestionThatFailsIsAskedAgainLater(t *testing.T) {
	w, sp := asleepAfterAMinute(t, "b1")
	sp.awakeErr = fmt.Errorf("%w: HTTP 503", provider.ErrUnavailable)
	w.runFor(AsleepEvery + time.Second)
	sp.awakeErr = nil
	sp.wakeOnItsOwn()
	w.runFor(AsleepEvery)
	if got := lastHealth(w); got.health != HealthOK {
		t.Fatalf("health = %+v, want ok once the question worked", got)
	}
	if len(sp.asked) != 2 {
		t.Errorf("questions = %d, want 2", len(sp.asked))
	}
}

// A provider that can be asleep but cannot be asked is checked with one
// background roster read every 5 minutes.
func TestAProviderThatCannotBeAskedIsCheckedWithABackgroundRead(t *testing.T) {
	w := newWorld("b1")
	w.runFor(time.Minute)
	w.prov.rosterErr = fmt.Errorf("%w: asleep", provider.ErrAsleep)
	w.runFor(16 * time.Second)
	if got := lastHealth(w); got.health != HealthAsleep {
		t.Fatalf("health = %+v, want asleep", got)
	}
	rosters := len(w.prov.rosters)
	w.runFor(time.Hour)
	near(t, "roster reads in an hour asleep", len(w.prov.rosters)-rosters, 12, 1)
	w.prov.rosterErr = nil
	w.runFor(AsleepEvery)
	if got := lastHealth(w); got != (healthEvent{HealthOK, "awake"}) {
		t.Errorf("health = %+v, want ok, awake", got)
	}
}

// writingProvider hands on the entries an agent wrote after the cursor, so a
// test can write some while the agents sleep.
type writingProvider struct {
	*sleepyProvider
	entries []provider.RawEntry
}

func (p *writingProvider) write(ids ...string) {
	for _, id := range ids {
		seq := int64(len(p.entries) + 1)
		p.entries = append(p.entries, provider.RawEntry{BotID: "b1", EntryID: id, Seq: &seq, JSON: []byte(`{}`)})
		p.bots[0].NewestEntryID = id
	}
}

func (p *writingProvider) Fetch(ctx context.Context, bot string, cur provider.Cursor, opt provider.FetchOptions) (provider.Page, error) {
	if _, err := p.sleepyProvider.Fetch(ctx, bot, cur, opt); err != nil {
		return provider.Page{}, err
	}
	page := provider.Page{Next: cur}
	for _, e := range p.entries {
		if cur.LastSeq == nil || *e.Seq > *cur.LastSeq {
			page.Entries = append(page.Entries, e)
			page.Next = provider.Cursor{LastEntryID: e.EntryID, LastSeq: e.Seq}
		}
	}
	return page, nil
}

// entryIDs are the entries the poller handed on, in order.
func entryIDs(w *world) []string {
	var out []string
	for _, p := range w.sink.pages {
		for _, e := range p.Entries {
			out = append(out, e.EntryID)
		}
	}
	return out
}

// What an agent did while Semper could not read it is read once it is up,
// never dropped. What was written while they slept, or in a
// short wake between two of Semper's checks, stays unread while they sleep
// and is all handed on when they wake, however they wake. Asleep is "not read
// since", never "nothing happened".
func TestWhatHappenedWhileAsleepIsReadOnWaking(t *testing.T) {
	for _, tt := range []struct {
		name string
		wake func(w *world, p *writingProvider)
	}{
		{"an agent's run wakes them", func(w *world, p *writingProvider) { p.wakeOnItsOwn(); w.runFor(AsleepEvery) }},
		{"the person opens an agent", func(w *world, _ *writingProvider) { w.p.Intent(w.now); w.runFor(time.Second) }},
	} {
		t.Run(tt.name, func(t *testing.T) {
			w, sp := newSleepyWorld("b1")
			wp := &writingProvider{sleepyProvider: sp}
			w.p = New(Options{Provider: wp, Sink: w.sink, Jitter: func() float64 { return 0.5 }})
			wp.write("e1")
			w.runFor(time.Minute)
			if got := entryIDs(w); len(got) != 1 {
				t.Fatalf("read %v before they slept, want e1", got)
			}
			sp.sleep()
			w.runFor(time.Minute)
			if got := lastHealth(w); got.health != HealthAsleep {
				t.Fatalf("health = %+v, want asleep", got)
			}
			// A run that came and went between two checks: a prompt, an
			// answer, and an ask still open.
			wp.write("prompt", "answer", "ask")
			w.runFor(time.Hour)
			if got := entryIDs(w); len(got) != 1 {
				t.Fatalf("read %v while they slept, want nothing new: Semper never wakes them for itself", got)
			}
			tt.wake(w, wp)
			w.runFor(time.Minute)
			if got := strings.Join(entryIDs(w), " "); got != "e1 prompt answer ask" {
				t.Errorf("read %q after waking, want everything they wrote, once", got)
			}
		})
	}
}
