package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"

	semperv1 "github.com/dalton-hq/semper/gen/semper/v1"
	"github.com/dalton-hq/semper/internal/engine"
	"github.com/dalton-hq/semper/internal/fact"
	"github.com/dalton-hq/semper/internal/provider"
	"github.com/dalton-hq/semper/internal/receipt"
)

// Every test here records inputs locally. Nothing reaches a provider.

// allCaps is a provider that can do everything an adapter can (DECISIONS 079).
func allCaps(provider.ID) provider.Capabilities {
	return provider.Capabilities{DeepLinks: true, AskReplies: true, Stop: true, Routines: true, ChooseMany: true,
		Asks: map[string][]string{
			"choice":      {provider.AnswerChoose, provider.AnswerSkip, provider.AnswerChange},
			"email_draft": {provider.AnswerSendDraft, provider.AnswerDiscard, provider.AnswerChange},
			"connect":     {provider.AnswerApprove, provider.AnswerSkip, provider.AnswerChange},
			"permission":  {provider.AnswerApprove, provider.AnswerDeny, provider.AnswerChange},
		}}
}

// liveCaps is a provider that takes choices only.
func liveCaps(provider.ID) provider.Capabilities {
	return provider.Capabilities{DeepLinks: true, AskReplies: true, ChooseMany: true, Asks: map[string][]string{"choice": {provider.AnswerChoose, provider.AnswerSkip}}}
}

// verbEnv has one agent, Helper, with a whole draft, a draft Semper cannot
// show whole, a Slack connect request, a GitHub one, a several-answers choice
// and a command to allow, plus a run with an agent message.
func verbEnv(t *testing.T, caps func(provider.ID) provider.Capabilities, allowed func(provider.ID, string) error) (*env, map[string]string) {
	t.Helper()
	var e *env
	e = newEnv(t, time.Date(2026, 11, 15, 9, 0, 0, 0, time.UTC), func(o *ServiceOptions) {
		o.Answer = SenderFunc(func(ctx context.Context, p provider.ID, botID string, c engine.CommandInput) (engine.OutboxRow, error) {
			return e.w.RecordAnswer(ctx, p, botID, c)
		})
		o.Act = SenderFunc(func(ctx context.Context, p provider.ID, botID string, c engine.CommandInput) (engine.OutboxRow, error) {
			return e.w.RecordAction(ctx, p, botID, c)
		})
		o.Capabilities, o.SendAllowed = caps, allowed
	})
	*e.clock = time.Date(2026, 11, 15, 8, 0, 0, 0, time.UTC)
	ctx := context.Background()
	if err := e.w.RecordRoster(ctx, "testbot", []provider.Bot{
		{ID: "bot-a", Name: "Helper", Running: true, Raw: json.RawMessage(`{"id":"bot-a"}`)},
		{ID: "grp", Name: "Team", IsGroup: true, MemberIDs: []string{"bot-a"}, Raw: json.RawMessage(`{"id":"grp"}`)},
	}); err != nil {
		t.Fatal(err)
	}
	if err := e.w.RecordPage(ctx, "testbot", "bot-a", provider.Page{Entries: []provider.RawEntry{
		promptEntry("t0u", "Go"),
		sayEntry("t1s1", 2, "Opened the PR."),
		askEntry("t1s2", 3, draftAsk()),
		askEntry("t1s3", 4, fact.Ask{Kind: fact.AskEmailDraft, Open: true, Title: "S", Draft: &fact.Draft{Platform: "email", To: []string{"a@example.com"}, Subject: "S", Body: "B"}}),
		askEntry("t1s4", 5, connectSlack),
		askEntry("t1s5", 6, fact.Ask{Kind: fact.AskConnect, Open: true, Title: "Connect GitHub"}),
		askEntry("t1s6", 7, fact.Ask{Kind: fact.AskChoice, Open: true, MultiSelect: true, Title: "Which?", Options: options("A", "a", "B", "b")}),
		askEntry("t1s7", 8, permission("r1", "rm -rf build")),
	}}); err != nil {
		t.Fatal(err)
	}
	snap, err := e.client.GetSnapshot(ctx, connect.NewRequest(&semperv1.GetSnapshotRequest{}))
	if err != nil {
		t.Fatal(err)
	}
	ids := map[string]string{}
	for _, in := range snap.Msg.Interrupts {
		ids[in.GetAsk().GetEntryId()] = in.Id
	}
	for _, r := range snap.Msg.OpenRuns {
		ids["run"] = r.Id
	}
	return e, ids
}

func askByEntry(t *testing.T, e *env) map[string]*semperv1.Ask {
	t.Helper()
	snap, err := e.client.GetSnapshot(context.Background(), connect.NewRequest(&semperv1.GetSnapshotRequest{}))
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]*semperv1.Ask{}
	for _, in := range snap.Msg.Interrupts {
		out[in.GetAsk().GetEntryId()] = in.GetAsk()
	}
	return out
}

func TestEveryAskSaysWhatSemperCanDoForIt(t *testing.T) {
	e, _ := verbEnv(t, allCaps, nil)
	asks := askByEntry(t, e)
	tests := []struct {
		entry, actions, why string
	}{
		// Every ask also takes words (DECISIONS 167): with its no where it has
		// one (CHANGE), else as a reply beside it (REPLY).
		{"t1s2", "[ASK_ACTION_SEND_DRAFT ASK_ACTION_DISCARD ASK_ACTION_CHANGE ASK_ACTION_HAND_OFF]", ""},
		{"t1s3", "[ASK_ACTION_REPLY ASK_ACTION_HAND_OFF]", "Answer it in testbot"},
		{"t1s4", "[ASK_ACTION_APPROVE ASK_ACTION_SKIP ASK_ACTION_CHANGE ASK_ACTION_HAND_OFF]", ""},
		{"t1s5", "[ASK_ACTION_REPLY ASK_ACTION_HAND_OFF]", "Answer it in testbot"},
		{"t1s6", "[ASK_ACTION_CHOOSE ASK_ACTION_SKIP ASK_ACTION_CHANGE ASK_ACTION_HAND_OFF]", ""}, // several picks (DECISIONS 097)
		{"t1s7", "[ASK_ACTION_APPROVE ASK_ACTION_DENY ASK_ACTION_CHANGE ASK_ACTION_HAND_OFF]", ""},
	}
	for _, tt := range tests {
		a := asks[tt.entry]
		if a == nil {
			t.Errorf("%s: no ask", tt.entry)
			continue
		}
		if fmt.Sprint(a.Actions) != tt.actions || (tt.why == "") != (a.WhyNot == "") || !strings.Contains(a.WhyNot, tt.why) {
			t.Errorf("%s: actions %v why %q, want %s and %q", tt.entry, a.Actions, a.WhyNot, tt.actions, tt.why)
		}
		if strings.Contains(a.WhyNot, "this account") || strings.Contains(a.WhyNot, "comes next") {
			t.Errorf("%s: an old line: %q", tt.entry, a.WhyNot)
		}
	}
	d := asks["t1s2"].GetDraft()
	if d == nil || d.Platform != "email" || d.From != "me@example.com" || fmt.Sprint(d.To) != "[customer@example.com]" ||
		fmt.Sprint(d.Cc) != "[team@example.com]" || d.Subject != "About the outage" || d.Body != "Hi,\nSorry about yesterday." {
		t.Errorf("draft = %v", d)
	}
	// The signature is shown as text, never its HTML.
	if d.Signature != "Best,\nMe" || d.InReplyTo != "Outage from Customer <customer@example.com>" ||
		fmt.Sprint(d.FromChoices) != "[me@example.com support@example.com]" {
		t.Errorf("draft = %v", d)
	}
}

func TestAnAskTheProviderCannotTakeSaysWhereToAnswer(t *testing.T) {
	e, _ := verbEnv(t, liveCaps, nil)
	asks := askByEntry(t, e)
	for _, entry := range []string{"t1s2", "t1s4", "t1s7"} {
		a := asks[entry]
		if fmt.Sprint(a.Actions) != "[ASK_ACTION_REPLY ASK_ACTION_HAND_OFF]" || !strings.Contains(a.WhyNot, "Answer it in testbot") {
			t.Errorf("%s: %v %q, want Reply, a hand-off and where to answer it", entry, a.Actions, a.WhyNot)
		}
	}
}

// TestAskForChanges: where the provider can say no with your words (Claude's
// deny_message), an ask offers Change instead
// of Reply. It needs the words, takes nothing else, and is queued as one
// answer that carries them. An ask with no no to go with the words (a draft
// Semper cannot show whole) takes a Reply, never a Change (DECISIONS 167).
func TestAskForChanges(t *testing.T) {
	caps := func(provider.ID) provider.Capabilities {
		return provider.Capabilities{Asks: map[string][]string{"permission": {provider.AnswerApprove, provider.AnswerDeny, provider.AnswerChange}}}
	}
	e, ids := verbEnv(t, caps, nil)
	ctx := context.Background()
	asks := askByEntry(t, e)
	if got := fmt.Sprint(asks["t1s7"].Actions); got != "[ASK_ACTION_APPROVE ASK_ACTION_DENY ASK_ACTION_CHANGE]" {
		t.Fatalf("actions = %s", got)
	}
	change := func(id, text string, values ...string) error {
		_, err := e.client.AnswerAsk(ctx, connect.NewRequest(&semperv1.AnswerAskRequest{InterruptId: id, Action: semperv1.AskAction_ASK_ACTION_CHANGE,
			Text: text, Values: values, ClientRequestId: "c-" + text[:min(len(text), 8)]}))
		return err
	}
	for _, bad := range []struct {
		text   string
		values []string
	}{{"", nil}, {"   ", nil}, {strings.Repeat("x", 4001), nil}, {"Use a dry run", []string{"once"}}} {
		if err := change(ids["t1s7"], bad.text, bad.values...); connect.CodeOf(err) != connect.CodeInvalidArgument {
			t.Errorf("change %q %v = %v, want invalid argument", bad.text[:min(len(bad.text), 20)], bad.values, err)
		}
	}
	if err := change(ids["t1s7"], "  Build into a temp folder first, then swap.  "); err != nil {
		t.Fatal(err)
	}
	var body string
	if err := e.db.Reader().QueryRow(`SELECT body FROM outbox WHERE client_request_id = 'c-  Build '`).Scan(&body); err != nil {
		t.Fatal(err)
	}
	var b engine.AnswerBody
	_ = json.Unmarshal([]byte(body), &b)
	if b.Action != provider.AnswerChange || b.Text != "Build into a temp folder first, then swap." || b.AskKind != "permission" {
		t.Errorf("queued = %+v", b)
	}

	g, gids := verbEnv(t, allCaps, nil)
	_, err := g.client.AnswerAsk(ctx, connect.NewRequest(&semperv1.AnswerAskRequest{InterruptId: gids["t1s3"], Action: semperv1.AskAction_ASK_ACTION_CHANGE, Text: "No"}))
	if err == nil {
		t.Error("Change on a draft Semper cannot show whole went through, want refused: it takes a reply")
	}
}

func TestSendADraftExactlyAsShown(t *testing.T) {
	e, ids := verbEnv(t, allCaps, nil)
	ctx := context.Background()
	asks := askByEntry(t, e)
	send := &semperv1.AnswerAskRequest{InterruptId: ids["t1s2"], Action: semperv1.AskAction_ASK_ACTION_SEND_DRAFT, ClientRequestId: "d1"}
	if _, err := e.client.AnswerAsk(ctx, connect.NewRequest(send)); connect.CodeOf(err) != connect.CodeInvalidArgument {
		t.Errorf("without the version seen: %v, want invalid argument", err)
	}
	send.EntryHash = asks["t1s2"].EntryHash
	if _, err := e.client.AnswerAsk(ctx, connect.NewRequest(send)); err != nil {
		t.Fatal(err)
	}
	var body string
	if err := e.db.Reader().QueryRow(`SELECT body FROM outbox WHERE client_request_id = 'd1'`).Scan(&body); err != nil {
		t.Fatal(err)
	}
	var b engine.AnswerBody
	_ = json.Unmarshal([]byte(body), &b)
	var sent map[string]any
	_ = json.Unmarshal(b.Draft, &sent)
	if b.Action != "send_draft" || b.Platform != "email" || sent["body"] != "Hi,\r\nSorry about yesterday." || sent["subject"] != "About the outage" {
		t.Errorf("queued = %+v draft %v", b, sent)
	}
	if b.ShownSignature == nil || *b.ShownSignature != draftSignature {
		t.Errorf("shown signature = %v, want the HTML Semper showed as text", b.ShownSignature)
	}
	bad := &semperv1.AnswerAskRequest{InterruptId: ids["t1s3"], Action: semperv1.AskAction_ASK_ACTION_SEND_DRAFT, EntryHash: asks["t1s3"].EntryHash}
	if _, err := e.client.AnswerAsk(ctx, connect.NewRequest(bad)); connect.CodeOf(err) != connect.CodeFailedPrecondition {
		t.Errorf("a draft Semper cannot show whole: %v", err)
	}
	if _, err := e.client.AnswerAsk(ctx, connect.NewRequest(&semperv1.AnswerAskRequest{InterruptId: ids["t1s4"], Action: semperv1.AskAction_ASK_ACTION_APPROVE, ClientRequestId: "g1"})); err != nil {
		t.Fatal(err)
	}
	if err := e.db.Reader().QueryRow(`SELECT body FROM outbox WHERE client_request_id = 'g1'`).Scan(&body); err != nil {
		t.Fatal(err)
	}
	_ = json.Unmarshal([]byte(body), &b)
	if b.AskKind != "connect" || b.Action != "approve" || b.RequestID != "grant-9" {
		t.Errorf("connect answer = %+v", b)
	}
}

// An email draft you edited is sent as it stands on screen, in one call, with
// the signature shown.
func TestSendAnEditedDraft(t *testing.T) {
	e, ids := verbEnv(t, allCaps, nil)
	ctx := context.Background()
	asks := askByEntry(t, e)
	edit := func(f func(d *semperv1.DraftEdit)) *semperv1.AnswerAskRequest {
		d := &semperv1.DraftEdit{From: "support@example.com", To: []string{" dana@example.com ", "lee@example.com"}, Cc: nil,
			Subject: "About yesterday", Body: "Hi Dana,\nSorry about yesterday."}
		if f != nil {
			f(d)
		}
		return &semperv1.AnswerAskRequest{InterruptId: ids["t1s2"], Action: semperv1.AskAction_ASK_ACTION_SEND_DRAFT,
			EntryHash: asks["t1s2"].EntryHash, Draft: d}
	}

	bad := []struct {
		name string
		f    func(d *semperv1.DraftEdit)
		want string
	}{
		{"no one to send to", func(d *semperv1.DraftEdit) { d.To = []string{" ", ""} }, "Add at least one address in To."},
		{"a bad address in To", func(d *semperv1.DraftEdit) { d.To = []string{"dana@"} }, `"dana@" is not an email address.`},
		{"a name with the address", func(d *semperv1.DraftEdit) { d.To = []string{"Dana <dana@example.com>"} }, "is not an email address."},
		{"a bad address in Cc", func(d *semperv1.DraftEdit) { d.Cc = []string{"lee at example.com"} }, `"lee at example.com" is not an email address.`},
		{"a From the provider did not verify", func(d *semperv1.DraftEdit) { d.From = "ceo@example.com" }, "Send from an address testbot verified"},
		{"an empty message", func(d *semperv1.DraftEdit) { d.Body = " \n " }, "Write something in the message."},
		{"a subject on two lines", func(d *semperv1.DraftEdit) { d.Subject = "One\nTwo" }, "Keep the subject on one line."},
		{"a message too long", func(d *semperv1.DraftEdit) { d.Body = strings.Repeat("x", 20_001) }, "longer than 20000 characters"},
		{"too many addresses", func(d *semperv1.DraftEdit) {
			d.To = nil
			for i := range 101 {
				d.To = append(d.To, fmt.Sprintf("p%d@example.com", i))
			}
		}, "at most 100 addresses"},
	}
	for _, tt := range bad {
		_, err := e.client.AnswerAsk(ctx, connect.NewRequest(edit(tt.f)))
		if connect.CodeOf(err) != connect.CodeInvalidArgument || !strings.Contains(err.Error(), tt.want) {
			t.Errorf("%s: %v, want invalid argument with %q", tt.name, err, tt.want)
		}
	}
	// Edits go only with Send, and only on an email draft.
	discard := edit(nil)
	discard.Action = semperv1.AskAction_ASK_ACTION_DISCARD
	if _, err := e.client.AnswerAsk(ctx, connect.NewRequest(discard)); connect.CodeOf(err) != connect.CodeInvalidArgument {
		t.Errorf("an edit with Discard: %v", err)
	}
	var n int
	_ = e.db.Reader().QueryRow(`SELECT count(*) FROM outbox`).Scan(&n)
	if n != 0 {
		t.Fatalf("a refused edit queued %d rows", n)
	}

	req := edit(nil)
	req.ClientRequestId = "e1"
	if _, err := e.client.AnswerAsk(ctx, connect.NewRequest(req)); err != nil {
		t.Fatal(err)
	}
	var body string
	if err := e.db.Reader().QueryRow(`SELECT body FROM outbox WHERE client_request_id = 'e1'`).Scan(&body); err != nil {
		t.Fatal(err)
	}
	var b engine.AnswerBody
	_ = json.Unmarshal([]byte(body), &b)
	var sent map[string]any
	_ = json.Unmarshal(b.Draft, &sent)
	want := map[string]any{"from": "support@example.com", "to": []any{"dana@example.com", "lee@example.com"}, "cc": []any{},
		"subject": "About yesterday", "body": "Hi Dana,\nSorry about yesterday."}
	if fmt.Sprint(sent) != fmt.Sprint(want) || b.Platform != "email" {
		t.Errorf("queued draft = %v, want %v", sent, want)
	}
	if b.ShownSignature == nil || *b.ShownSignature != draftSignature {
		t.Errorf("shown signature = %v", b.ShownSignature)
	}
	if strings.Contains(body, "bcc") {
		t.Errorf("a bcc went with the draft: %s", body)
	}
}

func TestDraftEditsAreForEmailOnly(t *testing.T) {
	e, ids := verbEnv(t, allCaps, nil)
	ctx := context.Background()
	asks := askByEntry(t, e)
	// A connect request takes no draft.
	req := &semperv1.AnswerAskRequest{InterruptId: ids["t1s4"], Action: semperv1.AskAction_ASK_ACTION_APPROVE, EntryHash: asks["t1s4"].EntryHash,
		Draft: &semperv1.DraftEdit{To: []string{"a@example.com"}, Body: "x"}}
	if _, err := e.client.AnswerAsk(ctx, connect.NewRequest(req)); connect.CodeOf(err) != connect.CodeInvalidArgument {
		t.Errorf("a draft on a connect request: %v", err)
	}
}

func TestStopRun(t *testing.T) {
	e, ids := verbEnv(t, allCaps, nil)
	ctx := context.Background()
	req := &semperv1.StopRunRequest{BotKey: "testbot:bot-a", RunId: ids["run"], ClientRequestId: "s1"}
	res, err := e.client.StopRun(ctx, connect.NewRequest(req))
	if err != nil {
		t.Fatal(err)
	}
	if st := res.Msg.Status; st.Verb != semperv1.Verb_VERB_STOP || st.State != semperv1.ActionState_ACTION_STATE_QUEUED || st.RunId != ids["run"] {
		t.Errorf("status = %v", st)
	}
	if _, err := e.client.StopRun(ctx, connect.NewRequest(req)); err != nil {
		t.Errorf("the same request again: %v", err)
	}
	if n := count(t, e, `SELECT COUNT(*) FROM outbox WHERE kind = 'action'`); n != 1 {
		t.Errorf("outbox rows = %d, want 1", n)
	}
	for _, tt := range []struct {
		name string
		req  *semperv1.StopRunRequest
		code connect.Code
	}{
		{"a group", &semperv1.StopRunRequest{BotKey: "testbot:grp"}, connect.CodeFailedPrecondition},
		{"nobody", &semperv1.StopRunRequest{BotKey: "testbot:nope"}, connect.CodeNotFound},
		{"another agent's run", &semperv1.StopRunRequest{BotKey: "testbot:bot-a", RunId: "run_other"}, connect.CodeInvalidArgument},
	} {
		_, err := e.client.StopRun(ctx, connect.NewRequest(tt.req))
		if connect.CodeOf(err) != tt.code {
			t.Errorf("%s: %v, want %v", tt.name, err, tt.code)
		}
		// A provider's group chat is named as one, not as Semper's saved groups (DECISIONS 146).
		if tt.name == "a group" && err != nil && err.(*connect.Error).Message() != "This is a group chat. Pick one of its agents." {
			t.Errorf("a group: %q", err.(*connect.Error).Message())
		}
	}
	live, _ := verbEnv(t, liveCaps, nil)
	if _, err := live.client.StopRun(ctx, connect.NewRequest(&semperv1.StopRunRequest{BotKey: "testbot:bot-a"})); connect.CodeOf(err) != connect.CodeFailedPrecondition {
		t.Errorf("a provider without Stop: %v", err)
	}
	blocked, _ := verbEnv(t, allCaps, func(provider.ID, string) error { return errors.New("off in this build") })
	if _, err := blocked.client.StopRun(ctx, connect.NewRequest(&semperv1.StopRunRequest{BotKey: "testbot:bot-a"})); connect.CodeOf(err) != connect.CodePermissionDenied {
		t.Errorf("the guardrail: %v", err)
	}
}

// A rating is kept in Semper and goes to no provider, whatever it can do.
func TestARatingStaysInSemper(t *testing.T) {
	ctx := context.Background()
	for _, setup := range []struct {
		caps    func(provider.ID) provider.Capabilities
		allowed func(provider.ID, string) error
	}{{allCaps, nil}, {liveCaps, nil}, {allCaps, func(provider.ID, string) error { return errors.New("off") }}} {
		e, ids := verbEnv(t, setup.caps, setup.allowed)
		rate := &semperv1.RateRunRequest{RunId: ids["run"], Rating: semperv1.RunRating_RUN_RATING_NOT_GOOD, ClientRequestId: "v1"}
		res, err := e.client.RateRun(ctx, connect.NewRequest(rate))
		if err != nil {
			t.Fatal(err)
		}
		if res.Msg.Run.Rating != semperv1.RunRating_RUN_RATING_NOT_GOOD || res.Msg.Status != nil {
			t.Errorf("response = %v, want the rating and no send", res.Msg)
		}
		if n := count(t, e, `SELECT COUNT(*) FROM outbox`); n != 0 {
			t.Errorf("outbox rows = %d, want none", n)
		}
		// The same rating again records nothing.
		inputs := count(t, e, `SELECT COUNT(*) FROM inputs`)
		if _, err := e.client.RateRun(ctx, connect.NewRequest(&semperv1.RateRunRequest{RunId: ids["run"], Rating: semperv1.RunRating_RUN_RATING_NOT_GOOD})); err != nil {
			t.Fatal(err)
		}
		if n := count(t, e, `SELECT COUNT(*) FROM inputs`); n != inputs {
			t.Errorf("inputs = %d, want %d: it is already so", n, inputs)
		}
		if _, err := e.client.RateRun(ctx, connect.NewRequest(&semperv1.RateRunRequest{RunId: ids["run"]})); connect.CodeOf(err) != connect.CodeInvalidArgument {
			t.Errorf("no rating: %v", err)
		}
	}
}

// Routines reach the app on the roster in the shared shape, and
// Run now, Pause and Resume go through ActOnRoutine as routine verbs
// (DECISIONS 089). The adapter decides the actions; the API keeps only what
// would go through now.
func TestRoutinesOnTheRoster(t *testing.T) {
	next, last := time.Date(2026, 11, 16, 8, 0, 0, 0, time.UTC), time.Date(2026, 11, 15, 8, 0, 0, 0, time.UTC)
	routines := []provider.Routine{
		{ID: "auto-1", Name: "Morning sweep", ScheduleNote: "Every day at 08:00", State: provider.RoutineActive, NextRunAt: &next, LastRunAt: &last,
			Actions: []string{provider.RoutineRunNow, provider.RoutinePause}},
		{ID: "auto-2", Name: "Old digest", State: provider.RoutinePaused, Actions: []string{provider.RoutineResume}},
		{ID: "auto-3", Name: "Unknown state", State: provider.RoutineUnknown, Actions: []string{provider.RoutineRunNow}},
	}
	env := func(caps func(provider.ID) provider.Capabilities, allowed func(provider.ID, string) error) *env {
		var e *env
		e = newEnv(t, time.Date(2026, 11, 15, 9, 0, 0, 0, time.UTC), func(o *ServiceOptions) {
			o.Act = SenderFunc(func(ctx context.Context, p provider.ID, botID string, c engine.CommandInput) (engine.OutboxRow, error) {
				return e.w.RecordAction(ctx, p, botID, c)
			})
			o.Capabilities, o.SendAllowed = caps, allowed
		})
		if err := e.w.RecordRoster(context.Background(), "testbot", []provider.Bot{{ID: "bot-a", Name: "Inbox", Routines: routines, Raw: json.RawMessage(`{}`)}}); err != nil {
			t.Fatal(err)
		}
		return e
	}
	e := env(allCaps, nil)
	ctx := context.Background()
	rs := botByKey(t, e, "testbot:bot-a").Routines
	if len(rs) != 3 || rs[0].Name != "Morning sweep" || rs[0].ScheduleNote != "Every day at 08:00" || rs[0].Schedule != "" ||
		rs[0].State != semperv1.RoutineState_ROUTINE_STATE_ACTIVE || !rs[0].NextRunAt.AsTime().Equal(next) || !rs[0].LastRunAt.AsTime().Equal(last) {
		t.Fatalf("routines = %v", rs)
	}
	if fmt.Sprint(rs[0].Actions, rs[1].Actions, rs[2].Actions) != "[ROUTINE_ACTION_RUN_NOW ROUTINE_ACTION_PAUSE] [ROUTINE_ACTION_RESUME] [ROUTINE_ACTION_RUN_NOW]" {
		t.Errorf("actions = %v %v %v", rs[0].Actions, rs[1].Actions, rs[2].Actions)
	}
	if rs[1].State != semperv1.RoutineState_ROUTINE_STATE_PAUSED || rs[2].State != semperv1.RoutineState_ROUTINE_STATE_UNKNOWN {
		t.Errorf("states = %v %v", rs[1].State, rs[2].State)
	}

	run, err := e.client.ActOnRoutine(ctx, connect.NewRequest(&semperv1.ActOnRoutineRequest{BotKey: "testbot:bot-a", RoutineId: "auto-1",
		Action: semperv1.RoutineAction_ROUTINE_ACTION_RUN_NOW, ClientRequestId: "r1"}))
	if err != nil || run.Msg.Status.Verb != semperv1.Verb_VERB_ROUTINE || run.Msg.Status.RoutineId != "auto-1" ||
		run.Msg.Status.RoutineAction != semperv1.RoutineAction_ROUTINE_ACTION_RUN_NOW {
		t.Fatalf("run now: %v %v", run, err)
	}
	pause, err := e.client.ActOnRoutine(ctx, connect.NewRequest(&semperv1.ActOnRoutineRequest{BotKey: "testbot:bot-a", RoutineId: "auto-1",
		Action: semperv1.RoutineAction_ROUTINE_ACTION_PAUSE, ClientRequestId: "r2"}))
	if err != nil || pause.Msg.Status.RoutineAction != semperv1.RoutineAction_ROUTINE_ACTION_PAUSE {
		t.Fatalf("pause: %v %v", pause, err)
	}
	var body, payload string
	e.db.Reader().QueryRow(`SELECT o.body, i.payload FROM outbox o JOIN inputs i ON i.seq = o.command_input_seq WHERE o.client_request_id = 'r2'`).Scan(&body, &payload)
	var b engine.ActionBody
	_ = json.Unmarshal([]byte(body), &b)
	if b != (engine.ActionBody{Verb: engine.CommandRoutine, RoutineID: "auto-1", Action: provider.RoutinePause}) {
		t.Errorf("pause body = %+v", b)
	}
	if !strings.Contains(payload, `"routine_name":"Morning sweep"`) {
		t.Errorf("the input does not record the routine's name as shown: %s", payload)
	}
	if _, err := e.client.ActOnRoutine(ctx, connect.NewRequest(&semperv1.ActOnRoutineRequest{BotKey: "testbot:bot-a", RoutineId: "auto-2",
		Action: semperv1.RoutineAction_ROUTINE_ACTION_RUN_NOW})); connect.CodeOf(err) != connect.CodeFailedPrecondition {
		t.Errorf("run now on a paused routine: %v", err)
	}
	if n := count(t, e, `SELECT count(*) FROM outbox WHERE kind = 'action'`); n != 2 {
		t.Errorf("outbox actions = %d, want 2", n)
	}

	live := env(liveCaps, nil)
	for _, r := range botByKey(t, live, "testbot:bot-a").Routines {
		if len(r.Actions) != 0 || !strings.Contains(r.CannotStart, "not reading testbot") {
			t.Errorf("writes off: %v, want no actions and why", r)
		}
	}
	if _, err := live.client.ActOnRoutine(ctx, connect.NewRequest(&semperv1.ActOnRoutineRequest{BotKey: "testbot:bot-a", RoutineId: "auto-1",
		Action: semperv1.RoutineAction_ROUTINE_ACTION_RUN_NOW})); connect.CodeOf(err) != connect.CodeFailedPrecondition {
		t.Errorf("acting with writes off: %v", err)
	}
	guarded := env(allCaps, func(provider.ID, string) error {
		return errors.New("this dev build sends only to the agents you allow")
	})
	for _, r := range botByKey(t, guarded, "testbot:bot-a").Routines {
		if len(r.Actions) != 0 || r.CannotStart != "This dev build sends only to the agents you allow." {
			t.Errorf("guarded: %v, want no actions and the guardrail's words", r)
		}
	}
}

// The person adds the skill in the agent's own app: Semper only shows it.
func TestReceiptSkill(t *testing.T) {
	e, _ := verbEnv(t, allCaps, nil)
	pre, err := e.client.PreviewReceiptSkill(context.Background(), connect.NewRequest(&semperv1.PreviewReceiptSkillRequest{}))
	if err != nil {
		t.Fatal(err)
	}
	if pre.Msg.Markdown != receipt.Skill() || pre.Msg.ContentSha256 != receipt.SkillSHA256() || !strings.Contains(pre.Msg.InstructionLine, "Run receipt skill") {
		t.Errorf("preview = %v", pre.Msg)
	}
}

func TestProviderStatusListsTheVerbsAndBotsSayRunning(t *testing.T) {
	e, _ := verbEnv(t, allCaps, nil)
	snap, err := e.client.GetSnapshot(context.Background(), connect.NewRequest(&semperv1.GetSnapshotRequest{}))
	if err != nil {
		t.Fatal(err)
	}
	if got := fmt.Sprint(snap.Msg.Providers[0].Verbs); got != "[VERB_STOP]" {
		t.Errorf("verbs = %s", got)
	}
	for _, b := range snap.Msg.Bots {
		if b.BotKey == "testbot:bot-a" && !b.Running {
			t.Error("Helper is running")
		}
	}
	live, _ := verbEnv(t, liveCaps, nil)
	snap, _ = live.client.GetSnapshot(context.Background(), connect.NewRequest(&semperv1.GetSnapshotRequest{}))
	if len(snap.Msg.Providers[0].Verbs) != 0 {
		t.Errorf("live verbs = %v, want none", snap.Msg.Providers[0].Verbs)
	}
}
