package engine

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/dalton-hq/semper/internal/hook"
	"github.com/dalton-hq/semper/internal/provider"
)

const hookA = "hook_a"

// hookSim is a sim with the agent "triage" and one email hook on it, on,
// past its first clicks.
func hookSim(t *testing.T, mut ...func(*HookRow)) *sim {
	s := newSim(t)
	s.m.Apply(Event{Bot: &BotRow{Provider: "testbot", BotID: bot, Name: "triage", Health: HealthIdle, MemberIDs: []string{}}})
	h := HookRow{ID: hookA, Name: "Customer email", Kind: hook.KindEmail, SourceID: "mbx_1", Rule: hook.Rule{From: []string{"acme.com"}},
		Provider: "testbot", BotID: bot, Include: hook.IncludeFirstLines, Limits: hook.DefaultLimits(), State: hook.StateOn, Version: "v1"}
	for _, f := range mut {
		f(&h)
	}
	s.m.Apply(Event{Hook: &h})
	return s
}

func email(key, from string, received time.Time, mut ...func(*hook.Event)) hook.Event {
	e := hook.Event{Kind: hook.KindEmail, SourceID: "mbx_1", Key: key, HookIDs: []string{hookA}, From: from, Subject: "Invoice " + key,
		ReceivedAt: received, Folder: hook.Inbox, Text: "Hi", Verified: true, VerifiedBy: "mx.google.com"}
	for _, f := range mut {
		f(&e)
	}
	return e
}

func (s *sim) mail(at time.Time, e hook.Event) []Event {
	s.t.Helper()
	return s.feed(Input{At: at, Kind: InputProvider, Hook: &HookInput{Type: HookInputEvent, Event: &e}})
}

func (s *sim) hookEvent(key string) HookEventRow {
	s.t.Helper()
	e, ok := s.m.HookEvent(HookEventID("mbx_1", key))
	if !ok {
		s.t.Fatalf("no hook event %s", key)
	}
	return e
}

func (s *sim) hook(id string) HookRow {
	s.t.Helper()
	h, ok := s.m.Hook(id)
	if !ok {
		s.t.Fatalf("no hook %s", id)
	}
	return h
}

func (s *sim) activeHookItems(face string) []InterruptRow {
	var out []InterruptRow
	for _, i := range s.m.ActiveHookInterrupts() {
		if i.Hook != nil && i.Hook.Face == face {
			out = append(out, i)
		}
	}
	return out
}

// fire records the hook's send for an event, as the hooks reactor or the
// person's click does.
func (s *sim) fire(at time.Time, eventID, by string) []Event {
	s.t.Helper()
	fid := FireID(hookA, eventID)
	return s.feed(Input{At: at, Kind: InputCommand, BotID: bot, Command: &CommandInput{Kind: CommandSend, Nonce: FireNonce(fid),
		ClientRequestID: fid, Text: "Semper hook", HookID: hookA, HookEventID: eventID, HookBy: by}})
}

func TestHookDecidesEachEmail(t *testing.T) {
	at := t0.Add(time.Hour)
	tests := []struct {
		name     string
		ev       hook.Event
		decision string
		reason   string
	}{
		{"fires", email("m1", "dana@acme.com", at), hook.Fire, ""},
		{"newsletter", email("m2", "news@acme.com", at, func(e *hook.Event) { e.ListHeader = "List-Id" }), hook.Skipped, hook.ReasonNewsletter},
		{"automatic reply", email("m3", "dana@acme.com", at, func(e *hook.Event) { e.AutoSubmitted = "auto-replied" }), hook.Skipped, hook.ReasonAutoReply},
		{"bounce", email("m4", "dana@acme.com", at, func(e *hook.Event) { e.ReturnPath = "<>" }), hook.Skipped, hook.ReasonBounce},
		{"spoofed sender", email("m5", "dana@acme.com", at, func(e *hook.Event) { e.Verified = false }), hook.Held, hook.ReasonNotVerified},
		{"a reply", email("m6", "dana@acme.com", at, func(e *hook.Event) { e.InReplyTo = "<m0>" }), hook.Skipped, hook.ReasonReply},
		{"own address", email("m7", "dana@acme.com", at, func(e *hook.Event) { e.OwnAddress = true }), hook.Skipped, hook.ReasonOwnAddress},
		{"late", email("m8", "dana@acme.com", at.Add(-3*time.Hour)), hook.Held, hook.ReasonLate},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			s := hookSim(t)
			s.mail(at, tc.ev)
			e := s.hookEvent(tc.ev.Key)
			if e.Decision != tc.decision || e.Reason != tc.reason || e.HookID != hookA {
				t.Fatalf("event = %s %q on %s, want %s %q", e.Decision, e.Reason, e.HookID, tc.decision, tc.reason)
			}
		})
	}
}

func TestHookLateMailAfterSleepIsOneInboxItem(t *testing.T) {
	s := hookSim(t)
	woke := t0.Add(4 * time.Hour)
	for _, k := range []string{"m1", "m2", "m3"} {
		s.mail(woke, email(k, "dana@acme.com", t0, func(e *hook.Event) { e.CaughtUp = true }))
	}
	held := s.activeHookItems(HookFaceHeld)
	if len(held) != 1 || len(held[0].Hook.EventIDs) != 3 || !strings.Contains(held[0].Title, "3 emails wait") ||
		!strings.Contains(held[0].Title, "slept") || held[0].BotID != bot {
		t.Fatalf("held items = %+v, want one item with 3 emails that arrived while the Mac slept", held)
	}
	if b, _ := s.m.Bot("testbot", bot); b.Health != HealthNeedsYou {
		t.Errorf("agent health = %s, want needs_you", b.Health)
	}
	// Sending one and dropping the rest settles the item.
	s.fire(woke.Add(time.Minute), held[0].Hook.EventIDs[0], FiredByPerson)
	s.feed(Input{At: woke.Add(2 * time.Minute), Kind: InputCommand, Command: &CommandInput{Kind: CommandHookDrop,
		Hook: &HookCommand{EventIDs: held[0].Hook.EventIDs[1:]}}})
	if got := s.activeHookItems(HookFaceHeld); len(got) != 0 {
		t.Fatalf("held items = %+v, want none left", got)
	}
}

func TestHookTheFourthMatchAfterThreeClicksFires(t *testing.T) {
	s := hookSim(t, func(h *HookRow) { h.ConfirmationsLeft = hook.Confirmations })
	at := t0
	for i := 1; i <= 3; i++ {
		at = at.Add(time.Minute)
		s.mail(at, email(fmt.Sprintf("m%d", i), fmt.Sprintf("p%d@acme.com", i), at))
	}
	waiting := s.activeHookItems(HookFaceConfirm)
	if len(waiting) != 3 || !strings.Contains(waiting[0].Title, "Send it to triage?") {
		t.Fatalf("confirm items = %+v, want 3 asking to send to triage", waiting)
	}
	// Send, Skip, Send: three clicks.
	s.fire(at.Add(time.Minute), s.hookEvent("m1").EventID, FiredByPerson)
	s.feed(Input{At: at.Add(2 * time.Minute), Kind: InputCommand, Command: &CommandInput{Kind: CommandHookDrop,
		Hook: &HookCommand{EventIDs: []string{s.hookEvent("m2").EventID}}}})
	s.fire(at.Add(3*time.Minute), s.hookEvent("m3").EventID, FiredByPerson)
	if h := s.hook(hookA); h.ConfirmationsLeft != 0 || h.LastFiredAt == nil {
		t.Fatalf("hook = %+v, want no confirmations left and a last fire", h)
	}
	if len(s.activeHookItems(HookFaceConfirm)) != 0 {
		t.Fatal("a confirm item is still open")
	}
	s.mail(at.Add(4*time.Minute), email("m4", "p4@acme.com", at.Add(4*time.Minute)))
	if e := s.hookEvent("m4"); e.Decision != hook.Fire {
		t.Fatalf("4th match = %s %q, want fire", e.Decision, e.Reason)
	}
	// An edit to the rule asks for the clicks again.
	s.feed(Input{At: at.Add(5 * time.Minute), Kind: InputCommand, Provider: "testbot", BotID: bot, Command: &CommandInput{Kind: CommandHookSave,
		Hook: &HookCommand{ID: hookA, Name: "Customer email", Kind: hook.KindEmail, SourceID: "mbx_1", Rule: hook.Rule{From: []string{"acme.com", "acme.io"}}}}})
	if h := s.hook(hookA); h.ConfirmationsLeft != hook.Confirmations || h.State != hook.StateOn {
		t.Fatalf("after an edit: %+v, want 3 confirmations again, still on", h)
	}
}

func TestHookTheEleventhFireInAnHourIsHeld(t *testing.T) {
	s := hookSim(t)
	at := t0
	for i := 1; i <= 11; i++ {
		at = at.Add(3 * time.Minute) // under the burst rule
		k := fmt.Sprintf("m%d", i)
		s.mail(at, email(k, fmt.Sprintf("p%d@acme.com", i), at))
	}
	for i := 1; i <= 10; i++ {
		if e := s.hookEvent(fmt.Sprintf("m%d", i)); e.Decision != hook.Fire {
			t.Fatalf("m%d = %s %q, want fire", i, e.Decision, e.Reason)
		}
	}
	if e := s.hookEvent("m11"); e.Decision != hook.Held || e.Reason != hook.ReasonOverLimit {
		t.Fatalf("m11 = %s %q, want held over the limit", e.Decision, e.Reason)
	}
	// An hour later the limit has room again.
	s.mail(at.Add(61*time.Minute), email("m12", "p12@acme.com", at.Add(61*time.Minute)))
	if e := s.hookEvent("m12"); e.Decision != hook.Fire {
		t.Fatalf("m12 = %s %q, want fire", e.Decision, e.Reason)
	}
}

func TestHookSenderCapAndDailyCap(t *testing.T) {
	s := hookSim(t, func(h *HookRow) { h.Limits.PerDay = 4 })
	at := t0
	for i := 1; i <= 4; i++ {
		at = at.Add(4 * time.Minute)
		s.mail(at, email(fmt.Sprintf("m%d", i), "dana@acme.com", at))
	}
	if e := s.hookEvent("m4"); e.Decision != hook.Held || e.Reason != hook.ReasonOverLimit {
		t.Fatalf("4th from one sender in an hour = %s %q, want held over the limit", e.Decision, e.Reason)
	}
	s.mail(at.Add(2*time.Hour), email("m5", "lee@acme.com", at.Add(2*time.Hour)))
	s.mail(at.Add(3*time.Hour), email("m6", "kim@acme.com", at.Add(3*time.Hour)))
	if e := s.hookEvent("m6"); e.Decision != hook.Held || e.Reason != hook.ReasonDailyCap {
		t.Fatalf("5th fire in a day = %s %q, want held over the daily cap", e.Decision, e.Reason)
	}
}

func TestHookBurstPausesTheHook(t *testing.T) {
	s := hookSim(t)
	at := t0
	for i := 1; i <= 11; i++ {
		at = at.Add(30 * time.Second)
		s.mail(at, email(fmt.Sprintf("m%d", i), fmt.Sprintf("p%d@acme.com", i), at))
	}
	if e := s.hookEvent("m11"); e.Decision != hook.Held || e.Reason != hook.ReasonBurst {
		t.Fatalf("m11 = %s %q, want held: burst", e.Decision, e.Reason)
	}
	if h := s.hook(hookA); h.State != hook.StatePaused || h.PausedReason != PausedBurst {
		t.Fatalf("hook = %s %s, want paused for the burst", h.State, h.PausedReason)
	}
	if p := s.activeHookItems(HookFacePaused); len(p) != 1 || !strings.Contains(p[0].Title, "Customer email paused") {
		t.Fatalf("paused items = %+v", p)
	}
	s.mail(at.Add(time.Second), email("m12", "p12@acme.com", at))
	if e := s.hookEvent("m12"); e.Decision != hook.Skipped || e.Reason != hook.ReasonPaused {
		t.Fatalf("after the pause = %s %q, want skipped: paused", e.Decision, e.Reason)
	}
}

func TestHookSendsFailingFiveTimesPauseTheHook(t *testing.T) {
	s := hookSim(t)
	at := t0
	for i := 1; i <= hook.MaxFailures; i++ {
		at = at.Add(5 * time.Minute)
		k := fmt.Sprintf("m%d", i)
		s.mail(at, email(k, fmt.Sprintf("p%d@acme.com", i), at))
		ev := s.hookEvent(k)
		s.fire(at, ev.EventID, FiredByHook)
		s.feed(Input{At: at.Add(time.Second), Kind: InputOutbox, BotID: bot, Outbox: &OutboxInput{Nonce: FireNonce(FireID(hookA, ev.EventID)),
			Result: SendRejected, Error: "testbot said no."}})
	}
	h := s.hook(hookA)
	if h.State != hook.StatePaused || h.PausedReason != PausedFailures || h.Failures != hook.MaxFailures {
		t.Fatalf("hook = %+v, want paused after 5 failures", h)
	}
	if f := s.activeHookItems(HookFaceFailed); len(f) != 1 || len(f[0].Hook.EventIDs) != 5 {
		t.Fatalf("failed items = %+v, want one item naming 5 sends", f)
	}
	// Turning it on again starts over.
	s.feed(Input{At: at.Add(time.Hour), Kind: InputCommand, Command: &CommandInput{Kind: CommandHookState, Hook: &HookCommand{ID: hookA, State: hook.StateOn}}})
	if h := s.hook(hookA); h.State != hook.StateOn || h.Failures != 0 || h.ConsentSeq == 0 {
		t.Fatalf("turned on = %+v", h)
	}
	if len(s.activeHookItems(HookFaceFailed))+len(s.activeHookItems(HookFacePaused)) != 0 {
		t.Fatal("turning on did not clear the failure items")
	}
}

func TestAHookSendStartsARunOnAnEvent(t *testing.T) {
	s := hookSim(t)
	s.mail(t0, email("m1", "dana@acme.com", t0))
	ev := s.hookEvent("m1")
	s.fire(t0, ev.EventID, FiredByHook)
	nonce := FireNonce(FireID(hookA, ev.EventID))
	if len(nonce) != 36 || nonce[14] != '4' {
		t.Fatalf("nonce %q is not a version 4 UUID", nonce)
	}
	s.entry(t0.Add(2*time.Second), sentPrompt("t1u", nonce, "Semper hook"))
	runs := s.runs()
	if len(runs) != 1 || runs[0].Trigger != "event" || runs[0].HookID != hookA {
		t.Fatalf("runs = %+v, want one started by the hook", runs)
	}
	// The divider names it like a routine (DECISIONS 216): "Hook: Customer email".
	if sb := runs[0].StartedBy; sb == nil || *sb != (RunStarter{Kind: StarterHook, ID: hookA, Name: "Customer email"}) {
		t.Fatalf("started by = %+v, want the hook by its name", sb)
	}
	if m, _ := s.m.Message("testbot", bot, "t1u"); m.HookID != hookA {
		t.Fatalf("message hook = %q", m.HookID)
	}
	if e := s.hookEvent("m1"); e.FireNonce != nonce || e.FiredBy != FiredByHook {
		t.Fatalf("event = %+v", e)
	}
}

func TestAMailboxSignedOutIsOneInboxItem(t *testing.T) {
	s := newSim(t)
	out := func(at time.Time, health string) {
		s.feed(Input{At: at, Kind: InputProvider, Hook: &HookInput{Type: HookInputMailbox, MailboxID: "mbx_1", Address: "me@gmail.com", Health: health}})
	}
	out(t0, MailboxSignedOut)
	out(t0.Add(time.Minute), MailboxSignedOut)
	items := s.activeHookItems(HookFaceMailbox)
	if len(items) != 1 || items[0].Title != "Your mailbox me@gmail.com is signed out" {
		t.Fatalf("items = %+v, want one", items)
	}
	out(t0.Add(time.Hour), MailboxOK)
	if len(s.activeHookItems(HookFaceMailbox)) != 0 {
		t.Fatal("signing in again did not clear it")
	}
}

func TestRemovingAHookDropsWhatWaits(t *testing.T) {
	s := hookSim(t, func(h *HookRow) { h.ConfirmationsLeft = 3 })
	s.mail(t0, email("m1", "dana@acme.com", t0))
	s.mail(t0, email("m2", "lee@acme.com", t0, func(e *hook.Event) { e.Verified = false }))
	s.feed(Input{At: t0.Add(time.Minute), Kind: InputCommand, Command: &CommandInput{Kind: CommandHookRemove, Hook: &HookCommand{ID: hookA}}})
	if h := s.hook(hookA); !h.Removed || h.State != hook.StateOff {
		t.Fatalf("hook = %+v", h)
	}
	if n := len(s.m.ActiveHookInterrupts()); n != 0 {
		t.Fatalf("%d hook items still open", n)
	}
	if e := s.hookEvent("m2"); e.DroppedAt == nil {
		t.Fatal("held mail was not dropped")
	}
	// Mail after the removal is not recorded at all.
	s.mail(t0.Add(time.Hour), email("m3", "dana@acme.com", t0.Add(time.Hour)))
	if _, ok := s.m.HookEvent(HookEventID("mbx_1", "m3")); ok {
		t.Fatal("a removed hook recorded mail")
	}
}

func TestPauseAllHooks(t *testing.T) {
	s := hookSim(t)
	s.m.Apply(Event{Hook: &HookRow{ID: "hook_b", Name: "Webhook", Kind: hook.KindWebhook, Provider: "hermes", BotID: "h1", State: hook.StateOn, Position: 1}})
	s.feed(Input{At: t0, Kind: InputCommand, Command: &CommandInput{Kind: CommandHookState, Hook: &HookCommand{All: true}}})
	for _, h := range s.m.Hooks() {
		if h.State != hook.StatePaused || h.PausedReason != PausedAll {
			t.Fatalf("hook %s = %s %s, want paused by pause all", h.ID, h.State, h.PausedReason)
		}
	}
}

func TestTheFirstMatchingHookWins(t *testing.T) {
	s := hookSim(t)
	s.m.Apply(Event{Hook: &HookRow{ID: "hook_b", Name: "Billing", Kind: hook.KindEmail, SourceID: "mbx_1", Rule: hook.Rule{From: []string{"acme.com"}},
		Provider: "testbot", BotID: bot, State: hook.StateOn, Position: 1, Limits: hook.DefaultLimits()}})
	s.mail(t0, email("m1", "dana@acme.com", t0))
	if e := s.hookEvent("m1"); e.HookID != hookA || len(e.AlsoMatched) != 1 || e.AlsoMatched[0] != "hook_b" {
		t.Fatalf("event = %s also %v, want %s also hook_b", e.HookID, e.AlsoMatched, hookA)
	}
	// The same email again is one event.
	if evs := s.mail(t0.Add(time.Minute), email("m1", "dana@acme.com", t0)); len(evs) != 0 {
		t.Fatalf("a duplicate gave %v", types(evs))
	}
}

func TestAPausedHookLetsTheNextOneMatch(t *testing.T) {
	s := hookSim(t, func(h *HookRow) { h.State, h.PausedReason = hook.StatePaused, PausedByPerson })
	s.m.Apply(Event{Hook: &HookRow{ID: "hook_b", Name: "Billing", Kind: hook.KindEmail, SourceID: "mbx_1", Rule: hook.Rule{From: []string{"acme.com"}},
		Provider: "testbot", BotID: bot, State: hook.StateOn, Position: 1, Limits: hook.DefaultLimits(), ConfirmationsLeft: 0}})
	s.mail(t0, email("m1", "dana@acme.com", t0, func(e *hook.Event) { e.HookIDs = []string{"hook_b"} }))
	if e := s.hookEvent("m1"); e.HookID != "hook_b" || e.Decision != hook.Fire {
		t.Fatalf("event went to %s as %s, want hook_b to fire", e.HookID, e.Decision)
	}
	// A hook paused after the mailbox matched it: skipped, and the log says so.
	s.mail(t0, email("m2", "dana@other.example", t0, func(e *hook.Event) { e.HookIDs = []string{hookA} }))
	if e := s.hookEvent("m2"); e.HookID != hookA || e.Decision != hook.Skipped || e.Reason != hook.ReasonRuleChanged {
		t.Fatalf("event %s %s %s", e.HookID, e.Decision, e.Reason)
	}
	s.mail(t0, email("m3", "dana@acme.com", t0, func(e *hook.Event) { e.HookIDs = []string{hookA} }))
	if e := s.hookEvent("m3"); e.HookID != "hook_b" {
		t.Fatalf("m3 went to %s, want the hook that is on", e.HookID)
	}
}

// TestHooksOnSQLiteReplayAndSendNothing runs hooks through the writer on
// SQLite, then replays: every hook, event and decision comes back the same,
// and the outbox is untouched.
func TestHooksOnSQLiteReplayAndSendNothing(t *testing.T) {
	ctx := context.Background()
	db := openDB(t)
	w, now := sqlWriter(t, db)
	*now = t0
	if err := w.RecordRoster(ctx, "testbot", []provider.Bot{{ID: bot, Name: "triage", Raw: json.RawMessage(`{}`)}}); err != nil {
		t.Fatal(err)
	}
	save := CommandInput{Kind: CommandHookSave, Hook: &HookCommand{ID: hookA, Name: "Customer email", Kind: hook.KindEmail, SourceID: "mbx_1",
		Rule: hook.Rule{From: []string{"acme.com"}}, Note: "Answer this customer.", Limits: hook.DefaultLimits()}}
	h, err := w.RecordHook(ctx, "testbot", bot, save, "")
	if err != nil || h.State != hook.StateOff || h.ConfirmationsLeft != 3 || h.Include != hook.IncludeFirstLines {
		t.Fatalf("saved %+v, %v", h, err)
	}
	if _, err := w.RecordHook(ctx, "testbot", bot, save, "stale"); err != ErrStaleHook {
		t.Fatalf("stale edit: %v, want ErrStaleHook", err)
	}
	*now = t0.Add(time.Minute)
	if _, err := w.RecordHook(ctx, "testbot", bot, CommandInput{Kind: CommandHookState, Hook: &HookCommand{ID: hookA, State: hook.StateOn}}, h.Version); err != nil {
		t.Fatal(err)
	}
	*now = t0.Add(2 * time.Minute)
	evs := []hook.Event{email("m1", "dana@acme.com", *now), email("m2", "lee@acme.com", *now, func(e *hook.Event) { e.Verified = false })}
	cur := HookCursor{SourceID: "mbx_1", Folder: hook.Inbox, UIDValidity: 7, LastUID: 42}
	if err := w.RecordMail(ctx, evs, &cur); err != nil {
		t.Fatal(err)
	}
	if err := w.RecordMail(ctx, evs, nil); err != nil { // the same mail again records nothing
		t.Fatal(err)
	}
	if c, ok, err := ReadHookCursor(ctx, db.Reader(), "mbx_1", hook.Inbox); err != nil || !ok || c.LastUID != 42 || c.UIDValidity != 7 {
		t.Fatalf("cursor = %+v %v %v", c, ok, err)
	}
	m1 := HookEventID("mbx_1", "m1")
	fid := FireID(hookA, m1)
	row, err := w.RecordSend(ctx, "testbot", bot, CommandInput{Kind: CommandSend, Nonce: FireNonce(fid), ClientRequestID: fid, Text: "hi",
		HookID: hookA, HookEventID: m1, HookBy: FiredByPerson})
	if err != nil || row.State != OutboxQueued {
		t.Fatalf("send: %+v %v", row, err)
	}
	if err := w.RecordHookInput(ctx, HookInput{Type: HookInputMailbox, MailboxID: "mbx_1", Address: "me@gmail.com", Health: MailboxSignedOut}); err != nil {
		t.Fatal(err)
	}
	ev, ok, err := HookEventByID(ctx, db.Reader(), m1)
	if err != nil || !ok || ev.FiredBy != FiredByPerson || ev.Event.Subject != "Invoice m1" {
		t.Fatalf("event m1 = %+v %v %v", ev, ok, err)
	}
	outbox := func() int {
		var n int
		if err := db.Reader().QueryRowContext(ctx, `SELECT COUNT(*) FROM outbox`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	before, sent := dumpSQL(t, db), outbox()
	if !bytes.Contains(before, []byte(`"face": "held"`)) || !bytes.Contains(before, []byte(`"face": "mailbox"`)) {
		t.Fatalf("dump lacks the held and mailbox items:\n%s", before)
	}
	if err := w.Replay(ctx); err != nil {
		t.Fatal(err)
	}
	if after := dumpSQL(t, db); !bytes.Equal(before, after) {
		diffLines(t, string(before), string(after))
	}
	if outbox() != sent {
		t.Fatal("replay touched the outbox")
	}
	if c, ok, _ := ReadHookCursor(ctx, db.Reader(), "mbx_1", hook.Inbox); !ok || c.LastUID != 42 {
		t.Fatal("replay touched the mailbox cursor")
	}
}
