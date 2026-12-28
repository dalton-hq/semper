package engine

import (
	"strings"
	"testing"
	"time"

	"github.com/dalton-hq/semper/internal/fact"
	"github.com/dalton-hq/semper/internal/provider"
)

// Hermes and Claude entries carry no nonce of Semper's: a send joins its run
// by the person's message in Semper's own conversation, matched by its text
// and files (DECISIONS 184).

func (s *sim) sendTo(p provider.ID, botID string, at time.Time, nonce, text string, extra ...func(*CommandInput)) {
	s.t.Helper()
	c := &CommandInput{Kind: CommandSend, Nonce: nonce, ClientRequestID: "req-" + nonce, Text: text}
	for _, f := range extra {
		f(c)
	}
	s.feed(Input{At: at, Kind: InputCommand, Provider: p, BotID: botID, Command: c})
}

func (s *sim) delivered(p provider.ID, botID string, at time.Time, nonce, result string) {
	s.t.Helper()
	s.feed(Input{At: at, Kind: InputOutbox, Provider: p, BotID: botID,
		Outbox: &OutboxInput{Nonce: nonce, ClientRequestID: "req-" + nonce, Result: result}})
}

// hermesOther is a row of another Hermes session, such as the CLI's.
func hermesOther(seq int, text string, at time.Time) map[string]any {
	e := hermesMessage(seq, "user", text, at)
	delete(e, "via")
	e["session"] = map[string]any{"id": "cli-1", "source": "cli"}
	return e
}

func claudeUser(id string, at time.Time, text string, files ...map[string]any) map[string]any {
	content := []any{map[string]any{"type": "text", "text": text}}
	for _, f := range files {
		content = append(content, f)
	}
	return claudeEvent(id, at, map[string]any{"type": "user.message", "content": content}, nil)
}

func claudeAgent(id string, at time.Time, text string) map[string]any {
	return claudeEvent(id, at, map[string]any{"type": "agent.message", "content": []any{map[string]any{"type": "text", "text": text}}}, nil)
}

// TestAMessageToSeveralAgentsJoinsEveryRun: the bug the multi-agent page
// showed. A message sent to Hermes, Claude and testbot together lands in
// a run for each, and each send names its run.
func TestAMessageToSeveralAgentsJoinsEveryRun(t *testing.T) {
	s := newSim(t)
	const text = "Status of the release?"
	batch := func(c *CommandInput) { c.BatchID = "b-1" }
	s.sendTo("testbot", bot, t0, "n-g", text, batch)
	s.sendTo("hermes", "hermes-agent", t0, "n-h", text, batch)
	s.sendTo("claude", "agent_1", t0, "n-c", text, batch)
	for _, d := range []struct {
		p     provider.ID
		bot   string
		nonce string
	}{{"testbot", bot, "n-g"}, {"hermes", "hermes-agent", "n-h"}, {"claude", "agent_1", "n-c"}} {
		s.delivered(d.p, d.bot, t0.Add(time.Second), d.nonce, SendAccepted)
	}
	s.entry(t0.Add(2*time.Second), sentPrompt("t1u", "n-g", text))
	s.hermes(t0.Add(2*time.Second), hermesMessage(1, "user", text, t0.Add(time.Second)))
	s.claude(t0.Add(2*time.Second), claudeUser("sevt_1", t0.Add(time.Second), text))
	s.hermes(t0.Add(5*time.Second), hermesMessage(2, "assistant", "Green.", t0.Add(4*time.Second)))
	s.claude(t0.Add(5*time.Second), claudeAgent("sevt_2", t0.Add(4*time.Second), "Shipped."))

	sends := s.m.SendsInBatch("b-1")
	if len(sends) != 3 {
		t.Fatalf("sends = %+v", sends)
	}
	for _, sd := range sends {
		want := ID("run", string(sd.Provider), sd.BotID, "nonce", sd.Nonce)
		if sd.RunID != want {
			t.Errorf("%s send run = %q, want %q", sd.Provider, sd.RunID, want)
		}
		run, ok := s.m.Run(want)
		if !ok || run.Trigger != RunTriggerSent || run.MessageCount != map[provider.ID]int{"testbot": 1, "hermes": 2, "claude": 2}[sd.Provider] {
			t.Errorf("%s run = %+v %v, want Semper's run with the message and its answer", sd.Provider, run, ok)
		}
	}
}

func TestOwnConversationSendsJoinByTextAndFiles(t *testing.T) {
	const hb, cb = "hermes-agent", "agent_1"
	sha := strings.Repeat("ab", 32)
	img := fact.Attachment{ID: sha, Name: "shot.png", MIME: "image/png", Size: 10}
	block := func(id string) map[string]any {
		return map[string]any{"type": "image", "source": map[string]any{"type": "base64", "media_type": "image/png", "semper_sha256": id, "semper_bytes": 10}}
	}
	type step func(s *sim)
	for _, tt := range []struct {
		name  string
		steps []step
		want  map[string]string // nonce: entry the send's run started from, "" for none
	}{
		{"hermes: the message joins its send",
			[]step{
				func(s *sim) { s.sendTo("hermes", hb, t0, "n1", "Clean up.") },
				func(s *sim) { s.hermes(t0.Add(time.Second), hermesMessage(1, "user", "Clean up.", t0)) },
			},
			map[string]string{"n1": "nonce"}},
		{"hermes: the entry comes before the delivery result",
			[]step{
				func(s *sim) { s.sendTo("hermes", hb, t0, "n1", "Clean up.") },
				func(s *sim) { s.hermes(t0.Add(time.Second), hermesMessage(1, "user", "Clean up.", t0)) },
				func(s *sim) { s.delivered("hermes", hb, t0.Add(2*time.Second), "n1", SendAccepted) },
			},
			map[string]string{"n1": "nonce"}},
		{"hermes: a lost answer, then the message shows it went",
			[]step{
				func(s *sim) { s.sendTo("hermes", hb, t0, "n1", "Clean up.") },
				func(s *sim) { s.delivered("hermes", hb, t0.Add(time.Second), "n1", SendUnknown) },
				func(s *sim) { s.hermes(t0.Add(2*time.Second), hermesMessage(1, "user", "Clean up.", t0)) },
			},
			map[string]string{"n1": "nonce"}},
		{"hermes: the same words twice join in order",
			[]step{
				func(s *sim) { s.sendTo("hermes", hb, t0, "n1", "Again.") },
				func(s *sim) { s.sendTo("hermes", hb, t0.Add(time.Hour), "n2", "Again.") },
				func(s *sim) { s.hermes(t0.Add(time.Second), hermesMessage(1, "user", "Again.", t0)) },
				func(s *sim) {
					s.hermes(t0.Add(time.Hour+time.Second), hermesMessage(2, "user", "Again.", t0.Add(time.Hour)))
				},
			},
			map[string]string{"n1": "nonce", "n2": "nonce"}},
		{"hermes: another session's message with the same words joins nothing",
			[]step{
				func(s *sim) { s.sendTo("hermes", hb, t0, "n1", "Clean up.") },
				func(s *sim) { s.hermes(t0.Add(time.Second), hermesOther(1, "Clean up.", t0)) },
			},
			map[string]string{"n1": ""}},
		{"hermes: other words join nothing",
			[]step{
				func(s *sim) { s.sendTo("hermes", hb, t0, "n1", "Clean up.") },
				func(s *sim) { s.hermes(t0.Add(time.Second), hermesMessage(1, "user", "Something else.", t0)) },
			},
			map[string]string{"n1": ""}},
		{"hermes: a refused send joins nothing",
			[]step{
				func(s *sim) { s.sendTo("hermes", hb, t0, "n1", "Clean up.") },
				func(s *sim) { s.delivered("hermes", hb, t0.Add(time.Second), "n1", SendRejected) },
				func(s *sim) { s.hermes(t0.Add(2*time.Second), hermesMessage(1, "user", "Clean up.", t0)) },
			},
			map[string]string{"n1": ""}},
		{"hermes: another agent's send joins nothing",
			[]step{
				func(s *sim) { s.sendTo("hermes", "other-profile", t0, "n1", "Clean up.") },
				func(s *sim) { s.hermes(t0.Add(time.Second), hermesMessage(1, "user", "Clean up.", t0)) },
			},
			map[string]string{"n1": ""}},
		{"claude: the message joins its send",
			[]step{
				func(s *sim) { s.sendTo("claude", cb, t0, "n1", "Ship it.") },
				func(s *sim) { s.claude(t0.Add(time.Second), claudeUser("sevt_1", t0, "Ship it.")) },
			},
			map[string]string{"n1": "nonce"}},
		{"claude: files must match too",
			[]step{
				func(s *sim) {
					s.sendTo("claude", cb, t0, "n1", "Look.", func(c *CommandInput) { c.Attachments = []fact.Attachment{img} })
				},
				func(s *sim) { s.sendTo("claude", cb, t0.Add(time.Second), "n2", "Look.") },
				func(s *sim) { s.claude(t0.Add(2*time.Second), claudeUser("sevt_1", t0, "Look.")) },
				func(s *sim) {
					s.claude(t0.Add(time.Hour), claudeUser("sevt_2", t0.Add(time.Hour), "Look.", block(sha)))
				},
			},
			map[string]string{"n1": "nonce", "n2": "nonce"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			s := newSim(t)
			for _, st := range tt.steps {
				st(s)
			}
			for nonce, want := range tt.want {
				got := s.sendRow(nonce)
				switch want {
				case "":
					if got.RunID != "" {
						t.Errorf("send %s joined %s, want none", nonce, got.RunID)
					}
				case "nonce":
					if w := ID("run", string(got.Provider), got.BotID, "nonce", nonce); got.RunID != w {
						t.Errorf("send %s run = %q, want its own run %q", nonce, got.RunID, w)
					}
				}
			}
		})
	}
}

// TestOwnConversationJoinsReplayToTheSameRows: the join reads only inputs.
func TestOwnConversationJoinsReplayToTheSameRows(t *testing.T) {
	feed := func() SendRow {
		s := newSim(t)
		s.sendTo("hermes", "hermes-agent", t0, "n1", "Clean up.", func(c *CommandInput) { c.BatchID = "b-1" })
		s.delivered("hermes", "hermes-agent", t0.Add(time.Second), "n1", SendAccepted)
		s.hermes(t0.Add(2*time.Second), hermesMessage(1, "user", "Clean up.", t0))
		return s.sendRow("n1")
	}
	a, b := feed(), feed()
	if a.RunID == "" || a.RunID != b.RunID {
		t.Errorf("runs = %q and %q, want the same run both times", a.RunID, b.RunID)
	}
}
