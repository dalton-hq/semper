package official

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/dalton-hq/semper/internal/engine"
	"github.com/dalton-hq/semper/internal/provider/connector"
)

// TestSendReplyAndCiteReachAConnectorAgent (DECISIONS 193, 194, 300): from
// the thread of an agent that reports to Semper, the person sends a
// message, replies to one of the agent's messages, cites another, and
// answers its ask. The connector cannot link a reply, so the app quotes the
// message in the words; Cite quotes too. Each waits held, and semper_answers
// hands them over once, word for word: the three as messages, the answer
// as the answer to its ask. A send that names a message to reply to is
// still a message, never an answer to an ask. Each says when it was handed
// over.
func TestSendReplyAndCiteReachAConnectorAgent(t *testing.T) {
	h := newHarness(t, Limits{})
	ctx := context.Background()
	s := h.clientAt("/mcp/duet", "duet-token")
	call(t, s, "semper_checkin", map[string]any{"agent": "blog", "run_title": "Draft the post"})
	call(t, s, "semper_report", map[string]any{"agent": "blog", "status": "working", "summary": "The outline is ready."})
	res, _ := call(t, s, "semper_ask", map[string]any{"agent": "blog", "question": "Publish today?", "options": []string{"Yes", "No"}})
	var ask struct {
		AskID string `json:"ask_id"`
	}
	b, _ := json.Marshal(res.StructuredContent)
	json.Unmarshal(b, &ask)

	// As the app writes them (web/src/lib/replies.ts quoteReply, citations.ts withCitations).
	sends := []struct{ nonce, text, replyTo string }{
		{"n1", "Use the short title.", ""},
		{"n2", "blog wrote:\n> The outline is ready.\n\nShorter, please.", ""},
		{"n3", "> The outline is ready.\n\nIs this the final order?\n\nKeep the intro.", ""},
		{"n4", "Linked by an older app.", "rep_1"},
	}
	for _, x := range sends {
		row, err := h.w.RecordSend(ctx, connector.DuetID, "blog", engine.CommandInput{Kind: engine.CommandSend, Nonce: x.nonce, ClientRequestID: "r-" + x.nonce,
			Text: x.text, ReplyToID: x.replyTo})
		if err != nil {
			t.Fatal(err)
		}
		row.State = engine.OutboxDone
		if err := h.w.UpdateOutbox(ctx, row, engine.SendHeld); err != nil {
			t.Fatal(err)
		}
	}
	in := h.store.Model().ActiveInterrupts(connector.DuetID, "blog")[0]
	row, err := h.w.RecordAnswer(ctx, connector.DuetID, "blog", engine.CommandInput{Kind: engine.CommandAnswer, Nonce: "n5", ClientRequestID: "r-n5",
		InterruptID: in.ID, EntryID: ask.AskID, AskKind: "choice", Action: "choose", Values: []string{"Yes"}})
	if err != nil {
		t.Fatal(err)
	}
	row.State, row.Settles, row.Note = engine.OutboxDone, true, engine.NoteHeld
	if err := h.w.UpdateOutbox(ctx, row, engine.SendAccepted); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"n1:sent", "n2:sent", "n3:sent", "n4:sent", "n5:answer"} {
		if m, ok := h.store.Model().Message(connector.DuetID, "blog", id); !ok || !m.Held || !m.HandedAt.IsZero() {
			t.Fatalf("%s before pickup: %+v %v", id, m, ok)
		}
	}

	res, _ = call(t, s, "semper_answers", map[string]any{"agent": "blog"})
	var got struct {
		Items []Item `json:"items"`
	}
	b, _ = json.Marshal(res.StructuredContent)
	json.Unmarshal(b, &got)
	if len(got.Items) != 5 {
		t.Fatalf("handed over %d: %+v", len(got.Items), got.Items)
	}
	for i, x := range sends {
		if it := got.Items[i]; it.Kind != "message" || it.Text != x.text || it.AskID != "" {
			t.Errorf("item %d = %+v, want the message %q as written", i, it, x.text)
		}
	}
	if it := got.Items[4]; it.Kind != "answer" || it.AskID != ask.AskID || it.Question != "Publish today?" || it.Text != "Yes" {
		t.Errorf("the answer = %+v", it)
	}
	_, text := call(t, s, "semper_answers", map[string]any{"agent": "blog"})
	if !strings.Contains(text, "Nothing waits") {
		t.Errorf("a second pickup said %q: each is handed over once", text)
	}
	for _, id := range []string{"n1:sent", "n2:sent", "n3:sent", "n4:sent", "n5:answer"} {
		if m, _ := h.store.Model().Message(connector.DuetID, "blog", id); m.Held || m.HandedAt.IsZero() {
			t.Errorf("%s after pickup: %+v", id, m)
		}
	}
}
