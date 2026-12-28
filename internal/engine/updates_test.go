package engine

import (
	"bytes"
	"context"
	"encoding/json"
	"reflect"
	"sort"
	"testing"
	"time"

	"github.com/dalton-hq/semper/internal/provider"
)

// rosterAt feeds one roster for testbot.
func (s *sim) rosterAt(at time.Time, bots ...provider.Bot) []Event {
	s.t.Helper()
	return s.feed(Input{At: at, Kind: InputRoster, Roster: bots})
}

// versionAt feeds one version a provider's poller saw.
func (s *sim) versionAt(at time.Time, p provider.ID, v string) []Event {
	s.t.Helper()
	return s.feed(Input{At: at, Kind: InputProvider, Provider: p, Version: &VersionInput{Version: v}})
}

// updatesIn returns the update rows events carry, in order.
func updatesIn(evs []Event) []UpdateRow {
	var out []UpdateRow
	for _, e := range evs {
		if e.Type == EvUpdateRecorded && e.Update != nil {
			out = append(out, *e.Update)
		}
	}
	return out
}

// kinds says what each update is, with its subject when it has one.
func kinds(us []UpdateRow) []string {
	out := []string{}
	for _, u := range us {
		k := u.BotID + " " + u.Kind
		if u.Subject != "" {
			k += " " + u.Subject
		}
		out = append(out, k)
	}
	return out
}

func agentBot(id, name string) provider.Bot {
	return provider.Bot{ID: id, Name: name, Title: name, Description: "Drafts posts.", Raw: json.RawMessage(`{"id":"` + id + `"}`)}
}

func routine(id, name, state, note string) provider.Routine {
	return provider.Routine{ID: id, Name: name, State: state, ScheduleNote: note}
}

func withRoutines(b provider.Bot, rs ...provider.Routine) provider.Bot {
	b.Routines = rs
	return b
}

// TestTheRosterSaysWhatChangedInAnAgent: each change a person can see in an
// agent's setup is one update, from and to, and the rest of the roster's
// churn (running, counters) is none.
func TestTheRosterSaysWhatChangedInAnAgent(t *testing.T) {
	blog := agentBot("b1", "blog")
	other := withRoutines(agentBot("b2", "triage"), routine("r9", "Hourly", provider.RoutineActive, "Every hour"))
	daily := routine("r1", "Daily post", provider.RoutineActive, "Every day around 9:00 AM")
	group := provider.Bot{ID: "g1", Name: "launch", Title: "launch", IsGroup: true, MemberIDs: []string{"b1", "b2"}}
	type change struct {
		kind, from, to string
		added, removed []string
	}
	for _, tt := range []struct {
		name   string
		before []provider.Bot
		after  []provider.Bot
		want   []change
	}{
		{"nothing changed", []provider.Bot{blog}, []provider.Bot{blog}, nil},
		{"running is not an update",
			[]provider.Bot{blog}, []provider.Bot{func() provider.Bot { b := blog; b.Running = true; return b }()}, nil},
		{"renamed",
			[]provider.Bot{blog}, []provider.Bot{func() provider.Bot { b := blog; b.Name, b.Title = "writer", "writer"; return b }()},
			[]change{{kind: UpdateRenamed, from: "blog", to: "writer"}}},
		{"a title of its own",
			[]provider.Bot{blog}, []provider.Bot{func() provider.Bot { b := blog; b.Title = "Blog writer"; return b }()},
			[]change{{kind: UpdateTitle, from: "blog", to: "Blog writer"}}},
		{"described anew",
			[]provider.Bot{blog}, []provider.Bot{func() provider.Bot { b := blog; b.Description = "Drafts posts and opens PRs."; return b }()},
			[]change{{kind: UpdateDescription, from: "Drafts posts.", to: "Drafts posts and opens PRs."}}},
		{"a new look",
			[]provider.Bot{func() provider.Bot { b := blog; b.AvatarShape, b.AvatarColor = "blob", "blue"; return b }()},
			[]provider.Bot{func() provider.Bot { b := blog; b.AvatarShape, b.AvatarColor = "hex", "blue"; return b }()},
			[]change{{kind: UpdateLook, from: "blob blue", to: "hex blue"}}},
		// Someone gave the agent a look in its tool (DECISIONS 171).
		{"a look where there was none",
			[]provider.Bot{blog, func() provider.Bot { b := other; b.AvatarShape, b.AvatarColor = "arch", "gray"; return b }()},
			[]provider.Bot{func() provider.Bot { b := blog; b.AvatarShape, b.AvatarColor = "hex", "red"; return b }(), func() provider.Bot { b := other; b.AvatarShape, b.AvatarColor = "arch", "gray"; return b }()},
			[]change{{kind: UpdateLook, to: "hex red"}}},
		// A look that goes is the pick an older Semper stored for an agent
		// with none of its own (DECISIONS 145, dropped by 171).
		{"a look that goes is not news",
			[]provider.Bot{func() provider.Bot { b := blog; b.AvatarShape, b.AvatarColor = "tablet", "green"; return b }(), func() provider.Bot { b := other; b.AvatarShape, b.AvatarColor = "arch", "gray"; return b }()},
			[]provider.Bot{blog, func() provider.Bot { b := other; b.AvatarShape, b.AvatarColor = "arch", "gray"; return b }()},
			nil},
		{"hidden", []provider.Bot{blog}, []provider.Bot{func() provider.Bot { b := blog; b.Hidden = true; return b }()},
			[]change{{kind: UpdateHidden}}},
		{"shown", []provider.Bot{func() provider.Bot { b := blog; b.Hidden = true; return b }()}, []provider.Bot{blog},
			[]change{{kind: UpdateShown}}},
		{"a group's members",
			[]provider.Bot{group}, []provider.Bot{func() provider.Bot { g := group; g.MemberIDs = []string{"b3", "b1"}; return g }()},
			[]change{{kind: UpdateMembers, added: []string{"b3"}, removed: []string{"b2"}}}},
		{"the same members in another order", []provider.Bot{group},
			[]provider.Bot{func() provider.Bot { g := group; g.MemberIDs = []string{"b2", "b1"}; return g }()}, nil},
		{"a routine added", []provider.Bot{blog, other}, []provider.Bot{withRoutines(blog, daily), other},
			[]change{{kind: UpdateRoutineAdded, to: "Every day around 9:00 AM"}}},
		{"a routine removed", []provider.Bot{withRoutines(blog, daily), other}, []provider.Bot{blog, other},
			[]change{{kind: UpdateRoutineRemoved, from: "Every day around 9:00 AM"}}},
		{"a routine paused",
			[]provider.Bot{withRoutines(blog, daily)},
			[]provider.Bot{withRoutines(blog, routine("r1", "Daily post", provider.RoutinePaused, "Every day around 9:00 AM"))},
			[]change{{kind: UpdateRoutinePaused}}},
		{"a routine resumed",
			[]provider.Bot{withRoutines(blog, routine("r1", "Daily post", provider.RoutinePaused, "Every day around 9:00 AM"))},
			[]provider.Bot{withRoutines(blog, daily)},
			[]change{{kind: UpdateRoutineResumed}}},
		{"a routine's state Semper cannot read is not a pause",
			[]provider.Bot{withRoutines(blog, daily)},
			[]provider.Bot{withRoutines(blog, routine("r1", "Daily post", provider.RoutineUnknown, "Every day around 9:00 AM"))}, nil},
		{"a routine rescheduled",
			[]provider.Bot{withRoutines(blog, daily)},
			[]provider.Bot{withRoutines(blog, routine("r1", "Daily post", provider.RoutineActive, "Weekdays around 9:00 AM"))},
			[]change{{kind: UpdateRoutineSchedule, from: "Every day around 9:00 AM", to: "Weekdays around 9:00 AM"}}},
		{"a cron and its zone",
			[]provider.Bot{withRoutines(blog, provider.Routine{ID: "r1", Name: "Daily post", State: provider.RoutineActive, Schedule: "0 9 * * *", TimeZone: "UTC"})},
			[]provider.Bot{withRoutines(blog, provider.Routine{ID: "r1", Name: "Daily post", State: provider.RoutineActive, Schedule: "0 9 * * *", TimeZone: "Asia/Jerusalem"})},
			[]change{{kind: UpdateRoutineSchedule, from: "CRON_TZ=UTC 0 9 * * *", to: "CRON_TZ=Asia/Jerusalem 0 9 * * *"}}},
		{"a raw cron read again in words is not a new schedule",
			[]provider.Bot{withRoutines(blog, routine("r1", "Daily post", provider.RoutineActive, "CRON_TZ=Asia/Jerusalem 0 9 * * *"))},
			[]provider.Bot{withRoutines(blog, daily)}, nil},
		{"a routine renamed",
			[]provider.Bot{withRoutines(blog, daily)},
			[]provider.Bot{withRoutines(blog, routine("r1", "Morning post", provider.RoutineActive, "Every day around 9:00 AM"))},
			[]change{{kind: UpdateRoutineRenamed, from: "Daily post", to: "Morning post"}}},
		{"a routine's prompt",
			[]provider.Bot{withRoutines(blog, func() provider.Routine { r := daily; r.Prompt = "Write a post."; return r }())},
			[]provider.Bot{withRoutines(blog, func() provider.Routine { r := daily; r.Prompt = "Write two posts."; return r }())},
			[]change{{kind: UpdateRoutinePrompt, from: "Write a post.", to: "Write two posts."}}},
		{"a prompt Semper starts to read is not a change",
			[]provider.Bot{withRoutines(blog, daily)},
			[]provider.Bot{withRoutines(blog, func() provider.Routine { r := daily; r.Prompt = "Write a post."; return r }())}, nil},
		{"next run and actions are not updates",
			[]provider.Bot{withRoutines(blog, daily)},
			[]provider.Bot{withRoutines(blog, func() provider.Routine {
				r := daily
				next := t0.Add(time.Hour)
				r.NextRunAt, r.Actions, r.CannotStart = &next, []string{provider.RoutineRunNow}, "switched off"
				return r
			}())}, nil},
	} {
		t.Run(tt.name, func(t *testing.T) {
			s := newSim(t)
			s.rosterAt(t0, tt.before...)
			got := updatesIn(s.rosterAt(t0.Add(time.Minute), tt.after...))
			if len(got) != len(tt.want) {
				t.Fatalf("updates = %v, want %d", kinds(got), len(tt.want))
			}
			for i, w := range tt.want {
				u := got[i]
				if u.Kind != w.kind || u.From != w.from || u.To != w.to || !reflect.DeepEqual(u.Added, w.added) || !reflect.DeepEqual(u.Removed, w.removed) {
					t.Errorf("update %d = %+v, want %+v", i, u, w)
				}
				if u.Provider != "testbot" || u.BotID == "" || u.First || !u.At.Equal(t0.Add(time.Minute)) || u.InputSeq != 2 {
					t.Errorf("update %d = %+v: want testbot, an agent, seen at the input's time and seq", i, u)
				}
				if stored, ok := s.m.Update(u.ID); !ok || !reflect.DeepEqual(stored, u) {
					t.Errorf("update %d not stored as emitted: %+v", i, stored)
				}
			}
		})
	}
}

// TestAgentsComingAndGoing: the first roster of a provider is how things
// are, not news; after it, a new agent, one that left and one that came
// back are each one update.
func TestAgentsComingAndGoing(t *testing.T) {
	s := newSim(t)
	if got := updatesIn(s.rosterAt(t0, agentBot("b1", "blog"), agentBot("b2", "triage"))); len(got) != 0 {
		t.Fatalf("first roster made updates %v", kinds(got))
	}
	got := updatesIn(s.rosterAt(t0.Add(time.Minute), agentBot("b1", "blog"), agentBot("b3", "social")))
	if want := []string{"b3 added", "b2 gone"}; !reflect.DeepEqual(kinds(got), want) {
		t.Errorf("updates = %v, want %v", kinds(got), want)
	}
	got = updatesIn(s.rosterAt(t0.Add(2*time.Minute), agentBot("b1", "blog"), agentBot("b2", "triage"), agentBot("b3", "social")))
	if want := []string{"b2 back"}; !reflect.DeepEqual(kinds(got), want) {
		t.Errorf("updates = %v, want %v", kinds(got), want)
	}
	// Another provider's first roster is its own: not news either.
	if got := updatesIn(s.feed(Input{At: t0.Add(3 * time.Minute), Kind: InputRoster, Provider: "hermes", Roster: []provider.Bot{agentBot("h1", "hermes")}})); len(got) != 0 {
		t.Errorf("hermes' first roster made updates %v", kinds(got))
	}
}

// TestRoutinesSemperStartsOrStopsReadingAreNotChanges: when a whole
// provider's roster gains its first routines, or loses every one at once,
// that is how a first read or a failed one looks, so it says nothing. The
// same goes for looks: the first time any agent of a provider has one.
func TestRoutinesSemperStartsOrStopsReadingAreNotChanges(t *testing.T) {
	daily := routine("r1", "Daily post", provider.RoutineActive, "Every day")
	s := newSim(t)
	s.rosterAt(t0, agentBot("b1", "blog"), agentBot("b2", "triage"))
	if got := updatesIn(s.rosterAt(t0.Add(time.Minute), withRoutines(agentBot("b1", "blog"), daily), agentBot("b2", "triage"))); len(got) != 0 {
		t.Errorf("first routines read made updates %v", kinds(got))
	}
	if got := updatesIn(s.rosterAt(t0.Add(2*time.Minute), agentBot("b1", "blog"), agentBot("b2", "triage"))); len(got) != 0 {
		t.Errorf("every routine gone at once made updates %v", kinds(got))
	}
	if got := updatesIn(s.rosterAt(t0.Add(3*time.Minute), withRoutines(agentBot("b1", "blog"), daily), agentBot("b2", "triage"))); len(got) != 0 {
		t.Errorf("routines read again made updates %v", kinds(got))
	}
	looked := agentBot("b2", "triage")
	looked.AvatarShape, looked.AvatarColor = "hex", "red"
	if got := updatesIn(s.rosterAt(t0.Add(4*time.Minute), withRoutines(agentBot("b1", "blog"), daily), looked)); len(got) != 0 {
		t.Errorf("first looks read made updates %v", kinds(got))
	}
}

// TestAnAgentSemperOnlyKnewFromItsHistoryIsNotRenamed: an agent first seen
// in a transcript has no name yet; its first roster names it.
func TestAnAgentSemperOnlyKnewFromItsHistoryIsNotRenamed(t *testing.T) {
	s := newSim(t)
	s.rosterAt(t0, agentBot("other", "other"))
	s.entry(t0.Add(time.Minute), say("e1", "hello"))
	if got := updatesIn(s.rosterAt(t0.Add(2*time.Minute), agentBot("other", "other"), agentBot(bot, "blog"))); len(got) != 0 {
		t.Errorf("updates = %v, want none", kinds(got))
	}
}

// TestAToolsVersion: the first version Semper sees is kept as how things
// are; the same again says nothing; a new one is one update from the last.
func TestAToolsVersion(t *testing.T) {
	s := newSim(t)
	first := updatesIn(s.versionAt(t0, "testbot", "1.1.0"))
	if len(first) != 1 || !first[0].First || first[0].To != "1.1.0" || first[0].From != "" || first[0].BotID != "" || first[0].Kind != UpdateVersion {
		t.Fatalf("first sighting = %+v", first)
	}
	if got := updatesIn(s.versionAt(t0.Add(time.Minute), "testbot", "1.1.0")); len(got) != 0 {
		t.Errorf("the same version made %v", kinds(got))
	}
	if got := updatesIn(s.versionAt(t0.Add(2*time.Minute), "testbot", " ")); len(got) != 0 {
		t.Errorf("no version made %v", kinds(got))
	}
	got := updatesIn(s.versionAt(t0.Add(time.Hour), "testbot", "1.2.0"))
	if len(got) != 1 || got[0].First || got[0].From != "1.1.0" || got[0].To != "1.2.0" || !got[0].At.Equal(t0.Add(time.Hour)) {
		t.Fatalf("update = %+v", got)
	}
	if cur, ok := s.m.ToolVersion("testbot"); !ok || cur.To != "1.2.0" {
		t.Errorf("tool version = %+v", cur)
	}
	if _, ok := s.m.ToolVersion("hermes"); ok {
		t.Error("hermes has a version it never said")
	}
	// A version input touches no agent and no provider health.
	if len(s.m.providers) != 0 {
		t.Errorf("providers = %v", s.m.providers)
	}
}

// TestUpdateIDsAreDeterministic: the same input gives the same ids, and two
// changes in one input get two.
func TestUpdateIDsAreDeterministic(t *testing.T) {
	run := func() []UpdateRow {
		s := newSim(t)
		s.rosterAt(t0, agentBot("b1", "blog"))
		b := agentBot("b1", "writer")
		b.Description = "Writes."
		return updatesIn(s.rosterAt(t0.Add(time.Minute), b))
	}
	one, two := run(), run()
	if len(one) != 2 || !reflect.DeepEqual(one, two) || one[0].ID == one[1].ID {
		t.Errorf("ids: %+v and %+v", one, two)
	}
}

// TestMarkingUpdatesSeen: seen moves forward only, by command input.
func TestMarkingUpdatesSeen(t *testing.T) {
	s := newSim(t)
	seen := func(through int64) []Event {
		return s.command(t0.Add(time.Hour), CommandInput{Kind: CommandUpdatesSeen, SeenThrough: through})
	}
	evs := seen(5)
	if len(evs) != 1 || evs[0].Type != EvUpdatesSeen || evs[0].UpdatesSeen == nil || evs[0].UpdatesSeen.ThroughSeq != 5 {
		t.Fatalf("events = %+v", evs)
	}
	if evs := seen(3); len(evs) != 0 {
		t.Errorf("seen going back made %v", types(evs))
	}
	if got := s.m.UpdatesSeen(); got.ThroughSeq != 5 || !got.At.Equal(t0.Add(time.Hour)) {
		t.Errorf("seen = %+v", got)
	}
}

// TestUpdatesReplayIdentically: through the writer, a replay rebuilds the
// same updates and seen mark, on memory and on SQLite.
func TestUpdatesReplayIdentically(t *testing.T) {
	ctx := context.Background()
	feed := func(t *testing.T, w *Writer, now *time.Time) {
		t.Helper()
		*now = t0
		must(t, w.RecordRoster(ctx, "testbot", []provider.Bot{agentBot("b1", "blog"), agentBot("b2", "triage")}))
		must(t, w.RecordVersion(ctx, "testbot", "1.1.0"))
		*now = t0.Add(time.Minute)
		must(t, w.RecordRoster(ctx, "testbot", []provider.Bot{agentBot("b1", "writer")}))
		must(t, w.RecordVersion(ctx, "testbot", "1.1.0"))
		*now = t0.Add(time.Hour)
		must(t, w.RecordVersion(ctx, "testbot", "1.2.0"))
		_, err := w.RecordUpdatesSeen(ctx, 1<<40)
		must(t, err)
	}
	t.Run("memory", func(t *testing.T) {
		st := NewMemStore()
		now := new(time.Time)
		w := NewWriter(WriterOptions{Store: st, Now: func() time.Time { return *now }})
		runWriter(t, w)
		feed(t, w, now)
		before, _ := st.Model().Dump()
		if n := countKind(st.Inputs(), InputProvider); n != 2 {
			t.Errorf("version inputs = %d, want 2: the same version again records nothing", n)
		}
		must(t, w.Replay(ctx))
		after, _ := st.Model().Dump()
		if !bytes.Equal(before, after) {
			t.Errorf("replay changed the projections:\n%s\n%s", before, after)
		}
		checkUpdates(t, st.Model())
	})
	t.Run("sqlite", func(t *testing.T) {
		db := openDB(t)
		w, now := sqlWriter(t, db)
		feed(t, w, now)
		before := dumpSQL(t, db)
		must(t, w.Replay(ctx))
		if after := dumpSQL(t, db); !bytes.Equal(before, after) {
			t.Errorf("replay changed the projections:\n%s\n%s", before, after)
		}
		m, err := LoadModel(ctx, db.Reader())
		must(t, err)
		checkUpdates(t, m)
		list, err := Updates(ctx, db.Reader(), UpdateFilter{})
		must(t, err)
		if want := []string{"testbot ", "b1 renamed", "b2 gone"}; !reflect.DeepEqual(kindsOrSubject(list), want) {
			t.Errorf("listed = %v, want %v (newest first, no first sightings)", kindsOrSubject(list), want)
		}
		agent, err := Updates(ctx, db.Reader(), UpdateFilter{Provider: "testbot", BotID: "b1"})
		must(t, err)
		if len(agent) != 1 || agent[0].Kind != UpdateRenamed {
			t.Errorf("b1's updates = %v", kinds(agent))
		}
		tools, err := ToolVersions(ctx, db.Reader())
		must(t, err)
		if v := tools["testbot"]; v.To != "1.2.0" || v.From != "1.1.0" || v.First {
			t.Errorf("tool versions = %+v", tools)
		}
		seen, unseen, err := UpdatesSeenState(ctx, db.Reader())
		must(t, err)
		if unseen != 0 || seen.ThroughSeq == 0 || seen.ThroughSeq >= 1<<40 {
			t.Errorf("seen = %+v, unseen %d: want every update seen, clamped to the newest", seen, unseen)
		}
	})
}

func kindsOrSubject(us []UpdateRow) []string {
	out := kinds(us)
	for i, u := range us {
		if u.Kind == UpdateVersion {
			out[i] = string(u.Provider) + " "
		}
	}
	return out
}

func checkUpdates(t *testing.T, m *Model) {
	t.Helper()
	var got []string
	for _, u := range m.updates {
		got = append(got, u.Kind+":"+u.From+">"+u.To)
	}
	sort.Strings(got)
	want := []string{"gone:triage>", "renamed:blog>writer", "version:1.1.0>1.2.0", "version:>1.1.0"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("updates = %v, want %v", got, want)
	}
	if m.UpdatesSeen().ThroughSeq == 0 {
		t.Error("the seen mark is gone")
	}
}

func countKind(ins []Input, k InputKind) int {
	n := 0
	for _, in := range ins {
		if in.Kind == k {
			n++
		}
	}
	return n
}

func runWriter(t *testing.T, w *Writer) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { w.Run(ctx); close(done) }()
	t.Cleanup(func() { cancel(); <-done })
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}
