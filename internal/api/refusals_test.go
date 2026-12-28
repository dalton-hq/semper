package api

import (
	"context"
	"strings"
	"testing"

	"connectrpc.com/connect"

	semperv1 "github.com/dalton-hq/semper/gen/semper/v1"
	"github.com/dalton-hq/semper/internal/engine"
)

// rawNotFound is the line an answer kept when the provider answered 404 before
// Semper put each refusal in words (DECISIONS 286).
const rawNotFound = "the provider refused: Approve: HTTP 404: Error"

func TestRefusalWords(t *testing.T) {
	notFound := "Hermes said it could not find this, so nothing changed. It may no longer have the request, or it may not know the call: Semper did not keep which. Check it in Hermes."
	for _, tt := range []struct {
		name, in, want string
	}{
		{"a 404 kept before the code was", rawNotFound, notFound},
		{"a 404 with a message", "the provider refused: AnswerChoice: HTTP 404: widget not found", notFound},
		{"another refusal says nothing more", "the provider refused: SendDraft: HTTP 400: Error",
			"Hermes did not accept this, so nothing changed. Check it in Hermes."},
		{"a status text says nothing more", "the provider refused: SendDraft: HTTP 409: Conflict",
			"Hermes did not accept this, so nothing changed. Check it in Hermes."},
		{"a reason is kept", "the provider refused: SendDraft: HTTP 400: the draft has no recipient",
			`Hermes did not accept this: "the draft has no recipient". Nothing changed. Check it in Hermes.`},
		{"words stay as they are", "Hermes did not know this call, so nothing changed. Hermes may have changed it. Do it in Hermes.",
			"Hermes did not know this call, so nothing changed. Hermes may have changed it. Do it in Hermes."},
		{"gone stays as it is", "Hermes no longer has this request: it was answered or expired there, so your answer changed nothing. Open it in Hermes to see how it ended.",
			"Hermes no longer has this request: it was answered or expired there, so your answer changed nothing. Open it in Hermes to see how it ended."},
		{"another shape stays", "the provider refused: refused by Hermes: no reason given", "the provider refused: refused by Hermes: no reason given"},
		{"empty", "", ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if got := refusalWords("hermes", tt.in); got != tt.want {
				t.Errorf("refusalWords(%q)\n got %q\nwant %q", tt.in, got, tt.want)
			}
		})
	}
	if got := refusalWords("claude", "the provider refused: Approve: HTTP 404: Error"); !strings.HasPrefix(got, "Claude said it could not find this") {
		t.Errorf("another provider = %q, want its own name", got)
	}
}

// TestARefusalKeptRawReadsInWords: an answer the provider met with a 404, kept
// as its raw line, shows in words in History, on the card and in
// the thread, never as "HTTP 404: Error", and claims no cause Semper cannot
// know. The card stays open: Semper did not answer it, and does not now.
func TestARefusalKeptRawReadsInWords(t *testing.T) {
	e, ids := controlEnv(t, controlCaps)
	ctx := context.Background()
	if _, err := e.client.AnswerAsk(ctx, connect.NewRequest(&semperv1.AnswerAskRequest{InterruptId: ids["t1s7"], Action: semperv1.AskAction_ASK_ACTION_APPROVE,
		EntryHash: ids["hash:t1s7"], Client: semperv1.Client_CLIENT_DESKTOP, ClientRequestId: "r404"})); err != nil {
		t.Fatal(err)
	}
	row, ok, err := engine.OutboxByRequestID(ctx, e.db.Reader(), "r404")
	if err != nil || !ok {
		t.Fatalf("row = %v %v", ok, err)
	}
	row.State, row.LastError = engine.OutboxFailed, rawNotFound
	if err := e.w.UpdateOutbox(ctx, row, engine.SendRejected); err != nil {
		t.Fatal(err)
	}
	words := refusalWords("testbot", rawNotFound)
	raw := func(where, s string) {
		t.Helper()
		if strings.Contains(s, "HTTP") || strings.Contains(s, "Approve:") {
			t.Errorf("%s shows the raw refusal: %q", where, s)
		}
	}

	hist, err := e.client.ListHistory(ctx, connect.NewRequest(&semperv1.ListHistoryRequest{}))
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, h := range hist.Msg.Entries {
		if h.Kind != semperv1.HistoryKind_HISTORY_KIND_ANSWER {
			continue
		}
		found = true
		raw("History", h.Note)
		if h.State != semperv1.ActionState_ACTION_STATE_REJECTED || h.Note != words {
			t.Errorf("History = %v %q, want refused with %q", h.State, h.Note, words)
		}
	}
	if !found {
		t.Fatal("the answer is not in History")
	}
	// The words are what History finds; the raw code is not a word to look for.
	for q, want := range map[string]int{"could not find": 1, "404": 0} {
		got, err := e.client.ListHistory(ctx, connect.NewRequest(&semperv1.ListHistoryRequest{Query: q, Kinds: []semperv1.HistoryKind{semperv1.HistoryKind_HISTORY_KIND_ANSWER}}))
		if err != nil {
			t.Fatal(err)
		}
		if len(got.Msg.Entries) != want {
			t.Errorf("History for %q = %d entries, want %d", q, len(got.Msg.Entries), want)
		}
	}

	snap, err := e.client.GetSnapshot(ctx, connect.NewRequest(&semperv1.GetSnapshotRequest{}))
	if err != nil {
		t.Fatal(err)
	}
	open := false
	for _, in := range snap.Msg.Interrupts {
		if in.Id != ids["t1s7"] {
			continue
		}
		open = in.State == semperv1.InterruptState_INTERRUPT_STATE_OPEN
		raw("the card", in.Error)
		if p := in.GetPending(); p != nil {
			raw("the answer on its way", p.Error)
		}
		if in.Error != words {
			t.Errorf("the card's error = %q, want %q", in.Error, words)
		}
	}
	if !open {
		t.Error("the card is not open: Semper did not answer it")
	}

}
