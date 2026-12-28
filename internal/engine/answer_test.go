package engine

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/dalton-hq/semper/internal/engine/enginetest"
	"github.com/dalton-hq/semper/internal/fact"
	"github.com/dalton-hq/semper/internal/provider"
)

// choiceEntry is a question with one option: open, answered with it, or
// skipped in the provider's own app.
func choiceEntry(answered string) provider.RawEntry {
	a := fact.Ask{Kind: fact.AskChoice, Open: answered == "", Title: "Merge them?", Options: []fact.Option{{Label: "Merge", Value: "merge-both"}}}
	switch answered {
	case "":
	case "skip":
		a.Status = "dismissed"
	default:
		a.Answer = answered
	}
	return enginetest.Raw("b1", 1, time.UnixMilli(1794560400000), enginetest.Ask("t1s1", a))
}

func TestAnAnswerResolvesTheAskWhenAReadShowsIt(t *testing.T) {
	db := openDB(t)
	w, now := sqlWriter(t, db)
	*now = time.Date(2026, 11, 13, 9, 0, 0, 0, time.UTC)
	ctx := context.Background()
	var published []Event
	w.opt.Publish = func(es []Event) { published = append(published, es...) }
	page := func(answered string) {
		if err := w.RecordPage(ctx, "testbot", "b1", provider.Page{Entries: []provider.RawEntry{choiceEntry(answered)}}); err != nil {
			t.Fatal(err)
		}
	}
	page("")
	ints, _ := ActiveInterruptsAll(ctx, db.Reader())
	if len(ints) != 1 || ints[0].ApprovalKind != "choice" {
		t.Fatalf("interrupts = %+v, want the open choice", ints)
	}
	in := ints[0]

	answer := func(req string) OutboxRow {
		row, err := w.RecordAnswer(ctx, "testbot", "b1", CommandInput{Kind: CommandAnswer, Nonce: "n-" + req, ClientRequestID: req,
			InterruptID: in.ID, EntryID: "t1s1", AskKind: "choice", Action: "choose", Values: []string{"merge-both"}})
		if err != nil {
			t.Fatal(err)
		}
		return row
	}
	state := func() InterruptRow {
		got, _ := ActiveInterruptsAll(ctx, db.Reader())
		if len(got) == 0 {
			return InterruptRow{}
		}
		return got[0]
	}

	// Rejected: back to open, with the reason on the card.
	row := answer("req-1")
	if row.Kind != OutboxAnswer || state().State != IntResolving {
		t.Fatalf("after the answer: outbox kind %q, interrupt %q; want %q and resolving", row.Kind, state().State, OutboxAnswer)
	}
	row.State, row.LastError = OutboxFailed, "refused by testbot: already answered"
	if err := w.UpdateOutbox(ctx, row, SendRejected); err != nil {
		t.Fatal(err)
	}
	if s := state(); s.State != IntOpen || s.Error != row.LastError {
		t.Fatalf("after a refusal: %+v, want open with the reason", s)
	}

	// Delivered, then a read shows the answer: resolved as answered.
	row = answer("req-2")
	row.State = OutboxDone
	if err := w.UpdateOutbox(ctx, row, SendAccepted); err != nil {
		t.Fatal(err)
	}
	if s := state(); s.State != IntResolving {
		t.Fatalf("delivered: %q, want resolving until a read shows it", s.State)
	}
	page("merge-both")
	if len(state().ID) != 0 {
		t.Fatal("the interrupt is still active after the read")
	}
	var resolution string
	db.Reader().QueryRow(`SELECT resolution FROM interrupts WHERE id = ?`, in.ID).Scan(&resolution)
	if resolution != "answered" {
		t.Errorf("resolution = %q, want answered", resolution)
	}

	var types []string
	for _, e := range published {
		if e.Action != nil {
			types = append(types, e.Type+":"+e.Action.State)
		}
	}
	want := "[action.requested:queued action.rejected:rejected action.requested:queued action.delivered:delivered]"
	if got := fmt.Sprint(types); got != want {
		t.Errorf("action events = %s, want %s", got, want)
	}
}

func TestAChoiceAnsweredInTheProvidersAppIsByProvider(t *testing.T) {
	db := openDB(t)
	w, now := sqlWriter(t, db)
	*now = time.Date(2026, 11, 13, 9, 0, 0, 0, time.UTC)
	ctx := context.Background()
	for _, a := range []string{"", "skip"} {
		if err := w.RecordPage(ctx, "testbot", "b1", provider.Page{Entries: []provider.RawEntry{choiceEntry(a)}}); err != nil {
			t.Fatal(err)
		}
	}
	var resolution string
	db.Reader().QueryRow(`SELECT resolution FROM interrupts`).Scan(&resolution)
	if resolution != "by_provider" {
		t.Errorf("resolution = %q, want by_provider", resolution)
	}
}
