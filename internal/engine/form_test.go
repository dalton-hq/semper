package engine

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/dalton-hq/semper/internal/engine/enginetest"
	"github.com/dalton-hq/semper/internal/fact"
	"github.com/dalton-hq/semper/internal/provider"
)

// signInEntry is a sign-in form: open, or how it ended.
func signInEntry(resolution string) provider.RawEntry {
	return enginetest.Raw("b1", 5, time.UnixMilli(1794560400000), enginetest.Ask("t9s5", fact.Ask{Kind: fact.AskSignIn, Open: resolution == "",
		Status: resolution, RequestID: "f1", Resolvable: true, Title: "Sign in to Example",
		Form: &fact.Form{Title: "Sign in to Example", Site: "app.example.com", SaveAvailable: true, Fields: []fact.FormField{
			{ID: "email", Label: "Email", Type: "text", Required: true},
			{ID: "pass", Label: "Password", Type: "password", Required: true, Secret: true}}}}))
}

// TestASignInRecordsWhichFieldsNeverAValue: the command input and the outbox
// row name the entry, the field ids and the save choice, and nothing typed
// . The ask resolves when a read shows how it ended.
func TestASignInRecordsWhichFieldsNeverAValue(t *testing.T) {
	db := openDB(t)
	w, now := sqlWriter(t, db)
	*now = time.Date(2026, 11, 15, 9, 0, 0, 0, time.UTC)
	ctx := context.Background()
	page := func(resolution string) {
		if err := w.RecordPage(ctx, "testbot", "b1", provider.Page{Entries: []provider.RawEntry{signInEntry(resolution)}}); err != nil {
			t.Fatal(err)
		}
	}
	page("")
	ints, _ := ActiveInterruptsAll(ctx, db.Reader())
	if len(ints) != 1 || ints[0].ApprovalKind != "sign_in" {
		t.Fatalf("interrupts = %+v, want the open sign-in", ints)
	}
	in := ints[0]
	row, err := w.RecordAnswer(ctx, "testbot", "b1", CommandInput{Kind: CommandAnswer, Nonce: "n1", ClientRequestID: "req-1",
		InterruptID: in.ID, EntryID: "t9s5", AskKind: "sign_in", Action: provider.AnswerSignIn, Fields: []string{"email", "pass"}, SaveInProvider: true})
	if err != nil {
		t.Fatal(err)
	}
	var b AnswerBody
	if err := json.Unmarshal(row.Body, &b); err != nil || b.Action != provider.AnswerSignIn || strings.Join(b.Fields, ",") != "email,pass" || !b.SaveInProvider {
		t.Fatalf("outbox body = %s (%v)", row.Body, err)
	}
	var input string
	db.Reader().QueryRow(`SELECT payload FROM inputs WHERE kind = 'command'`).Scan(&input)
	if !strings.Contains(input, `"fields":["email","pass"]`) || !strings.Contains(input, `"save_in_provider":true`) {
		t.Errorf("command input = %s, want the field ids and the save choice", input)
	}

	row.State = OutboxDone
	if err := w.UpdateOutbox(ctx, row, SendAccepted); err != nil {
		t.Fatal(err)
	}
	if got, _ := ActiveInterruptsAll(ctx, db.Reader()); len(got) != 1 || got[0].State != IntResolving {
		t.Fatalf("delivered: %+v, want resolving until a read shows it", got)
	}
	page("submitted")
	if got, _ := ActiveInterruptsAll(ctx, db.Reader()); len(got) != 0 {
		t.Fatalf("still active after a read shows it submitted: %+v", got)
	}
	var resolution string
	db.Reader().QueryRow(`SELECT resolution FROM interrupts WHERE id = ?`, in.ID).Scan(&resolution)
	if resolution != "answered" {
		t.Errorf("resolution = %q, want answered", resolution)
	}
}

func TestASignInEndedInTheProvidersAppIsByProvider(t *testing.T) {
	db := openDB(t)
	w, now := sqlWriter(t, db)
	*now = time.Date(2026, 11, 15, 9, 0, 0, 0, time.UTC)
	ctx := context.Background()
	for _, r := range []string{"", "escalated"} {
		if err := w.RecordPage(ctx, "testbot", "b1", provider.Page{Entries: []provider.RawEntry{signInEntry(r)}}); err != nil {
			t.Fatal(err)
		}
	}
	var resolution string
	db.Reader().QueryRow(`SELECT resolution FROM interrupts`).Scan(&resolution)
	if resolution != "by_provider" {
		t.Errorf("resolution = %q, want by_provider", resolution)
	}
}

// TestSecurityATypedValueNeverEntersAnInput: the writer refuses a sign-in or
// a secret that carries anything typed, whatever the API sent.
func TestSecurityATypedValueNeverEntersAnInput(t *testing.T) {
	db := openDB(t)
	w, now := sqlWriter(t, db)
	*now = time.Date(2026, 11, 15, 9, 0, 0, 0, time.UTC)
	ctx := context.Background()
	for _, c := range []CommandInput{
		{Action: provider.AnswerSignIn, Values: []string{"hunter2"}},
		{Action: provider.AnswerSignIn, Text: "hunter2"},
		{Action: provider.AnswerGiveSecret, Values: []string{"sk-live"}},
		{Action: provider.AnswerGiveSecret, Draft: json.RawMessage(`{"v":"sk-live"}`)},
	} {
		c.Kind, c.Nonce, c.InterruptID, c.EntryID, c.AskKind = CommandAnswer, "n", "int_x", "t9s5", "sign_in"
		if _, err := w.RecordAnswer(ctx, "testbot", "b1", c); err == nil {
			t.Errorf("recorded %+v", c)
		}
	}
	var n int
	db.Reader().QueryRow(`SELECT count(*) FROM inputs WHERE kind = 'command'`).Scan(&n)
	if n != 0 {
		t.Errorf("%d command inputs recorded, want none", n)
	}
}
