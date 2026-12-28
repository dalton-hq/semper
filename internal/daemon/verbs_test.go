package daemon

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"connectrpc.com/connect"

	semperv1 "github.com/dalton-hq/semper/gen/semper/v1"
	"github.com/dalton-hq/semper/internal/engine/enginetest"
	"github.com/dalton-hq/semper/internal/fact"
	"github.com/dalton-hq/semper/internal/provider"
)

func eventually(t *testing.T, what string, ok func() bool) {
	t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	for !ok() {
		if time.Now().After(deadline) {
			t.Fatalf("never: %s", what)
		}
		time.Sleep(100 * time.Millisecond)
	}
}

// TestEveryVerbEndToEnd: an email draft as the person edited it, a connect
// request, a tool permission, Stop, a rating and the routines, each from the
// API through the outbox to the provider and back by a read.
func TestEveryVerbEndToEnd(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	raw, _ := json.Marshal(map[string]any{"from": "support@example.com", "to": []string{"dana@example.com"}, "subject": "About the outage", "body": "Sorry about yesterday."})
	bot := newTestbot(
		enginetest.Prompt("u1", "Sort the inbox"),
		enginetest.Say("s1", "On it."),
		enginetest.Ask("draft", fact.Ask{Kind: fact.AskEmailDraft, Open: true, Resolvable: true, Title: "About the outage", Draft: &fact.Draft{
			Platform: "email", From: "support@example.com", To: []string{"dana@example.com"}, Subject: "About the outage", Body: "Sorry about yesterday.",
			Whole: true, Raw: raw, Signature: "Best,\nSupport", SignatureHTML: "<div>Best,</div><div>Support</div>",
			InReplyTo: "Outage? from Dana <dana@example.com>"}}),
		enginetest.Ask("grant", fact.Ask{Kind: fact.AskConnect, Open: true, Resolvable: true, Status: "pending", RequestID: "grant-1", Title: "Allow Slack"}),
		enginetest.Permission("card", "perm-1", "rm -rf /tmp/cache", "pending"))
	bot.running = true
	bot.routines = []provider.Routine{
		{ID: "auto-1", Name: "Morning sweep", Schedule: "Every day at 08:00", State: provider.RoutineActive, Actions: []string{provider.RoutineRunNow, provider.RoutinePause}},
		{ID: "auto-2", Name: "Evening digest", State: provider.RoutineActive, Actions: []string{provider.RoutineRunNow, provider.RoutinePause}},
	}
	r := start(t, shortDir(t), bot.only)
	client := apiClient(r, signIn(t, r))
	asks := openAsks(t, client, 3)
	runID := asks[fact.AskPermission].RunId

	// The draft as you edited it, with the signature shown.
	draft := asks[fact.AskEmailDraft]
	if d := draft.Ask.GetDraft(); d.Signature != "Best,\nSupport" || d.InReplyTo != "Outage? from Dana <dana@example.com>" || d.From != "support@example.com" {
		t.Errorf("draft shown = %v", d)
	}
	if _, err := client.AnswerAsk(ctx, connect.NewRequest(&semperv1.AnswerAskRequest{InterruptId: draft.Id, EntryHash: draft.Ask.EntryHash,
		Action: semperv1.AskAction_ASK_ACTION_SEND_DRAFT, ClientRequestId: "d1", Draft: &semperv1.DraftEdit{From: "support@example.com",
			To: []string{"dana@example.com"}, Cc: []string{"lee@example.com"}, Subject: "About the outage", Body: "Sorry about yesterday. It is fixed."}})); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the draft sent and its ask closed", askClosed(t, client, draft.Id))
	sent := bot.got()
	if len(sent) != 1 || sent[0].EntryID != "draft" || sent[0].Action != provider.AnswerSendDraft {
		t.Fatalf("answers = %+v, want the draft once", sent)
	}
	var edited map[string]any
	if err := json.Unmarshal(sent[0].Draft, &edited); err != nil || edited["body"] != "Sorry about yesterday. It is fixed." ||
		fmt.Sprint(edited["cc"]) != "[lee@example.com]" || edited["from"] != "support@example.com" {
		t.Errorf("sent draft = %s, %v", sent[0].Draft, err)
	}
	if s := sent[0].ShownSignature; s == nil || *s != "<div>Best,</div><div>Support</div>" {
		t.Errorf("shown signature = %v", s)
	}

	for _, a := range []struct {
		kind   string
		action semperv1.AskAction
		want   string
	}{
		{fact.AskConnect, semperv1.AskAction_ASK_ACTION_APPROVE, "grant-1 approve"},
		{fact.AskPermission, semperv1.AskAction_ASK_ACTION_DENY, "perm-1 deny"},
	} {
		in := asks[a.kind]
		if _, err := client.AnswerAsk(ctx, connect.NewRequest(&semperv1.AnswerAskRequest{InterruptId: in.Id, EntryHash: in.Ask.EntryHash,
			Action: a.action, ClientRequestId: "a-" + a.kind})); err != nil {
			t.Fatal(err)
		}
		eventually(t, a.want, askClosed(t, client, in.Id))
		got := bot.got()
		if last := got[len(got)-1]; last.RequestID+" "+last.Action != a.want {
			t.Errorf("%s: the provider got %s %s", a.kind, last.RequestID, last.Action)
		}
	}

	if _, err := client.StopRun(ctx, connect.NewRequest(&semperv1.StopRunRequest{BotKey: opsBot, RunId: runID, ClientRequestId: "s1"})); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the agent stopped", func() bool { bot.mu.Lock(); defer bot.mu.Unlock(); return bot.stopped == 1 && !bot.running })

	if _, err := client.RateRun(ctx, connect.NewRequest(&semperv1.RateRunRequest{RunId: runID, Rating: semperv1.RunRating_RUN_RATING_GOOD, ClientRequestId: "v1"})); err != nil {
		t.Fatal(err)
	}
	if run, err := client.GetRun(ctx, connect.NewRequest(&semperv1.GetRunRequest{RunId: runID})); err != nil || run.Msg.Run.Rating != semperv1.RunRating_RUN_RATING_GOOD {
		t.Errorf("the rating = %v, %v", run, err)
	}

	routinesOf := func() []*semperv1.Routine {
		snap, err := client.GetSnapshot(ctx, connect.NewRequest(&semperv1.GetSnapshotRequest{}))
		if err != nil {
			t.Fatal(err)
		}
		return botOf(snap.Msg, opsBot).GetRoutines()
	}
	// The routines come with the roster, in the shared shape (DECISIONS 089).
	eventually(t, "the routines on the roster", func() bool { return len(routinesOf()) == 2 })
	if rs := routinesOf(); rs[0].Name != "Morning sweep" || rs[0].State != semperv1.RoutineState_ROUTINE_STATE_ACTIVE ||
		fmt.Sprint(rs[0].Actions) != "[ROUTINE_ACTION_RUN_NOW ROUTINE_ACTION_PAUSE]" {
		t.Fatalf("routines = %v", rs)
	}
	if _, err := client.ActOnRoutine(ctx, connect.NewRequest(&semperv1.ActOnRoutineRequest{BotKey: opsBot, RoutineId: "auto-1",
		Action: semperv1.RoutineAction_ROUTINE_ACTION_PAUSE, ClientRequestId: "t1"})); err != nil {
		t.Fatal(err)
	}
	// The outbox reads the roster again at once, and its routines with it.
	eventually(t, "the routine paused", func() bool {
		rs := routinesOf()
		return len(rs) == 2 && rs[0].State == semperv1.RoutineState_ROUTINE_STATE_PAUSED &&
			fmt.Sprint(rs[0].Actions) == "[ROUTINE_ACTION_RESUME]"
	})
	if _, err := client.ActOnRoutine(ctx, connect.NewRequest(&semperv1.ActOnRoutineRequest{BotKey: opsBot, RoutineId: "auto-2",
		Action: semperv1.RoutineAction_ROUTINE_ACTION_RUN_NOW, ClientRequestId: "r1"})); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the routine ran", func() bool {
		bot.mu.Lock()
		defer bot.mu.Unlock()
		return len(bot.acted) == 2 && bot.acted[1].RoutineID == "auto-2" && bot.acted[1].Action == provider.RoutineRunNow
	})

	// Every resolution is what was done, read back from the store.
	got := map[string]string{}
	rows, err := openReader(t, r.db).Query(`SELECT approval_kind, resolution FROM interrupts WHERE kind = 'approval'`)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var k, res string
		rows.Scan(&k, &res)
		got[k] = res
	}
	rows.Close()
	if fmt.Sprint(got) != "map[connect:answered email_draft:sent permission:denied]" {
		t.Errorf("resolutions = %v", got)
	}
}

// TestAnsweringAChoiceInStepsEndToEnd: each step's picks and typed words
// reach the provider, beside the options as the person saw them, and the next
// read closes the ask as answered (DECISIONS 097).
func TestAnsweringAChoiceInStepsEndToEnd(t *testing.T) {
	opts := func(vs ...string) (out []fact.Option) {
		for _, v := range vs {
			out = append(out, fact.Option{Label: v, Value: v})
		}
		return out
	}
	bot := newTestbot(enginetest.Prompt("u1", "Plan the week"),
		enginetest.Ask("menu", fact.Ask{Kind: fact.AskChoice, Open: true, Title: "Weekend menu picks", Steps: []fact.Step{
			{Prompt: "Mains for the week?", Key: "mains", MultiSelect: true, Options: opts("chicken", "beef", "tofu")},
			{Prompt: "Sides", Key: "sides", MultiSelect: true, AllowCustom: true, Options: opts("rice", "greens")},
			{Prompt: "Breakfast", Key: "breakfast", Options: opts("oats", "eggs")},
		}}))
	r := start(t, shortDir(t), bot.only)
	client := apiClient(r, signIn(t, r))
	ask := openAsks(t, client, 1)[fact.AskChoice]
	if len(ask.Ask.Steps) != 3 {
		t.Fatalf("steps = %v", ask.Ask.Steps)
	}
	if _, err := client.AnswerAsk(context.Background(), connect.NewRequest(&semperv1.AnswerAskRequest{InterruptId: ask.Id, EntryHash: ask.Ask.EntryHash,
		Action: semperv1.AskAction_ASK_ACTION_CHOOSE, ClientRequestId: "req-steps", Steps: []*semperv1.AskStepAnswer{
			{Values: []string{"tofu", "chicken"}}, {Values: []string{"rice"}, Text: "roast potatoes"}, {}}})); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the choice answered", askClosed(t, client, ask.Id))
	got := bot.got()
	if len(got) != 1 || len(got[0].Steps) != 3 {
		t.Fatalf("answers = %+v", got)
	}
	want := `[{"key":"mains","options":["chicken","beef","tofu"],"multi_select":true,"values":["tofu","chicken"]},` +
		`{"key":"sides","options":["rice","greens"],"multi_select":true,"allow_custom":true,"values":["rice"],"text":"roast potatoes"},` +
		`{"key":"breakfast","options":["oats","eggs"]}]`
	if b, _ := json.Marshal(got[0].Steps); string(b) != want {
		t.Errorf("the provider got\n%s\nwant\n%s", b, want)
	}
}

// openReader opens the daemon's database read only, beside the running daemon.
func openReader(t *testing.T, path string) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite", "file:"+path+"?mode=ro")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return db
}
