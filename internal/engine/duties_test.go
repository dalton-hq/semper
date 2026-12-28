package engine

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/dalton-hq/semper/internal/provider"
)

// Duties in the reducer (ARCHITECTURE 8.4): defined by commands, decided by
// runs and by window timers, replayed from inputs like everything else.

var day0 = time.Date(2026, 11, 12, 0, 0, 0, 0, time.UTC) // a Thursday

func at(d time.Duration) time.Time { return day0.Add(d) }

func dailyDuty() DutyCommand {
	return DutyCommand{ID: "blog-daily", Name: "Daily post drafted", Schedule: "0 10 * * *", TimeZone: "UTC",
		GraceMs: (15 * time.Minute).Milliseconds(), LookbackMs: (2 * time.Hour).Milliseconds(), Expect: "receipt_ok"}
}

func (s *sim) defineDuty(when time.Time, d DutyCommand) []Event {
	s.t.Helper()
	if _, ok := s.m.Bot("testbot", bot); !ok {
		s.feed(Input{At: when, Kind: InputRoster, Roster: []provider.Bot{{ID: bot, Name: "blog"}}})
	}
	return s.feed(Input{At: when, Kind: InputCommand, BotID: bot, Command: &CommandInput{Kind: CommandDutyUpsert, Duty: &d}})
}

func (s *sim) deleteDuty(when time.Time, id string) []Event {
	s.t.Helper()
	return s.feed(Input{At: when, Kind: InputCommand, BotID: bot, Command: &CommandInput{Kind: CommandDutyDelete, Duty: &DutyCommand{ID: id}}})
}

// window fires the window timer of a due time at `when`.
func (s *sim) window(when time.Time, dutyID string, due time.Time, grace time.Duration) []Event {
	s.t.Helper()
	return s.feed(Input{At: when, Kind: InputClock, Clock: &ClockInput{Reason: ClockWindow, DutyID: dutyID, WindowDue: &due, Due: due.Add(grace)}})
}

func dutyReceipt(text, status, summary, duty string) string {
	b, _ := json.Marshal(map[string]any{"v": 1, "status": status, "summary": summary, "duty": duty})
	return text + "\n```semper-receipt\n" + string(b) + "\n```"
}

func (s *sim) duty(id string) DutyRow {
	s.t.Helper()
	d, ok := s.m.Duty(id)
	if !ok {
		s.t.Fatalf("no duty %s", id)
	}
	return d
}

func (s *sim) win(id string, due time.Time) (DutyWindowRow, bool) { return s.m.Window(id, due) }

func hasType(events []Event, typ string) bool {
	for _, e := range events {
		if e.Type == typ {
			return true
		}
	}
	return false
}

func TestDefiningADutyIsACommand(t *testing.T) {
	s := newSim(t)
	ev := s.defineDuty(at(8*time.Hour), dailyDuty())
	if !hasType(ev, EvDutyDefined) {
		t.Fatalf("events %v", types(ev))
	}
	d := s.duty("blog-daily")
	if d.BotID != bot || d.Provider != "testbot" || d.Name != "Daily post drafted" || d.Grace != 15*time.Minute || d.Lookback != 2*time.Hour {
		t.Errorf("duty %+v", d)
	}
	if !d.CreatedAt.Equal(at(8*time.Hour)) || !d.ActiveFrom.Equal(at(8*time.Hour)) {
		t.Errorf("created %s, active from %s", d.CreatedAt, d.ActiveFrom)
	}

	// A new name keeps the record going.
	renamed := dailyDuty()
	renamed.Name = "Post drafted"
	s.defineDuty(at(9*time.Hour), renamed)
	d = s.duty("blog-daily")
	if d.Name != "Post drafted" || !d.ActiveFrom.Equal(at(8*time.Hour)) || !d.UpdatedAt.Equal(at(9*time.Hour)) || !d.CreatedAt.Equal(at(8*time.Hour)) {
		t.Errorf("after a rename: %+v", d)
	}
	// A new schedule starts counting again.
	moved := renamed
	moved.Schedule = "0 11 * * *"
	s.defineDuty(at(10*time.Hour), moved)
	if d = s.duty("blog-daily"); !d.ActiveFrom.Equal(at(10 * time.Hour)) {
		t.Errorf("after a new schedule, active from %s", d.ActiveFrom)
	}

	// A command Semper cannot read changes nothing.
	broken := dailyDuty()
	broken.ID, broken.Schedule = "other", "not a cron"
	if ev := s.defineDuty(at(11*time.Hour), broken); len(ev) != 0 {
		t.Errorf("a broken duty made %v", types(ev))
	}
	if _, ok := s.m.Duty("other"); ok {
		t.Error("a broken duty was saved")
	}
}

func TestARunClosingInsideTheWindowMarksItMet(t *testing.T) {
	s := newSim(t)
	s.defineDuty(at(-24*time.Hour), dailyDuty())
	due := at(10 * time.Hour)
	ev := s.entry(at(9*time.Hour+50*time.Minute), say("t1s1", dutyReceipt("Done.", "ok", "Drafted the post", "blog-daily")))
	if !hasType(ev, EvDutyMet) {
		t.Fatalf("events %v", types(ev))
	}
	w, ok := s.win("blog-daily", due)
	if !ok || w.State != WindowMet || w.RunID != s.runs()[0].ID || w.DecidedAt == nil || !w.DecidedAt.Equal(at(9*time.Hour+50*time.Minute)) {
		t.Fatalf("window %+v", w)
	}
	// The timer at due + grace then does nothing.
	if ev := s.window(due.Add(15*time.Minute), "blog-daily", due, 15*time.Minute); len(ev) != 0 {
		t.Errorf("the timer after a met window made %v", types(ev))
	}
	if len(s.interrupts(KindMissedDuty)) != 0 {
		t.Error("a met window raised a missed interrupt")
	}
}

func TestNoRunByTheGraceRaisesMissedAndALateRunClearsIt(t *testing.T) {
	s := newSim(t)
	s.defineDuty(at(-24*time.Hour), dailyDuty())
	due := at(10 * time.Hour)
	fired := due.Add(15 * time.Minute)
	ev := s.window(fired.Add(3*time.Second), "blog-daily", due, 15*time.Minute)
	if !hasType(ev, EvDutyMissed) || !hasType(ev, EvInterruptRaised) {
		t.Fatalf("events %v", types(ev))
	}
	w, _ := s.win("blog-daily", due)
	if w.State != WindowMissed || w.DecidedAt == nil || !w.DecidedAt.Equal(fired) {
		t.Errorf("window %+v: decided at the scheduled time, not when the timer arrived", w)
	}
	ints := s.interrupts(KindMissedDuty)
	if len(ints) != 1 {
		t.Fatalf("missed interrupts: %d", len(ints))
	}
	in := ints[0]
	if in.ID != ID("int", "missed", "blog-daily", due.Format(time.RFC3339)) || in.DutyID != "blog-daily" || in.Title != "Daily post drafted" ||
		in.DutyDueAt == nil || !in.DutyDueAt.Equal(due) || !in.CreatedAt.Equal(fired) || in.State != IntOpen || in.BotID != bot {
		t.Errorf("interrupt %+v", in)
	}
	if h := s.bot().Health; h != HealthMissed {
		t.Errorf("health %s, want missed", h)
	}
	// Repeated, the timer does nothing.
	if ev := s.window(fired.Add(time.Minute), "blog-daily", due, 15*time.Minute); len(ev) != 0 {
		t.Errorf("a repeated timer made %v", types(ev))
	}

	// A late run clears the interrupt; the window stays missed, with the run.
	s.entry(at(11*time.Hour), say("t1s1", dutyReceipt("Done, late.", "ok", "Drafted the post", "blog-daily")))
	in, _ = s.m.Interrupt(in.ID)
	if in.State != IntResolved || in.Resolution != "landed_late" || !in.ResolvedAt.Equal(at(11*time.Hour)) {
		t.Errorf("after the late run: %+v", in)
	}
	w, _ = s.win("blog-daily", due)
	if w.State != WindowMissed || w.RunID == "" {
		t.Errorf("window after the late run %+v", w)
	}
	// Missed in the last 24 h: the agent still shows it, until the health timer.
	if h := s.bot().Health; h != HealthMissed {
		t.Errorf("health %s, want missed for 24 h", h)
	}
	s.feed(Input{At: fired.Add(24 * time.Hour), Kind: InputClock, Clock: &ClockInput{Reason: ClockHealth, BotID: bot, Due: fired.Add(24 * time.Hour)}})
	if h := s.bot().Health; h != HealthIdle {
		t.Errorf("health %s after 24 h, want idle", h)
	}
}

func TestARunInTheWindowReadAfterTheMissIsMet(t *testing.T) {
	// Semper was down: the timer fired on start, before the poller read the run.
	s := newSim(t)
	s.defineDuty(at(-24*time.Hour), dailyDuty())
	due := at(10 * time.Hour)
	s.window(at(12*time.Hour), "blog-daily", due, 15*time.Minute)
	s.entrySeen(at(9*time.Hour+50*time.Minute), at(12*time.Hour+time.Minute), say("t1s1", dutyReceipt("Done.", "ok", "Drafted", "blog-daily")))
	w, _ := s.win("blog-daily", due)
	if w.State != WindowMet || w.RunID == "" {
		t.Errorf("window %+v, want met", w)
	}
	in := s.interrupts(KindMissedDuty)[0]
	if in.State != IntResolved || in.Resolution != "met" {
		t.Errorf("interrupt %+v", in)
	}
	if h := s.bot().Health; h != HealthIdle {
		t.Errorf("health %s, want idle: the window was met", h)
	}
}

func TestAnyActivityCountsAnyMessageFromTheAgent(t *testing.T) {
	s := newSim(t)
	d := dailyDuty()
	d.Expect = "any_activity"
	s.defineDuty(at(-24*time.Hour), d)
	s.entry(at(9*time.Hour), say("t1s1", "Working on it."))
	if w, _ := s.win("blog-daily", at(10*time.Hour)); w.State != WindowMet {
		t.Errorf("window %+v, want met by a message", w)
	}
}

func TestOnlyAReportNamingTheDutyCounts(t *testing.T) {
	s := newSim(t)
	s.defineDuty(at(-24*time.Hour), dailyDuty())
	s.entry(at(9*time.Hour), say("t1s1", "Working on it."))
	s.entry(at(9*time.Hour+time.Minute), say("t1s2", dutyReceipt("Done.", "ok", "Other work", "other-duty")))
	s.entry(at(9*time.Hour+20*time.Minute), say("t2s1", dutyReceipt("Failed.", "failed", "Could not", "blog-daily")))
	if _, ok := s.win("blog-daily", at(10*time.Hour)); ok {
		t.Error("a message, another duty's report or a failed run met the window")
	}
	// Another agent's report naming the duty does not count either.
	s.feed(Input{At: at(9*time.Hour + 30*time.Minute), Kind: InputRaw, BotID: "b2", Entry: entryAt(t, at(9*time.Hour+29*time.Minute),
		say("t1s1", dutyReceipt("Done.", "ok", "Drafted", "blog-daily")))})
	if _, ok := s.win("blog-daily", at(10*time.Hour)); ok {
		t.Error("another agent met the window")
	}
}

func entryAt(t *testing.T, when time.Time, e map[string]any) *RawInput {
	t.Helper()
	e["at_ms"] = when.UnixMilli()
	raw, _ := json.Marshal(e)
	_, hash := canonicalize(raw)
	return &RawInput{EntryID: e["id"].(string), ContentHash: hash, JSON: raw}
}

func TestWindowsThatStartedBeforeTheDutyDoNotCount(t *testing.T) {
	s := newSim(t)
	s.defineDuty(at(9*time.Hour), dailyDuty()) // today's window opened at 08:00
	if ev := s.window(at(10*time.Hour+15*time.Minute), "blog-daily", at(10*time.Hour), 15*time.Minute); len(ev) != 0 {
		t.Errorf("a window that opened before the duty made %v", types(ev))
	}
	tomorrow := at(34 * time.Hour)
	if ev := s.window(tomorrow.Add(15*time.Minute), "blog-daily", tomorrow, 15*time.Minute); !hasType(ev, EvDutyMissed) {
		t.Errorf("tomorrow's window made %v, want missed", types(ev))
	}
}

func TestATimerThatNoLongerMatchesDoesNothing(t *testing.T) {
	s := newSim(t)
	s.defineDuty(at(-24*time.Hour), dailyDuty())
	due := at(10 * time.Hour)

	// Not a due time of the schedule.
	if ev := s.window(at(11*time.Hour+15*time.Minute), "blog-daily", at(11*time.Hour), 15*time.Minute); len(ev) != 0 {
		t.Errorf("a time off the schedule made %v", types(ev))
	}
	// The grace grew after the timer was set: too early now.
	longer := dailyDuty()
	longer.GraceMs = time.Hour.Milliseconds()
	s.defineDuty(at(-23*time.Hour), longer)
	if ev := s.window(due.Add(15*time.Minute), "blog-daily", due, 15*time.Minute); len(ev) != 0 {
		t.Errorf("an early timer made %v", types(ev))
	}
	// Paused: nothing counts.
	paused := longer
	paused.Paused = true
	s.defineDuty(at(-22*time.Hour), paused)
	if ev := s.window(due.Add(time.Hour), "blog-daily", due, time.Hour); len(ev) != 0 {
		t.Errorf("a paused duty made %v", types(ev))
	}
	// Unknown duty.
	if ev := s.window(due.Add(time.Hour), "gone", due, time.Hour); len(ev) != 0 {
		t.Errorf("an unknown duty made %v", types(ev))
	}
}

func TestDeletingADutyEndsItsMissedInterrupt(t *testing.T) {
	s := newSim(t)
	s.defineDuty(at(-24*time.Hour), dailyDuty())
	s.window(at(10*time.Hour+15*time.Minute), "blog-daily", at(10*time.Hour), 15*time.Minute)
	ev := s.deleteDuty(at(12*time.Hour), "blog-daily")
	if !hasType(ev, EvDutyRemoved) {
		t.Fatalf("events %v", types(ev))
	}
	if _, ok := s.m.Duty("blog-daily"); ok {
		t.Error("the duty is still there")
	}
	if _, ok := s.win("blog-daily", at(10*time.Hour)); ok {
		t.Error("its windows are still there")
	}
	in := s.interrupts(KindMissedDuty)[0]
	if in.State != IntDismissed || in.Resolution != "duty_removed" {
		t.Errorf("interrupt %+v", in)
	}
	if h := s.bot().Health; h != HealthIdle {
		t.Errorf("health %s, want idle", h)
	}
	if ev := s.deleteDuty(at(13*time.Hour), "blog-daily"); len(ev) != 0 {
		t.Errorf("deleting twice made %v", types(ev))
	}
}

func TestWindowsAcrossDST(t *testing.T) {
	for _, c := range []struct {
		zone       string
		before     time.Time // the day before clocks go forward, 00:00 UTC
		wantDue    []string  // 09:00 local on three days, in UTC
		wantMissed int
	}{
		{"America/New_York", time.Date(2026, 3, 7, 0, 0, 0, 0, time.UTC), []string{"2026-03-07T14:00:00Z", "2026-03-08T13:00:00Z", "2026-03-09T13:00:00Z"}, 3},
		{"Asia/Jerusalem", time.Date(2026, 3, 26, 0, 0, 0, 0, time.UTC), []string{"2026-03-26T07:00:00Z", "2026-03-27T06:00:00Z", "2026-03-28T06:00:00Z"}, 3},
		{"America/New_York", time.Date(2026, 10, 31, 0, 0, 0, 0, time.UTC), []string{"2026-10-31T13:00:00Z", "2026-11-01T14:00:00Z", "2026-11-02T14:00:00Z"}, 3},
		{"Asia/Jerusalem", time.Date(2026, 10, 24, 0, 0, 0, 0, time.UTC), []string{"2026-10-24T06:00:00Z", "2026-10-25T07:00:00Z", "2026-10-26T07:00:00Z"}, 3},
	} {
		t.Run(c.zone+" "+c.before.Format("Jan"), func(t *testing.T) {
			s := newSim(t)
			d := dailyDuty()
			d.Schedule, d.TimeZone = "0 9 * * *", c.zone
			s.defineDuty(c.before.Add(-48*time.Hour), d)
			for _, w := range c.wantDue {
				due, _ := time.Parse(time.RFC3339, w)
				// The off-by-an-hour time is not a due time; the real one is.
				if ev := s.window(due.Add(time.Hour+15*time.Minute), "blog-daily", due.Add(time.Hour), 15*time.Minute); len(ev) != 0 {
					t.Errorf("%s plus an hour counted as due", w)
				}
				if ev := s.window(due.Add(15*time.Minute), "blog-daily", due, 15*time.Minute); !hasType(ev, EvDutyMissed) {
					t.Errorf("%s: %v, want missed", w, types(ev))
				}
			}
			if n := len(s.interrupts(KindMissedDuty)); n != c.wantMissed {
				t.Errorf("missed %d, want %d", n, c.wantMissed)
			}
		})
	}
}

const dutiesGolden = "../../testdata/golden/engine/duties.json"

// dutyStream is a scripted day: a roster, duties defined and changed, runs
// that meet, miss and land late, window timers, and a duty deleted.
func dutyStream() []Input {
	ins := []Input{
		{At: at(0), Kind: InputRoster, Roster: []provider.Bot{{ID: bot, Name: "blog", Raw: json.RawMessage(`{"id":"b1"}`)},
			{ID: "b2", Name: "standup", Raw: json.RawMessage(`{"id":"b2"}`)}}},
	}
	cmd := func(when time.Time, botID, kind string, d DutyCommand) Input {
		return Input{At: when, Kind: InputCommand, BotID: botID, Command: &CommandInput{Kind: kind, Duty: &d}}
	}
	entry := func(when, seen time.Time, botID string, e map[string]any) Input {
		e["at_ms"] = when.UnixMilli()
		raw, _ := json.Marshal(e)
		_, hash := canonicalize(raw)
		return Input{At: seen, Kind: InputRaw, BotID: botID, Entry: &RawInput{EntryID: e["id"].(string), ContentHash: hash, JSON: raw}}
	}
	clock := func(when time.Time, id string, due time.Time, grace time.Duration) Input {
		return Input{At: when, Kind: InputClock, Clock: &ClockInput{Reason: ClockWindow, DutyID: id, WindowDue: &due, Due: due.Add(grace)}}
	}
	blog := dailyDuty()
	notes := DutyCommand{ID: "standup-notes", Name: "Team notes in Slack", Schedule: "30 8 * * 1-5", TimeZone: "Asia/Jerusalem",
		GraceMs: (10 * time.Minute).Milliseconds(), LookbackMs: (3 * time.Hour).Milliseconds(), Expect: "any_activity"}
	ins = append(ins,
		cmd(at(1*time.Hour), bot, CommandDutyUpsert, blog),
		cmd(at(1*time.Hour), "b2", CommandDutyUpsert, notes),
		// Day 1: standup talks at 06:00 UTC (08:00 in Jerusalem), blog misses and lands late.
		entry(at(6*time.Hour), at(6*time.Hour+5*time.Second), "b2", say("t1s1", "Posting the notes.")),
		clock(at(6*time.Hour+40*time.Minute), "standup-notes", at(6*time.Hour+30*time.Minute), 10*time.Minute),
		clock(at(10*time.Hour+15*time.Minute), "blog-daily", at(10*time.Hour), 15*time.Minute),
		entry(at(11*time.Hour), at(11*time.Hour+5*time.Second), bot, say("t1s1", dutyReceipt("Late.", "ok", "Drafted", "blog-daily"))),
		// Day 2: standup is silent and missed; blog meets it; the blog duty is renamed.
		clock(at(30*time.Hour+40*time.Minute), "standup-notes", at(30*time.Hour+30*time.Minute), 10*time.Minute),
		entry(at(33*time.Hour), at(33*time.Hour+5*time.Second), bot, say("t2s1", dutyReceipt("Done.", "ok", "Drafted", "blog-daily"))),
		cmd(at(33*time.Hour+30*time.Minute), bot, CommandDutyUpsert, func() DutyCommand { d := blog; d.Name = "Post drafted"; return d }()),
		clock(at(34*time.Hour+15*time.Minute), "blog-daily", at(34*time.Hour), 15*time.Minute),
		// The standup duty is deleted, with its missed interrupt.
		cmd(at(40*time.Hour), "b2", CommandDutyDelete, DutyCommand{ID: "standup-notes"}),
	)
	for i := range ins {
		ins[i].Provider = "testbot"
	}
	return ins
}

func TestDutyReplayGolden(t *testing.T) {
	build := func() []byte {
		m := NewModel(nil)
		for i, in := range dutyStream() {
			in.Seq = int64(i + 1)
			for _, e := range Reduce(m, in) {
				m.Apply(e)
			}
		}
		d, err := m.Dump()
		if err != nil {
			t.Fatal(err)
		}
		return d
	}
	got := build()
	if again := build(); !bytes.Equal(got, again) {
		t.Fatal("a replay gave different duties and windows")
	}
	if *update {
		if err := os.WriteFile(dutiesGolden, got, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(dutiesGolden)
	if err != nil {
		t.Fatalf("read golden (run with -update to create it): %v", err)
	}
	if !bytes.Equal(got, want) {
		t.Errorf("duties differ from %s; run with -update and read the diff", dutiesGolden)
	}
}

// TestDutiesReplayOnSQLite: the scripted day through the writer on SQLite, then
// a replay, gives the golden duties and windows both times.
func TestDutiesReplayOnSQLite(t *testing.T) {
	db := openDB(t)
	w, now := sqlWriter(t, db)
	ctx := context.Background()
	for _, in := range dutyStream() {
		*now = in.At
		if err := w.submit(ctx, job{fn: func(tx Tx, at time.Time, out *[]Event) error {
			in := in
			in.At = at
			return record(tx, in, out)
		}}); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(dutiesGolden)
	if err != nil {
		t.Fatal(err)
	}
	if got := dumpSQL(t, db); !bytes.Equal(got, want) {
		os.WriteFile(filepath.Join(t.TempDir(), "duties.json"), got, 0o644)
		t.Errorf("SQLite duties differ from %s", dutiesGolden)
		diffLines(t, string(want), string(got))
	}
	if err := w.Replay(ctx); err != nil {
		t.Fatal(err)
	}
	if got := dumpSQL(t, db); !bytes.Equal(got, want) {
		t.Error("the replay on SQLite gave different duties and windows")
		diffLines(t, string(want), string(got))
	}
}

// Mark as done on a missed deadline (Dismiss with mark_duty_met, DECISIONS
// 026): the window becomes waived, so it counts as on time, and the agent no
// longer shows missed for it. Plain Dismiss leaves the window missed.
func TestMarkAsDoneWaivesTheMissedWindow(t *testing.T) {
	s := newSim(t)
	s.defineDuty(at(-24*time.Hour), dailyDuty())
	due := at(10 * time.Hour)
	s.window(due.Add(15*time.Minute), "blog-daily", due, 15*time.Minute)
	in := s.interrupts(KindMissedDuty)[0]

	ev := s.feed(Input{At: at(11 * time.Hour), Kind: InputCommand, BotID: bot,
		Command: &CommandInput{Kind: CommandDismiss, InterruptID: in.ID, MarkDutyMet: true}})
	if !hasType(ev, EvDutyWaived) || !hasType(ev, EvInterruptCleared) {
		t.Fatalf("events %v", types(ev))
	}
	w, _ := s.win("blog-daily", due)
	if w.State != WindowWaived || w.DecidedAt == nil || !w.DecidedAt.Equal(at(11*time.Hour)) {
		t.Errorf("window %+v, want waived at the command's time", w)
	}
	if h := s.bot().Health; h != HealthIdle {
		t.Errorf("health %s, want idle once the miss is marked done", h)
	}

	// A plain Dismiss of the next miss keeps that window missed.
	next := due.Add(24 * time.Hour)
	s.window(next.Add(15*time.Minute), "blog-daily", next, 15*time.Minute)
	var open InterruptRow
	for _, x := range s.interrupts(KindMissedDuty) {
		if x.State == IntOpen {
			open = x
		}
	}
	ev = s.feed(Input{At: next.Add(time.Hour), Kind: InputCommand, BotID: bot,
		Command: &CommandInput{Kind: CommandDismiss, InterruptID: open.ID}})
	if hasType(ev, EvDutyWaived) {
		t.Errorf("a plain Dismiss waived the window: %v", types(ev))
	}
	if w, _ := s.win("blog-daily", next); w.State != WindowMissed {
		t.Errorf("window %+v, want missed", w)
	}
}
