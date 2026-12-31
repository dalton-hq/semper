package engine

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/dalton-hq/semper/internal/provider"
)

// An approval an agent asked for (DECISIONS 408): the person's yes or no is
// their own line in the thread, by name, and how the approval ended is on
// record. The agent hears "approved" from that record and nowhere else.
func TestOfficialApprovalIsAnsweredByName(t *testing.T) {
	tests := []struct {
		action, text      string // what the person pressed, and typed with it
		resolution, reads string
	}{
		{provider.AnswerApprove, "", "approved", "Approved."},
		{provider.AnswerDeny, "", "denied", "Denied."},
		{provider.AnswerChange, "Use the April one", "denied", "Use the April one"},
	}
	for _, tt := range tests {
		t.Run(tt.action, func(t *testing.T) {
			db := openDB(t)
			w, now := sqlWriter(t, db)
			*now = t0
			ctx := context.Background()
			raw, _ := json.Marshal(map[string]any{"kind": "approval", "id": "apr_1", "agent": bot, "at_ms": now.UnixMilli(), "action": "Send the invoice", "details": "To Dana"})
			if err := w.RecordPage(ctx, official, bot, provider.Page{Entries: []provider.RawEntry{{Provider: official, BotID: bot, EntryID: "apr_1", JSON: raw}}}); err != nil {
				t.Fatal(err)
			}
			ints, _ := ActiveInterruptsAll(ctx, db.Reader())
			if len(ints) != 1 || ints[0].Kind != KindApproval || ints[0].ApprovalKind != "permission" || ints[0].Title != "Send the invoice" || !ints[0].Resolvable {
				t.Fatalf("interrupts = %+v", ints)
			}
			runs, _ := queryAll(ctx, db.Reader(), `SELECT `+runCols+` FROM runs`, scanRun)
			if len(runs) != 1 || runs[0].State != RunWaitingHuman {
				t.Errorf("runs = %+v, want one that waits for the person", runs)
			}
			*now = t0.Add(time.Minute)
			row, err := w.RecordAnswer(ctx, official, bot, CommandInput{Kind: CommandAnswer, Nonce: "n1", ClientRequestID: "req-1",
				InterruptID: ints[0].ID, EntryID: "apr_1", AskKind: "permission", Action: tt.action, Text: tt.text})
			if err != nil {
				t.Fatal(err)
			}
			row.State, row.Settles, row.Note = OutboxDone, true, NoteHeld
			if err := w.UpdateOutbox(ctx, row, SendAccepted); err != nil {
				t.Fatal(err)
			}
			for _, when := range []string{"live", "after a replay"} {
				if when != "live" {
					if err := w.Replay(ctx); err != nil {
						t.Fatal(err)
					}
				}
				in, _, err := InterruptByID(ctx, db.Reader(), ints[0].ID)
				if err != nil || in.State != IntResolved || in.Resolution != tt.resolution {
					t.Errorf("%s: approval = %+v, %v; want %s", when, in, err, tt.resolution)
				}
				m, ok, err := MessageByEntry(ctx, db.Reader(), official, bot, "n1:answer")
				if err != nil || !ok || m.Text != tt.reads || m.ReplyToID != "apr_1" || !m.Held || m.Role != "user" {
					t.Errorf("%s: answer = %+v, %v, %v; want %q, held", when, m, ok, err, tt.reads)
				}
			}
		})
	}
}

func TestAnswerWords(t *testing.T) {
	for _, tt := range []struct {
		name string
		body AnswerBody
		want string
	}{
		{"typed", AnswerBody{Action: provider.AnswerCustom, Text: "Yes, today"}, "Yes, today"},
		{"picked", AnswerBody{Action: provider.AnswerChoose, Values: []string{"Publish"}}, "Publish"},
		{"picked and typed", AnswerBody{Action: provider.AnswerChoose, Values: []string{"A", "B"}, Text: "and C"}, "A, B. and C"},
		{"a yes", AnswerBody{Action: provider.AnswerApprove}, "Approved."},
		{"a no", AnswerBody{Action: provider.AnswerDeny}, "Denied."},
		{"a no with words", AnswerBody{Action: provider.AnswerChange, Text: "Use the April one"}, "Use the April one"},
		{"a no with empty words", AnswerBody{Action: provider.AnswerChange, Text: " "}, "Denied."},
	} {
		if got := AnswerWords(tt.body); got != tt.want {
			t.Errorf("%s = %q, want %q", tt.name, got, tt.want)
		}
	}
}
