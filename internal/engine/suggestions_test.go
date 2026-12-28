package engine

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"reflect"
	"sort"
	"testing"
	"time"

	"github.com/dalton-hq/semper/internal/fact"
	"github.com/dalton-hq/semper/internal/provider"
	"github.com/dalton-hq/semper/internal/suggest"
)

// Suggested tasks (DECISIONS 260 to 265).

const duet provider.ID = "claude-duet"

func asSuggest(c *CommandInput) { c.Suggest = true }

func starting(id string) func(*CommandInput) {
	return func(c *CommandInput) { c.SuggestionID = id }
}

// openSuggestions lists an agent's suggestions in a state, by time.
func (s *sim) suggestions(p provider.ID, botID, state string) []SuggestionRow {
	var out []SuggestionRow
	for _, r := range s.m.SuggestionsOf(p, botID) {
		if state == "" || r.State == state {
			out = append(out, r)
		}
	}
	return out
}

func titles(rows []SuggestionRow) []string {
	out := []string{}
	for _, r := range rows {
		out = append(out, r.Title)
	}
	return out
}

func (s *sim) ask(nonce string) SuggestAskRow {
	s.t.Helper()
	a, ok := s.m.SuggestAsk(nonce)
	if !ok {
		s.t.Fatalf("no suggest ask %s", nonce)
	}
	return a
}

func hasEvent(evs []Event, typ string) bool {
	for _, e := range evs {
		if e.Type == typ {
			return true
		}
	}
	return false
}

const reply = "Here is what I would take on.\n- Suggested: Write the launch post - The draft is half done\n- Suggested: Fix the flaky test - It failed twice today"

// TestSuggestionsAreReadFromTheReplyToASuggestSend: the agent's reply in the
// run the send landed in, only after the person's message.
func TestSuggestionsAreReadFromTheReplyToASuggestSend(t *testing.T) {
	s := newSim(t)
	s.entry(t0, say("e0", "Suggested: Not this one - it came before the ask"))
	evs := s.send(t0.Add(time.Minute), "n1", asSuggest)
	if !hasEvent(evs, EvSuggestAskUpdated) {
		t.Fatalf("events = %v, want %s", types(evs), EvSuggestAskUpdated)
	}
	if a := s.ask("n1"); a.State != AskAsked || !a.Reading || a.RunID != "" || !a.AskedAt.Equal(t0.Add(time.Minute)) {
		t.Fatalf("ask after the send = %+v", a)
	}
	s.entry(t0.Add(2*time.Minute), sentPrompt("e1", "n1", suggest.Prompt(false)))
	run := s.sendRow("n1").RunID
	if a := s.ask("n1"); a.RunID != run || run == "" {
		t.Fatalf("ask run = %q, send run = %q", a.RunID, run)
	}
	evs = s.entry(t0.Add(3*time.Minute), say("e2", reply))
	if !hasEvent(evs, EvSuggestionRecorded) {
		t.Fatalf("events = %v, want %s", types(evs), EvSuggestionRecorded)
	}
	open := s.suggestions("testbot", bot, SuggestionOpen)
	if got, want := titles(open), []string{"Write the launch post", "Fix the flaky test"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("open = %v, want %v", got, want)
	}
	first := open[0]
	if first.Source != SuggestFromReply || first.EntryID != "e2" || first.RunID != run || first.Why != "The draft is half done" ||
		first.ID != ID("sug", "testbot", bot, "e2", "0") || !first.At.Equal(t0.Add(3*time.Minute)) {
		t.Errorf("first = %+v", first)
	}
	if a := s.ask("n1"); a.State != AskRead || a.Found != 2 || !a.Reading {
		t.Errorf("ask after the reply = %+v, want read with 2 found", a)
	}
}

func TestAReplyWithNoLinesIsItsOwnWordsUntilALaterOneHasThem(t *testing.T) {
	s := newSim(t)
	s.send(t0, "n1", asSuggest)
	s.entry(t0.Add(time.Minute), sentPrompt("e1", "n1", suggest.Prompt(false)))
	s.entry(t0.Add(2*time.Minute), say("e2", "Let me look at the channel first."))
	if a := s.ask("n1"); a.State != AskOwnWords {
		t.Fatalf("ask = %+v, want own_words", a)
	}
	s.entry(t0.Add(3*time.Minute), say("e3", "Suggested: Triage the inbox - 40 unread"))
	if a := s.ask("n1"); a.State != AskRead || a.Found != 1 {
		t.Fatalf("ask = %+v, want read with 1 found", a)
	}
	// A later reply with no lines does not undo what was read.
	s.entry(t0.Add(4*time.Minute), say("e4", "That is all."))
	if a := s.ask("n1"); a.State != AskRead {
		t.Errorf("ask = %+v, want still read", a)
	}
}

// TestASuggestTasksTypedInTheAgentsOwnAppIsReadByItsWords: in the provider's own
// app Semper sends nothing, so the person's message with the words opens the
// ask (DECISIONS 261). The words alone, a connector agent and a message that
// came from a Semper send open nothing more.
func TestASuggestTasksTypedInTheAgentsOwnAppIsReadByItsWords(t *testing.T) {
	s := newSim(t)
	s.entry(t0, prompt("e1", "Before we start:\n"+suggest.Prompt(false)))
	a := s.ask("entry:e1")
	if a.State != AskAsked || !a.Reading || a.RunID == "" || !a.AskedAt.Equal(t0) {
		t.Fatalf("ask = %+v, want asked and reading in the message's run", a)
	}
	s.entry(t0.Add(time.Minute), say("e2", reply))
	if got := titles(s.suggestions("testbot", bot, SuggestionOpen)); len(got) != 2 {
		t.Fatalf("open = %v, want the reply's two", got)
	}
	if a := s.ask("entry:e1"); a.State != AskRead || a.Found != 2 {
		t.Errorf("ask = %+v, want read with 2 found", a)
	}

	t.Run("not the tool's words, nor a send's own message", func(t *testing.T) {
		s := newSim(t)
		s.entry(t0, prompt("e1", suggest.Prompt(true)))
		s.send(t0.Add(time.Minute), "n1", asSuggest)
		s.entry(t0.Add(2*time.Minute), sentPrompt("e2", "n1", suggest.Prompt(false)))
		if asks := s.m.SuggestAsksOf("testbot", bot); len(asks) != 1 || asks[0].Nonce != "n1" {
			t.Errorf("asks = %+v, want only the send's", asks)
		}
	})
}

func TestOnlyTheReplyIsRead(t *testing.T) {
	t.Run("a message with no suggest ask", func(t *testing.T) {
		s := newSim(t)
		s.send(t0, "n1")
		s.entry(t0.Add(time.Minute), sentPrompt("e1", "n1", "How is it going?"))
		s.entry(t0.Add(2*time.Minute), say("e2", reply))
		if got := s.suggestions("testbot", bot, ""); len(got) != 0 {
			t.Errorf("suggestions = %v, want none", titles(got))
		}
	})
	t.Run("after another message from the person", func(t *testing.T) {
		s := newSim(t)
		s.send(t0, "n1", asSuggest)
		s.entry(t0.Add(time.Minute), sentPrompt("e1", "n1", suggest.Prompt(false)))
		s.entry(t0.Add(2*time.Minute), prompt("e2", "Actually, never mind."))
		if a := s.ask("n1"); a.Reading {
			t.Fatalf("ask = %+v, want reading off after the person's next message", a)
		}
		s.entry(t0.Add(3*time.Minute), say("e3", reply))
		if got := s.suggestions("testbot", bot, ""); len(got) != 0 {
			t.Errorf("suggestions = %v, want none", titles(got))
		}
		if a := s.ask("n1"); a.State != AskAsked {
			t.Errorf("ask = %+v, want still asked", a)
		}
	})
	t.Run("a new suggest ask takes over", func(t *testing.T) {
		s := newSim(t)
		s.send(t0, "n1", asSuggest)
		s.entry(t0.Add(time.Minute), sentPrompt("e1", "n1", suggest.Prompt(false)))
		s.send(t0.Add(2*time.Minute), "n2", asSuggest)
		s.entry(t0.Add(2*time.Minute), sentPrompt("e2", "n2", suggest.Prompt(false)))
		s.entry(t0.Add(3*time.Minute), say("e3", reply))
		if a := s.ask("n1"); a.Reading || a.Found != 0 {
			t.Errorf("first ask = %+v, want closed with none", a)
		}
		if a := s.ask("n2"); !a.Reading || a.Found != 2 {
			t.Errorf("second ask = %+v, want reading with 2", a)
		}
	})
}

// TestTheSameEntrySeenAgainChangesNothingTwice: a reply that grows as the
// agent writes (Hermes streams) keeps one row per line.
func TestTheSameEntrySeenAgainChangesNothingTwice(t *testing.T) {
	s := newSim(t)
	s.send(t0, "n1", asSuggest)
	s.entry(t0.Add(time.Minute), sentPrompt("e1", "n1", suggest.Prompt(false)))
	s.entry(t0.Add(2*time.Minute), say("e2", "Suggested: Write the post - due"))
	s.entry(t0.Add(2*time.Minute), say("e2", "Suggested: Write the post - due Friday\nSuggested: Plan Q1 - soon"))
	got := s.suggestions("testbot", bot, "")
	if want := []string{"Write the post", "Plan Q1"}; !reflect.DeepEqual(titles(got), want) {
		t.Fatalf("suggestions = %v, want %v", titles(got), want)
	}
	if got[0].Why != "due Friday" {
		t.Errorf("why = %q, want the newer words", got[0].Why)
	}
	if a := s.ask("n1"); a.Found != 2 {
		t.Errorf("found = %d, want 2", a.Found)
	}
	// The same version once more: no event at all for it.
	evs := s.entry(t0.Add(2*time.Minute), say("e2", "Suggested: Write the post - due Friday\nSuggested: Plan Q1 - soon"))
	if hasEvent(evs, EvSuggestionRecorded) || hasEvent(evs, EvSuggestAskUpdated) {
		t.Errorf("events = %v, want no suggestion events", types(evs))
	}
}

func TestTheSameTitleReplacesTheOpenOne(t *testing.T) {
	s := newSim(t)
	s.call2(duet, t0, map[string]any{"kind": "suggest", "id": "s1", "tasks": []map[string]string{{"title": "Write the post", "why": "old"}}})
	s.call2(duet, t0.Add(time.Hour), map[string]any{"kind": "suggest", "id": "s2", "tasks": []map[string]string{{"title": " write  the post. ", "why": "new"}, {"title": "Other"}}})
	open := s.suggestions(duet, bot, SuggestionOpen)
	if len(open) != 2 {
		t.Fatalf("open = %v, want 2", titles(open))
	}
	sort.Slice(open, func(i, j int) bool { return open[i].ID < open[j].ID })
	var post SuggestionRow
	for _, r := range open {
		if suggest.Key(r.Title) == suggest.Key("Write the post") {
			post = r
		}
	}
	if post.ID != ID("sug", string(duet), bot, "s1", "0") || post.Why != "new" || post.EntryID != "s2" || !post.At.Equal(t0.Add(time.Hour)) {
		t.Errorf("replaced = %+v, want the first id with the newer why, entry and time", post)
	}
	// Dismissed, the same title comes back as a new one.
	s.command(t0.Add(2*time.Hour), CommandInput{Kind: CommandSuggestionDismiss, SuggestionID: post.ID})
	s.call2(duet, t0.Add(3*time.Hour), map[string]any{"kind": "suggest", "id": "s3", "tasks": []map[string]string{{"title": "Write the post"}}})
	if got := s.suggestions(duet, bot, SuggestionOpen); len(got) != 2 {
		t.Errorf("open = %v, want Other and a new Write the post", titles(got))
	}
}

func TestToolSuggestionsAnswerTheNewestAsk(t *testing.T) {
	s := newSim(t)
	s.sendTo(duet, bot, t0, "n1", suggest.Prompt(true), asSuggest)
	s.delivered(duet, bot, t0.Add(time.Second), "n1", SendHeld)
	if a := s.ask("n1"); a.RunID == "" || a.State != AskAsked {
		t.Fatalf("ask = %+v, want asked, in the held message's run", a)
	}
	// A connector agent's check-in is no answer in its own words.
	s.call2(duet, t0.Add(time.Minute), map[string]any{"kind": "checkin", "id": "c1"})
	if a := s.ask("n1"); a.State != AskAsked {
		t.Fatalf("ask after the check-in = %+v, want still asked", a)
	}
	evs := s.call2(duet, t0.Add(2*time.Minute), map[string]any{"kind": "suggest", "id": "s1", "tasks": []map[string]string{
		{"title": "Write the post", "why": "due"}, {"title": "Plan Q1"}}})
	if !hasEvent(evs, EvSuggestionRecorded) {
		t.Fatalf("events = %v", types(evs))
	}
	got := s.suggestions(duet, bot, SuggestionOpen)
	if len(got) != 2 || got[0].Source != SuggestFromTool || got[0].EntryID != "s1" {
		t.Fatalf("suggestions = %+v", got)
	}
	if a := s.ask("n1"); a.State != AskRead || a.Found != 2 {
		t.Errorf("ask = %+v, want read with 2 found", a)
	}
	if m, ok := s.m.Message(duet, bot, "s1"); !ok || m.Text != "Suggested 2 tasks." {
		t.Errorf("the call's note = %+v, %v", m, ok)
	}
}

func TestStartingASuggestionIsASend(t *testing.T) {
	s := newSim(t)
	s.send(t0, "n1", asSuggest)
	s.entry(t0.Add(time.Minute), sentPrompt("e1", "n1", suggest.Prompt(false)))
	s.entry(t0.Add(2*time.Minute), say("e2", reply))
	id := s.suggestions("testbot", bot, SuggestionOpen)[0].ID

	evs := s.send(t0.Add(time.Hour), "n2", starting(id))
	if !hasEvent(evs, EvSuggestionStarted) {
		t.Fatalf("events = %v, want %s", types(evs), EvSuggestionStarted)
	}
	got, _ := s.m.Suggestion(id)
	if got.State != SuggestionStarted || got.StartNonce != "n2" || got.StartedAt == nil || !got.StartedAt.Equal(t0.Add(time.Hour)) {
		t.Fatalf("after Start = %+v", got)
	}
	if r := s.sendRow("n2"); r.SuggestionID != id {
		t.Errorf("send row = %+v, want it to name the suggestion", r)
	}
	s.entry(t0.Add(time.Hour+time.Minute), sentPrompt("e3", "n2", suggest.StartText(got.Title, got.Why)))
	got, _ = s.m.Suggestion(id)
	if got.StartRunID == "" || got.StartRunID != s.sendRow("n2").RunID {
		t.Errorf("start run = %q, want the send's %q", got.StartRunID, s.sendRow("n2").RunID)
	}
	// Starting it again changes nothing.
	if evs := s.send(t0.Add(2*time.Hour), "n3", starting(id)); hasEvent(evs, EvSuggestionStarted) {
		t.Errorf("a second Start made %v", types(evs))
	}
}

// TestATaskForAnotherAgentStartsWithTheOneItIsSentTo (DECISIONS 307): planner
// on Claude Duet suggests work for travel on OpenAI dots. Nothing goes until
// the person sends it; then the send to travel starts it.
func TestATaskForAnotherAgentStartsWithTheOneItIsSentTo(t *testing.T) {
	const dots provider.ID = "openai-dots"
	s := newSim(t)
	s.call2(duet, t0, map[string]any{"kind": "checkin", "id": "c1"})
	s.call2(dots, t0, map[string]any{"kind": "checkin", "id": "c1"})
	s.call2(duet, t0.Add(time.Minute), map[string]any{"kind": "suggest", "id": "s1", "tasks": []map[string]string{
		{"title": "Book a room", "why": "The review is there", "for": "travel"}, {"title": "Book a room"}}})
	open := s.suggestions(duet, bot, SuggestionOpen)
	if len(open) != 2 || open[0].For != "travel" || open[1].For != "" {
		t.Fatalf("suggestions = %+v, want one for travel and one its own, though the titles match", open)
	}

	// Its own task still starts only with itself; the other goes to who gets it.
	s.sendTo(dots, bot, t0.Add(time.Hour), "n0", "go", starting(open[1].ID))
	if own, _ := s.m.Suggestion(open[1].ID); own.State != SuggestionOpen {
		t.Fatalf("its own task started with another agent: %+v", own)
	}
	s.sendTo(dots, bot, t0.Add(time.Hour), "n1", suggest.StartText(open[0].Title, open[0].Why), starting(open[0].ID))
	s.delivered(dots, bot, t0.Add(time.Hour+time.Second), "n1", SendHeld)
	got, _ := s.m.Suggestion(open[0].ID)
	if got.State != SuggestionStarted || got.StartNonce != "n1" || got.BotID != bot || got.Provider != duet || got.StartRunID != s.sendRow("n1").RunID || got.StartRunID == "" {
		t.Errorf("after the send = %+v, want started, in the other agent's run", got)
	}
}

// TestKeepGoingNeverSendsAnotherAgentsTask: only the person hands work over.
func TestKeepGoingNeverSendsAnotherAgentsTask(t *testing.T) {
	s := newSim(t)
	s.call2(duet, t0, map[string]any{"kind": "suggest", "id": "s1", "tasks": []map[string]string{{"title": "Book a room", "for": "travel"}}})
	r := reducer{m: s.m}
	if r.hasOpenSuggestion(duet, bot) {
		t.Error("Keep going would take a task that is for another agent")
	}
	s.call2(duet, t0.Add(time.Minute), map[string]any{"kind": "suggest", "id": "s2", "tasks": []map[string]string{{"title": "Plan Q1"}}})
	if got, ok := r.firstOpen(duet, bot); !ok || got.Title != "Plan Q1" {
		t.Errorf("first open = %+v, %v, want its own", got, ok)
	}
}

// TestAStartTypedInTheAgentsOwnAppStartsIt: Start through the provider's app
// puts its words in the box; the person's message with them starts the
// suggestion it names, in the run it landed in (DECISIONS 261).
func TestAStartTypedInTheAgentsOwnAppStartsIt(t *testing.T) {
	s := newSim(t)
	s.entry(t0, prompt("e1", suggest.Prompt(false)))
	s.entry(t0.Add(time.Minute), say("e2", reply))
	open := s.suggestions("testbot", bot, SuggestionOpen)
	evs := s.entry(t0.Add(time.Hour), prompt("e3", suggest.StartText(open[1].Title, open[1].Why)))
	if !hasEvent(evs, EvSuggestionStarted) {
		t.Fatalf("events = %v, want %s", types(evs), EvSuggestionStarted)
	}
	got, _ := s.m.Suggestion(open[1].ID)
	if got.State != SuggestionStarted || got.StartedAt == nil || !got.StartedAt.Equal(t0.Add(time.Hour)) || got.StartRunID == "" || got.StartNonce != "" {
		t.Errorf("after a typed Start = %+v", got)
	}
	if first, _ := s.m.Suggestion(open[0].ID); first.State != SuggestionOpen {
		t.Errorf("the other one = %+v, want still open", first)
	}
	// Words that only begin the same, or name no suggestion, start nothing.
	if evs := s.entry(t0.Add(2*time.Hour), prompt("e4", suggest.StartPrefix+"something else.")); hasEvent(evs, EvSuggestionStarted) {
		t.Errorf("an unknown title made %v", types(evs))
	}
}

func TestARefusedStartOpensItAgain(t *testing.T) {
	s := newSim(t)
	s.call2(duet, t0, map[string]any{"kind": "suggest", "id": "s1", "tasks": []map[string]string{{"title": "Write the post"}}})
	id := s.suggestions(duet, bot, SuggestionOpen)[0].ID
	s.sendTo(duet, bot, t0.Add(time.Minute), "n1", suggest.StartText("Write the post", ""), starting(id))
	s.feed(Input{At: t0.Add(2 * time.Minute), Kind: InputOutbox, Provider: duet, BotID: bot,
		Outbox: &OutboxInput{Nonce: "n1", Result: SendRejected, Error: "Claude Duet is off."}})
	got, _ := s.m.Suggestion(id)
	if got.State != SuggestionOpen || got.StartError != "Claude Duet is off." || got.StartNonce != "" || got.StartedAt != nil {
		t.Errorf("after a refused Start = %+v, want open with why", got)
	}
}

func TestARefusedSuggestSendIsNotSent(t *testing.T) {
	s := newSim(t)
	s.send(t0, "n1", asSuggest)
	s.outbox(t0.Add(time.Second), "n1", SendRejected)
	if a := s.ask("n1"); a.State != AskNotSent || a.Reading {
		t.Errorf("ask = %+v, want not_sent", a)
	}
}

func TestDismissingASuggestion(t *testing.T) {
	s := newSim(t)
	s.call2(duet, t0, map[string]any{"kind": "suggest", "id": "s1", "tasks": []map[string]string{{"title": "A"}, {"title": "B"}}})
	rows := s.suggestions(duet, bot, SuggestionOpen)
	evs := s.command(t0.Add(time.Minute), CommandInput{Kind: CommandSuggestionDismiss, SuggestionID: rows[0].ID})
	if !hasEvent(evs, EvSuggestionDismissed) {
		t.Fatalf("events = %v", types(evs))
	}
	got, _ := s.m.Suggestion(rows[0].ID)
	if got.State != SuggestionDismissed || got.DismissedAt == nil || !got.DismissedAt.Equal(t0.Add(time.Minute)) {
		t.Errorf("dismissed = %+v", got)
	}
	// Again, or a started one: nothing.
	if evs := s.command(t0.Add(2*time.Minute), CommandInput{Kind: CommandSuggestionDismiss, SuggestionID: rows[0].ID}); len(evs) != 0 {
		t.Errorf("dismiss again: %v", types(evs))
	}
	s.sendTo(duet, bot, t0.Add(3*time.Minute), "n1", "Go ahead", starting(rows[1].ID))
	if evs := s.command(t0.Add(4*time.Minute), CommandInput{Kind: CommandSuggestionDismiss, SuggestionID: rows[1].ID}); len(evs) != 0 {
		t.Errorf("dismiss a started one: %v", types(evs))
	}
}

// TestAGroupChatMemberIsNamed: in a group chat, the member who wrote the line.
func TestAGroupChatMemberIsNamed(t *testing.T) {
	s := newSim(t)
	s.send(t0, "n1", asSuggest)
	s.entry(t0.Add(time.Minute), sentPrompt("e1", "n1", suggest.Prompt(false)))
	r := &reducer{m: s.m, in: Input{Seq: 99, At: t0.Add(2 * time.Minute), Kind: InputRaw, Provider: "testbot", BotID: bot}, touched: map[string]bool{}}
	r.fact(fact.Fact{Kind: fact.BotMessage, Role: fact.RoleBot, EntryID: "e2", At: t0.Add(2 * time.Minute), Text: "Suggested: Tidy the docs - stale", Author: "research"}, "e2", false)
	for _, e := range r.out {
		s.m.Apply(e)
	}
	got := s.suggestions("testbot", bot, SuggestionOpen)
	if len(got) != 1 || got[0].Author != "research" {
		t.Errorf("suggestions = %+v, want one by research", got)
	}
}

// call2 feeds one connector tool call for a provider, as the door records it.
func (s *sim) call2(p provider.ID, at time.Time, c map[string]any) []Event {
	s.t.Helper()
	c["at_ms"] = at.UnixMilli()
	c["agent"] = bot
	raw, _ := json.Marshal(c)
	sum := sha256.Sum256(raw)
	id, _ := c["id"].(string)
	return s.feed(Input{At: at, Kind: InputRaw, Provider: p, BotID: bot,
		Entry: &RawInput{EntryID: id, ContentHash: hex.EncodeToString(sum[:]), JSON: raw}})
}

const suggestionsGolden = "../../testdata/golden/engine/suggestions.json"

// suggestionsDay is one morning of Suggested tasks: an agent asked,
// answering in lines, one started and one dismissed; a Duet agent asked,
// answering through the tool; a refused Start.
func suggestionsDay(t *testing.T) *sim {
	t.Helper()
	s := newSim(t)
	s.feed(Input{At: t0, Kind: InputRoster, Roster: []provider.Bot{{ID: bot, Name: "blog"}}})
	s.send(t0, "n1", asSuggest)
	s.entry(t0.Add(time.Minute), sentPrompt("e1", "n1", suggest.Prompt(false)))
	s.entry(t0.Add(2*time.Minute), say("e2", reply))
	open := s.suggestions("testbot", bot, SuggestionOpen)
	s.send(t0.Add(time.Hour), "n2", starting(open[0].ID))
	s.entry(t0.Add(time.Hour+time.Minute), sentPrompt("e3", "n2", suggest.StartText(open[0].Title, open[0].Why)))
	s.command(t0.Add(2*time.Hour), CommandInput{Kind: CommandSuggestionDismiss, SuggestionID: open[1].ID})

	s.sendTo(duet, bot, t0, "n3", suggest.Prompt(true), asSuggest)
	s.delivered(duet, bot, t0.Add(time.Second), "n3", SendHeld)
	s.call2(duet, t0.Add(time.Minute), map[string]any{"kind": "checkin", "id": "c1"})
	s.call2(duet, t0.Add(2*time.Minute), map[string]any{"kind": "suggest", "id": "s1", "tasks": []map[string]string{
		{"title": "Plan the week", "why": "Monday is busy"}, {"title": "Close stale issues"}}})
	duetOpen := s.suggestions(duet, bot, SuggestionOpen)
	s.sendTo(duet, bot, t0.Add(3*time.Minute), "n4", suggest.StartText(duetOpen[1].Title, ""), starting(duetOpen[1].ID))
	s.feed(Input{At: t0.Add(4 * time.Minute), Kind: InputOutbox, Provider: duet, BotID: bot,
		Outbox: &OutboxInput{Nonce: "n4", Result: SendRejected, Error: "Claude Duet is off."}})
	return s
}

// TestGoldenSuggestions: the morning above, compared with
// testdata/golden/engine/suggestions.json. Run with -update after an
// intended change and read the diff.
func TestGoldenSuggestions(t *testing.T) {
	got, err := suggestionsDay(t).m.Dump()
	if err != nil {
		t.Fatal(err)
	}
	if *update {
		if err := os.WriteFile(suggestionsGolden, got, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(suggestionsGolden)
	if err != nil {
		t.Fatalf("read golden (run with -update to create it): %v", err)
	}
	if !bytes.Equal(got, want) {
		t.Errorf("projections differ from %s; run with -update and read the diff", suggestionsGolden)
		diffLines(t, string(want), string(got))
	}
}

// TestSuggestionsOnSQLiteReplayToTheSameRows: the rows read back from SQLite
// are the reducer's, and a replay rebuilds them byte for byte.
func TestSuggestionsOnSQLiteReplayToTheSameRows(t *testing.T) {
	db := openDB(t)
	w, now := sqlWriter(t, db)
	ctx := context.Background()
	*now = t0
	if err := w.RecordRoster(ctx, "testbot", []provider.Bot{{ID: bot, Name: "blog", Raw: json.RawMessage(`{}`)}}); err != nil {
		t.Fatal(err)
	}
	if _, err := w.RecordSend(ctx, "testbot", bot, CommandInput{Kind: CommandSend, Nonce: "n1", ClientRequestID: "r1", Text: suggest.Prompt(false), Suggest: true}); err != nil {
		t.Fatal(err)
	}
	*now = t0.Add(time.Minute)
	if err := w.RecordPage(ctx, "testbot", bot, page(rawEntry("e1", t0.Add(time.Minute), sentPrompt("e1", "n1", suggest.Prompt(false))),
		rawEntry("e2", t0.Add(2*time.Minute), say("e2", reply)))); err != nil {
		t.Fatal(err)
	}
	all, err := ListSuggestions(ctx, db.Reader(), t0)
	if err != nil || len(all) != 2 || all[0].Title != "Write the launch post" || all[1].Title != "Fix the flaky test" {
		t.Fatalf("ListSuggestions = %+v, %v", all, err)
	}
	*now = t0.Add(time.Hour)
	if _, err := w.RecordSend(ctx, "testbot", bot, CommandInput{Kind: CommandSend, Nonce: "n2", ClientRequestID: "r2", Text: "Go", SuggestionID: all[0].ID}); err != nil {
		t.Fatal(err)
	}
	dismissed, err := w.RecordSuggestionDismiss(ctx, CommandInput{Kind: CommandSuggestionDismiss, SuggestionID: all[1].ID})
	if err != nil || dismissed.State != SuggestionDismissed {
		t.Fatalf("dismiss = %+v, %v", dismissed, err)
	}
	if _, err := w.RecordSuggestionDismiss(ctx, CommandInput{Kind: CommandSuggestionDismiss, SuggestionID: all[1].ID}); !errors.Is(err, ErrSuggestionClosed) {
		t.Errorf("dismiss again = %v, want ErrSuggestionClosed", err)
	}
	if _, err := w.RecordSuggestionDismiss(ctx, CommandInput{Kind: CommandSuggestionDismiss, SuggestionID: "sug_none"}); !errors.Is(err, ErrNotFound) {
		t.Errorf("dismiss none = %v, want ErrNotFound", err)
	}
	// Started ones show for a while; dismissed ones never.
	if shown, _ := ListSuggestions(ctx, db.Reader(), t0); len(shown) != 1 || shown[0].State != SuggestionStarted {
		t.Errorf("shown = %+v, want the started one", shown)
	}
	if shown, _ := ListSuggestions(ctx, db.Reader(), t0.Add(2*time.Hour)); len(shown) != 0 {
		t.Errorf("shown after its window = %+v, want none", shown)
	}
	asks, err := LatestSuggestAsks(ctx, db.Reader())
	if err != nil || len(asks) != 1 || asks[0].State != AskRead || asks[0].Found != 2 {
		t.Errorf("LatestSuggestAsks = %+v, %v", asks, err)
	}
	if got, ok, err := SuggestionByID(ctx, db.Reader(), all[0].ID); err != nil || !ok || got.StartNonce != "n2" {
		t.Errorf("SuggestionByID = %+v, %v, %v", got, ok, err)
	}
	before := dumpSQL(t, db)
	if !bytes.Contains(before, []byte(`"suggestions"`)) || !bytes.Contains(before, []byte(`"suggest_asks"`)) {
		t.Fatal("the dump leaves out suggestions")
	}
	if err := w.Replay(ctx); err != nil {
		t.Fatal(err)
	}
	if after := dumpSQL(t, db); !bytes.Equal(before, after) {
		t.Error("replay changed the projections")
		diffLines(t, string(before), string(after))
	}
}
