package engine

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/dalton-hq/semper/internal/provider"
	"github.com/dalton-hq/semper/internal/store"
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

// Two answers in the same moment, one from a phone: the first counts, and the
// second is refused where answers are written, so nothing of it is kept.
func TestOnlyTheFirstOfTwoAnswersCounts(t *testing.T) {
	db := openDB(t)
	w, now := sqlWriter(t, db)
	*now = t0
	ctx := context.Background()
	in := askedApproval(t, w, db, *now, 0)
	answer := func(req, action string) (OutboxRow, error) {
		return w.RecordAnswer(ctx, official, bot, CommandInput{Kind: CommandAnswer, Nonce: "n-" + req, ClientRequestID: req,
			InterruptID: in.ID, EntryID: in.ApprovalEntryID, AskKind: "permission", Action: action})
	}
	yes, err := answer("yes", provider.AnswerApprove)
	if err != nil {
		t.Fatal(err)
	}
	var kept, after int
	count := `SELECT (SELECT count(*) FROM inputs) + (SELECT count(*) FROM outbox)`
	db.Reader().QueryRow(count).Scan(&kept)
	if _, err := answer("no", provider.AnswerDeny); !errors.Is(err, ErrAnswering) {
		t.Errorf("a no while the yes is on its way: %v, want ErrAnswering", err)
	}
	if again, err := answer("yes", provider.AnswerApprove); err != nil || again.Nonce != yes.Nonce {
		t.Errorf("the same request again: %+v, %v; want its first result", again, err)
	}
	yes.State, yes.Settles, yes.Note = OutboxDone, true, NoteHeld
	if err := w.UpdateOutbox(ctx, yes, SendAccepted); err != nil {
		t.Fatal(err)
	}
	db.Reader().QueryRow(count).Scan(&kept)
	if _, err := answer("late", provider.AnswerApprove); !errors.Is(err, ErrAskOver) {
		t.Errorf("a yes after it ended: %v, want ErrAskOver", err)
	}
	if db.Reader().QueryRow(count).Scan(&after); after != kept {
		t.Errorf("a refused answer left %d rows", after-kept)
	}
	if got, _, _ := InterruptByID(ctx, db.Reader(), in.ID); got.Resolution != "approved" {
		t.Errorf("approval = %+v", got)
	}
}

// An agent says how long it waits. A yes after that is refused, also while the
// timer that ends the approval is late: the computer slept.
func TestAYesAfterTheAgentStoppedWaitingIsRefused(t *testing.T) {
	for _, tt := range []struct {
		name  string
		after time.Duration
		want  error
	}{{"in time", 9 * time.Minute, nil}, {"too late", 10 * time.Minute, ErrAskOver}} {
		t.Run(tt.name, func(t *testing.T) {
			db := openDB(t)
			w, now := sqlWriter(t, db)
			*now = t0
			in := askedApproval(t, w, db, *now, 10*time.Minute)
			*now = t0.Add(tt.after)
			_, err := w.RecordAnswer(context.Background(), official, bot, CommandInput{Kind: CommandAnswer, Nonce: "n1", InterruptID: in.ID,
				EntryID: in.ApprovalEntryID, AskKind: "permission", Action: provider.AnswerApprove})
			if !errors.Is(err, tt.want) {
				t.Errorf("RecordAnswer = %v, want %v", err, tt.want)
			}
		})
	}
}

// askedApproval records one approval the agent waits life for (0: as long as
// it takes) and returns it, open.
func askedApproval(t *testing.T, w *Writer, db *store.DB, at time.Time, life time.Duration) InterruptRow {
	t.Helper()
	call := map[string]any{"kind": "approval", "id": "apr_1", "agent": bot, "at_ms": at.UnixMilli(), "action": "Send the invoice", "details": "To Dana"}
	if life > 0 {
		call["expires_ms"] = at.Add(life).UnixMilli()
	}
	raw, _ := json.Marshal(call)
	ctx := context.Background()
	if err := w.RecordPage(ctx, official, bot, provider.Page{Entries: []provider.RawEntry{{Provider: official, BotID: bot, EntryID: "apr_1", JSON: raw}}}); err != nil {
		t.Fatal(err)
	}
	ints, err := ActiveInterruptsAll(ctx, db.Reader())
	if err != nil || len(ints) != 1 || !ints[0].Resolvable {
		t.Fatalf("interrupts = %+v, %v", ints, err)
	}
	return ints[0]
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
