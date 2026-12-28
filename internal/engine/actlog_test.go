package engine

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/dalton-hq/semper/internal/provider"
)

// logInput records one input as it is, the way the writer does.
func logInput(t *testing.T, w *Writer, in Input) {
	t.Helper()
	if err := w.submit(context.Background(), job{fn: func(tx Tx, at time.Time, evs *[]Event) error {
		in.At = at
		return record(tx, in, evs)
	}}); err != nil {
		t.Fatal(err)
	}
}

// TestCommandsReadsWhatThePersonDidFromTheInputLog: every command the person
// gave, newest first, with where it came from, what was shown and how its
// delivery ended (DECISIONS 207). Other inputs are not commands.
func TestCommandsReadsWhatThePersonDidFromTheInputLog(t *testing.T) {
	db := openDB(t)
	w, now := sqlWriter(t, db)
	ctx := context.Background()

	*now = t0
	logInput(t, w, Input{Kind: InputCommand, Provider: "testbot", BotID: "a1", Command: &CommandInput{Kind: CommandSend, Nonce: "n1",
		Text: "Draft the post", Client: ClientDesktop}})
	*now = t0.Add(time.Minute)
	logInput(t, w, Input{Kind: InputCommand, Provider: "claude", BotID: "b1", Command: &CommandInput{Kind: CommandStop, Nonce: "n2",
		OnRun: "run-1", Client: ClientCLI, TogetherID: "stopall-1", Shown: "Opening the pull request"}})
	*now = t0.Add(2 * time.Minute)
	logInput(t, w, Input{Kind: InputOutbox, Provider: "claude", BotID: "b1", Outbox: &OutboxInput{Kind: CommandStop, Nonce: "n2",
		Result: SendAccepted, Note: "Nothing was running."}})
	*now = t0.Add(3 * time.Minute)
	logInput(t, w, Input{Kind: InputCommand, Provider: "hermes", BotID: "h1", Command: &CommandInput{Kind: CommandDismiss, Nonce: "n3",
		InterruptID: "int-1", Shown: "Run: rm -rf build", Client: ClientBrowser}})
	*now = t0.Add(4 * time.Minute)
	logInput(t, w, Input{Kind: InputCommand, Command: &CommandInput{Kind: "send_mode"}})
	*now = t0.Add(5 * time.Minute)
	logInput(t, w, Input{Kind: InputClock, Clock: &ClockInput{Reason: "nothing", Due: t0}})

	all, err := Commands(ctx, db.Reader(), CommandFilter{Kinds: HistoryKinds})
	if err != nil {
		t.Fatal(err)
	}
	if len(all) != 3 {
		t.Fatalf("got %d commands, want the dismiss, the stop and the send: %+v", len(all), all)
	}
	dismiss, stop, send := all[0], all[1], all[2]
	if dismiss.Command.Kind != CommandDismiss || dismiss.Command.Client != ClientBrowser || dismiss.Command.Shown != "Run: rm -rf build" ||
		dismiss.Provider != "hermes" || dismiss.BotID != "h1" || !dismiss.At.Equal(t0.Add(3*time.Minute)) || dismiss.Outcome != nil {
		t.Errorf("dismiss = %+v", dismiss)
	}
	if stop.Command.Kind != CommandStop || stop.Command.TogetherID != "stopall-1" || stop.Outcome == nil ||
		stop.Outcome.Result != SendAccepted || stop.Outcome.Note != "Nothing was running." {
		t.Errorf("stop = %+v, outcome %+v", stop, stop.Outcome)
	}
	if send.Command.Kind != CommandSend || send.Command.Text != "Draft the post" || send.Outcome != nil || send.Seq >= stop.Seq {
		t.Errorf("send = %+v", send)
	}

	for _, tt := range []struct {
		name string
		f    CommandFilter
		want []string
	}{
		{"one kind", CommandFilter{Kinds: []string{CommandStop}}, []string{"n2"}},
		{"one agent", CommandFilter{Kinds: HistoryKinds, Provider: "testbot", BotID: "a1"}, []string{"n1"}},
		{"a page", CommandFilter{Kinds: HistoryKinds, Limit: 2}, []string{"n3", "n2"}},
		{"the next page", CommandFilter{Kinds: HistoryKinds, BeforeSeq: stop.Seq}, []string{"n1"}},
		{"no kind is no command", CommandFilter{}, nil},
	} {
		t.Run(tt.name, func(t *testing.T) {
			got, err := Commands(ctx, db.Reader(), tt.f)
			if err != nil {
				t.Fatal(err)
			}
			var nonces []string
			for _, c := range got {
				nonces = append(nonces, c.Command.Nonce)
			}
			if len(nonces) != len(tt.want) {
				t.Fatalf("got %v, want %v", nonces, tt.want)
			}
			for i := range nonces {
				if nonces[i] != tt.want[i] {
					t.Fatalf("got %v, want %v", nonces, tt.want)
				}
			}
		})
	}
}

// TestAnswerOfFindsTheAnswerSemperSent: the latest answer recorded for an
// ask, with where it came from and how it went, so the thread can say
// "Approved by you at 02:14 from the desktop app" (DECISIONS 207).
func TestAnswerOfFindsTheAnswerSemperSent(t *testing.T) {
	db := openDB(t)
	w, now := sqlWriter(t, db)
	ctx := context.Background()
	*now = t0
	if _, ok, err := AnswerOf(ctx, db.Reader(), "int-1"); err != nil || ok {
		t.Fatalf("before any answer: %v, %v", ok, err)
	}
	if _, err := w.RecordAnswer(ctx, "claude", "b1", CommandInput{Kind: CommandAnswer, Nonce: "a1", InterruptID: "int-1", EntryID: "e1",
		AskKind: "permission", Action: provider.AnswerDeny, Client: ClientBrowser}); err != nil {
		t.Fatal(err)
	}
	*now = t0.Add(time.Minute)
	if _, err := w.RecordAnswer(ctx, "claude", "b1", CommandInput{Kind: CommandAnswer, Nonce: "a2", InterruptID: "int-1", EntryID: "e1",
		AskKind: "permission", Action: provider.AnswerApprove, Client: ClientDesktop}); err != nil {
		t.Fatal(err)
	}
	got, ok, err := AnswerOf(ctx, db.Reader(), "int-1")
	if err != nil || !ok {
		t.Fatalf("answer = %v, %v", ok, err)
	}
	if got.Command.Nonce != "a2" || got.Command.Client != ClientDesktop || got.Command.Action != provider.AnswerApprove || !got.At.Equal(t0.Add(time.Minute)) {
		t.Errorf("answer = %+v", got)
	}
	raw, _ := json.Marshal(got.Command)
	if want := `"client":"desktop"`; !json.Valid(raw) || !strings.Contains(string(raw), want) {
		t.Errorf("the input's JSON = %s, want %s", raw, want)
	}
}
