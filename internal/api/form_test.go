package api

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/encoding/protojson"

	semperv1 "github.com/dalton-hq/semper/gen/semper/v1"
	"github.com/dalton-hq/semper/internal/engine"
	"github.com/dalton-hq/semper/internal/fact"
	"github.com/dalton-hq/semper/internal/provider"
	"github.com/dalton-hq/semper/internal/secrets"
)

// Sign-ins and secrets answered in Semper: the form is
// shown, and what the person types goes to the hand-off for the one call,
// never into an input, the outbox, an answer or an event.

const (
	typedPassword = "correct-horse-battery"
	typedEmail    = "typed-user@example.com" // not the form's default, so it can only come from typing
)

func signInAsk() fact.Ask {
	return fact.Ask{Kind: fact.AskSignIn, Open: true, Resolvable: true, RequestID: "f1", Title: "Sign in to Example", Form: &fact.Form{
		Title: "Sign in to Example", Instruction: "Use the team account.", SaveAvailable: true, Site: "app.example.com", Fields: []fact.FormField{
			{ID: "email", Label: "Email", Type: "text", Required: true, Default: "owner@example.com"},
			{ID: "pass", Label: "Password", Type: "password", Required: true, Secret: true}}}}
}

func secretAsk() fact.Ask {
	return fact.Ask{Kind: fact.AskSecret, Open: true, Resolvable: true, Title: "OpenAI key", Form: &fact.Form{Title: "OpenAI key",
		Instruction: "For the nightly report.", Target: "The environment variable OPENAI_API_KEY on the agent's computer",
		Fields: []fact.FormField{{ID: fact.SecretFieldID, Label: "OpenAI key", Type: "password", Required: true, Secret: true}}}}
}

func cardAsk() fact.Ask {
	return fact.Ask{Kind: fact.AskSignIn, Open: true, Why: fact.WhyPaymentCard, Title: "Pay for the order", Form: &fact.Form{Title: "Pay for the order",
		Fields: []fact.FormField{{ID: "cc_number", Label: "Card number", Type: "text"}}}}
}

// formEnv has one agent with an open sign-in (t2s1), a secret request
// (t2s2) and a payment card form, which Semper never answers (t2s3). live:
// the adapter can send sign-ins and secrets, and skip a sign-in (their
// switches are on).
func formEnv(t *testing.T, live bool, typed *secrets.Handoff) (*env, map[string]*semperv1.Interrupt) {
	t.Helper()
	var e *env
	e = newEnv(t, time.Date(2026, 11, 15, 9, 0, 0, 0, time.UTC), func(o *ServiceOptions) {
		o.Answer = SenderFunc(func(ctx context.Context, p provider.ID, botID string, c engine.CommandInput) (engine.OutboxRow, error) {
			return e.w.RecordAnswer(ctx, p, botID, c)
		})
		o.Capabilities = func(provider.ID) provider.Capabilities {
			c := provider.Capabilities{DeepLinks: true, AskReplies: true}
			if live {
				c.Asks = map[string][]string{"sign_in": {provider.AnswerSignIn, provider.AnswerSkip}, "secret": {provider.AnswerGiveSecret}}
			}
			return c
		}
		o.Typed = typed
	})
	*e.clock = time.Date(2026, 11, 15, 8, 0, 0, 0, time.UTC)
	ctx := context.Background()
	if err := e.w.RecordRoster(ctx, "testbot", []provider.Bot{{ID: "bot-a", Name: "Helper", Raw: json.RawMessage(`{"id":"bot-a","name":"Helper"}`)}}); err != nil {
		t.Fatal(err)
	}
	if err := e.w.RecordPage(ctx, "testbot", "bot-a", provider.Page{Entries: []provider.RawEntry{
		askEntry("t2s1", 1, signInAsk()),
		askEntry("t2s2", 2, secretAsk()),
		askEntry("t2s3", 3, cardAsk()),
	}}); err != nil {
		t.Fatal(err)
	}
	snap, err := e.client.GetSnapshot(ctx, connect.NewRequest(&semperv1.GetSnapshotRequest{}))
	if err != nil {
		t.Fatal(err)
	}
	byEntry := map[string]*semperv1.Interrupt{}
	for _, in := range snap.Msg.Interrupts {
		byEntry[in.GetAsk().GetEntryId()] = in
	}
	if len(byEntry) != 3 {
		t.Fatalf("asks = %v", byEntry)
	}
	return e, byEntry
}

func TestFormsShowTheirFieldsAndWhatSemperCanDo(t *testing.T) {
	_, asks := formEnv(t, true, secrets.NewHandoff(time.Now))
	signIn := asks["t2s1"].Ask
	// Sign in, say no, answer in words, or open its app.
	if fmt.Sprint(signIn.Actions) != "[ASK_ACTION_SIGN_IN ASK_ACTION_SKIP ASK_ACTION_REPLY ASK_ACTION_HAND_OFF]" || signIn.WhyNot != "" {
		t.Errorf("sign-in actions = %v, why not %q", signIn.Actions, signIn.WhyNot)
	}
	f := signIn.Form
	if f == nil || f.Title != "Sign in to Example" || f.Instruction != "Use the team account." || !f.SaveAvailable || f.Site != "app.example.com" || len(f.Fields) != 2 {
		t.Fatalf("form = %v", f)
	}
	if e := f.Fields[0]; e.Id != "email" || e.Label != "Email" || e.Type != "text" || !e.Required || e.Secret || e.DefaultValue != "owner@example.com" {
		t.Errorf("email field = %v", e)
	}
	if p := f.Fields[1]; p.Id != "pass" || p.Type != "password" || !p.Secret || p.DefaultValue != "" {
		t.Errorf("password field = %v", p)
	}

	secret := asks["t2s2"].Ask
	// No call turns a secret down: say no in words.
	if fmt.Sprint(secret.Actions) != "[ASK_ACTION_GIVE_SECRET ASK_ACTION_REPLY ASK_ACTION_HAND_OFF]" || secret.Form.GetTarget() != "The environment variable OPENAI_API_KEY on the agent's computer" ||
		len(secret.Form.GetFields()) != 1 || !secret.Form.Fields[0].Secret || secret.Form.SaveAvailable {
		t.Errorf("secret = %v", secret)
	}

	// A payment card form is neither filled in nor turned down (DECISIONS 045).
	other := asks["t2s3"].Ask
	if fmt.Sprint(other.Actions) != "[ASK_ACTION_REPLY ASK_ACTION_HAND_OFF]" || !strings.Contains(other.WhyNot, "payment card") {
		t.Errorf("a payment card form = %v, why not %q", other.Actions, other.WhyNot)
	}

	// A provider that takes neither: the card says where to answer it, not
	// that Semper never handles passwords.
	_, off := formEnv(t, false, secrets.NewHandoff(time.Now))
	for _, id := range []string{"t2s1", "t2s2"} {
		a := off[id].Ask
		if fmt.Sprint(a.Actions) != "[ASK_ACTION_REPLY ASK_ACTION_HAND_OFF]" || !strings.Contains(a.WhyNot, "Answer it in testbot") || strings.Contains(a.WhyNot, "never") || a.Form == nil {
			t.Errorf("%s off: actions %v, why not %q, form %v", id, a.Actions, a.WhyNot, a.Form)
		}
	}
	// Without the hand-off the daemon cannot carry the values: nothing is offered.
	_, none := formEnv(t, true, nil)
	if a := none["t2s1"].Ask; fmt.Sprint(a.Actions) != "[ASK_ACTION_SKIP ASK_ACTION_REPLY ASK_ACTION_HAND_OFF]" {
		t.Errorf("without a hand-off: %v", a.Actions)
	}
}

// TestSecurityASignInGoesOnlyToTheHandoff: the values reach the hand-off
// under the outbox row's nonce, and nothing that is stored, answered or
// published holds one.
func TestSecurityASignInGoesOnlyToTheHandoff(t *testing.T) {
	h := secrets.NewHandoff(time.Now)
	e, asks := formEnv(t, true, h)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	w := watch(t, e, ctx, uint64(e.hub.Head()))
	in := asks["t2s1"]
	req := &semperv1.AnswerAskRequest{InterruptId: in.Id, EntryHash: in.Ask.EntryHash, Action: semperv1.AskAction_ASK_ACTION_SIGN_IN,
		ClientRequestId: "req-1", SaveInProvider: true,
		FormValues: []*semperv1.AskFormValue{{FieldId: "email", Value: typedEmail}, {FieldId: "pass", Value: typedPassword}}}
	res, err := e.client.AnswerAsk(ctx, connect.NewRequest(req))
	if err != nil {
		t.Fatal(err)
	}
	if res.Msg.Status.GetState() != semperv1.ActionState_ACTION_STATE_QUEUED || res.Msg.Status.GetAction() != semperv1.AskAction_ASK_ACTION_SIGN_IN {
		t.Errorf("status = %v", res.Msg.Status)
	}
	var nonce, body string
	e.db.Reader().QueryRow(`SELECT nonce, body FROM outbox`).Scan(&nonce, &body)
	got, ok := h.Take(nonce)
	if !ok || got["pass"] != typedPassword || got["email"] != typedEmail || len(got) != 2 {
		t.Errorf("hand-off under %q = %v %v", nonce, got, ok)
	}

	// The same request again returns the first result and keeps nothing new.
	again, err := e.client.AnswerAsk(ctx, connect.NewRequest(req))
	if err != nil || h.Len() != 0 {
		t.Errorf("again: %v, hand-off holds %d", err, h.Len())
	}

	var input string
	e.db.Reader().QueryRow(`SELECT payload FROM inputs WHERE kind = 'command'`).Scan(&input)
	if !strings.Contains(input, `"fields":["email","pass"]`) || !strings.Contains(input, `"save_in_provider":true`) {
		t.Errorf("command input = %s", input)
	}
	var events string
	for {
		m := w.nextEvent(t)
		events += protojson.Format(m)
		if m.GetAction() != nil {
			break
		}
	}
	for what, text := range map[string]string{
		"the command input": input, "the outbox row": body, "the answer": protojson.Format(res.Msg), "the retried answer": protojson.Format(again.Msg),
		"the events": events,
	} {
		if strings.Contains(text, typedPassword) || strings.Contains(text, typedEmail) {
			t.Errorf("%s holds a typed value: %s", what, text)
		}
	}
}

func TestGiveASecretQueuesTheOneValue(t *testing.T) {
	h := secrets.NewHandoff(time.Now)
	e, asks := formEnv(t, true, h)
	in := asks["t2s2"]
	_, err := e.client.AnswerAsk(context.Background(), connect.NewRequest(&semperv1.AnswerAskRequest{InterruptId: in.Id, EntryHash: in.Ask.EntryHash,
		Action: semperv1.AskAction_ASK_ACTION_GIVE_SECRET, FormValues: []*semperv1.AskFormValue{{FieldId: "secret", Value: " sk-test-1 "}}}))
	if err != nil {
		t.Fatal(err)
	}
	var nonce string
	e.db.Reader().QueryRow(`SELECT nonce FROM outbox`).Scan(&nonce)
	if got, ok := h.Take(nonce); !ok || got["secret"] != " sk-test-1 " {
		t.Errorf("hand-off = %v %v, want the secret as typed", got, ok)
	}
}

func TestAnswerAskRefusesBadForms(t *testing.T) {
	h := secrets.NewHandoff(time.Now)
	e, asks := formEnv(t, true, h)
	signIn, secret := asks["t2s1"], asks["t2s2"]
	vals := func(kv ...string) []*semperv1.AskFormValue {
		var out []*semperv1.AskFormValue
		for i := 0; i+1 < len(kv); i += 2 {
			out = append(out, &semperv1.AskFormValue{FieldId: kv[i], Value: kv[i+1]})
		}
		return out
	}
	sign := func(fv []*semperv1.AskFormValue) *semperv1.AnswerAskRequest {
		return &semperv1.AnswerAskRequest{InterruptId: signIn.Id, EntryHash: signIn.Ask.EntryHash, Action: semperv1.AskAction_ASK_ACTION_SIGN_IN, FormValues: fv}
	}
	give := func(fv []*semperv1.AskFormValue) *semperv1.AnswerAskRequest {
		return &semperv1.AnswerAskRequest{InterruptId: secret.Id, EntryHash: secret.Ask.EntryHash, Action: semperv1.AskAction_ASK_ACTION_GIVE_SECRET, FormValues: fv}
	}
	with := func(r *semperv1.AnswerAskRequest, f func(*semperv1.AnswerAskRequest)) *semperv1.AnswerAskRequest {
		f(r)
		return r
	}
	tests := []struct {
		name string
		req  *semperv1.AnswerAskRequest
		code connect.Code
	}{
		{"no version", with(sign(vals("email", "a@b.example", "pass", typedPassword)), func(r *semperv1.AnswerAskRequest) { r.EntryHash = "" }), connect.CodeInvalidArgument},
		{"an old version", with(sign(vals("email", "a@b.example", "pass", typedPassword)), func(r *semperv1.AnswerAskRequest) { r.EntryHash = "old" }), connect.CodeFailedPrecondition},
		{"a field the form does not have", sign(vals("email", "a@b.example", "pass", typedPassword, "token", typedPassword)), connect.CodeInvalidArgument},
		{"a field twice", sign(vals("email", "a@b.example", "pass", typedPassword, "pass", typedPassword)), connect.CodeInvalidArgument},
		{"a required field left blank", sign(vals("email", "a@b.example", "pass", "   ")), connect.CodeInvalidArgument},
		{"a required field missing", sign(vals("pass", typedPassword)), connect.CodeInvalidArgument},
		{"a value too long", sign(vals("email", "a@b.example", "pass", strings.Repeat("x", 2001))), connect.CodeInvalidArgument},
		{"values beside the form", with(sign(vals("email", "a@b.example", "pass", typedPassword)), func(r *semperv1.AnswerAskRequest) { r.Values = []string{typedPassword} }), connect.CodeInvalidArgument},
		{"text beside the form", with(sign(vals("email", "a@b.example", "pass", typedPassword)), func(r *semperv1.AnswerAskRequest) { r.Text = typedPassword }), connect.CodeInvalidArgument},
		{"a secret with two values", give(vals("secret", typedPassword, "other", "x")), connect.CodeInvalidArgument},
		{"a blank secret", give(vals("secret", " ")), connect.CodeInvalidArgument},
		{"a secret saved with the provider", with(give(vals("secret", typedPassword)), func(r *semperv1.AnswerAskRequest) { r.SaveInProvider = true }), connect.CodeInvalidArgument},
		{"sign in on a secret", with(give(vals("secret", typedPassword)), func(r *semperv1.AnswerAskRequest) { r.Action = semperv1.AskAction_ASK_ACTION_SIGN_IN }), connect.CodeInvalidArgument},
		{"form values on another action", &semperv1.AnswerAskRequest{InterruptId: signIn.Id, Action: semperv1.AskAction_ASK_ACTION_SKIP, FormValues: vals("pass", typedPassword)}, connect.CodeInvalidArgument},
		{"save on another action", &semperv1.AnswerAskRequest{InterruptId: signIn.Id, Action: semperv1.AskAction_ASK_ACTION_SKIP, SaveInProvider: true}, connect.CodeInvalidArgument},
		{"a payment card form", &semperv1.AnswerAskRequest{InterruptId: asks["t2s3"].Id, EntryHash: asks["t2s3"].Ask.EntryHash,
			Action: semperv1.AskAction_ASK_ACTION_SIGN_IN, FormValues: vals("cc_number", "4111")}, connect.CodeFailedPrecondition},
		{"skipping a payment card form", &semperv1.AnswerAskRequest{InterruptId: asks["t2s3"].Id, Action: semperv1.AskAction_ASK_ACTION_SKIP}, connect.CodeFailedPrecondition},
		{"skipping a secret, which no call can", &semperv1.AnswerAskRequest{InterruptId: secret.Id, Action: semperv1.AskAction_ASK_ACTION_SKIP}, connect.CodeInvalidArgument},
	}
	for _, tt := range tests {
		_, err := e.client.AnswerAsk(context.Background(), connect.NewRequest(tt.req))
		if connect.CodeOf(err) != tt.code {
			t.Errorf("%s: %v, want %v", tt.name, err, tt.code)
		}
		if err != nil && (strings.Contains(err.Error(), typedPassword) || strings.Contains(err.Error(), "a@b.example")) {
			t.Errorf("%s: the error repeats a typed value: %v", tt.name, err)
		}
	}
	if n := count(t, e, `SELECT COUNT(*) FROM outbox`); n != 0 || h.Len() != 0 {
		t.Errorf("after refusals: %d outbox rows, %d held, want none", n, h.Len())
	}
}

// TestSkipASignIn: no is an answer too. It carries nothing
// typed and goes out like any other answer, once.
func TestSkipASignIn(t *testing.T) {
	h := secrets.NewHandoff(time.Now)
	e, asks := formEnv(t, true, h)
	in := asks["t2s1"]
	res, err := e.client.AnswerAsk(context.Background(), connect.NewRequest(&semperv1.AnswerAskRequest{InterruptId: in.Id, EntryHash: in.Ask.EntryHash,
		Action: semperv1.AskAction_ASK_ACTION_SKIP, ClientRequestId: "skip-1"}))
	if err != nil {
		t.Fatal(err)
	}
	if res.Msg.Status.GetAction() != semperv1.AskAction_ASK_ACTION_SKIP || res.Msg.Status.GetState() != semperv1.ActionState_ACTION_STATE_QUEUED {
		t.Errorf("status = %v", res.Msg.Status)
	}
	var body string
	e.db.Reader().QueryRow(`SELECT body FROM outbox WHERE client_request_id = 'skip-1'`).Scan(&body)
	var b engine.AnswerBody
	_ = json.Unmarshal([]byte(body), &b)
	if b.AskKind != "sign_in" || b.Action != provider.AnswerSkip || len(b.Fields) != 0 || h.Len() != 0 {
		t.Errorf("outbox body = %s, hand-off holds %d", body, h.Len())
	}
}

// TestAGuardrailedSignInKeepsNothing: the dev guardrail refuses before the
// hand-off sees a value.
func TestAGuardrailedSignInKeepsNothing(t *testing.T) {
	h := secrets.NewHandoff(time.Now)
	blocked := func(provider.ID, string) error { return fmt.Errorf("answering this agent is off in this build") }
	var g *env
	g = newEnv(t, time.Date(2026, 11, 15, 9, 0, 0, 0, time.UTC), func(o *ServiceOptions) {
		o.Answer = SenderFunc(func(ctx context.Context, p provider.ID, botID string, c engine.CommandInput) (engine.OutboxRow, error) {
			return g.w.RecordAnswer(ctx, p, botID, c)
		})
		o.Capabilities = func(provider.ID) provider.Capabilities {
			return provider.Capabilities{DeepLinks: true, AskReplies: true, Asks: map[string][]string{"sign_in": {provider.AnswerSignIn}}}
		}
		o.Typed = h
		o.SendAllowed = blocked
	})
	*g.clock = time.Date(2026, 11, 15, 8, 0, 0, 0, time.UTC)
	ctx := context.Background()
	if err := g.w.RecordPage(ctx, "testbot", "bot-a", provider.Page{Entries: []provider.RawEntry{askEntry("t2s1", 1, signInAsk())}}); err != nil {
		t.Fatal(err)
	}
	snap, _ := g.client.GetSnapshot(ctx, connect.NewRequest(&semperv1.GetSnapshotRequest{}))
	in := snap.Msg.Interrupts[0]
	req := &semperv1.AnswerAskRequest{InterruptId: in.Id, EntryHash: in.Ask.EntryHash, Action: semperv1.AskAction_ASK_ACTION_SIGN_IN,
		FormValues: []*semperv1.AskFormValue{{FieldId: "email", Value: "a@b.example"}, {FieldId: "pass", Value: typedPassword}}}
	if _, err := g.client.AnswerAsk(ctx, connect.NewRequest(req)); connect.CodeOf(err) != connect.CodePermissionDenied {
		t.Errorf("guardrail: %v", err)
	}
	if h.Len() != 0 || count(t, g, `SELECT COUNT(*) FROM outbox`) != 0 {
		t.Error("a refused sign-in left something behind")
	}
}

// TestTypedValuesOfEveryFieldKind: a checkbox is "true" when ticked, a pick
// from a list is one of its options, and a required checkbox must be ticked
// . No error repeats a value.
func TestTypedValuesOfEveryFieldKind(t *testing.T) {
	form := &fact.Form{Fields: []fact.FormField{
		{ID: "code", Type: "otp", Secret: true, Required: true},
		{ID: "terms", Type: "checkbox", Label: "I agree", Required: true},
		{ID: "remember", Type: "checkbox"},
		{ID: "region", Type: "select", Options: []fact.Option{{Label: "Europe", Value: "eu"}, {Label: "US", Value: "us"}}},
	}}
	ask := fact.Ask{Kind: fact.AskSignIn, Form: form}
	req := func(kv ...string) *semperv1.AnswerAskRequest {
		m := &semperv1.AnswerAskRequest{}
		for i := 0; i+1 < len(kv); i += 2 {
			m.FormValues = append(m.FormValues, &semperv1.AskFormValue{FieldId: kv[i], Value: kv[i+1]})
		}
		return m
	}
	got, ids, err := typedValues(ask, provider.AnswerSignIn, req("code", "481516", "terms", "true", "region", "eu"))
	if err != nil || got["terms"] != "true" || got["region"] != "eu" || fmt.Sprint(ids) != "[code region terms]" {
		t.Errorf("good values = %v %v %v", got, ids, err)
	}
	for name, r := range map[string]*semperv1.AnswerAskRequest{
		"a required checkbox left unticked": req("code", "481516", "terms", ""),
		"a checkbox with some other value":  req("code", "481516", "terms", "yes-please"),
		"a pick that is not an option":      req("code", "481516", "terms", "true", "region", "mars-colony"),
	} {
		_, _, err := typedValues(ask, provider.AnswerSignIn, r)
		if connect.CodeOf(err) != connect.CodeInvalidArgument {
			t.Errorf("%s: %v, want invalid argument", name, err)
		}
		if err != nil && (strings.Contains(err.Error(), "yes-please") || strings.Contains(err.Error(), "mars-colony")) {
			t.Errorf("%s: the error repeats a value: %v", name, err)
		}
	}
	if got, _, err := typedValues(ask, provider.AnswerSignIn, req("code", "481516", "terms", "true", "remember", "false")); err != nil || got["remember"] != "" {
		t.Errorf("an unticked checkbox is left out: %v %v", got, err)
	}
}
