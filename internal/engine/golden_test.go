package engine

import (
	"bytes"
	"flag"
	"math/rand"
	"os"
	"path/filepath"
	"regexp"
	"testing"
	"time"

	"github.com/dalton-hq/semper/internal/engine/enginetest"
	"github.com/dalton-hq/semper/internal/provider"
)

var update = flag.Bool("update", false, "rewrite golden files")

const (
	golden = "../../testdata/golden/engine/fixtures.json"
)

// build feeds the stream in poll batches: every input of a batch is seen at
// the batch's time, a few seconds after its newest entry.
func build(t *testing.T, rosters []enginetest.Roster, entries []enginetest.Entry, batch func() int) []byte {
	t.Helper()
	m := NewModel(nil)
	seq := int64(0)
	feed := func(p provider.ID, in Input) {
		seq++
		in.Seq, in.Provider = seq, p
		for _, e := range Reduce(m, in) {
			m.Apply(e)
		}
	}
	for _, r := range rosters {
		feed(r.Provider, Input{At: entries[0].At, Kind: InputRoster, Roster: r.Bots})
	}
	for i := 0; i < len(entries); {
		n := batch()
		if i+n > len(entries) {
			n = len(entries) - i
		}
		seen := entries[i+n-1].At.Add(5 * time.Second)
		for _, e := range entries[i : i+n] {
			feed(e.Provider, Input{At: seen, Kind: InputRaw, BotID: e.Bot, Entry: &RawInput{EntryID: e.ID, ContentHash: e.Hash, JSON: e.JSON}})
		}
		i += n
	}
	dump, err := m.Dump()
	if err != nil {
		t.Fatal(err)
	}
	return dump
}

// TestGoldenFixtures feeds every provider's fixtures through the reducer and compares
// the projections with testdata/golden/engine. Run with -update after an
// intended change and read the diff.
func TestGoldenFixtures(t *testing.T) {
	rosters, entries := enginetest.Load(t)
	got := build(t, rosters, entries, func() int { return 1 })
	if *update {
		if err := os.MkdirAll(filepath.Dir(golden), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(golden, got, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(golden)
	if err != nil {
		t.Fatalf("read golden (run with -update to create it): %v", err)
	}
	if !bytes.Equal(got, want) {
		t.Errorf("projections differ from %s; run with -update and read the diff", golden)
	}
}

// TestReplayGivesTheSameProjections: rebuilding from the same inputs gives
// byte-identical projections (ARCHITECTURE 6.5).
func TestReplayGivesTheSameProjections(t *testing.T) {
	rosters, entries := enginetest.Load(t)
	one := build(t, rosters, entries, func() int { return 1 })
	two := build(t, rosters, entries, func() int { return 1 })
	if !bytes.Equal(one, two) {
		t.Error("a replay gave different projections")
	}
}

// TestPollBatchingDoesNotChangeTheResult: the same entries in the same order,
// cut into different poll batches, give the same projections (T1.4). Only
// the times Semper saw something change differ: a suggestion's last touch and
// an ask's end. An entry with no time of its own takes the poll's, so those
// are left out.
func TestPollBatchingDoesNotChangeTheResult(t *testing.T) {
	rosters, all := enginetest.Load(t)
	var entries []enginetest.Entry
	for _, e := range all {
		if e.Timed {
			entries = append(entries, e)
		}
	}
	seen := regexp.MustCompile(`"(updated|resolved)_at": "[^"]*"`)
	want := seen.ReplaceAll(build(t, rosters, entries, func() int { return 1 }), nil)
	for seed := int64(1); seed <= 20; seed++ {
		rng := rand.New(rand.NewSource(seed))
		got := seen.ReplaceAll(build(t, rosters, entries, func() int { return 1 + rng.Intn(12) }), nil)
		if !bytes.Equal(got, want) {
			t.Fatalf("batching with seed %d changed the projections", seed)
		}
	}
}
