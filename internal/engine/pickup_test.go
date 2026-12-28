package engine

import (
	"testing"
	"time"

	"github.com/dalton-hq/semper/internal/provider"
)

// A held message belongs to the run where the agent picks it up (DECISIONS
// 306). Sent while the agent is on something else, it waits past that run's
// end: that run's report is not the answer to it.
func TestAHeldMessageLandsInTheRunThatPicksItUp(t *testing.T) {
	s := newSim(t)
	call := func(at time.Time, c map[string]any) { s.t.Helper(); s.call2(duetID, at, c) }
	at := func(sec int) time.Time { return t0.Add(time.Duration(sec) * time.Second) }

	call(at(0), map[string]any{"kind": "checkin", "id": "c1", "run_title": "Draft the agenda"})
	s.sendTo(duetID, bot, at(10), "n1", "What is still open?")
	s.delivered(duetID, bot, at(10), "n1", SendHeld)
	call(at(30), map[string]any{"kind": "report", "id": "r1", "status": "done", "summary": "Drafted the agenda."})
	s.pickup(duetID, at(60), "a1", "n1:sent")
	call(at(61), map[string]any{"kind": "checkin", "id": "c2", "run_title": "Look at what is open"})
	call(at(90), map[string]any{"kind": "report", "id": "r2", "status": "done", "summary": "Two meetings."})

	runs := runsOf(s, duetID)
	if len(runs) != 2 {
		t.Fatalf("runs = %+v, want the agenda and the answer", runs)
	}
	old, answer := runs[0], runs[1]
	if old.Summary != "Drafted the agenda." || old.MessageCount != 2 || old.LastEntryID != "r1" {
		t.Errorf("the run that was open when it was sent = %+v, want its own two messages", old)
	}
	if answer.Summary != "Two meetings." || answer.Trigger != RunTriggerSent || answer.MessageCount != 3 || !answer.OpenedAt.Equal(at(60)) || answer.State != RunSucceeded {
		t.Errorf("the run that picked it up = %+v", answer)
	}
	msg, _ := s.m.Message(duetID, bot, "n1:sent")
	send, _ := s.m.Send("n1")
	if msg.RunID != answer.ID || send.RunID != answer.ID || send.State != SendAccepted {
		t.Errorf("message in %q, send in %q (%s), want both in %q", msg.RunID, send.RunID, send.State, answer.ID)
	}
	if note, _ := s.m.Message(duetID, bot, "a1"); note.RunID != answer.ID {
		t.Errorf("the pickup's line is in %q, want %q", note.RunID, answer.ID)
	}
	if !msg.At.Equal(at(10)) || !msg.HandedAt.Equal(at(60)) {
		t.Errorf("sent %v, handed over %v", msg.At, msg.HandedAt)
	}
}

// Two that waited open one run, not two; one that was picked up while its
// run was still open stays there; an answer stays with its question.
func TestWhatIsPickedUpInItsOwnRunStays(t *testing.T) {
	at := func(sec int) time.Time { return t0.Add(time.Duration(sec) * time.Second) }
	t.Run("two at once", func(t *testing.T) {
		s := newSim(t)
		s.call2(duetID, at(0), map[string]any{"kind": "checkin", "id": "c1", "run_title": "Draft the agenda"})
		for i, n := range []string{"n1", "n2"} {
			s.sendTo(duetID, bot, at(10+i), n, "Message "+n)
			s.delivered(duetID, bot, at(10+i), n, SendHeld)
		}
		s.call2(duetID, at(30), map[string]any{"kind": "report", "id": "r1", "status": "done", "summary": "Drafted the agenda."})
		s.pickup(duetID, at(60), "a1", "n1:sent", "n2:sent")
		one, _ := s.m.Message(duetID, bot, "n1:sent")
		two, _ := s.m.Message(duetID, bot, "n2:sent")
		if runs := runsOf(s, duetID); len(runs) != 2 || one.RunID != runs[1].ID || two.RunID != runs[1].ID || runs[1].MessageCount != 2 {
			t.Errorf("runs %+v, messages in %q and %q", runs, one.RunID, two.RunID)
		}
	})
	t.Run("the next morning", func(t *testing.T) {
		s := newSim(t)
		s.sendTo(duetID, bot, at(0), "n1", "What is still open?")
		s.delivered(duetID, bot, at(0), "n1", SendHeld)
		morning := t0.Add(9 * time.Hour)
		open := runsOf(s, duetID)[0]
		s.feed(Input{At: t0.Add(2 * time.Hour), Kind: InputClock, Provider: duetID, BotID: bot, Clock: &ClockInput{Reason: ClockQuiet, RunID: open.ID}})
		if runs := runsOf(s, duetID); len(runs) != 1 || runs[0].State != RunSending {
			t.Fatalf("overnight: %+v, want the one that still waits: nobody started it, so it cannot go quiet", runs)
		}
		s.pickup(duetID, morning, "a1", "n1:sent")
		s.call2(duetID, morning.Add(time.Minute), map[string]any{"kind": "report", "id": "r1", "status": "done", "summary": "Two meetings."})
		if runs := runsOf(s, duetID); len(runs) != 1 || runs[0].State != RunSucceeded || runs[0].Summary != "Two meetings." {
			t.Errorf("runs = %+v, want the message and its answer in one", runs)
		}
	})
	t.Run("mid-run", func(t *testing.T) {
		s := newSim(t)
		s.call2(duetID, at(0), map[string]any{"kind": "checkin", "id": "c1", "run_title": "Draft the agenda"})
		s.sendTo(duetID, bot, at(10), "n1", "Add a slot for Dana")
		s.delivered(duetID, bot, at(10), "n1", SendHeld)
		s.pickup(duetID, at(20), "a1", "n1:sent")
		s.call2(duetID, at(30), map[string]any{"kind": "report", "id": "r1", "status": "done", "summary": "Drafted it, with a slot for Dana."})
		if runs := runsOf(s, duetID); len(runs) != 1 || runs[0].MessageCount != 3 {
			t.Errorf("runs = %+v, want the one it was picked up in", runs)
		}
	})
}

// Words that wait in Semper start nothing (DECISIONS 328): the run says they
// wait and the agent is idle, until it takes them or speaks.
func TestWordsThatWaitAreNotWork(t *testing.T) {
	at := func(sec int) time.Time { return t0.Add(time.Duration(sec) * time.Second) }
	state := func(t *testing.T, s *sim, run, health string, open bool) {
		t.Helper()
		runs := runsOf(s, duetID)
		b, _ := s.m.Bot(duetID, bot)
		if got := runs[len(runs)-1]; got.State != run || b.Health != health || (b.OpenRunID != "") != open {
			t.Errorf("run %s, agent %s, open run %q; want %s, %s, open %v", got.State, b.Health, b.OpenRunID, run, health, open)
		}
	}
	send := func(s *sim, sec int, n string) {
		s.sendTo(duetID, bot, at(sec), n, "Message "+n)
		s.delivered(duetID, bot, at(sec), n, SendHeld)
	}
	t.Run("until it takes them", func(t *testing.T) {
		s := newSim(t)
		send(s, 0, "n1")
		state(t, s, RunSending, HealthIdle, false)
		send(s, 7200, "n2")
		state(t, s, RunSending, HealthIdle, false)
		s.pickup(duetID, at(9000), "a1", "n1:sent", "n2:sent")
		state(t, s, RunRunning, HealthWorking, true)
		if runs := runsOf(s, duetID); len(runs) != 1 || !runs[0].LastActivityAt.Equal(at(9000)) {
			t.Errorf("runs = %+v, want one, last active at the pickup", runs)
		}
	})
	t.Run("until it speaks", func(t *testing.T) {
		s := newSim(t)
		send(s, 0, "n1")
		s.call2(duetID, at(9000), map[string]any{"kind": "checkin", "id": "c1", "run_title": "Morning"})
		state(t, s, RunRunning, HealthWorking, true)
		if runs := runsOf(s, duetID); len(runs) != 1 {
			t.Errorf("runs = %+v, want the check-in in the run that waited for it", runs)
		}
	})
	t.Run("an agent at work stays at work", func(t *testing.T) {
		s := newSim(t)
		s.call2(duetID, at(0), map[string]any{"kind": "checkin", "id": "c1"})
		send(s, 10, "n1")
		state(t, s, RunRunning, HealthWorking, true)
	})
	t.Run("a webhook that took them did start it", func(t *testing.T) {
		s := newSim(t)
		s.sendTo(duetID, bot, at(0), "n1", "Go")
		s.delivered(duetID, bot, at(0), "n1", SendAccepted)
		state(t, s, RunRunning, HealthWorking, true)
	})
	answered := func(t *testing.T) *sim {
		t.Helper()
		s := newSim(t)
		s.call2(duetID, at(0), map[string]any{"kind": "checkin", "id": "c1", "run_title": "Daily post"})
		s.call2(duetID, at(10), map[string]any{"kind": "ask", "id": "q1", "question": "Publish it?", "options": []any{"Yes", "No"}})
		ask := s.interrupts(KindApproval)[0]
		s.feed(Input{At: at(20), Kind: InputCommand, Provider: duetID, BotID: bot, Command: &CommandInput{Kind: CommandAnswer,
			Nonce: "n1", InterruptID: ask.ID, EntryID: "q1", AskKind: "choice", Action: "choose", Values: []string{"Yes"}}})
		s.feed(Input{At: at(21), Kind: InputOutbox, Provider: duetID, BotID: bot, Outbox: &OutboxInput{Kind: CommandAnswer,
			Nonce: "n1", Result: SendAccepted, InterruptID: ask.ID, Action: "choose", Settles: true, Note: NoteHeld, Text: "Yes"}})
		return s
	}
	t.Run("an answer waits too, and goes on when it is taken", func(t *testing.T) {
		s := answered(t)
		state(t, s, RunSending, HealthIdle, false)
		s.pickup(duetID, at(9000), "a1", "n1:answer")
		state(t, s, RunRunning, HealthWorking, true)
		s.call2(duetID, at(9010), map[string]any{"kind": "report", "id": "r1", "status": "done", "summary": "Published."})
		if runs := runsOf(s, duetID); len(runs) != 1 || runs[0].State != RunSucceeded {
			t.Errorf("runs = %+v, want the asking run to end with the report", runs)
		}
	})
	t.Run("the next day's run is its own", func(t *testing.T) {
		s := answered(t)
		s.call2(duetID, at(86400), map[string]any{"kind": "checkin", "id": "c2", "run_title": "Daily post"})
		runs := runsOf(s, duetID)
		if len(runs) != 2 || runs[0].State != RunSettled || !runs[1].OpenedAt.Equal(at(86400)) {
			t.Errorf("runs = %+v, want yesterday's closed and today's open", runs)
		}
	})
}

// runsOf are a provider's runs, oldest first.
func runsOf(s *sim, p provider.ID) (out []RunRow) {
	for _, r := range s.runs() {
		if r.Provider == p {
			out = append(out, r)
		}
	}
	return out
}
