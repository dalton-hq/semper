package claudemock

import (
	"testing"
	"time"
)

// The lab's showcase starts sessions from outside Semper: a message about a
// build makes the agent wait for a tool confirmation, one about research
// keeps it working, and Waiting and Working count them.
func TestStartedSessionsWaitAndWork(t *testing.T) {
	s := NewServer(Key)
	defer s.Close()
	now := time.Date(2026, 12, 14, 10, 0, 0, 0, time.UTC)
	s.Clock = func() time.Time { return now }
	s.AddAgent("agent_b", "builder", "")
	s.AddAgent("agent_s", "support", "")
	if s.Waiting("agent_b") != 0 || s.Working("agent_s") != 0 {
		t.Fatal("an empty mock waits or works")
	}
	id := s.Start("agent_b", "Rebuild the site", "Rebuild the site: clear ./build first.")
	if id == "" || len(s.Sessions("agent_b")) != 1 {
		t.Fatalf("Start = %q, sessions %v", id, s.Sessions("agent_b"))
	}
	s.Start("agent_s", "Shipping delays", "Research why orders ship late this week.")
	if s.Working("agent_s") != 1 {
		t.Errorf("support works on %d sessions, want 1", s.Working("agent_s"))
	}
	now = now.Add(5 * time.Second)
	s.mu.Lock()
	s.advance()
	s.mu.Unlock()
	if s.Waiting("agent_b") != 1 {
		t.Errorf("builder waits on %d tool confirmations, want 1", s.Waiting("agent_b"))
	}
	if s.Working("agent_s") != 1 {
		t.Errorf("support stopped researching after 5 s")
	}
}

// Turns that end without the work, as Claude's docs describe them, so a
// person can see what Semper shows for each.
func TestTurnsThatFail(t *testing.T) {
	for word, want := range map[string]string{"overload": "retries_exhausted", "budget": "budget_reached", "refuse": "refusal"} {
		s := NewServer(Key)
		defer s.Close()
		now := time.Date(2026, 12, 14, 10, 0, 0, 0, time.UTC)
		s.Clock = func() time.Time { return now }
		s.AddAgent("agent_b", "builder", "")
		id := s.Start("agent_b", "A turn that fails", "Please "+word+" this.")
		now = now.Add(5 * time.Second)
		s.mu.Lock()
		s.advance()
		se := s.sessions[id]
		last := se.events[len(se.events)-1]
		s.mu.Unlock()
		stop, _ := last["stop_reason"].(map[string]any)
		if last["type"] != "session.status_idle" || stop["type"] != want || se.Status != "idle" {
			t.Errorf("%s: ends with %v, session %s; want an idle with %s", word, last, se.Status, want)
		}
		if n := s.Working("agent_b"); n != 0 {
			t.Errorf("%s: works on %d sessions after it failed", word, n)
		}
	}
}
