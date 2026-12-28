package engine

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dalton-hq/semper/internal/provider"
)

// The Semper connector (DECISIONS 198) moved Grok Bot's official mode onto
// one door for every platform. officialGolden was written by integration's
// official mode, before the move: a replay of the same inputs must give the
// same projections, byte for byte. It changed once since, on purpose: a
// message an agent picked up carries the pickup's time, handed_at
// (DECISIONS 300), and nothing else moved.
const officialGolden = "../../testdata/golden/engine/official.json"

// officialDay is a day of one agent in official mode, as the MCP server and
// the outbox record it: check-ins, an ask answered and held, a message held
// and picked up, every kind of report, and a run that goes quiet.
func officialDay(t *testing.T, p provider.ID) *sim {
	t.Helper()
	s := newSim(t)
	call := func(at time.Time, c map[string]any) {
		c["at_ms"] = at.UnixMilli()
		c["agent"] = bot
		raw, _ := json.Marshal(c)
		sum := sha256.Sum256(raw)
		id, _ := c["id"].(string)
		s.feed(Input{At: at, Kind: InputRaw, Provider: p, BotID: bot,
			Entry: &RawInput{EntryID: id, ContentHash: hex.EncodeToString(sum[:]), JSON: raw}})
	}
	s.feed(Input{At: t0, Kind: InputRoster, Provider: p, Roster: []provider.Bot{{ID: bot, Name: bot, Title: "Grok Bot agent",
		Description: "Reports to Semper.", Raw: json.RawMessage(`{"key":"` + bot + `","route":"pickup"}`)}}})

	call(t0, map[string]any{"kind": "checkin", "id": "chk_1", "run_title": "Daily post"})
	call(t0.Add(time.Minute), map[string]any{"kind": "ask", "id": "ask_1", "question": "Publish it?", "options": []any{"Publish", "Hold"}, "urgency": "high"})
	var ask InterruptRow
	for _, in := range s.m.ActiveInterrupts(p, bot) {
		ask = in
	}
	s.feed(Input{At: t0.Add(2 * time.Minute), Kind: InputCommand, Provider: p, BotID: bot, Command: &CommandInput{Kind: CommandAnswer,
		Nonce: "n1", ClientRequestID: "req-1", InterruptID: ask.ID, EntryID: "ask_1", AskKind: "choice", Action: "choose", Values: []string{"Publish"}}})
	s.feed(Input{At: t0.Add(3 * time.Minute), Kind: InputOutbox, Provider: p, BotID: bot, Outbox: &OutboxInput{Kind: CommandAnswer,
		Nonce: "n1", ClientRequestID: "req-1", Result: SendAccepted, InterruptID: ask.ID, Action: "choose", Settles: true, Note: NoteHeld, Text: "Publish"}})
	call(t0.Add(4*time.Minute), map[string]any{"kind": "report", "id": "rep_1", "status": "blocked", "summary": "Needs the cover image"})

	s.feed(Input{At: t0.Add(10 * time.Minute), Kind: InputCommand, Provider: p, BotID: bot, Command: &CommandInput{Kind: CommandSend,
		Nonce: "n2", ClientRequestID: "req-2", Text: "Use the photo from Tuesday"}})
	s.feed(Input{At: t0.Add(11 * time.Minute), Kind: InputOutbox, Provider: p, BotID: bot, Outbox: &OutboxInput{Nonce: "n2", ClientRequestID: "req-2", Result: SendHeld}})

	call(t0.Add(time.Hour), map[string]any{"kind": "checkin", "id": "chk_2"})
	var delivered []any
	for _, m := range s.m.HeldMessages(p, bot) {
		delivered = append(delivered, m.EntryID)
	}
	call(t0.Add(time.Hour+time.Second), map[string]any{"kind": "answers", "id": "ans_1", "delivered": delivered})
	call(t0.Add(time.Hour+time.Minute), map[string]any{"kind": "report", "id": "rep_2", "status": "working", "summary": "Halfway"})
	call(t0.Add(time.Hour+2*time.Minute), map[string]any{"kind": "report", "id": "rep_3", "status": "done", "summary": "Published the post",
		"deadline": "blog-daily", "links": []any{map[string]any{"url": "https://example.com/post", "title": "The post"}, map[string]any{"url": "javascript:alert(1)"}}})

	call(t0.Add(3*time.Hour), map[string]any{"kind": "checkin", "id": "chk_3", "run_title": "Weekly digest"})
	call(t0.Add(3*time.Hour+time.Minute), map[string]any{"kind": "report", "id": "rep_4", "status": "failed", "summary": "The feed was down"})

	call(t0.Add(5*time.Hour), map[string]any{"kind": "checkin", "id": "chk_4"})
	for _, r := range s.runs() {
		if r.Provider == p && r.State == RunRunning {
			s.feed(Input{At: t0.Add(7 * time.Hour), Kind: InputClock, Provider: p, BotID: bot, Clock: &ClockInput{Reason: ClockQuiet, RunID: r.ID}})
		}
	}
	call(t0.Add(8*time.Hour), map[string]any{"kind": "a kind from a newer Semper", "id": "x_1"})
	return s
}

func TestGoldenOfficialReplayIsUnchanged(t *testing.T) {
	got, err := officialDay(t, official).m.Dump()
	if err != nil {
		t.Fatal(err)
	}
	if *update {
		if err := os.MkdirAll(filepath.Dir(officialGolden), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(officialGolden, got, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(officialGolden)
	if err != nil {
		t.Fatalf("read golden (run with -update to create it): %v", err)
	}
	if !bytes.Equal(got, want) {
		t.Errorf("official mode's projections differ from %s, written before the connector: read the diff", officialGolden)
		diffLines(t, string(want), string(got))
	}
}

// TestConnectorPlatformsReplayLikeOfficialMode: the same calls on any of
// the connector's platforms give the same projections as Grok Bot's, but
// for the provider's id (and the ids made from it).
func TestConnectorPlatformsReplayLikeOfficialMode(t *testing.T) {
	type shape struct {
		Runs  []string
		Asks  []string
		Held  int
		Texts []string
	}
	of := func(s *sim, p provider.ID) shape {
		var sh shape
		for _, r := range s.runs() {
			if r.Provider == p {
				sh.Runs = append(sh.Runs, string(r.State)+": "+r.Summary)
			}
		}
		for _, in := range s.m.interrupts {
			if in.Provider == p {
				sh.Asks = append(sh.Asks, in.Kind+" "+string(in.State)+": "+in.Title)
			}
		}
		sh.Held = len(s.m.HeldMessages(p, bot))
		for _, m := range s.m.messages {
			if m.Provider == p {
				sh.Texts = append(sh.Texts, m.Role+": "+m.Text)
			}
		}
		slices.Sort(sh.Asks)
		slices.Sort(sh.Texts)
		return sh
	}
	base := of(officialDay(t, official), official)
	if base.Held != 0 || len(base.Runs) != 3 {
		t.Fatalf("the day: %+v", base)
	}
	want, _ := json.Marshal(base)
	for _, p := range []provider.ID{"claude-duet", "openai-dots", "meta-muse", "rakazo", "mcp-agent"} {
		got, _ := json.Marshal(of(officialDay(t, p), p))
		if !bytes.Equal(got, want) {
			t.Errorf("%s:\n%s\nwant\n%s", p, got, want)
		}
		if strings.Contains(string(got), "other") && !strings.Contains(string(want), "other") {
			t.Errorf("%s kept a call as other", p)
		}
	}
}

// A blocked report that waits in the agent's own app raises its question
// with the in_app detail beside the summary (DECISIONS 202).
func TestABlockedReportInTheAgentsAppSaysSo(t *testing.T) {
	for _, inApp := range []bool{true, false} {
		s := newSim(t)
		p := provider.ID("claude-duet")
		c := map[string]any{"kind": "report", "id": "rep_1", "agent": bot, "status": "blocked", "summary": "Approve the payment in Duet", "at_ms": t0.UnixMilli()}
		if inApp {
			c["in_app"] = true
		}
		raw, _ := json.Marshal(c)
		sum := sha256.Sum256(raw)
		s.feed(Input{At: t0, Kind: InputRaw, Provider: p, BotID: bot, Entry: &RawInput{EntryID: "rep_1", ContentHash: hex.EncodeToString(sum[:]), JSON: raw}})
		var got []Detail
		for _, in := range s.m.ActiveInterrupts(p, bot) {
			if in.Kind == KindQuestion {
				got = in.Details
			}
		}
		want := []Detail{{"summary", "Approve the payment in Duet"}}
		if inApp {
			want = append(want, Detail{"in_app", "yes"})
		}
		if !slices.Equal(got, want) {
			t.Errorf("in_app %v: details %+v, want %+v", inApp, got, want)
		}
	}
}
