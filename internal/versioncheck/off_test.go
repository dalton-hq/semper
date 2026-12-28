package versioncheck

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"
)

// The remote off switch (DECISIONS 181): a line "semper-provider-off:
// claude-duet", or "semper-provider-off: claude-duet: <reason>", in the latest
// release's notes turns that provider off in every Semper that checks, until
// a later release drops the line. It can only turn a provider off, never
// anything on. The fake GitHub stands in for api.github.com.

func TestProvidersOffReadsOnlyWholeLines(t *testing.T) {
	for _, tc := range []struct {
		name, body string
		want       map[string]string
	}{
		{"none", "Notes\n\n- Faster Inbox", map[string]string{}},
		{"a provider", "Notes\nsemper-provider-off: claude-duet\n", map[string]string{"claude-duet": ""}},
		{"with a reason", "semper-provider-off: claude-duet: Anthropic asked us to pause while they look at it", map[string]string{"claude-duet": "Anthropic asked us to pause while they look at it"}},
		{"Windows line ends and spaces", "Notes\r\n  semper-provider-off:  claude-duet :  until 1 December  \r\n", map[string]string{"claude-duet": "until 1 December"}},
		{"any case for the key and the id", "Semper-Provider-Off: Claude-Duet", map[string]string{"claude-duet": ""}},
		{"two providers", "semper-provider-off: claude-duet\nsemper-provider-off: hermes: testing", map[string]string{"claude-duet": "", "hermes": "testing"}},
		{"in a sentence is not a line", "To stop it, a release says `semper-provider-off: claude-duet`.", map[string]string{}},
		{"a bullet is not the line", "- semper-provider-off: claude-duet", map[string]string{}},
		{"no provider", "semper-provider-off:", map[string]string{}},
		{"not an id", "semper-provider-off: grok bot!", map[string]string{}},
		{"a reason is cleaned", "semper-provider-off: claude-duet: a\u0007b\u200bc " + strings.Repeat("x", 300), map[string]string{"claude-duet": "abc " + strings.Repeat("x", MaxOffReason-4)}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := Release{Off: offLines(tc.body)}.ProvidersOff()
			if !reflect.DeepEqual(got, tc.want) {
				t.Errorf("ProvidersOff = %#v, want %#v", got, tc.want)
			}
		})
	}
}

func TestLatestReadsTheOffSwitchFromTheReleaseNotes(t *testing.T) {
	f := newFakeGitHub(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, strings.Replace(releaseJSON, `"body": "Notes"`, `"body": "Notes\r\n\r\nsemper-provider-off: claude-duet: Anthropic asked us to pause"`, 1))
	})
	rel, err := f.client(t, time.Second).Latest(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if got := rel.ProvidersOff(); !reflect.DeepEqual(got, map[string]string{"claude-duet": "Anthropic asked us to pause"}) {
		t.Errorf("ProvidersOff = %v", got)
	}
}

// offs records what the checker said each time GitHub answered.
type offs struct {
	mu   sync.Mutex
	seen []map[string]string
}

func (o *offs) hear(off map[string]string) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.seen = append(o.seen, off)
}

func (o *offs) all() []map[string]string {
	o.mu.Lock()
	defer o.mu.Unlock()
	return append([]map[string]string(nil), o.seen...)
}

func TestCheckerSaysWhatTheLatestReleaseTurnsOff(t *testing.T) {
	clk := &clock{now: time.Date(2026, 12, 15, 8, 0, 0, 0, time.UTC)}
	off := v011
	off.Off = offLines("semper-provider-off: claude-duet: Anthropic asked us to pause")
	answers := []func() (Release, error){
		func() (Release, error) { return off, nil },                      // the line is there
		func() (Release, error) { return Release{}, errors.New("down") }, // no news: nothing changes
		func() (Release, error) { return v011, nil },                     // a later release dropped it
	}
	f := newFetches(func(n int) (Release, error) { return answers[min(n, len(answers))-1]() })
	o := &offs{}
	c := New(Options{Running: "0.1.1", Enabled: true, Fetch: f.Fetch, Now: clk.Now, FirstDelay: time.Millisecond, Tick: time.Millisecond})
	c.WatchProvidersOff(o.hear)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); c.Run(ctx) }()
	t.Cleanup(func() { cancel(); <-done })

	f.wait(t)
	waitStatus(t, c, func(s Status) bool { return !s.CheckedAt.IsZero() })
	for i := 0; i < 2; i++ {
		clk.Add(25 * time.Hour)
		f.wait(t)
	}
	waitFor(t, func() bool { return len(o.all()) == 2 })
	got := o.all()
	if !reflect.DeepEqual(got[0], map[string]string{"claude-duet": "Anthropic asked us to pause"}) || len(got[1]) != 0 {
		t.Errorf("heard = %v, want claude-duet off, then nothing off (a failed check says nothing)", got)
	}
}

func TestACheckerThatDoesNotAskHearsNothing(t *testing.T) {
	f := newFetches(always(v011, nil))
	o := &offs{}
	c := New(Options{Running: "0.1.0", Enabled: false, Fetch: f.Fetch, FirstDelay: time.Millisecond, Tick: time.Millisecond})
	c.WatchProvidersOff(o.hear)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); c.Run(ctx) }()
	t.Cleanup(func() { cancel(); <-done })
	f.none(t)
	if len(o.all()) != 0 {
		t.Errorf("heard = %v", o.all())
	}
	if c.RemoteSwitchApplies() {
		t.Error("the remote switch applies while the check is off")
	}
	if _, err := c.SetEnabled(true); err != nil {
		t.Fatal(err)
	}
	if !c.RemoteSwitchApplies() {
		t.Error("the remote switch does not apply while the check is on")
	}
	if New(Options{Running: "", Enabled: true, Fetch: f.Fetch}).RemoteSwitchApplies() {
		t.Error("a development build never checks, so the switch cannot reach it")
	}
}

func waitFor(t *testing.T, ok func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !ok() {
		if time.Now().After(deadline) {
			t.Fatal("not after 5 s")
		}
		time.Sleep(time.Millisecond)
	}
}

// TestAnOffLineMeansOnlyItsOwnProvider: a line for "grokbot", the connection
// this Semper does not have, says nothing about official mode, and the other
// way round (DECISIONS 181).
func TestAnOffLineMeansOnlyItsOwnProvider(t *testing.T) {
	only := Release{Off: offLines("semper-provider-off: grokbot: a reason")}.ProvidersOff()
	if _, ok := only["grokbot-official"]; ok || only["grokbot"] != "a reason" || len(only) != 1 {
		t.Errorf("a grokbot line = %v, want only grokbot", only)
	}
	official := Release{Off: offLines("semper-provider-off: grokbot-official: Grok Bot asked us to pause")}.ProvidersOff()
	if _, ok := official["grokbot"]; ok || official["grokbot-official"] != "Grok Bot asked us to pause" || len(official) != 1 {
		t.Errorf("a grokbot-official line = %v, want only grokbot-official", official)
	}
	both := Release{Off: offLines("notes\nsemper-provider-off: grokbot\nsemper-provider-off: grokbot-official\n")}.ProvidersOff()
	if len(both) != 2 {
		t.Errorf("both lines = %v", both)
	}
}
