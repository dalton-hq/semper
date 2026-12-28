package engine

import (
	"reflect"
	"testing"
	"time"

	"github.com/dalton-hq/semper/internal/provider"
	"github.com/dalton-hq/semper/internal/suggest"
)

// The platforms Suggested tasks must work on first:
// Hermes answers in lines Semper reads from the reply;
// Grok Bot official, Claude Duet, OpenAI dots and Meta Muse answer through
// semper_suggest. Each: ask, answer, then Start one.

// platformDay plays one platform's Suggest tasks and Start, and returns the
// agent's bot id there.
type platformDay struct {
	p      provider.ID
	botID  string
	tool   bool
	ask    func(s *sim, at time.Time, nonce, text string)
	answer func(s *sim, at time.Time)
	start  func(s *sim, at time.Time, nonce, text, id string)
	// startRun is whether the start's run is known once its message lands.
	startRun bool
}

var lineTasks = "Here is what I would take on next.\n1. **Suggested:** Write the launch post - The draft is half done\n2. Suggested: Fix the flaky test – It failed twice today"

var toolTasks = []map[string]string{{"title": "Write the launch post", "why": "The draft is half done"}, {"title": "Fix the flaky test", "why": "It failed twice today"}}

func connectorDay(p provider.ID) platformDay {
	return platformDay{
		p: p, botID: bot, tool: true,
		ask: func(s *sim, at time.Time, nonce, text string) {
			s.sendTo(p, bot, at, nonce, text, asSuggest)
			s.delivered(p, bot, at.Add(time.Second), nonce, SendHeld)
		},
		answer: func(s *sim, at time.Time) {
			s.call2(p, at, map[string]any{"kind": "checkin", "id": "c1"})
			s.call2(p, at.Add(time.Second), map[string]any{"kind": "suggest", "id": "s1", "tasks": toolTasks})
		},
		start: func(s *sim, at time.Time, nonce, text, id string) {
			s.sendTo(p, bot, at, nonce, text, starting(id))
			s.delivered(p, bot, at.Add(time.Second), nonce, SendHeld)
		},
	}
}

func TestSuggestTasksWorksOnEveryMainPlatform(t *testing.T) {
	days := []platformDay{
		{
			p: "testbot", botID: bot, startRun: true,
			ask: func(s *sim, at time.Time, nonce, text string) {
				s.send(at, nonce, asSuggest)
				s.entry(at.Add(time.Second), sentPrompt("e1", nonce, text))
			},
			answer: func(s *sim, at time.Time) { s.entry(at, say("e2", lineTasks)) },
			start: func(s *sim, at time.Time, nonce, text, id string) {
				s.send(at, nonce, starting(id))
				s.entry(at.Add(time.Second), sentPrompt("e3", nonce, text))
			},
		},
		{
			p: "hermes", botID: "hermes-agent", startRun: true,
			ask: func(s *sim, at time.Time, nonce, text string) {
				s.sendTo("hermes", "hermes-agent", at, nonce, text, asSuggest)
				s.delivered("hermes", "hermes-agent", at.Add(time.Second), nonce, SendAccepted)
				s.hermes(at.Add(2*time.Second), hermesMessage(1, "user", text, at.Add(time.Second)))
			},
			answer: func(s *sim, at time.Time) {
				s.hermes(at, hermesMessage(2, "assistant", lineTasks, at))
			},
			start: func(s *sim, at time.Time, nonce, text, id string) {
				s.sendTo("hermes", "hermes-agent", at, nonce, text, starting(id))
				s.delivered("hermes", "hermes-agent", at.Add(time.Second), nonce, SendAccepted)
				s.hermes(at.Add(2*time.Second), hermesMessage(3, "user", text, at.Add(time.Second)))
			},
		},
		connectorDay("grokbot-official"),
		connectorDay("claude-duet"),
		connectorDay("openai-dots"), connectorDay("meta-muse"),
	}
	for _, d := range days {
		t.Run(string(d.p), func(t *testing.T) {
			if got := Echoes(d.p); got != d.tool {
				t.Fatalf("Echoes(%s) = %v: it answers through the tool = %v", d.p, got, d.tool)
			}
			s := newSim(t)
			d.ask(s, t0, "n1", suggest.Prompt(d.tool))
			if a := s.ask("n1"); a.State != AskAsked {
				t.Fatalf("ask after the send = %+v", a)
			}
			d.answer(s, t0.Add(time.Minute))
			open := s.suggestions(d.p, d.botID, SuggestionOpen)
			if got, want := titles(open), []string{"Write the launch post", "Fix the flaky test"}; !reflect.DeepEqual(got, want) {
				t.Fatalf("open = %v, want %v", got, want)
			}
			source := SuggestFromReply
			if d.tool {
				source = SuggestFromTool
			}
			for _, o := range open {
				if o.Source != source || o.Why == "" {
					t.Errorf("suggestion = %+v, want source %s with its why", o, source)
				}
			}
			if a := s.ask("n1"); a.State != AskRead || a.Found != 2 {
				t.Fatalf("ask after the answer = %+v, want read with 2 found", a)
			}

			first := open[0]
			d.start(s, t0.Add(time.Hour), "n2", suggest.StartText(first.Title, first.Why), first.ID)
			got, ok := s.m.Suggestion(first.ID)
			if !ok || got.State != SuggestionStarted || got.StartNonce != "n2" || got.StartedAt == nil {
				t.Fatalf("started = %+v", got)
			}
			if d.startRun && (got.StartRunID == "" || got.StartRunID != s.sendRow("n2").RunID) {
				t.Errorf("start run = %q, send run = %q", got.StartRunID, s.sendRow("n2").RunID)
			}
			if left := s.suggestions(d.p, d.botID, SuggestionOpen); len(left) != 1 || left[0].Title != "Fix the flaky test" {
				t.Errorf("open after Start = %v", titles(left))
			}
		})
	}
}

// TestASuggestTasksTypedToHermesOnTelegramIsRead: a person who asks Hermes on
// Telegram with the same words gets the same Suggested list (DECISIONS 261).
func TestASuggestTasksTypedToHermesOnTelegramIsRead(t *testing.T) {
	s := newSim(t)
	telegram := func(seq int, role, text string, at time.Time) map[string]any {
		e := hermesMessage(seq, role, text, at)
		delete(e, "via")
		e["session"] = map[string]any{"id": "tg-1", "source": "telegram"}
		return e
	}
	s.hermes(t0.Add(time.Second), telegram(1, "user", suggest.Prompt(false), t0))
	s.hermes(t0.Add(time.Minute), telegram(2, "assistant", lineTasks, t0.Add(30*time.Second)))
	open := s.suggestions("hermes", "hermes-agent", SuggestionOpen)
	if got, want := titles(open), []string{"Write the launch post", "Fix the flaky test"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("open = %v, want %v", got, want)
	}
	if a := s.ask(TypedAsk("m1")); a.State != AskRead || a.Found != 2 || a.RunID == "" || a.RunID != open[0].RunID {
		t.Errorf("typed ask = %+v, suggestions' run %q", a, open[0].RunID)
	}
	// Starting one from Semper is a send through Semper's own conversation.
	s.sendTo("hermes", "hermes-agent", t0.Add(time.Hour), "n1", suggest.StartText(open[1].Title, open[1].Why), starting(open[1].ID))
	if got, _ := s.m.Suggestion(open[1].ID); got.State != SuggestionStarted || got.StartNonce != "n1" {
		t.Errorf("started = %+v", got)
	}
}
