package api

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/types/known/timestamppb"

	semperv1 "github.com/dalton-hq/semper/gen/semper/v1"
	"github.com/dalton-hq/semper/internal/engine"
	"github.com/dalton-hq/semper/internal/engine/enginetest"
	"github.com/dalton-hq/semper/internal/provider"
)

// handoffEnv is sendEnv with a second agent, research, that said something in
// a run of its own: the words the person hands over to bot-a.
func handoffEnv(t *testing.T) (*env, string) {
	t.Helper()
	e, _ := sendEnv(t, nil)
	ctx := context.Background()
	if err := e.w.RecordRoster(ctx, "testbot", []provider.Bot{
		{ID: "bot-a", Name: "Helper", Raw: json.RawMessage(`{"id":"bot-a","name":"Helper"}`)},
		{ID: "research", Name: "research", Raw: json.RawMessage(`{"id":"research","name":"research"}`)},
	}); err != nil {
		t.Fatal(err)
	}
	seq := int64(1)
	if err := e.w.RecordPage(ctx, "testbot", "research", provider.Page{
		Entries: []provider.RawEntry{enginetest.Raw("research", seq, *e.clock, enginetest.Say("r1", "The build is red since 02:00."))},
		Next:    provider.Cursor{LastEntryID: "r1", LastSeq: &seq}}); err != nil {
		t.Fatal(err)
	}
	m, ok, err := engine.MessageByEntry(ctx, e.db.Reader(), "testbot", "research", "r1")
	if err != nil || !ok || m.RunID == "" {
		t.Fatalf("research's message = %+v %v %v", m, ok, err)
	}
	return e, m.RunID
}

// TestAHandoffIsRecordedOnBothSides (DECISIONS 210): a send that carries
// where its quote came from keeps it; the message it lands as says so; and
// the source run lists it as handed off, with where it went.
func TestAHandoffIsRecordedOnBothSides(t *testing.T) {
	e, srcRun := handoffEnv(t)
	ctx := context.Background()
	at := e.clock.Add(-time.Minute)
	from := &semperv1.Handoff{BotKey: "testbot:research", RunId: srcRun, EntryId: "r1", Kind: semperv1.HandoffKind_HANDOFF_KIND_MESSAGE, At: timestamppb.New(at)}
	text := "From research in Testbot, 02:14:\n> The build is red since 02:00.\n\nCan you look?"
	res, err := e.client.SendPrompt(ctx, connect.NewRequest(&semperv1.SendPromptRequest{BotKey: "testbot:bot-a", Text: text,
		ClientRequestId: "req-1", Handoffs: []*semperv1.Handoff{from}}))
	if err != nil {
		t.Fatal(err)
	}
	var payload string
	if err := e.db.Reader().QueryRow(`SELECT payload FROM inputs WHERE kind = 'command'`).Scan(&payload); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(payload, `"handoffs":[{"provider":"testbot","bot_id":"research","run_id":"`+srcRun+`","entry_id":"r1","kind":"message"`) {
		t.Fatalf("command input = %s, want the origin", payload)
	}
	var body string
	if err := e.db.Reader().QueryRow(`SELECT body FROM outbox`).Scan(&body); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(body, "handoffs") || strings.Contains(body, srcRun) {
		t.Fatalf("outbox body = %s: the origin is Semper's own record, never sent", body)
	}

	// The source run shows where its words went, before and after the send lands.
	src, err := e.client.GetRun(ctx, connect.NewRequest(&semperv1.GetRunRequest{RunId: srcRun}))
	if err != nil {
		t.Fatal(err)
	}
	if got := src.Msg.HandedOff; len(got) != 1 || got[0].ToBotKey != "testbot:bot-a" || got[0].Nonce != res.Msg.Nonce ||
		got[0].From.GetEntryId() != "r1" || got[0].From.GetKind() != semperv1.HandoffKind_HANDOFF_KIND_MESSAGE ||
		got[0].State != semperv1.SendState_SEND_STATE_QUEUED || got[0].ToRunId != "" {
		t.Fatalf("handed off = %v", got)
	}

	*e.clock = e.clock.Add(time.Minute)
	record(t, e, sentEntry("t1u", 1, *e.clock, text, res.Msg.Nonce))
	runID := engine.ID("run", "testbot", "bot-a", "nonce", res.Msg.Nonce)
	got, err := e.client.GetRun(ctx, connect.NewRequest(&semperv1.GetRunRequest{RunId: runID}))
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Msg.Messages) != 1 {
		t.Fatalf("messages = %v", got.Msg.Messages)
	}
	h := got.Msg.Messages[0].Handoffs
	if len(h) != 1 || h[0].BotKey != "testbot:research" || h[0].RunId != srcRun || h[0].EntryId != "r1" || !h[0].At.AsTime().Equal(at) {
		t.Fatalf("message handoffs = %v", h)
	}
	src, _ = e.client.GetRun(ctx, connect.NewRequest(&semperv1.GetRunRequest{RunId: srcRun}))
	if got := src.Msg.HandedOff; len(got) != 1 || got[0].ToRunId != runID {
		t.Fatalf("after it landed: %v, want run %s", got, runID)
	}
}

func TestSendPromptRefusesAHandoffItCannotKeep(t *testing.T) {
	e, srcRun := handoffEnv(t)
	ctx := context.Background()
	ok := func() *semperv1.Handoff {
		return &semperv1.Handoff{BotKey: "testbot:research", RunId: srcRun, EntryId: "r1", Kind: semperv1.HandoffKind_HANDOFF_KIND_MESSAGE}
	}
	with := func(f func(h *semperv1.Handoff)) []*semperv1.Handoff {
		h := ok()
		f(h)
		return []*semperv1.Handoff{h}
	}
	six := make([]*semperv1.Handoff, 6)
	for i := range six {
		six[i] = ok()
	}
	cases := []struct {
		name  string
		list  []*semperv1.Handoff
		words string
	}{
		{"too many", six, "at most 5"},
		{"bad key", with(func(h *semperv1.Handoff) { h.BotKey = "research" }), "provider:id"},
		{"unknown agent", with(func(h *semperv1.Handoff) { h.BotKey = "testbot:nobody" }), "does not know"},
		{"itself", with(func(h *semperv1.Handoff) { h.BotKey = "testbot:bot-a" }), "another agent"},
		{"no kind", with(func(h *semperv1.Handoff) { h.Kind = semperv1.HandoffKind_HANDOFF_KIND_UNSPECIFIED }), "kind"},
		{"not a web link", with(func(h *semperv1.Handoff) {
			h.Kind, h.Url = semperv1.HandoffKind_HANDOFF_KIND_OUTPUT, "javascript:alert(1)"
		}), "http"},
		{"long run id", with(func(h *semperv1.Handoff) { h.RunId = strings.Repeat("r", 201) }), "too long"},
	}
	for _, c := range cases {
		_, err := e.client.SendPrompt(ctx, connect.NewRequest(&semperv1.SendPromptRequest{BotKey: "testbot:bot-a", Text: "hi", Handoffs: c.list}))
		if connect.CodeOf(err) != connect.CodeInvalidArgument || !strings.Contains(err.Error(), c.words) {
			t.Errorf("%s: %v, want invalid argument saying %q", c.name, err, c.words)
		}
	}
	if n := count(t, e, `SELECT COUNT(*) FROM outbox`); n != 0 {
		t.Errorf("outbox rows = %d after refusals, want 0", n)
	}
}

// TestAskSemperAboutOneAgent (DECISIONS 211): /ask in a thread asks about
// that agent unless the question names another.
func TestAskSemperAboutOneAgent(t *testing.T) {
	e, _ := handoffEnv(t)
	ctx := context.Background()
	res, err := e.client.AskSemper(ctx, connect.NewRequest(&semperv1.AskSemperRequest{Text: "what happened", AboutBotKey: "testbot:research"}))
	if err != nil {
		t.Fatal(err)
	}
	if a := res.Msg.Answer; a.Kind != "agent" || !strings.HasPrefix(a.Title, "research, ") {
		t.Errorf("answer = %v, want about research", a)
	}
	named, err := e.client.AskSemper(ctx, connect.NewRequest(&semperv1.AskSemperRequest{Text: "what did Helper do", AboutBotKey: "testbot:research"}))
	if err != nil || !strings.HasPrefix(named.Msg.Answer.Title, "Helper, ") {
		t.Errorf("a question naming another agent = %v, %v", named, err)
	}
	if _, err := e.client.AskSemper(ctx, connect.NewRequest(&semperv1.AskSemperRequest{Text: "what happened", AboutBotKey: "research"})); connect.CodeOf(err) != connect.CodeInvalidArgument {
		t.Errorf("bad key: %v", err)
	}
}
