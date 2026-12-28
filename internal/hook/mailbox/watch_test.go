package mailbox

import (
	"context"
	"crypto/tls"
	"errors"
	"io"
	"log/slog"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/dalton-hq/semper/internal/hook"
	"github.com/dalton-hq/semper/internal/hook/mailbox/mailboxtest"
	"github.com/dalton-hq/semper/internal/usage"
)

// fakeIMAP is mailboxtest's fake mailbox. Never a real mailbox.
type fakeIMAP struct {
	*mailboxtest.Server
	client *tls.Config
}

const testPassword = "abcd efgh ijkl mnop"

func newFakeIMAP(t *testing.T) *fakeIMAP {
	t.Helper()
	s, err := mailboxtest.New("me@example.org", testPassword, "Receipts")
	if err != nil {
		t.Fatal(err)
	}
	s.Trusted = "mx.example.org"
	t.Cleanup(s.Close)
	return &fakeIMAP{Server: s, client: s.TLS()}
}

func (f *fakeIMAP) deliver(t *testing.T, folder, from, subject, body string) {
	t.Helper()
	if err := f.Deliver(mailboxtest.Mail{Folder: folder, From: from, Subject: subject, Body: body}); err != nil {
		t.Fatal(err)
	}
}

func (f *fakeIMAP) account() Account {
	return Account{ID: "mbx_test", Address: "me@example.org", Host: f.Host, Port: f.Port, TrustedCheck: "mx.example.org", Own: []string{"me@example.org"}}
}

// fakeSink is the daemon's side: cursors and events, as the writer keeps them.
type fakeSink struct {
	mu      sync.Mutex
	cursors map[string]Cursor
	events  []hook.Event
	health  []string
	changed chan struct{}
}

func newSink() *fakeSink {
	return &fakeSink{cursors: map[string]Cursor{}, changed: make(chan struct{}, 100)}
}

func (s *fakeSink) Cursor(_ context.Context, _, folder string) (Cursor, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	c, ok := s.cursors[folder]
	return c, ok, nil
}

func (s *fakeSink) Mail(_ context.Context, events []hook.Event, c Cursor) error {
	s.mu.Lock()
	s.events = append(s.events, events...)
	s.cursors[c.Folder] = c
	s.mu.Unlock()
	s.changed <- struct{}{}
	return nil
}

func (s *fakeSink) Health(_ context.Context, _, _, health string) error {
	s.mu.Lock()
	s.health = append(s.health, health)
	s.mu.Unlock()
	s.changed <- struct{}{}
	return nil
}

func (s *fakeSink) snapshot() ([]hook.Event, map[string]Cursor, []string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	cur := map[string]Cursor{}
	for k, v := range s.cursors {
		cur[k] = v
	}
	return append([]hook.Event(nil), s.events...), cur, append([]string(nil), s.health...)
}

func waitFor(t *testing.T, what string, ok func() bool) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for !ok() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

var acmeRule = []Rule{{HookID: "hook_acme", Rule: hook.Rule{From: []string{"acme.com"}}}}

func start(t *testing.T, o Options) (*Watcher, chan error) {
	t.Helper()
	if o.Password == nil {
		o.Password = func(context.Context) (string, error) { return testPassword, nil }
	}
	if o.Rules == nil {
		o.Rules = func() []Rule { return acmeRule }
	}
	if o.Log == nil {
		o.Log = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	w := New(o)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- w.Run(ctx) }()
	t.Cleanup(func() {
		cancel()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Error("the watcher did not stop")
		}
	})
	return w, done
}

func TestWatcherSendsANewMatchingEmailThroughIdle(t *testing.T) {
	f := newFakeIMAP(t)
	sink := newSink()
	w, _ := start(t, Options{Account: f.account(), Sink: sink, TLS: f.client, Poll: time.Hour})
	waitFor(t, "watching", func() bool { return w.Status().State == StateWatching })
	_, cur, health := sink.snapshot()
	if c := cur["INBOX"]; c.LastUID != 0 || c.UIDValidity == 0 {
		t.Fatalf("the first connection starts at the newest mail: %+v", c)
	}
	if len(health) == 0 || health[0] != HealthOK {
		t.Errorf("health %v, want ok after a good sign-in", health)
	}

	f.deliver(t, "INBOX", "news@other.example", "Hello", "nothing for us")
	f.deliver(t, "INBOX", "dana@acme.com", "Invoice 42", "Please pay by Friday.")
	waitFor(t, "the acme email", func() bool { ev, _, _ := sink.snapshot(); return len(ev) == 1 })
	ev, cur, _ := sink.snapshot()
	e := ev[0]
	if e.From != "dana@acme.com" || e.Subject != "Invoice 42" || e.Text != "Please pay by Friday." {
		t.Errorf("event %+v", e)
	}
	if len(e.HookIDs) != 1 || e.HookIDs[0] != "hook_acme" || !e.Verified || e.CaughtUp {
		t.Errorf("hooks %v, verified %v, caught up %v", e.HookIDs, e.Verified, e.CaughtUp)
	}
	waitFor(t, "the cursor past both", func() bool { _, cur, _ = sink.snapshot(); return cur["INBOX"].LastUID == 2 })
	if st := w.Status(); st.Mode != ModeIdle {
		t.Errorf("mode %q, want idle", st.Mode)
	}
}

func TestWatcherPollsWhenTheServerHasNoIdle(t *testing.T) {
	f := newFakeIMAP(t)
	sink := newSink()
	w, _ := start(t, Options{Account: f.account(), Sink: sink, TLS: f.client, Poll: 50 * time.Millisecond, forcePoll: true})
	waitFor(t, "watching", func() bool { return w.Status().State == StateWatching })
	f.deliver(t, "INBOX", "dana@acme.com", "Ping", "by poll")
	waitFor(t, "the email", func() bool { ev, _, _ := sink.snapshot(); return len(ev) == 1 })
	if st := w.Status(); st.Mode != ModePoll {
		t.Errorf("mode %q, want poll", st.Mode)
	}
}

func TestWatcherCatchesUpFromItsCursorAndSaysSo(t *testing.T) {
	f := newFakeIMAP(t)
	f.deliver(t, "INBOX", "dana@acme.com", "Seen before", "old")
	f.deliver(t, "INBOX", "dana@acme.com", "While off 1", "a")
	f.deliver(t, "INBOX", "dana@acme.com", "While off 2", "b")
	sink := newSink()
	sink.cursors["INBOX"] = Cursor{SourceID: "mbx_test", Folder: "INBOX", UIDValidity: statusOf(t, f), LastUID: 1}

	w, _ := start(t, Options{Account: f.account(), Sink: sink, TLS: f.client, Poll: time.Hour})
	waitFor(t, "two caught up", func() bool { ev, _, _ := sink.snapshot(); return len(ev) == 2 })
	ev, _, _ := sink.snapshot()
	for _, e := range ev {
		if !e.CaughtUp {
			t.Errorf("%q not marked caught up", e.Subject)
		}
	}
	waitFor(t, "the note", func() bool { return w.Status().Note == "Caught up 2 emails from while Semper was off." })
}

func statusOf(t *testing.T, f *fakeIMAP) uint32 {
	t.Helper()
	v, err := f.UIDValidity("INBOX")
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func TestWatcherSaysWhenTheMacSlept(t *testing.T) {
	f := newFakeIMAP(t)
	sink := newSink()
	var slept atomic.Bool
	w, _ := start(t, Options{
		Account: f.account(), Sink: sink, TLS: f.client, Poll: time.Hour, Heartbeat: 20 * time.Millisecond, forcePoll: true,
		Slept: func(prev, now time.Time) bool { return slept.Swap(false) },
	})
	waitFor(t, "watching", func() bool { return w.Status().State == StateWatching })
	f.deliver(t, "INBOX", "dana@acme.com", "While asleep", "zzz")
	slept.Store(true)
	waitFor(t, "the note", func() bool { return w.Status().Note == "Caught up 1 email from while your Mac slept." })
	ev, _, _ := sink.snapshot()
	if len(ev) != 1 || !ev[0].CaughtUp {
		t.Fatalf("events %+v", ev)
	}
}

func TestWatcherWatchesTheFolderARuleNames(t *testing.T) {
	f := newFakeIMAP(t)
	sink := newSink()
	rules := []Rule{{HookID: "hook_receipts", Rule: hook.Rule{Folder: "Receipts"}}}
	w, _ := start(t, Options{Account: f.account(), Sink: sink, TLS: f.client, Poll: time.Hour, Rules: func() []Rule { return rules }})
	waitFor(t, "watching", func() bool { return w.Status().State == StateWatching })
	f.deliver(t, "INBOX", "shop@store.example", "Receipt in the inbox", "no")
	f.deliver(t, "Receipts", "shop@store.example", "Receipt 7", "yes")
	waitFor(t, "the receipt", func() bool { ev, _, _ := sink.snapshot(); return len(ev) == 1 })
	ev, cur, _ := sink.snapshot()
	if ev[0].Folder != "Receipts" || ev[0].HookIDs[0] != "hook_receipts" {
		t.Errorf("%+v", ev[0])
	}
	if _, ok := cur["INBOX"]; ok {
		t.Error("no hook watches the inbox, so the watcher keeps no cursor there")
	}
}

func TestWatcherReloadsWhenHooksChange(t *testing.T) {
	f := newFakeIMAP(t)
	sink := newSink()
	var mu sync.Mutex
	var rules []Rule
	w, _ := start(t, Options{Account: f.account(), Sink: sink, TLS: f.client, Poll: time.Hour, Rules: func() []Rule {
		mu.Lock()
		defer mu.Unlock()
		return rules
	}})
	waitFor(t, "waiting for a hook", func() bool { return w.Status().State == StateNoHooks })
	mu.Lock()
	rules = acmeRule
	mu.Unlock()
	w.Reload()
	waitFor(t, "watching", func() bool { return w.Status().State == StateWatching })
}

func TestWatcherSignsOutOnAWrongPassword(t *testing.T) {
	f := newFakeIMAP(t)
	sink := newSink()
	w, done := start(t, Options{Account: f.account(), Sink: sink, TLS: f.client, Poll: time.Hour,
		Password: func(context.Context) (string, error) { return "wrong password", nil }})
	select {
	case err := <-done:
		if !errors.Is(err, ErrSignedOut) {
			t.Fatalf("Run = %v, want ErrSignedOut", err)
		}
		done <- err // for the cleanup
	case <-time.After(10 * time.Second):
		t.Fatal("still running after a wrong password")
	}
	_, _, health := sink.snapshot()
	if len(health) != 1 || health[0] != HealthSignedOut {
		t.Errorf("health %v", health)
	}
	st := w.Status()
	if st.State != StateSignedOut || strings.Contains(st.Note, "wrong password") {
		t.Errorf("status %+v", st)
	}
}

func TestWatcherNeverSignsInWithoutAVerifiedCertificate(t *testing.T) {
	f := newFakeIMAP(t)
	sink := newSink()
	var asked atomic.Bool
	w, _ := start(t, Options{Account: f.account(), Sink: sink, Poll: time.Hour, // the system roots: the fake's certificate fails
		Password: func(context.Context) (string, error) { asked.Store(true); return testPassword, nil }})
	waitFor(t, "offline", func() bool { return w.Status().State == StateOffline })
	if asked.Load() {
		t.Error("the password was read before TLS checked the server")
	}
	if _, _, h := sink.snapshot(); len(h) != 0 {
		t.Errorf("health %v", h)
	}
}

func TestWatcherStartsOverWhenTheFolderWasRebuilt(t *testing.T) {
	f := newFakeIMAP(t)
	f.deliver(t, "INBOX", "dana@acme.com", "Old", "old")
	sink := newSink()
	sink.cursors["INBOX"] = Cursor{SourceID: "mbx_test", Folder: "INBOX", UIDValidity: statusOf(t, f) + 1, LastUID: 0}
	w, _ := start(t, Options{Account: f.account(), Sink: sink, TLS: f.client, Poll: time.Hour})
	waitFor(t, "watching", func() bool { return w.Status().State == StateWatching })
	ev, cur, _ := sink.snapshot()
	if len(ev) != 0 || cur["INBOX"].UIDValidity != statusOf(t, f) || cur["INBOX"].LastUID != 1 {
		t.Errorf("events %d, cursor %+v", len(ev), cur["INBOX"])
	}
	if !strings.Contains(w.Status().Note, "rebuilt") {
		t.Errorf("note %q", w.Status().Note)
	}
}

func TestCheckAccountKeepsPresetsOnTheirHost(t *testing.T) {
	for _, tc := range []struct {
		preset, host string
		port         int
		ok           bool
	}{
		{"gmail", "imap.gmail.com", 993, true},
		{"gmail", "imap.evil.example", 993, false},
		{"icloud", "imap.mail.me.com", 993, true},
		{"other", "mail.example.org", 993, true},
		{"other", "mail.example.org/path", 993, false},
		{"other", "https://mail.example.org", 993, false},
		{"other", "mail.example.org", 0, false},
		{"other", "", 993, false},
		{"nope", "mail.example.org", 993, false},
	} {
		err := CheckAccount(tc.preset, tc.host, tc.port)
		if (err == nil) != tc.ok {
			t.Errorf("CheckAccount(%q, %q, %d) = %v", tc.preset, tc.host, tc.port, err)
		}
	}
}

// TestWatcherCountsEveryCallItDeclares: Settings, Usage names each call the
// watcher makes (DECISIONS 183).
func TestWatcherCountsEveryCallItDeclares(t *testing.T) {
	f := newFakeIMAP(t)
	sink := newSink()
	meter := usage.NewMeter(time.Now)
	w, _ := start(t, Options{Account: f.account(), Sink: sink, TLS: f.client, Poll: time.Hour, Meter: meter})
	waitFor(t, "watching", func() bool { return w.Status().State == StateWatching })
	f.deliver(t, "INBOX", "dana@acme.com", "Counted", "yes")
	waitFor(t, "the email", func() bool { ev, _, _ := sink.snapshot(); return len(ev) == 1 })
	if err := CheckLogin(context.Background(), f.account(), testPassword, f.client, meter); err != nil {
		t.Fatal(err)
	}
	if err := CheckLogin(context.Background(), f.account(), "nope", f.client, meter); !errors.Is(err, ErrSignedOut) {
		t.Fatalf("a wrong password: %v", err)
	}
	declared := Usage().Keys()
	seen := map[string]bool{}
	for _, c := range meter.Snapshot() {
		if c.Tool != UsageTool {
			continue
		}
		seen[c.Key] = true
		if !declared[c.Key] {
			t.Errorf("%q is counted but not declared", c.Key)
		}
	}
	for k := range declared {
		if !seen[k] {
			t.Errorf("%q is declared but never counted", k)
		}
	}
}
