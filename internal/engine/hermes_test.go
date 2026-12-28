package engine

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"testing"
	"time"
)

// Hermes entries as the adapter records them (docs/HERMES_API.md 2).

const hermesRun = "run_0123456789abcdef0123456789abcdef"

func (s *sim) hermes(seen time.Time, e map[string]any) []Event {
	s.t.Helper()
	raw, _ := json.Marshal(e)
	sum := sha256.Sum256(raw)
	id, _ := e["id"].(string)
	return s.feed(Input{At: seen, Kind: InputRaw, Provider: "hermes", BotID: "hermes-agent",
		Entry: &RawInput{EntryID: id, ContentHash: hex.EncodeToString(sum[:]), JSON: raw}})
}

func hermesMessage(seq int, role, text string, at time.Time) map[string]any {
	return map[string]any{"kind": "message", "id": "m" + itoa(seq), "seq": seq, "via": "semper",
		"session": map[string]any{"id": "semper-1", "source": "api_server"},
		"message": map[string]any{"id": seq, "role": role, "content": text, "timestamp": float64(at.UnixMilli()) / 1000}}
}

func hermesApproval(state string, seenAt time.Time) map[string]any {
	return map[string]any{"kind": "ask", "id": "ask:" + hermesRun + ":p1", "run_id": hermesRun, "session_id": "semper-1",
		"seen_at_ms": seenAt.UnixMilli(), "timeout_s": 300, "state": state,
		"prompt": map[string]any{"kind": "approval", "prompt_id": "p1", "execution_generation": 3, "command": "rm -rf ./build",
			"description": "recursive delete", "choices": []string{"once", "deny", "session", "always"}}}
}

func itoa(n int) string {
	b, _ := json.Marshal(n)
	return string(b)
}

func (s *sim) hermesInterrupt() InterruptRow {
	s.t.Helper()
	for _, in := range s.m.interrupts {
		if in.Provider == "hermes" && in.Kind == KindApproval {
			return in
		}
	}
	s.t.Fatal("no Hermes approval interrupt")
	return InterruptRow{}
}

// TestHermesRunWithAnApproval: Semper's prompt opens a run, the agent's
// approval raises an ask with Hermes's deadline, and the run waits on you.
func TestHermesRunWithAnApproval(t *testing.T) {
	s := newSim(t)
	s.hermes(t0.Add(time.Second), hermesMessage(1, "user", "Clean the build folder.", t0))
	s.hermes(t0.Add(6*time.Second), hermesMessage(2, "assistant", "I will clear ./build first.", t0.Add(5*time.Second)))
	seen := t0.Add(7 * time.Second)
	s.hermes(seen, hermesApproval("pending", seen))

	in := s.hermesInterrupt()
	if in.ApprovalKind != "permission" || !in.Resolvable || in.State != IntOpen || in.Title != "Run: rm -rf ./build" {
		t.Fatalf("interrupt = %+v", in)
	}
	if in.DeadlineAt == nil || !in.DeadlineAt.Equal(seen.Add(300*time.Second)) {
		t.Errorf("deadline = %v, want Hermes's 300 s from when Semper saw it", in.DeadlineAt)
	}
	if due, ok := AskExpiry(in); !ok || !due.Equal(*in.DeadlineAt) {
		t.Errorf("AskExpiry = %v %v, want the deadline", due, ok)
	}
	runs := s.runs()
	if len(runs) != 1 || runs[0].State != RunWaitingHuman || runs[0].Trigger != "user" {
		t.Errorf("runs = %+v", runs)
	}
}

func TestHermesApprovalOutcomes(t *testing.T) {
	seen := t0.Add(7 * time.Second)
	for _, tt := range []struct {
		name, state      string
		answeredBySemper bool
		wantState        string
		wantResolution   string
	}{
		{"approved through Semper", "approved", true, IntResolved, "approved"},
		{"denied through Semper", "denied", true, IntResolved, "denied"},
		{"gone after its deadline", "expired", false, IntExpired, "expired"},
		{"answered somewhere else", "settled", false, IntResolved, "by_provider"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			s := newSim(t)
			s.hermes(t0.Add(time.Second), hermesMessage(1, "user", "Clean the build folder.", t0))
			s.hermes(seen, hermesApproval("pending", seen))
			in := s.hermesInterrupt()
			if tt.answeredBySemper {
				s.feed(Input{At: seen.Add(10 * time.Second), Kind: InputCommand, Provider: "hermes", BotID: "hermes-agent",
					Command: &CommandInput{Kind: CommandAnswer, Nonce: "n1", InterruptID: in.ID, Action: "approve"}})
			}
			s.hermes(seen.Add(20*time.Second), hermesApproval(tt.state, seen))
			got, _ := s.m.Interrupt(in.ID)
			if got.State != tt.wantState || got.Resolution != tt.wantResolution {
				t.Errorf("interrupt = %s %s, want %s %s", got.State, got.Resolution, tt.wantState, tt.wantResolution)
			}
			if r := s.runs()[0]; r.State != RunRunning {
				t.Errorf("run = %s, want running again once nothing waits on you", r.State)
			}
		})
	}
}

// TestHermesApprovalExpiresAtItsDeadline: the timer at Hermes's deadline
// marks the ask expired, even when Semper could not read Hermes then.
func TestHermesApprovalExpiresAtItsDeadline(t *testing.T) {
	s := newSim(t)
	seen := t0.Add(7 * time.Second)
	s.hermes(seen, hermesApproval("pending", seen))
	in := s.hermesInterrupt()
	due := seen.Add(300 * time.Second)
	s.feed(Input{At: due.Add(2 * time.Second), Kind: InputClock, Provider: "hermes",
		Clock: &ClockInput{Reason: ClockAskExpiry, InterruptID: in.ID, Due: due}})
	got, _ := s.m.Interrupt(in.ID)
	if got.State != IntExpired || got.ResolvedAt == nil || !got.ResolvedAt.Equal(due) {
		t.Errorf("interrupt = %+v, want expired at the deadline", got)
	}
}

// TestAsksWithoutADeadline: a choice or a permission the provider keeps open
// never expires by timer; an unsent draft counts for 24 h.
func TestAsksWithoutADeadline(t *testing.T) {
	for _, in := range []InterruptRow{{Kind: KindApproval, ApprovalKind: "choice"}, {Kind: KindApproval, ApprovalKind: "permission"}} {
		if due, ok := AskExpiry(in); ok {
			t.Errorf("%s expires at %v, want never", in.ApprovalKind, due)
		}
	}
	if due, ok := AskExpiry(InterruptRow{Kind: KindApproval, ApprovalKind: "email_draft", CreatedAt: t0}); !ok || !due.Equal(t0.Add(AskLifetime)) {
		t.Errorf("email draft expires at %v %v, want 24 h", due, ok)
	}
}

// TestOnlyAProvidersOwnDeadlineIsHard: Hermes Agent gives up at its
// deadline, so Semper ends the ask then; an ask without one of the provider's
// is never called expired (DECISIONS 273).
func TestOnlyAProvidersOwnDeadlineIsHard(t *testing.T) {
	hermes := t0.Add(300 * time.Second)
	for _, c := range []struct {
		name string
		in   InterruptRow
		want bool
	}{
		{"Hermes Agent's permission", InterruptRow{Kind: KindApproval, ApprovalKind: "permission", DeadlineAt: &hermes}, true},
		{"Hermes Agent's choice", InterruptRow{Kind: KindApproval, ApprovalKind: "choice", DeadlineAt: &hermes}, true},
		{"no deadline", InterruptRow{Kind: KindApproval, ApprovalKind: "permission"}, false},
		{"an email draft's 24 h", InterruptRow{Kind: KindApproval, ApprovalKind: "email_draft", CreatedAt: t0}, false},
	} {
		if got := DeadlineHard(c.in); got != c.want {
			t.Errorf("%s: hard %v, want %v", c.name, got, c.want)
		}
	}
}

// Seen live (2026-11-15): Hermes ends a turn with an assistant row whose
// finish_reason is "stop" (rows in the middle of a turn say "tool_calls").
// The run then closes at once instead of after QuietClose, unless it waits on
// a person.
func TestHermesRunClosesWhenTheTurnEnds(t *testing.T) {
	s := newSim(t)
	s.hermes(t0.Add(time.Second), hermesMessage(1, "user", "Reply with pong.", t0))
	mid := hermesMessage(2, "assistant", "", t0.Add(2*time.Second))
	mid["message"].(map[string]any)["finish_reason"] = "tool_calls"
	s.hermes(t0.Add(3*time.Second), mid)
	if runs := s.runs(); len(runs) != 1 || runs[0].State != RunRunning {
		t.Fatalf("mid turn: runs = %+v, want one running", runs)
	}
	end := hermesMessage(3, "assistant", "pong", t0.Add(4*time.Second))
	end["message"].(map[string]any)["finish_reason"] = "stop"
	s.hermes(t0.Add(5*time.Second), end)
	runs := s.runs()
	if len(runs) != 1 || runs[0].State != RunSettled || runs[0].ClosedAt == nil || !runs[0].ClosedAt.Equal(t0.Add(4*time.Second)) {
		t.Fatalf("after the turn: runs = %+v, want settled at the reply's time", runs)
	}
}

func TestHermesRunWaitingOnYouStaysOpenWhenTheTurnEnds(t *testing.T) {
	s := newSim(t)
	s.hermes(t0.Add(time.Second), hermesMessage(1, "user", "Clean the build folder.", t0))
	seen := t0.Add(3 * time.Second)
	s.hermes(seen, hermesApproval("pending", seen))
	end := hermesMessage(2, "assistant", "Waiting for your approval.", t0.Add(4*time.Second))
	end["message"].(map[string]any)["finish_reason"] = "stop"
	s.hermes(t0.Add(5*time.Second), end)
	if runs := s.runs(); len(runs) != 1 || runs[0].State != RunWaitingHuman {
		t.Fatalf("runs = %+v, want it still waiting on you", runs)
	}
}

// TestHermesMessagesKeepWhereTheyCameFrom: a message from Telegram keeps its
// surface on the row, and a new version of the row keeps it too. Semper's own messages say nothing.
func TestHermesMessagesKeepWhereTheyCameFrom(t *testing.T) {
	s := newSim(t)
	tg := hermesMessage(1, "user", "morning", t0)
	delete(tg, "via")
	tg["session"] = map[string]any{"id": "20261115_081500_a1b2c3", "source": "telegram"}
	s.hermes(t0.Add(time.Second), tg)
	s.hermes(t0.Add(2*time.Second), hermesMessage(2, "user", "from Semper", t0.Add(time.Second)))
	if m, _ := s.m.Message("hermes", "hermes-agent", "m1"); m.Via != "telegram" {
		t.Errorf("m1 via = %q, want telegram", m.Via)
	}
	if m, _ := s.m.Message("hermes", "hermes-agent", "m2"); m.Via != "" {
		t.Errorf("m2 via = %q, want none for Semper's own", m.Via)
	}
	tg["message"].(map[string]any)["content"] = "good morning"
	s.hermes(t0.Add(3*time.Second), tg)
	if m, _ := s.m.Message("hermes", "hermes-agent", "m1"); m.Via != "telegram" || m.Text != "good morning" {
		t.Errorf("m1 after an edit = %q %q", m.Via, m.Text)
	}
}

// TestHermesFailedRunSaysWhyAndCloses: the run's end, from Hermes's live
// stream, is a note in the run with Hermes's reason, and it closes the run
// at the event's time (DECISIONS 096 and 099).
func TestHermesFailedRunSaysWhyAndCloses(t *testing.T) {
	s := newSim(t)
	s.hermes(t0.Add(time.Second), hermesMessage(1, "user", "Summarize the logs.", t0))
	at := t0.Add(4 * time.Second)
	s.hermes(t0.Add(5*time.Second), map[string]any{"kind": "run_end", "id": "end:" + hermesRun, "run_id": hermesRun,
		"session_id": "semper-1", "status": "failed", "seen_at_ms": t0.Add(5 * time.Second).UnixMilli(), "followed": "live",
		"event": map[string]any{"event": "run.failed", "run_id": hermesRun, "timestamp": float64(at.UnixMilli()) / 1000,
			"error": "The model provider timed out after 3 retries."}})
	runs := s.runs()
	if len(runs) != 1 || runs[0].State != RunFailed || runs[0].ClosedAt == nil || !runs[0].ClosedAt.Equal(at) {
		t.Fatalf("runs = %+v, want failed at the event's time", runs)
	}
	m, ok := s.m.Message("hermes", "hermes-agent", "end:"+hermesRun)
	if !ok || m.RunID != runs[0].ID || m.Text != "Run failed: The model provider timed out after 3 retries." {
		t.Errorf("note = %+v %v, want Hermes's reason in the run", m, ok)
	}
}
