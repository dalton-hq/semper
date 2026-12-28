package engine

import (
	"bytes"
	"context"
	"testing"
	"time"

	"github.com/dalton-hq/semper/internal/provider"
)

// Stops are inputs (DECISIONS 180, 181): a refusal and the remote switch are
// recorded once, the reducer keeps them as projections, and a replay
// rebuilds them.

var refusedSends = provider.Stop{Cause: provider.StopRefused, Method: "POST /v1/messages", What: "sends", Status: 403, Message: "Forbidden"}

func TestARefusalIsAStopUntilThePersonTurnsItBackOn(t *testing.T) {
	s := newSim(t)
	evs := s.feed(Input{At: t0, Kind: InputProvider, Stop: &StopInput{Stop: refusedSends}})
	if len(evs) != 1 || evs[0].Type != EvProviderStopped || evs[0].Stop == nil {
		t.Fatalf("events = %+v", evs)
	}
	want := StopRow{Provider: "testbot", Cause: provider.StopRefused, Scope: "sends", Method: "POST /v1/messages", What: "sends",
		Status: 403, Message: "Forbidden", Since: t0, InputSeq: 1}
	if got := s.m.Stops("testbot"); len(got) != 1 || got[0] != want {
		t.Fatalf("stops = %+v, want %+v", got, want)
	}
	// The same refusal again changes nothing.
	if evs := s.feed(Input{At: t0.Add(time.Minute), Kind: InputProvider, Stop: &StopInput{Stop: refusedSends}}); len(evs) != 0 {
		t.Errorf("a second refusal of the same kind = %+v", evs)
	}
	// A refused read stops every call, beside the sends.
	reads := provider.Stop{Cause: provider.StopRefused, All: true, Method: "GET /v1/agents", What: "reads", Status: 502, Message: "This key may not read agents"}
	s.feed(Input{At: t0.Add(2 * time.Minute), Kind: InputProvider, Stop: &StopInput{Stop: reads}})
	if got := s.m.Stops("testbot"); len(got) != 2 || got[0].Scope != "all" || got[1].Scope != "sends" {
		t.Fatalf("stops = %+v", got)
	}
	// The person turns sends back on: only that stop goes.
	evs = s.command(t0.Add(time.Hour), CommandInput{Kind: CommandAllowAgain, AllowAgain: &AllowAgainCommand{Scope: "sends"}})
	if len(evs) != 1 || evs[0].Type != EvProviderResumed || !evs[0].Stop.Lifted {
		t.Fatalf("events = %+v", evs)
	}
	if got := s.m.Stops("testbot"); len(got) != 1 || got[0].Scope != "all" {
		t.Fatalf("stops after sends came back = %+v", got)
	}
	// Turning on what is not off changes nothing.
	if evs := s.command(t0.Add(2*time.Hour), CommandInput{Kind: CommandAllowAgain, AllowAgain: &AllowAgainCommand{Scope: "sends"}}); len(evs) != 0 {
		t.Errorf("events = %+v", evs)
	}
	// A person never turns the remote switch back on: only a release does.
	s.feed(Input{At: t0.Add(3 * time.Hour), Kind: InputProvider, Stop: &StopInput{Stop: provider.Stop{Cause: provider.StopRemote, All: true, Message: "paused"}}})
	if evs := s.command(t0.Add(4*time.Hour), CommandInput{Kind: CommandAllowAgain, AllowAgain: &AllowAgainCommand{Scope: "all"}}); len(evs) != 1 {
		t.Fatalf("turning reads back on = %+v", evs)
	}
	if got := s.m.Stops("testbot"); len(got) != 1 || got[0].Cause != provider.StopRemote {
		t.Fatalf("stops = %+v, want only the remote one", got)
	}
}

func TestTheRemoteSwitchComesAndGoesWithTheRelease(t *testing.T) {
	s := newSim(t)
	off := provider.Stop{Cause: provider.StopRemote, All: true, Message: "The maker asked us to pause"}
	s.feed(Input{At: t0, Kind: InputProvider, Stop: &StopInput{Stop: off}})
	if got := s.m.Stops("testbot"); len(got) != 1 || got[0].Scope != "all" || got[0].Message != "The maker asked us to pause" {
		t.Fatalf("stops = %+v", got)
	}
	// A newer release with another reason: the row says the new one.
	off.Message = "until 1 December"
	if evs := s.feed(Input{At: t0.Add(time.Hour), Kind: InputProvider, Stop: &StopInput{Stop: off}}); len(evs) != 1 || evs[0].Stop.Message != "until 1 December" {
		t.Fatalf("events = %+v", evs)
	}
	// A release without the line lifts it.
	evs := s.feed(Input{At: t0.Add(2 * time.Hour), Kind: InputProvider, Stop: &StopInput{Stop: provider.Stop{Cause: provider.StopRemote}, Lifted: true}})
	if len(evs) != 1 || evs[0].Type != EvProviderResumed {
		t.Fatalf("events = %+v", evs)
	}
	if got := s.m.Stops("testbot"); len(got) != 0 {
		t.Errorf("stops = %+v", got)
	}
}

// TestStopsReplayOnSQLite: what the writer recorded comes back byte
// for byte after a replay (DECISIONS 180: replay keeps it).
func TestStopsReplayOnSQLite(t *testing.T) {
	db := openDB(t)
	w, now := sqlWriter(t, db)
	ctx := context.Background()
	*now = t0
	if changed, err := w.RecordStop(ctx, "testbot", StopInput{Stop: refusedSends}); err != nil || !changed {
		t.Fatalf("record = %v, %v", changed, err)
	}
	*now = t0.Add(time.Minute)
	if changed, err := w.RecordStop(ctx, "testbot", StopInput{Stop: refusedSends}); err != nil || changed {
		t.Errorf("the same stop again = %v, %v; want nothing recorded", changed, err)
	}
	*now = t0.Add(2 * time.Minute)
	if _, err := w.RecordStop(ctx, "testbot", StopInput{Stop: provider.Stop{Cause: provider.StopRemote, All: true, Message: "paused"}}); err != nil {
		t.Fatal(err)
	}
	stops, err := ProviderStops(ctx, db.Reader(), "testbot")
	if err != nil || len(stops) != 2 {
		t.Fatalf("stops = %+v, %v", stops, err)
	}
	before := dumpSQL(t, db)
	if err := w.Replay(ctx); err != nil {
		t.Fatal(err)
	}
	if after := dumpSQL(t, db); !bytes.Equal(before, after) {
		t.Error("replay changed the projections")
		diffLines(t, string(before), string(after))
	}
	for _, want := range []string{`"stops"`, `"` + refusedSends.Method + `"`} {
		if !bytes.Contains(before, []byte(want)) {
			t.Errorf("the dump leaves out %s", want)
		}
	}

	// The person turns sends back on; the remote switch is lifted by a release.
	*now = t0.Add(time.Hour)
	if changed, err := w.RecordAllowAgain(ctx, "testbot", "sends"); err != nil || !changed {
		t.Fatalf("allow again = %v, %v", changed, err)
	}
	if changed, err := w.RecordAllowAgain(ctx, "testbot", "sends"); err != nil || changed {
		t.Errorf("allow again twice = %v, %v; want nothing recorded", changed, err)
	}
	if _, err := w.RecordStop(ctx, "testbot", StopInput{Stop: provider.Stop{Cause: provider.StopRemote}, Lifted: true}); err != nil {
		t.Fatal(err)
	}
	if stops, _ := ProviderStops(ctx, db.Reader(), "testbot"); len(stops) != 0 {
		t.Fatalf("stops = %+v", stops)
	}
	if err := w.Replay(ctx); err != nil {
		t.Fatal(err)
	}
	if stops, _ := ProviderStops(ctx, db.Reader(), "testbot"); len(stops) != 0 {
		t.Errorf("after replay, stops = %+v", stops)
	}
}
