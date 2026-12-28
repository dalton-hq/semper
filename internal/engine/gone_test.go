package engine

import (
	"context"
	"testing"
	"time"

	"github.com/dalton-hq/semper/internal/engine/enginetest"
	"github.com/dalton-hq/semper/internal/fact"
	"github.com/dalton-hq/semper/internal/provider"
)

const goneWords = "testbot no longer has this request: it was answered or expired there, so your answer changed nothing. Open it in testbot to see how it ended."

// pendingCard is a permission card, still pending in the provider's
// transcript after the provider forgot it.
func pendingCard(at time.Time, reason string) provider.RawEntry {
	e := enginetest.Permission("ar-r1", "r1", "launch campaign A", "pending")
	a := e["ask"].(fact.Ask)
	a.Details = append(a.Details, fact.Detail{Key: "reason", Value: reason})
	e["ask"] = a
	return enginetest.Raw("b1", 1, at, e)
}

// TestAnAskTheProviderNoLongerHasLeavesNeedsYou (DECISIONS 286): the person
// answered, and the provider said it no longer has the ask. Nothing can
// answer it now, so it leaves Needs you, as gone, with the provider's words:
// never as approved or denied. A later read of the card, still pending in
// the transcript, does not bring it back, and replay gives the same.
func TestAnAskTheProviderNoLongerHasLeavesNeedsYou(t *testing.T) {
	db := openDB(t)
	w, now := sqlWriter(t, db)
	t0 := time.Date(2026, 12, 6, 9, 16, 0, 0, time.UTC)
	*now = t0
	ctx := context.Background()
	if err := w.RecordPage(ctx, "testbot", "b1", provider.Page{Entries: []provider.RawEntry{pendingCard(t0, "Ask first.")}}); err != nil {
		t.Fatal(err)
	}
	ints, _ := ActiveInterruptsAll(ctx, db.Reader())
	if len(ints) != 1 {
		t.Fatalf("interrupts = %+v, want the card", ints)
	}
	in := ints[0]
	*now = time.Date(2026, 12, 14, 19, 20, 32, 0, time.UTC)
	row, err := w.RecordAnswer(ctx, "testbot", "b1", CommandInput{Kind: CommandAnswer, Nonce: "n1", ClientRequestID: "c1",
		InterruptID: in.ID, EntryID: in.ApprovalEntryID, AskKind: in.ApprovalKind, Action: provider.AnswerApprove, RequestID: "r1"})
	if err != nil {
		t.Fatal(err)
	}
	row.State, row.LastError, row.Gone = OutboxFailed, goneWords, true
	if err := w.UpdateOutbox(ctx, row, SendRejected); err != nil {
		t.Fatal(err)
	}
	check := func(when string) {
		t.Helper()
		var state, res, msg string
		db.Reader().QueryRow(`SELECT state, coalesce(resolution, ''), coalesce(error, '') FROM interrupts WHERE id = ?`, in.ID).Scan(&state, &res, &msg)
		if state != IntResolved || res != ResolutionGone || msg != goneWords {
			t.Errorf("%s: %s %q %q, want resolved as gone with the words", when, state, res, msg)
		}
		if open, _ := ActiveInterruptsAll(ctx, db.Reader()); len(open) != 0 {
			t.Errorf("%s: open asks = %+v, want none", when, open)
		}
	}
	check("after the answer")

	*now = now.Add(time.Minute)
	if err := w.RecordPage(ctx, "testbot", "b1", provider.Page{Entries: []provider.RawEntry{pendingCard(t0, "Ask first, as saved.")}}); err != nil {
		t.Fatal(err)
	}
	check("after a read that still says pending")

	if err := w.Replay(ctx); err != nil {
		t.Fatal(err)
	}
	check("after replay")
}

// TestAPlainRefusalKeepsTheAskOpen: a refusal that is not gone puts the ask
// back as it was, with the reason (ARCHITECTURE 8.2).
func TestAPlainRefusalKeepsTheAskOpen(t *testing.T) {
	db := openDB(t)
	w, now := sqlWriter(t, db)
	t0 := time.Date(2026, 12, 6, 9, 16, 0, 0, time.UTC)
	*now = t0
	ctx := context.Background()
	if err := w.RecordPage(ctx, "testbot", "b1", provider.Page{Entries: []provider.RawEntry{pendingCard(t0, "Ask first.")}}); err != nil {
		t.Fatal(err)
	}
	ints, _ := ActiveInterruptsAll(ctx, db.Reader())
	in := ints[0]
	row, err := w.RecordAnswer(ctx, "testbot", "b1", CommandInput{Kind: CommandAnswer, Nonce: "n1", InterruptID: in.ID, EntryID: in.ApprovalEntryID,
		AskKind: in.ApprovalKind, Action: provider.AnswerApprove, RequestID: "r1"})
	if err != nil {
		t.Fatal(err)
	}
	row.State, row.LastError = OutboxFailed, "testbot did not know this call."
	if err := w.UpdateOutbox(ctx, row, SendRejected); err != nil {
		t.Fatal(err)
	}
	var state, msg string
	db.Reader().QueryRow(`SELECT state, coalesce(error, '') FROM interrupts WHERE id = ?`, in.ID).Scan(&state, &msg)
	if state != IntOpen || msg != "testbot did not know this call." {
		t.Errorf("after a refusal: %s %q, want open with the reason", state, msg)
	}
}
