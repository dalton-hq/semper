package engine

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dalton-hq/semper/internal/duty"
	"github.com/dalton-hq/semper/internal/provider"
	"github.com/dalton-hq/semper/internal/provider/grokofficial/normalize"
)

// Runs of the person's own scripts that reached Semper after they ended
// (DECISIONS 384, 385).

const script = "backup"

func scriptEntry(t *testing.T, at time.Time, c normalize.Call) provider.RawEntry {
	t.Helper()
	c.Agent, c.AtMS, c.NoWords = script, at.UnixMilli(), true
	if c.Chat == "" {
		c.Chat = "bkp5n1"
	}
	if c.Kind == normalize.KindCheckIn {
		c.ChatTitle, c.Job, c.RunTitle = c.Chat, true, c.Chat
	}
	raw, err := json.Marshal(c)
	if err != nil {
		t.Fatal(err)
	}
	return provider.RawEntry{Provider: "local", BotID: script, EntryID: c.ID, JSON: raw}
}

func began(t *testing.T, run string, at time.Time) provider.RawEntry {
	return scriptEntry(t, at, normalize.Call{Kind: normalize.KindCheckIn, ID: "chk_" + run, Run: run})
}

func ended(t *testing.T, run string, at time.Time, status, summary string) provider.RawEntry {
	return scriptEntry(t, at, normalize.Call{Kind: normalize.KindReport, ID: "rep_" + run, Run: run, Status: status, Summary: summary})
}

// see feeds entries that Semper saw at one moment, whenever they happened.
func (s *sim) see(seen time.Time, entries ...provider.RawEntry) (evs []Event) {
	s.t.Helper()
	for _, e := range entries {
		canonical, hash := canonicalize(e.JSON)
		evs = append(evs, s.feed(Input{At: seen, Kind: InputRaw, Provider: e.Provider, BotID: e.BotID, Entry: &RawInput{EntryID: e.EntryID, ContentHash: hash, JSON: canonical}})...)
	}
	return evs
}

func (s *sim) waits(kind string) []InterruptRow {
	return slices.DeleteFunc(s.interrupts(kind), func(in InterruptRow) bool { return !in.Active() })
}

func TestALateRunHasItsOwnTimes(t *testing.T) {
	s := newSim(t)
	start, end, seen := t0, t0.Add(12*time.Minute), t0.Add(6*time.Hour)
	s.see(seen, began(t, "nightone01", start), ended(t, "nightone01", end, "failed", "disk full (exit code 1)"))
	runs := s.runs()
	if len(runs) != 1 || runs[0].State != RunFailed || !runs[0].OpenedAt.Equal(start) || !runs[0].LastActivityAt.Equal(end) || runs[0].ClosedAt == nil || !runs[0].ClosedAt.Equal(end) {
		t.Fatalf("runs = %+v", runs)
	}
	if in := s.waits(KindFailedRun); len(in) != 1 || !in[0].CreatedAt.Equal(end) || in[0].Title != "disk full (exit code 1)" {
		t.Errorf("the Inbox has %+v, want it once, with when it failed", in)
	}
	if b, _ := s.m.Bot("local", script); b.LastActivityAt == nil || !b.LastActivityAt.Equal(end) {
		t.Errorf("the bot was last at work %v", b.LastActivityAt)
	}
	if c, _ := s.m.Chat("local", script, "bkp5n1"); !c.OpenedAt.Equal(start) || !c.LastActivityAt.Equal(end) {
		t.Errorf("its chat = %+v", c)
	}
	for _, m := range s.m.messages {
		if m.At.After(end) {
			t.Errorf("%q says %v, when it reached Semper", m.Text, m.At)
		}
	}
}

// Semper closed in the middle of a run, and opened hours after it ended: the
// run that Semper saw begin is the one that ended.
func TestARunThatWasGoingWhenSemperClosed(t *testing.T) {
	for _, quiet := range []bool{false, true} {
		s := newSim(t)
		s.see(t0, began(t, "nightone01", t0))
		end, seen := t0.Add(5*time.Hour), t0.Add(9*time.Hour)
		if quiet { // it was taken as over before its end came
			s.feed(Input{At: seen, Kind: InputClock, Provider: "local", BotID: script, Clock: &ClockInput{Reason: ClockQuiet, RunID: s.runs()[0].ID}})
			if s.runs()[0].State != RunSettled {
				t.Fatal("the run did not go quiet")
			}
		}
		s.see(seen, ended(t, "nightone01", end, "done", "412 files copied"))
		if runs := s.runs(); len(runs) != 1 || runs[0].State != RunSucceeded || !runs[0].ClosedAt.Equal(end) || !runs[0].OpenedAt.Equal(t0) || runs[0].Summary != "412 files copied" {
			t.Errorf("quiet %v: runs = %+v", quiet, runs)
		}
	}
}

// A long run says where it is once Semper opened again: it works, it did not
// end without a report.
func TestARunThatWasTakenAsOverGoesOn(t *testing.T) {
	s := newSim(t)
	s.see(t0, began(t, "nightone01", t0))
	s.feed(Input{At: t0.Add(3 * time.Hour), Kind: InputClock, Provider: "local", BotID: script, Clock: &ClockInput{Reason: ClockQuiet, RunID: s.runs()[0].ID}})
	s.see(t0.Add(3*time.Hour), scriptEntry(t, t0.Add(3*time.Hour), normalize.Call{Kind: normalize.KindReport, ID: "rep_still0001", Run: "nightone01", Status: "working", Summary: "Still running after 3 hours."}))
	if runs := s.runs(); len(runs) != 1 || runs[0].State != RunRunning || runs[0].ClosedAt != nil {
		t.Errorf("runs = %+v", runs)
	}
	if b, _ := s.m.Bot("local", script); b.Health != HealthWorking {
		t.Errorf("health = %s", b.Health)
	}
}

// The late run of a job that runs again right now ends itself, and nothing else.
func TestALateRunLeavesTheOneAtWorkAlone(t *testing.T) {
	s := newSim(t)
	now := t0.Add(8 * time.Hour)
	s.see(now, began(t, "now0000001", now))
	s.see(now.Add(time.Second), began(t, "nightone01", t0), ended(t, "nightone01", t0.Add(time.Minute), "done", "old"))
	runs := s.runs()
	if len(runs) != 2 || runs[0].State != RunSucceeded || runs[1].State != RunRunning || !runs[1].OpenedAt.Equal(now) {
		t.Fatalf("runs = %+v", runs)
	}
	if c, _ := s.m.Chat("local", script, "bkp5n1"); !c.LastActivityAt.Equal(now) {
		t.Errorf("the chat was last at work %v", c.LastActivityAt)
	}
}

// A word from the middle of a run that comes after its last one changes
// nothing: the run stays over.
func TestAWordFromTheMiddleComesLast(t *testing.T) {
	s := newSim(t)
	s.see(t0, began(t, "nightone01", t0), ended(t, "nightone01", t0.Add(time.Hour), "failed", "disk full"))
	s.see(t0.Add(2*time.Hour), scriptEntry(t, t0.Add(time.Minute), normalize.Call{Kind: normalize.KindReport, ID: "rep_middle001", Run: "nightone01", Status: "working", Summary: "Halfway"}))
	if runs := s.runs(); len(runs) != 1 || runs[0].State != RunFailed || runs[0].Summary != "disk full" || !runs[0].ClosedAt.Equal(t0.Add(time.Hour)) || len(s.waits(KindFailedRun)) != 1 {
		t.Errorf("runs = %+v", runs)
	}
}

// A script that says itself how it went, and then fails: one run, that failed.
func TestARunThatReportsTwiceIsOneRun(t *testing.T) {
	s := newSim(t)
	said := scriptEntry(t, t0.Add(time.Minute), normalize.Call{Kind: normalize.KindReport, ID: "rep_itsownword", Run: "nightone01", Status: "done", Summary: "Copied 312 files"})
	s.see(t0, began(t, "nightone01", t0), said, ended(t, "nightone01", t0.Add(2*time.Minute), "failed", "the clean-up broke (exit code 1)"))
	if runs := s.runs(); len(runs) != 1 || runs[0].State != RunFailed || runs[0].Summary != "the clean-up broke (exit code 1)" {
		t.Errorf("runs = %+v", runs)
	}
	if in := s.waits(KindFailedRun); len(in) != 1 {
		t.Errorf("the Inbox has %+v", in)
	}
}

// A run that said it failed and then goes on takes its card with it: what it
// says next is what is so.
func TestARunThatGoesOnAfterItFailedLeavesNoCard(t *testing.T) {
	for _, chat := range []string{"", "clean1"} { // a job's chat, and one that is not
		for _, next := range []string{"blocked", "failed", "done"} {
			s := newSim(t)
			say := func(kind, id, status, words string, at time.Time) provider.RawEntry {
				return scriptEntry(t, at, normalize.Call{Kind: kind, ID: id, Run: "nightone01", Chat: chat, Status: status, Summary: words})
			}
			if chat == "" {
				s.see(t0, began(t, "nightone01", t0))
			}
			s.see(t0, say(normalize.KindReport, "rep_first00001", "failed", "no disk", t0.Add(time.Minute)))
			if in := s.waits(KindFailedRun); len(in) != 1 || in[0].Title != "no disk" {
				t.Fatalf("it failed, and the Inbox has %+v", in)
			}
			s.see(t0, say(normalize.KindReport, "rep_second0001", next, "Which disk?", t0.Add(2*time.Minute)))
			in := s.waits(KindFailedRun)
			if next == "failed" && (len(in) != 1 || in[0].Title != "Which disk?") || next != "failed" && len(in) != 0 {
				t.Errorf("chat %q, then %s: the Inbox has %+v", chat, next, in)
			}
			if asks := s.waits(KindQuestion); next == "blocked" && len(asks) != 1 {
				t.Errorf("chat %q: it is blocked, and asks %+v", chat, asks)
			}
		}
	}
}

// A job that fails every night has one card: the newest failure.
func TestAJobThatKeepsFailingIsOneCard(t *testing.T) {
	s := newSim(t)
	seen := t0.AddDate(0, 0, 100)
	for i := range 100 {
		run, at := fmt.Sprintf("night%05d", i), t0.AddDate(0, 0, i)
		s.see(seen, began(t, run, at), ended(t, run, at.Add(time.Minute), "failed", fmt.Sprintf("night %d failed", i)))
	}
	in := s.waits(KindFailedRun)
	if len(in) != 1 || in[0].Title != "night 99 failed" {
		t.Fatalf("the Inbox has %d cards: %+v", len(in), in)
	}
	// Another job of the same bot has a card of its own.
	b, e := began(t, "other00001", t0), scriptEntry(t, t0.Add(time.Minute), normalize.Call{Kind: normalize.KindReport, ID: "rep_other00001", Run: "other00001", Chat: "clean1", Status: "failed", Summary: "clean-up failed"})
	b = scriptEntry(t, t0, normalize.Call{Kind: normalize.KindCheckIn, ID: b.EntryID, Run: "other00001", Chat: "clean1"})
	s.see(seen, b, e)
	if in := s.waits(KindFailedRun); len(in) != 2 {
		t.Errorf("two jobs fail, and the Inbox has %+v", in)
	}
	// The next night it works, and its card goes.
	s.see(seen, began(t, "night00100", seen), ended(t, "night00100", seen.Add(time.Minute), "done", "ok"))
	if in := s.waits(KindFailedRun); len(in) != 1 || in[0].Title != "clean-up failed" {
		t.Errorf("after it worked: %+v", in)
	}
}

// What is older says nothing of what came after it.
func TestALateRunDoesNotSpeakForANewerOne(t *testing.T) {
	s := newSim(t)
	now := t0.Add(8 * time.Hour)
	s.see(now, began(t, "now0000001", now), ended(t, "now0000001", now.Add(time.Minute), "failed", "failed now"))
	s.see(now.Add(time.Hour), began(t, "nightone01", t0), ended(t, "nightone01", t0.Add(time.Minute), "done", "went well last night"))
	if in := s.waits(KindFailedRun); len(in) != 1 || in[0].Title != "failed now" {
		t.Errorf("an old success took the newer failure away: %+v", in)
	}
	s.see(now.Add(time.Hour), began(t, "nighttwo02", t0.Add(time.Hour)), ended(t, "nighttwo02", t0.Add(2*time.Hour), "failed", "failed last night"))
	if in := s.waits(KindFailedRun); len(in) != 1 || in[0].Title != "failed now" {
		t.Errorf("an old failure stands beside the newer one, or in its place: %+v", in)
	}
}

// A deadline is met by when the run ended, not by when Semper heard of it.
func TestADeadlineIsJudgedByWhenTheRunEnded(t *testing.T) {
	due := time.Date(2026, 11, 20, 3, 0, 0, 0, time.UTC)
	of := func(end time.Time, status string) (*sim, WindowsOf) {
		s := newSim(t)
		s.feed(Input{At: due.AddDate(0, 0, -2), Kind: InputCommand, Provider: "local", BotID: script, Command: &CommandInput{Kind: CommandDutyUpsert, Duty: &DutyCommand{
			ID: "backup-nightly", Name: "Nightly backup", Schedule: "0 3 * * *", TimeZone: "UTC", GraceMs: time.Hour.Milliseconds(), LookbackMs: time.Hour.Milliseconds(), Expect: duty.ExpectReceiptOK}}})
		morning := due.Add(6 * time.Hour)
		s.feed(Input{At: morning, Kind: InputClock, Provider: "local", BotID: script, Clock: &ClockInput{Reason: ClockWindow, DutyID: "backup-nightly", WindowDue: &due, Due: due.Add(time.Hour)}})
		if len(s.waits(KindMissedDuty)) != 1 {
			t.Fatal("nothing was missed before the run came")
		}
		e := scriptEntry(t, end, normalize.Call{Kind: normalize.KindReport, ID: "rep_nightone01", Run: "nightone01", Status: status, Summary: "x", Deadline: "backup-nightly"})
		s.see(morning, began(t, "nightone01", end.Add(-time.Minute)), e)
		return s, func() DutyWindowRow { w, _ := s.m.Window("backup-nightly", due); return w }
	}
	if s, w := of(due.Add(10*time.Minute), "done"); w().State != WindowMet || len(s.waits(KindMissedDuty)) != 0 {
		t.Errorf("in time: %+v", w())
	}
	if s, w := of(due.Add(2*time.Hour), "done"); w().State != WindowMissed || len(s.waits(KindMissedDuty)) != 0 {
		t.Errorf("done too late: %+v, %+v", w(), s.waits(KindMissedDuty))
	}
	if s, w := of(due.Add(10*time.Minute), "failed"); w().State != WindowMissed || len(s.waits(KindMissedDuty)) != 1 {
		t.Errorf("failed in time: %+v", w())
	}
}

// WindowsOf reads a duty's window.
type WindowsOf func() DutyWindowRow

// The count of runs that are not here stands in the run it came with.
func TestTheCountStandsInItsRun(t *testing.T) {
	s := newSim(t)
	seen := t0.Add(9 * time.Hour)
	gone := scriptEntry(t, t0, normalize.Call{Kind: normalize.KindGone, ID: "gone_nightone01", Run: "nightone01", Gone: 37})
	s.see(seen, began(t, "nightone01", t0), gone, ended(t, "nightone01", t0.Add(time.Minute), "done", "ok"))
	m, ok := s.m.Message("local", script, "gone_nightone01")
	if runs := s.runs(); !ok || len(runs) != 1 || m.RunID != runs[0].ID || !strings.Contains(m.Text, "37 older runs") || runs[0].Summary != "ok" || runs[0].State != RunSucceeded {
		t.Errorf("note %+v in %+v", m, s.runs())
	}
}

// What came late is an input like any other: a rebuild gives the same rows,
// and so does the same page again after a crash.
func TestLateRunsRebuildTheSame(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	store := NewMemStore()
	now := t0.Add(20 * time.Hour)
	w := NewWriter(WriterOptions{Store: store, Now: func() time.Time { return now }})
	go w.Run(ctx)
	page := func(entries ...provider.RawEntry) {
		t.Helper()
		if err := w.RecordPage(ctx, "local", script, provider.Page{Entries: entries, Once: true}); err != nil {
			t.Fatal(err)
		}
	}
	page(began(t, "now0000001", now))
	late := []provider.RawEntry{began(t, "nightone01", t0), ended(t, "nightone01", t0.Add(time.Minute), "failed", "disk full")}
	page(late...)
	page(began(t, "nighttwo02", t0.Add(time.Hour)), ended(t, "nighttwo02", t0.Add(2*time.Hour), "failed", "disk still full"))
	page(ended(t, "now0000001", now.Add(time.Minute), "done", "copied"))
	inputs := len(store.Inputs())
	before, err := store.Model().Dump()
	if err != nil {
		t.Fatal(err)
	}
	// Once: a report Semper has stays as it is, though this one says another time.
	page(append(late, began(t, "nightone01", t0.Add(3*time.Minute)), ended(t, "nightone01", t0.Add(4*time.Minute), "done", "another word"))...)
	if n := len(store.Inputs()); n != inputs {
		t.Errorf("the same run twice made %d inputs more", n-inputs)
	}
	if err := w.Replay(ctx); err != nil {
		t.Fatal(err)
	}
	after, err := store.Model().Dump()
	if err != nil {
		t.Fatal(err)
	}
	if string(before) != string(after) {
		diffLines(t, string(before), string(after))
		t.Error("a rebuild gives other rows")
	}
}
