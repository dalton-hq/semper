package poller

import (
	"context"
	"errors"
	"fmt"
	"net"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/dalton-hq/semper/internal/provider"
)

var t0 = time.Date(2026, 11, 13, 9, 0, 0, 0, time.UTC)

type fetchCall struct {
	at  time.Time
	bot string
	cur provider.Cursor
	opt provider.FetchOptions
}

// fakeProvider answers from a script and records every call.
type fakeProvider struct {
	mu        sync.Mutex
	now       *time.Time
	bots      []provider.Bot
	rosterErr error
	fetchErr  map[string]error // bot → error to return
	rosters   []time.Time
	fetches   []fetchCall
	nextSeq   int64
}

func (f *fakeProvider) ID() provider.ID { return "fake" }
func (f *fakeProvider) Capabilities() provider.Capabilities {
	return provider.Capabilities{LiveStatus: true}
}
func (f *fakeProvider) Connect(context.Context) error { return nil }
func (f *fakeProvider) Send(context.Context, provider.SendRequest) (provider.Delivery, error) {
	return 0, provider.ErrNotImplemented
}
func (f *fakeProvider) SendStatus(context.Context, string, string) (provider.Delivery, error) {
	return 0, provider.ErrNotImplemented
}
func (f *fakeProvider) ListBots(context.Context) ([]provider.Bot, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.rosters = append(f.rosters, *f.now)
	if f.rosterErr != nil {
		return nil, f.rosterErr
	}
	return append([]provider.Bot(nil), f.bots...), nil
}

func (f *fakeProvider) Fetch(_ context.Context, bot string, cur provider.Cursor, opt provider.FetchOptions) (provider.Page, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.fetches = append(f.fetches, fetchCall{*f.now, bot, cur, opt})
	if err := f.fetchErr[bot]; err != nil {
		return provider.Page{}, err
	}
	f.nextSeq++
	seq := f.nextSeq
	return provider.Page{Next: provider.Cursor{LastEntryID: "e", LastSeq: &seq}}, nil
}

func (f *fakeProvider) fetchesOf(bot string) []fetchCall {
	var out []fetchCall
	for _, c := range f.fetches {
		if c.bot == bot {
			out = append(out, c)
		}
	}
	return out
}

type healthEvent struct {
	health Health
	reason string
}

type fakeSink struct {
	rosters  int
	pages    []provider.Page
	health   []healthEvent
	versions []string
}

func (s *fakeSink) Roster(context.Context, provider.ID, []provider.Bot, time.Time) error {
	s.rosters++
	return nil
}
func (s *fakeSink) Page(_ context.Context, _ provider.ID, _ string, p provider.Page, _ time.Time) error {
	s.pages = append(s.pages, p)
	return nil
}
func (s *fakeSink) Health(_ context.Context, _ provider.ID, h Health, reason string, _ time.Time) error {
	s.health = append(s.health, healthEvent{h, reason})
	return nil
}
func (s *fakeSink) Version(_ context.Context, _ provider.ID, v string, _ time.Time) error {
	s.versions = append(s.versions, v)
	return nil
}

type world struct {
	p    *Poller
	prov *fakeProvider
	sink *fakeSink
	now  time.Time
	asks map[string][]string
	runs map[string]bool
}

func newWorld(bots ...string) *world {
	w := &world{now: t0, asks: map[string][]string{}, runs: map[string]bool{}, sink: &fakeSink{}}
	w.prov = &fakeProvider{now: &w.now, fetchErr: map[string]error{}}
	for _, b := range bots {
		w.prov.bots = append(w.prov.bots, provider.Bot{ID: b, NewestEntryID: "n0"})
	}
	w.p = New(Options{
		Provider: w.prov,
		Sink:     w.sink,
		OpenAsks: func(bot string) []string { return w.asks[bot] },
		OpenRun:  func(bot string) bool { return w.runs[bot] },
		Jitter:   func() float64 { return 0.5 }, // no jitter
	})
	return w
}

// runFor steps the poller from now for d, jumping to each next wake-up time.
func (w *world) runFor(d time.Duration) {
	end := w.now.Add(d)
	for w.now.Before(end) {
		next := w.p.step(context.Background(), w.now)
		if !next.After(w.now) {
			next = w.now.Add(time.Millisecond)
		}
		if next.After(end) {
			w.now = end
			return
		}
		w.now = next
	}
}

func near(t *testing.T, what string, got, want, slack int) {
	t.Helper()
	if got < want-slack || got > want+slack {
		t.Errorf("%s = %d, want about %d", what, got, want)
	}
}

func TestRosterEvery15Seconds(t *testing.T) {
	w := newWorld("b1")
	w.runFor(time.Hour)
	near(t, "roster calls in an hour", len(w.prov.rosters), 240, 2)
}

func TestColdAgentIsFetchedEvery10Minutes(t *testing.T) {
	w := newWorld("b1")
	w.runFor(time.Hour)
	near(t, "fetches of a quiet agent in an hour", len(w.prov.fetchesOf("b1")), 7, 1) // the first, then every 10 min
}

func TestANewEntryIsFetchedAtOnce(t *testing.T) {
	w := newWorld("b1")
	w.runFor(time.Minute)
	before := len(w.prov.fetchesOf("b1"))
	changed := w.now
	w.prov.bots[0].NewestEntryID = "n1"
	w.runFor(16 * time.Second) // the next roster read sees it
	calls := w.prov.fetchesOf("b1")
	if len(calls) != before+1 {
		t.Fatalf("fetches = %d, want one more after the roster changed", len(calls)-before)
	}
	var sawIt time.Time
	for _, r := range w.prov.rosters {
		if !r.Before(changed) {
			sawIt = r
			break
		}
	}
	if got := calls[len(calls)-1].at; !got.Equal(sawIt) {
		t.Errorf("fetched at %v, want %v: in the same step as the roster read that saw the change", got, sawIt)
	}
}

func TestOpenAskKeepsTheAgentWarmAndIsReReadOncePerMinute(t *testing.T) {
	w := newWorld("b1")
	w.asks["b1"] = []string{"t5s2"}
	w.runFor(time.Hour)
	calls := w.prov.fetchesOf("b1")
	near(t, "fetches with an open ask in an hour", len(calls), 240, 2)
	ensured := 0
	for _, c := range calls {
		if len(c.opt.EnsureIDs) > 0 {
			ensured++
			if c.opt.EnsureIDs[0] != "t5s2" {
				t.Errorf("EnsureIDs = %v", c.opt.EnsureIDs)
			}
		}
	}
	near(t, "fetches that re-read the ask", ensured, 60, 1)
}

func TestOpenRunAndRunningAgentsAreWarm(t *testing.T) {
	w := newWorld("b1", "b2")
	w.runs["b1"] = true
	w.prov.bots[1].Running = true
	w.runFor(10 * time.Minute)
	near(t, "fetches with an open run", len(w.prov.fetchesOf("b1")), 40, 1)
	near(t, "fetches of a running agent", len(w.prov.fetchesOf("b2")), 40, 1)
}

// Off screen, an agent that was just active is read every 15 s, not every
// 2 s: nobody sees the difference, and a notification waits a minute for
// others anyway. On screen it is hot.
func TestRecentActivityOffScreenIsWarm(t *testing.T) {
	w := newWorld("b1")
	w.prov.bots[0].LastActivityAt = t0
	w.runFor(time.Minute)
	near(t, "fetches in the first minute after activity", len(w.prov.fetchesOf("b1")), 4, 1)
}

func TestViewingIsHotFor30Seconds(t *testing.T) {
	w := newWorld("b1")
	w.runFor(11 * time.Minute) // settle into cold
	before := len(w.prov.fetchesOf("b1"))
	w.p.SetViewing([]string{"b1"}, w.now)
	w.runFor(30 * time.Second)
	near(t, "fetches while on screen", len(w.prov.fetchesOf("b1"))-before, 15, 1)
	mid := len(w.prov.fetchesOf("b1"))
	w.runFor(5 * time.Minute)
	if extra := len(w.prov.fetchesOf("b1")) - mid; extra > 1 {
		t.Errorf("fetches after the view expired = %d, want back to cold", extra)
	}
}

func TestFirstFetchBackfillsSevenDaysThenFollowsTheCursor(t *testing.T) {
	w := newWorld("b1")
	w.p.opt.Cursors = nil
	w.prov.bots[0].LastActivityAt = t0
	w.runFor(16 * time.Second)
	calls := w.prov.fetchesOf("b1")
	first := calls[0]
	if !first.cur.Empty() || !first.opt.Since.Equal(t0.Add(-7*24*time.Hour)) || first.opt.PageSize != 200 {
		t.Errorf("first fetch = cursor %+v since %v size %d; want empty, 7 days back, 200", first.cur, first.opt.Since, first.opt.PageSize)
	}
	second := calls[1]
	if second.cur.LastSeq == nil || *second.cur.LastSeq != 1 || !second.opt.Since.IsZero() {
		t.Errorf("second fetch = cursor %+v since %v; want the first page's cursor and no since", second.cur, second.opt.Since)
	}
	if first.opt.MaxWalk != 1000 || second.opt.MaxWalk != 1000 {
		t.Errorf("max walk = %d, %d; want 1000 (ARCHITECTURE 9.3)", first.opt.MaxWalk, second.opt.MaxWalk)
	}
}

func TestSavedCursorsAreUsed(t *testing.T) {
	w := newWorld("b1")
	seq := int64(40)
	w.p.opt.Cursors = map[string]provider.Cursor{"b1": {LastEntryID: "t9s3", LastSeq: &seq}}
	w.runFor(time.Second)
	if c := w.prov.fetchesOf("b1")[0]; c.cur.LastSeq == nil || *c.cur.LastSeq != 40 || !c.opt.Since.IsZero() {
		t.Errorf("first fetch cursor = %+v, want the saved one", c.cur)
	}
}

func TestBackoffAfterFailuresThenDegradedThenRecovered(t *testing.T) {
	for _, failure := range []error{provider.ErrUnavailable, provider.ErrRateLimited} {
		t.Run(failure.Error(), func(t *testing.T) {
			w := newWorld("b1")
			w.prov.bots[0].LastActivityAt = t0 // hot: would poll every 2 s without backoff
			w.prov.fetchErr["b1"] = failure
			w.runFor(40 * time.Second)
			var gaps []time.Duration
			calls := w.prov.fetchesOf("b1")
			for i := 1; i < len(calls); i++ {
				gaps = append(gaps, calls[i].at.Sub(calls[i-1].at))
			}
			want := []time.Duration{5 * time.Second, 10 * time.Second, 20 * time.Second}
			if len(gaps) != len(want) {
				t.Fatalf("gaps between attempts = %v, want %v", gaps, want)
			}
			for i := range want {
				if gaps[i] != want[i] {
					t.Fatalf("gaps between attempts = %v, want %v", gaps, want)
				}
			}
			// The roster read works first (connected), then the agent's reads fail.
			if len(w.sink.health) != 2 || w.sink.health[0].reason != "connected" || w.sink.health[1].health != HealthDegraded {
				t.Fatalf("health = %+v, want connected, then degraded after 3 failures", w.sink.health)
			}
			delete(w.prov.fetchErr, "b1")
			w.runFor(time.Minute)
			if last := w.sink.health[len(w.sink.health)-1]; last.health != HealthOK || last.reason != "recovered" || len(w.sink.health) != 3 {
				t.Errorf("health = %+v, want recovered once", w.sink.health)
			}
		})
	}
}

// TestACertificateProblemIsTheReason: a provider on another machine whose
// certificate fails the check is degraded with the problem named, so Settings
// can say it plainly (DECISIONS 109).
func TestACertificateProblemIsTheReason(t *testing.T) {
	w := newWorld("b1")
	w.prov.bots[0].LastActivityAt = t0
	cert := &provider.CertificateError{Problem: "its certificate has expired or is not valid yet", Err: errors.New("x509: expired")}
	w.prov.fetchErr["b1"] = fmt.Errorf("%w: %w", provider.ErrUnavailable, cert)
	w.runFor(40 * time.Second)
	if len(w.sink.health) != 2 || w.sink.health[1].health != HealthDegraded ||
		w.sink.health[1].reason != "certificate: its certificate has expired or is not valid yet" {
		t.Fatalf("health = %+v, want degraded with the certificate problem as the reason", w.sink.health)
	}
	if !errors.Is(w.prov.fetchErr["b1"], provider.ErrUnavailable) || !strings.Contains(cert.Error(), "expired") {
		t.Errorf("CertificateError = %v", cert)
	}
}

func TestBackoffIsCappedAtFiveMinutes(t *testing.T) {
	w := newWorld("b1")
	w.prov.fetchErr["b1"] = provider.ErrUnavailable
	w.runFor(time.Hour)
	calls := w.prov.fetchesOf("b1")
	for i := 1; i < len(calls); i++ {
		if gap := calls[i].at.Sub(calls[i-1].at); gap > 5*time.Minute {
			t.Fatalf("gap %v between attempts, want at most 5 min", gap)
		}
	}
	near(t, "attempts in an hour at the cap", len(calls), 18, 2)
}

func TestAuthExpiredStopsPollingUntilRetry(t *testing.T) {
	w := newWorld("b1")
	w.prov.rosterErr = provider.ErrAuthExpired
	w.runFor(time.Minute)
	if len(w.prov.rosters) != 1 || len(w.prov.fetches) != 0 {
		t.Fatalf("roster calls = %d, fetches = %d; want 1 and 0 after the sign-in expired", len(w.prov.rosters), len(w.prov.fetches))
	}
	if len(w.sink.health) != 1 || w.sink.health[0].health != HealthAuthExpired {
		t.Fatalf("health = %+v, want auth expired", w.sink.health)
	}
	w.prov.rosterErr = nil
	w.p.Retry(w.now)
	w.runFor(time.Second)
	if len(w.prov.rosters) != 2 || len(w.prov.fetches) == 0 {
		t.Errorf("after Retry: roster calls = %d, fetches = %d", len(w.prov.rosters), len(w.prov.fetches))
	}
	if last := w.sink.health[len(w.sink.health)-1]; last.health != HealthOK {
		t.Errorf("health after Retry = %+v, want ok", last)
	}
}

func TestFetchAuthExpiredStopsToo(t *testing.T) {
	w := newWorld("b1", "b2")
	w.prov.fetchErr["b1"] = errors.Join(provider.ErrAuthExpired, errors.New("417"))
	w.runFor(time.Minute)
	if n := len(w.prov.fetches); n != 1 {
		t.Errorf("fetches = %d, want 1: nothing after the sign-in expired", n)
	}
}

func TestPagesReachTheSink(t *testing.T) {
	w := newWorld("b1")
	w.runFor(time.Second)
	if len(w.sink.pages) != 1 || w.sink.rosters != 1 {
		t.Errorf("sink pages = %d, rosters = %d; want 1 and 1", len(w.sink.pages), w.sink.rosters)
	}
}

func TestJitterIsPlusOrMinus20Percent(t *testing.T) {
	for _, tt := range []struct {
		r    float64
		want time.Duration
	}{{0, 80 * time.Second}, {0.5, 100 * time.Second}, {1, 120 * time.Second}} {
		if got := jitter(100*time.Second, tt.r); got != tt.want {
			t.Errorf("jitter(100 s, %v) = %v, want %v", tt.r, got, tt.want)
		}
	}
}

func TestRunStartsAtOnceWakesOnViewingAndStops(t *testing.T) {
	now := time.Now()
	prov := &fakeProvider{now: &now, fetchErr: map[string]error{}, bots: []provider.Bot{{ID: "b1"}}}
	p := New(Options{Provider: prov, Sink: &fakeSink{}})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { p.Run(ctx); close(done) }()

	waitUntil(t, func() bool { prov.mu.Lock(); defer prov.mu.Unlock(); return len(prov.fetches) == 1 })
	p.SetViewing([]string{"b1"}, time.Now()) // a cold agent would wait 10 min; viewing wakes the loop
	waitUntil(t, func() bool { prov.mu.Lock(); defer prov.mu.Unlock(); return len(prov.fetches) >= 2 })
	cancel()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("Run did not stop after cancel")
	}
}

func waitUntil(t *testing.T, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("condition not met within 2 s")
}

// TestTheFirstGoodReadSaysConnected: health is unknown until a read works,
// so a provider that never fails still reports that it is fine.
func TestTheFirstGoodReadSaysConnected(t *testing.T) {
	w := newWorld("b1")
	w.runFor(time.Second)
	if len(w.sink.health) != 1 || w.sink.health[0].health != HealthOK || w.sink.health[0].reason != "connected" {
		t.Fatalf("health = %+v, want one ok, connected", w.sink.health)
	}
	w.runFor(time.Minute)
	if len(w.sink.health) != 1 {
		t.Errorf("health = %+v, want no more reports while nothing changes", w.sink.health)
	}
}

func TestLastPollIsTheLastReadOfTheProvider(t *testing.T) {
	w := newWorld("b1")
	if !w.p.LastPoll().IsZero() {
		t.Fatal("last poll is set before any read")
	}
	w.runFor(20 * time.Second) // rosters at 0 s and 15 s
	if got, want := w.p.LastPoll(), t0.Add(15*time.Second); !got.Equal(want) {
		t.Errorf("last poll = %v, want %v", got, want)
	}
}

// TestRecheckReReadsOpenAsksAtOnce: after Semper answers an ask, the poller
// re-reads it on the next step instead of waiting for the once-a-minute check.
func TestRecheckReReadsOpenAsksAtOnce(t *testing.T) {
	w := newWorld("b1")
	w.asks["b1"] = []string{"ask-1"}
	w.runFor(5 * time.Second) // the first fetch already carried the ask
	before := len(w.prov.fetchesOf("b1"))
	w.p.Recheck("b1", w.now)
	w.runFor(time.Second)
	calls := w.prov.fetchesOf("b1")
	if len(calls) <= before {
		t.Fatal("no fetch after Recheck")
	}
	if got := calls[len(calls)-1].opt.EnsureIDs; len(got) != 1 || got[0] != "ask-1" {
		t.Errorf("EnsureIDs after Recheck = %v, want [ask-1]", got)
	}
}

// TestRefreshRosterReadsTheRosterAtOnce: after a routine action the roster
// is read again without waiting 15 s, so the change shows.
func TestRefreshRosterReadsTheRosterAtOnce(t *testing.T) {
	w := newWorld("b1")
	w.runFor(2 * time.Second)
	before := len(w.prov.rosters)
	w.p.RefreshRoster()
	w.runFor(time.Second)
	if len(w.prov.rosters) != before+1 {
		t.Errorf("rosters = %d, want %d", len(w.prov.rosters), before+1)
	}
}

// TestWakeReadsTheAgentAtOnce: a provider that follows its agents live says
// one changed, and the poller reads it on the next step instead of at its
// tier's interval (DECISIONS 099). Its open asks wait for their minute.
func TestWakeReadsTheAgentAtOnce(t *testing.T) {
	w := newWorld("b1", "b2")
	w.asks["b1"] = []string{"ask-1"}
	w.runFor(5 * time.Second) // cold now: the next read is minutes away
	before1, before2 := len(w.prov.fetchesOf("b1")), len(w.prov.fetchesOf("b2"))
	w.p.Wake("b1")
	w.p.Wake("nobody") // an agent the poller does not know is ignored
	w.runFor(time.Second)
	calls := w.prov.fetchesOf("b1")
	if len(calls) != before1+1 {
		t.Fatalf("fetches of b1 = %d, want %d", len(calls), before1+1)
	}
	if got := calls[len(calls)-1].opt.EnsureIDs; len(got) != 0 {
		t.Errorf("EnsureIDs after Wake = %v, want none: a wake is not an answer", got)
	}
	if len(w.prov.fetchesOf("b2")) != before2 {
		t.Errorf("b2 was read too")
	}
}

// An expired sign-in is not asked again and again: the poller waits for the
// person's Retry.
func TestAnExpiredSignInWaitsForARetry(t *testing.T) {
	w := newWorld("b1")
	w.prov.rosterErr = provider.ErrAuthExpired
	w.runFor(5 * time.Minute)
	if len(w.prov.rosters) != 1 || len(w.prov.fetches) != 0 {
		t.Fatalf("roster calls = %d, fetches = %d; want 1 and 0 while signed out", len(w.prov.rosters), len(w.prov.fetches))
	}
	w.prov.rosterErr = nil
	w.p.Retry(w.now)
	w.runFor(time.Second)
	want := []healthEvent{{HealthAuthExpired, "the sign-in expired"}, {HealthOK, "recovered"}}
	if len(w.sink.health) != 2 || w.sink.health[0] != want[0] || w.sink.health[1] != want[1] {
		t.Errorf("health = %+v, want %+v", w.sink.health, want)
	}
}

// versionedProvider is a fakeProvider that says its tool's version.
type versionedProvider struct {
	*fakeProvider
	version string
	err     error
	asked   int
}

func (v *versionedProvider) ToolVersion(context.Context) (string, error) {
	v.asked++
	return v.version, v.err
}

// TestTheToolsVersionIsReadAboutOnceAMinute: a provider.Versioner is asked
// after a roster read that worked, at most every VersionEvery; an empty or
// failed answer hands nothing over, and a provider without one is never asked.
func TestTheToolsVersionIsReadAboutOnceAMinute(t *testing.T) {
	w := newWorld("b1")
	vp := &versionedProvider{fakeProvider: w.prov, version: "1.1.0"}
	w.p = New(Options{Provider: vp, Sink: w.sink, Jitter: func() float64 { return 0.5 }})
	w.runFor(10 * time.Minute)
	near(t, "version reads in 10 min", vp.asked, 10, 1)
	if len(w.sink.versions) != vp.asked || w.sink.versions[0] != "1.1.0" {
		t.Errorf("versions handed over = %v", w.sink.versions)
	}
	vp.version = ""
	before := len(w.sink.versions)
	w.runFor(3 * time.Minute)
	vp.version, vp.err = "1.2.0", errors.New("no answer")
	w.runFor(3 * time.Minute)
	if len(w.sink.versions) != before {
		t.Errorf("an empty or failed answer handed over %v", w.sink.versions[before:])
	}

	plain := newWorld("b1")
	plain.runFor(5 * time.Minute)
	if len(plain.sink.versions) != 0 {
		t.Errorf("a provider with no version handed over %v", plain.sink.versions)
	}
}

// While the roster read fails, the provider is not answering as a whole: the
// agents wait for it instead of failing one by one, so a provider that is down
// costs one call per backoff, not one per agent.
func TestAgentsWaitWhileTheRosterReadFails(t *testing.T) {
	w := newWorld("b1", "b2", "b3")
	for i := range w.prov.bots {
		w.prov.bots[i].LastActivityAt = t0 // warm: each would be read every 15 s
	}
	w.runFor(time.Second)
	before := len(w.prov.fetches)
	if before != 3 {
		t.Fatalf("first fetches = %d, want 3", before)
	}
	w.prov.rosterErr = provider.ErrUnavailable
	w.now = w.now.Add(RosterEvery) // the next roster read fails
	w.runFor(5 * time.Minute)
	if n := len(w.prov.fetches) - before; n != 0 {
		t.Errorf("agent reads while the roster failed = %d, want 0", n)
	}
	// Retry while it still fails: one roster read, no agent reads.
	rosters := len(w.prov.rosters)
	w.p.Retry(w.now)
	w.runFor(time.Second)
	if n := len(w.prov.rosters) - rosters; n != 1 {
		t.Errorf("roster reads after Retry = %d, want 1", n)
	}
	if n := len(w.prov.fetches) - before; n != 0 {
		t.Errorf("agent reads after a Retry that failed = %d, want 0", n)
	}
	if last := w.sink.health[len(w.sink.health)-1]; last.health != HealthDegraded {
		t.Errorf("health = %+v, want degraded", last)
	}
	w.prov.rosterErr = nil
	w.runFor(5 * time.Minute)
	if n := len(w.prov.fetches) - before; n < 3 {
		t.Errorf("agent reads after the roster came back = %d, want each agent read again", n)
	}
	if last := w.sink.health[len(w.sink.health)-1]; last.health != HealthOK || last.reason != "recovered" {
		t.Errorf("health = %+v, want recovered", last)
	}
}

// TestReadsThatFailWhileTheMacWakesLoseNothing: while a Mac wakes, every read
// can fail with "no such host" for some minutes. Semper backs off and says the
// provider is not answering, and once reads work again it carries on from the last entry it
// read, so what the agents wrote meanwhile is read, never skipped.
func TestReadsThatFailWhileTheMacWakesLoseNothing(t *testing.T) {
	w := newWorld("b1")
	w.prov.bots[0].LastActivityAt = t0
	w.runFor(time.Minute)
	calls := w.prov.fetchesOf("b1")
	if len(calls) == 0 {
		t.Fatal("no read before the failures")
	}
	lastGood := w.prov.nextSeq // the cursor the last read that worked handed on

	lookup := fmt.Errorf("%w: read messages: dial tcp: %w", provider.ErrUnavailable,
		&net.DNSError{Err: "no such host", Name: "agents.example.test", IsNotFound: true})
	w.prov.fetchErr["b1"] = lookup
	w.prov.rosterErr = fmt.Errorf("%w: read agents: dial tcp: %w", provider.ErrUnavailable,
		&net.DNSError{Err: "no such host", Name: "agents.example.test", IsNotFound: true})
	w.runFor(11 * time.Minute)
	if last := w.sink.health[len(w.sink.health)-1]; last.health != HealthDegraded || last.reason != provider.ErrUnavailable.Error() {
		t.Fatalf("health = %+v, want degraded: not answering", w.sink.health)
	}
	if w.prov.nextSeq != lastGood {
		t.Fatalf("a failed read moved the cursor")
	}

	delete(w.prov.fetchErr, "b1")
	w.prov.rosterErr = nil
	w.prov.bots[0].NewestEntryID = "n1" // the agents wrote while Semper could not read
	failedReads := len(w.prov.fetchesOf("b1"))
	w.runFor(6 * time.Minute) // past the longest backoff
	after := w.prov.fetchesOf("b1")[failedReads:]
	var first *fetchCall
	for i := range after {
		if after[i].at.After(t0) {
			first = &after[i]
			break
		}
	}
	if first == nil {
		t.Fatal("no read once the provider answered again")
	}
	if first.cur.LastSeq == nil || *first.cur.LastSeq != lastGood {
		t.Errorf("the first read after the failures started at %+v, want the last good cursor (seq %d): nothing skipped", first.cur, lastGood)
	}
	if last := w.sink.health[len(w.sink.health)-1]; last.health != HealthOK {
		t.Errorf("health = %+v, want ok again", w.sink.health)
	}
}
