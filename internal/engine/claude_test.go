package engine

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"testing"
	"time"
)

// Claude Managed Agents entries as the adapter records them (docs/CLAUDE_API.md 2).

func (s *sim) claude(seen time.Time, e map[string]any) []Event {
	s.t.Helper()
	raw, _ := json.Marshal(e)
	sum := sha256.Sum256(raw)
	id, _ := e["id"].(string)
	return s.feed(Input{At: seen, Kind: InputRaw, Provider: "claude", BotID: "agent_1",
		Entry: &RawInput{EntryID: id, ContentHash: hex.EncodeToString(sum[:]), JSON: raw}})
}

func claudeEvent(id string, at time.Time, ev map[string]any, extra map[string]any) map[string]any {
	ev["id"] = id
	ev["processed_at"] = at.UTC().Format(time.RFC3339Nano)
	e := map[string]any{"kind": "event", "id": "sesn_1:" + id, "seq": at.UnixMilli(), "session": map[string]any{"id": "sesn_1", "via": "semper"}, "event": ev}
	for k, v := range extra {
		e[k] = v
	}
	return e
}

// TestClaudeConfirmationsWaitWithoutADeadline: Claude waits for a tool
// confirmation as long as it takes, so Semper shows no deadline and never marks
// it expired; the answer closes it.
func TestClaudeConfirmationsWaitWithoutADeadline(t *testing.T) {
	s := newSim(t)
	s.claude(t0, claudeEvent("sevt_1", t0, map[string]any{"type": "user.message", "content": []any{map[string]any{"type": "text", "text": "Rebuild."}}}, nil))
	use := map[string]any{"type": "agent.tool_use", "name": "bash", "input": map[string]any{"command": "rm -rf ./build"}, "evaluated_permission": "ask"}
	s.claude(t0.Add(5*time.Second), claudeEvent("sevt_2", t0.Add(5*time.Second), use, map[string]any{"ask": "pending"}))

	var in InterruptRow
	for _, i := range s.m.interrupts {
		if i.Provider == "claude" && i.Kind == KindApproval {
			in = i
		}
	}
	if in.ID == "" || in.ApprovalKind != "permission" || !in.Resolvable || in.DeadlineAt != nil {
		t.Fatalf("interrupt = %+v, want an open permission ask without a deadline", in)
	}
	if _, ok := AskExpiry(in); ok {
		t.Error("a Claude confirmation must not expire")
	}
	// A message an hour later does not end it.
	s.claude(t0.Add(time.Hour), claudeEvent("sevt_3", t0.Add(time.Hour), map[string]any{"type": "agent.message", "content": []any{map[string]any{"type": "text", "text": "Still waiting."}}}, nil))
	if got := s.m.interrupts[in.ID]; got.State != IntOpen {
		t.Fatalf("after an hour: %+v", got)
	}
	use2 := map[string]any{"type": "agent.tool_use", "name": "bash", "input": map[string]any{"command": "rm -rf ./build"}, "evaluated_permission": "ask"}
	s.claude(t0.Add(time.Hour+time.Second), claudeEvent("sevt_2", t0.Add(5*time.Second), use2, map[string]any{"ask": "allowed"}))
	if got := s.m.interrupts[in.ID]; got.State == IntOpen || got.Resolution != "approved" {
		t.Errorf("after allow: %+v", got)
	}
}
