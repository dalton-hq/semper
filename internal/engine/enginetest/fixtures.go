// Package enginetest helps tests in and outside the engine: it loads the
// fixtures of the providers that stay the same shape everywhere (Grok Bot's
// official mode, Hermes Agent, Claude Managed Agents, Claude Code routines)
// and feeds them to a writer, and it has a provider of its own (testbot.go).
// It does not import the engine, so the engine's own tests can use it.
package enginetest

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"testing"
	"time"

	"github.com/dalton-hq/semper/internal/fact"
	"github.com/dalton-hq/semper/internal/provider"
	claude "github.com/dalton-hq/semper/internal/provider/claude/normalize"
	official "github.com/dalton-hq/semper/internal/provider/grokofficial/normalize"
	hermes "github.com/dalton-hq/semper/internal/provider/hermes/normalize"
	routines "github.com/dalton-hq/semper/internal/provider/routines/normalize"
)

// Entry is one fixture entry as the poller would hand it over.
type Entry struct {
	Provider provider.ID
	Bot      string
	At       time.Time
	Timed    bool // At is the entry's own; else it is fallbackAt
	Seq      int64
	ID       string
	Hash     string
	JSON     json.RawMessage
}

// Roster is one provider's agents.
type Roster struct {
	Provider provider.ID
	Bots     []provider.Bot
}

// fixtureFile is one provider's recorded shapes.
type fixtureFile struct {
	provider provider.ID
	path     string
	bot      string // the agent, when the entries do not name one
	norm     fact.Normalizer
}

var fixtureFiles = []fixtureFile{
	{"claude", "claude/agent.jsonl", "agent_1", claude.Normalizer},
	{"claude-routines", "claude-routines/fires.jsonl", "", routines.Normalizer},
	{"grokbot-official", "grokbot-official/calls.jsonl", "", official.Normalizer},
	{"hermes", "hermes/profile.jsonl", "hermes-agent", hermes.Normalizer},
}

// Dir is the fixture directory.
func Dir() string {
	_, file, _, _ := runtime.Caller(0)
	return filepath.Join(filepath.Dir(file), "..", "..", "..", "testdata", "fixtures")
}

// Load returns the rosters and every entry, oldest first across agents.
func Load(t testing.TB) ([]Roster, []Entry) {
	t.Helper()
	var rosters []Roster
	var all []Entry
	for _, f := range fixtureFiles {
		b, err := os.ReadFile(filepath.Join(Dir(), f.path))
		if err != nil {
			t.Fatal(err)
		}
		r := Roster{Provider: f.provider}
		seen := map[string]bool{}
		sc := bufio.NewScanner(bytes.NewReader(b))
		sc.Buffer(make([]byte, 64<<10), 4<<20)
		for n := int64(1); sc.Scan(); n++ {
			line := bytes.TrimSpace(sc.Bytes())
			if len(line) == 0 {
				continue
			}
			var head struct {
				ID      string `json:"id"`
				Seq     int64  `json:"seq"`
				Agent   string `json:"agent"`
				Routine string `json:"routine"`
			}
			_ = json.Unmarshal(line, &head)
			e := Entry{Provider: f.provider, Bot: f.bot, Seq: head.Seq, ID: head.ID, JSON: append(json.RawMessage(nil), line...)}
			for _, name := range []string{head.Agent, head.Routine} {
				if f.bot == "" && name != "" {
					e.Bot = name
				}
			}
			if e.Seq == 0 {
				e.Seq = n
			}
			read := f.norm.Entry(e.JSON, fallbackAt)
			e.At, e.Timed = read.At, read.AtSource == fact.AtEntry
			sum := sha256.Sum256(line)
			e.Hash = hex.EncodeToString(sum[:])
			if e.Bot == "" || e.ID == "" {
				continue // an entry no adapter would hand over
			}
			if !seen[e.Bot] {
				seen[e.Bot] = true
				r.Bots = append(r.Bots, provider.Bot{ID: e.Bot, Name: e.Bot, Raw: json.RawMessage(`{}`)})
			}
			all = append(all, e)
		}
		rosters = append(rosters, r)
	}
	sort.SliceStable(all, func(i, j int) bool { return all[i].At.Before(all[j].At) })
	return rosters, all
}

// fallbackAt is the time of an entry that has none of its own.
var fallbackAt = time.Date(2026, 11, 16, 9, 0, 0, 0, time.UTC)

// Recorder is the part of the engine's writer that Feed uses.
type Recorder interface {
	RecordRoster(ctx context.Context, p provider.ID, bots []provider.Bot) error
	RecordPage(ctx context.Context, p provider.ID, botID string, page provider.Page) error
}

// Feed sends the fixture stream through w: the rosters, then one entry per
// page, each seen 5 s after it was written. now is the writer's clock; each
// call waits for its commit, so setting it between calls is safe.
func Feed(t testing.TB, w Recorder, now *time.Time) {
	t.Helper()
	ctx := context.Background()
	rosters, entries := Load(t)
	*now = entries[0].At
	for _, r := range rosters {
		if err := w.RecordRoster(ctx, r.Provider, r.Bots); err != nil {
			t.Fatal(err)
		}
	}
	for _, e := range entries {
		*now = e.At.Add(5 * time.Second)
		seq := e.Seq
		r := provider.RawEntry{Provider: e.Provider, BotID: e.Bot, EntryID: e.ID, Seq: &seq, JSON: e.JSON}
		next := provider.Cursor{LastEntryID: e.ID, LastSeq: &seq}
		if err := w.RecordPage(ctx, e.Provider, e.Bot, provider.Page{Entries: []provider.RawEntry{r}, Next: next}); err != nil {
			t.Fatal(err)
		}
	}
}
