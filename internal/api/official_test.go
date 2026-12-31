package api

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"

	semperv1 "github.com/dalton-hq/semper/gen/semper/v1"
	"github.com/dalton-hq/semper/internal/engine"
	"github.com/dalton-hq/semper/internal/fact"
	"github.com/dalton-hq/semper/internal/provider"
	"github.com/dalton-hq/semper/internal/provider/connector"
)

// fakeOfficial is the daemon's official mode, as the API sees it.
type fakeOfficial struct {
	setup   OfficialSetup
	changes []OfficialAgentChange
	turnOns []bool
	fail    error
}

func (f *fakeOfficial) Setup(_ context.Context, check bool) (OfficialSetup, error) {
	st := f.setup
	if check {
		st.Tailscale = &OfficialTailscale{Installed: true, LoggedIn: true, DNSName: "mac.tail1.ts.net"}
		st.ConnectorURL = "https://mac.tail1.ts.net/mcp"
	}
	return st, nil
}

func (f *fakeOfficial) TurnOn(_ context.Context, newKey bool) (OfficialSetup, string, error) {
	f.turnOns = append(f.turnOns, newKey)
	f.setup.On, f.setup.HasKey = true, true
	return f.setup, "semper_mcp_shown_once", nil
}

func (f *fakeOfficial) TurnOff(context.Context) (OfficialSetup, error) {
	f.setup.On, f.setup.HasKey = false, false
	return f.setup, nil
}

func (f *fakeOfficial) SetAgent(_ context.Context, c OfficialAgentChange) (OfficialSetup, error) {
	if f.fail != nil {
		return f.setup, f.fail
	}
	f.changes = append(f.changes, c)
	return f.setup, nil
}

func TestOfficialSetupCalls(t *testing.T) {
	f := &fakeOfficial{setup: OfficialSetup{Available: true, Port: 7725, ServeCommand: "tailscale serve --bg 7725", SkillMarkdown: "# Report to Semper"}}
	e := newEnv(t, time.Date(2026, 11, 17, 9, 0, 0, 0, time.UTC), func(o *ServiceOptions) { o.Official = f })
	ctx := context.Background()

	got, err := e.client.GetOfficialSetup(ctx, connect.NewRequest(&semperv1.GetOfficialSetupRequest{}))
	if err != nil {
		t.Fatal(err)
	}
	st := got.Msg.Setup
	if st.On || st.Tailscale != nil || st.HeaderName != "Authorization" || st.HeaderPrefix != "Bearer " || st.AutoReviewRule == "" || st.Skill == "" {
		t.Errorf("setup = %+v", st)
	}
	got, _ = e.client.GetOfficialSetup(ctx, connect.NewRequest(&semperv1.GetOfficialSetupRequest{CheckTailscale: true}))
	if got.Msg.Setup.Tailscale == nil || got.Msg.Setup.ConnectorUrl != "https://mac.tail1.ts.net/mcp" {
		t.Errorf("checked = %+v", got.Msg.Setup)
	}

	on, err := e.client.SetUpOfficial(ctx, connect.NewRequest(&semperv1.SetUpOfficialRequest{}))
	if err != nil || on.Msg.Key != "semper_mcp_shown_once" || !on.Msg.Setup.On {
		t.Fatalf("turn on = %+v, %v", on, err)
	}
	if _, err := e.client.TurnOffOfficial(ctx, connect.NewRequest(&semperv1.TurnOffOfficialRequest{})); err != nil {
		t.Fatal(err)
	}
}

func TestSetOfficialAgentChecksBeforeKeeping(t *testing.T) {
	f := &fakeOfficial{setup: OfficialSetup{Available: true}}
	e := newEnv(t, time.Date(2026, 11, 17, 9, 0, 0, 0, time.UTC), func(o *ServiceOptions) { o.Official = f })
	ctx := context.Background()
	hook := "https://hooks.cursor.com/r/aut_1"
	tests := []struct {
		name string
		req  *semperv1.SetOfficialAgentRequest
		ok   bool
	}{
		{"a webhook", &semperv1.SetOfficialAgentRequest{Key: "Blog", WebhookUrl: hook, WebhookKey: "Bearer sk_123"}, true},
		{"a share link", &semperv1.SetOfficialAgentRequest{Key: "blog", ShareLink: "https://grokbot.example/b/bot_abc123"}, true},
		{"another host", &semperv1.SetOfficialAgentRequest{Key: "blog", WebhookUrl: "https://evil.example/r/aut_1", WebhookKey: "k"}, false},
		{"http", &semperv1.SetOfficialAgentRequest{Key: "blog", WebhookUrl: "http://hooks.cursor.com/r/aut_1", WebhookKey: "k"}, false},
		{"no key", &semperv1.SetOfficialAgentRequest{Key: "blog", WebhookUrl: hook}, false},
		{"a key alone", &semperv1.SetOfficialAgentRequest{Key: "blog", WebhookKey: "k"}, false},
		{"remove and paste", &semperv1.SetOfficialAgentRequest{Key: "blog", WebhookUrl: hook, WebhookKey: "k", RemoveWebhook: true}, false},
		{"a bad name", &semperv1.SetOfficialAgentRequest{Key: "blog post"}, false},
		{"a bad link", &semperv1.SetOfficialAgentRequest{Key: "blog", ShareLink: "javascript:alert(1)"}, false},
	}
	for _, tt := range tests {
		_, err := e.client.SetOfficialAgent(ctx, connect.NewRequest(tt.req))
		if (err == nil) != tt.ok {
			t.Errorf("%s: %v", tt.name, err)
		}
		if err != nil && strings.Contains(err.Error(), "sk_123") {
			t.Errorf("%s: the key is in the error", tt.name)
		}
	}
	if len(f.changes) != 2 || f.changes[0].Key != "blog" || f.changes[0].WebhookKey != "sk_123" || f.changes[0].WebhookURL != hook ||
		f.changes[1].ShareLink != "bot_abc123" {
		t.Errorf("changes = %+v", f.changes)
	}

	f.fail = errors.New("could not keep sk_secret_9 in the keychain")
	_, err := e.client.SetOfficialAgent(ctx, connect.NewRequest(&semperv1.SetOfficialAgentRequest{Key: "blog", WebhookUrl: hook, WebhookKey: "sk_secret_9"}))
	if err == nil || strings.Contains(err.Error(), "sk_secret_9") {
		t.Errorf("err = %v, want the key taken out", err)
	}
}

func TestOfficialCallsWithoutOfficialAreUnavailable(t *testing.T) {
	e := newEnv(t, time.Date(2026, 11, 17, 9, 0, 0, 0, time.UTC), nil)
	_, err := e.client.GetOfficialSetup(context.Background(), connect.NewRequest(&semperv1.GetOfficialSetupRequest{}))
	if connect.CodeOf(err) != connect.CodeUnavailable {
		t.Errorf("err = %v", err)
	}
}

func TestOfficialBotsSayTheirRouteAndMessagesSayHeld(t *testing.T) {
	b := toBot(engine.BotRow{Provider: OfficialProvider, BotID: "blog", Raw: []byte(`{"key":"blog","app_id":"bot_1","route":"pickup"}`)}, 0, -1)
	if b.AppBotId != "bot_1" || b.Route != "pickup" {
		t.Errorf("bot = %+v", b)
	}
	if b := toBot(engine.BotRow{Provider: "hermes", BotID: "x", Raw: []byte(`{"app_id":"nope","route":"webhook"}`)}, 0, -1); b.AppBotId != "" || b.Route != "" {
		t.Errorf("another agent = %+v", b)
	}
	if m := toMessage(engine.MessageRow{Provider: OfficialProvider, BotID: "blog", EntryID: "n1:sent", Role: "user", Held: true}); !m.Held || m.HandedAt != nil {
		t.Error("held lost")
	}
	// Handed over (DECISIONS 300): no longer held, with when.
	handed := time.Date(2026, 12, 15, 9, 42, 0, 0, time.UTC)
	if m := toMessage(engine.MessageRow{Provider: OfficialProvider, BotID: "blog", EntryID: "n1:sent", Role: "user", HandedAt: handed}); m.Held ||
		!m.HandedAt.AsTime().Equal(handed) {
		t.Errorf("handed over = %+v", m)
	}
	if sendState[engine.SendHeld] != semperv1.SendState_SEND_STATE_HELD {
		t.Error("held send state")
	}
}

// An official agent's ask is answered in Semper: its options or a typed
// answer. No plain reply that would leave it open, nothing to hand off to.
func TestOfficialAsksOfferChoiceAndTypedAnswerOnly(t *testing.T) {
	answer := SenderFunc(func(context.Context, provider.ID, string, engine.CommandInput) (engine.OutboxRow, error) {
		return engine.OutboxRow{}, nil
	})
	caps := func(p provider.ID) provider.Capabilities {
		// Words beside the ask reach other agents (DECISIONS 167); an official one still gets no plain reply.
		return provider.Capabilities{DeepLinks: true, AskReplies: true, Asks: map[string][]string{fact.AskChoice: {provider.AnswerChoose, provider.AnswerCustom}}}
	}
	s := NewService(ServiceOptions{Answer: answer, Capabilities: caps})
	raw, _ := json.Marshal(fact.Ask{Kind: fact.AskChoice, Open: true, Resolvable: true, AllowCustom: true, Title: "Publish?",
		Options: []fact.Option{{Label: "Publish", Value: "Publish"}}})
	got := s.askOf(OfficialProvider, raw, "ask_1", "h", false)
	want := []semperv1.AskAction{semperv1.AskAction_ASK_ACTION_CHOOSE, semperv1.AskAction_ASK_ACTION_CUSTOM}
	if !slices.Equal(got.Actions, want) {
		t.Errorf("official actions = %v, want %v", got.Actions, want)
	}
	if other := s.askOf("hermes", raw, "e1", "h", false); !slices.Contains(other.Actions, semperv1.AskAction_ASK_ACTION_REPLY) ||
		!slices.Contains(other.Actions, semperv1.AskAction_ASK_ACTION_HAND_OFF) {
		t.Errorf("another provider's ask keeps Reply and the way to its app: %v", other.Actions)
	}
	// One its own agent ended says so: nobody skipped it (DECISIONS 359).
	over := json.RawMessage(strings.Replace(string(raw), `"open":true`, `"open":false`, 1))
	if got := s.askOf(connector.OtherID, over, "ask_1", "h", false); got.Status != "taken_back" || !got.Skipped {
		t.Errorf("a question taken back = %+v", got)
	}
	if got := s.askOf("grokbot", over, "ask_1", "h", false); got.Status == "taken_back" {
		t.Errorf("a question skipped in Grok Bot = %+v", got)
	}
	noOptions, _ := json.Marshal(fact.Ask{Kind: fact.AskChoice, Open: true, Resolvable: true, AllowCustom: true, Title: "What next?"})
	if got := s.askOf(OfficialProvider, noOptions, "ask_2", "h", false); !slices.Equal(got.Actions, []semperv1.AskAction{semperv1.AskAction_ASK_ACTION_CUSTOM}) {
		t.Errorf("a question with no options = %v, want a typed answer only", got.Actions)
	}
}

// An approval its own program ended says so as well: nobody said no to it
// (DECISIONS 408). Only the person's own programs take one back.
func TestAnApprovalTakenBackSaysSo(t *testing.T) {
	s := NewService(ServiceOptions{})
	over, _ := json.Marshal(fact.Ask{Kind: fact.AskPermission, Title: "Send the invoice to Acme"})
	for p, want := range map[provider.ID]bool{connector.LocalID: true, connector.OtherID: true, OfficialProvider: false, "hermes": false} {
		if got := s.askOf(p, over, "apr_1", "h", false); (got.Status == "taken_back") != want || got.Skipped != want {
			t.Errorf("%s: status %q, skipped %v, want taken back %v", p, got.Status, got.Skipped, want)
		}
	}
}

// How urgent an agent says its approval is belongs to its Inbox item, never
// among what a yes would do: with it there, a plain yes or no would look like
// one with more to read. Another provider's approval may carry an input by
// that name, and every input shows.
func TestAnApprovalAskedForInSemperShowsOnlyWhatAYesDoes(t *testing.T) {
	s := NewService(ServiceOptions{})
	raw, _ := json.Marshal(fact.Ask{Kind: fact.AskPermission, Open: true, Resolvable: true, Title: "Send the invoice to Acme",
		Details: []fact.Detail{{Key: "what", Value: "The whole email"}, {Key: "urgency", Value: "high"}}})
	for p, want := range map[provider.ID][]string{OfficialProvider: {"what"}, connector.DuetID: {"what"}, connector.LocalID: {"what"},
		"hermes": {"what", "urgency"}, "claude": {"what", "urgency"}} {
		var got []string
		for _, d := range s.askOf(p, raw, "apr_1", "h", false).Details {
			got = append(got, d.Key)
		}
		if !slices.Equal(got, want) {
			t.Errorf("%s: details %v, want %v", p, got, want)
		}
	}
}

// An approval that is not here whole takes no yes, and there is no other app
// to give one in: the agent asked for it in Semper.
func TestAnApprovalNotHereWholeSaysWhatToDo(t *testing.T) {
	answer := SenderFunc(func(context.Context, provider.ID, string, engine.CommandInput) (engine.OutboxRow, error) {
		return engine.OutboxRow{}, nil
	})
	caps := func(provider.ID) provider.Capabilities {
		return provider.Capabilities{DeepLinks: true, Asks: map[string][]string{fact.AskPermission: {provider.AnswerApprove, provider.AnswerDeny, provider.AnswerChange}}}
	}
	s := NewService(ServiceOptions{Answer: answer, Capabilities: caps})
	raw, _ := json.Marshal(fact.Ask{Kind: fact.AskPermission, Open: true, Title: "Send the invoice to…", Truncated: true})
	got := s.askOf(OfficialProvider, raw, "apr_1", "h", false)
	if len(got.Actions) != 0 || got.WhyNot != "This did not arrive whole, so there is nothing to approve. Dismiss it, and tell the agent to ask again." {
		t.Errorf("actions %v, why %q", got.Actions, got.WhyNot)
	}
	if other := s.askOf("hermes", raw, "e1", "h", false); other.WhyNot != "Semper cannot answer this kind of ask yet. Answer it in Hermes." {
		t.Errorf("another provider's: %q", other.WhyNot)
	}
}

// An approval's input can have any name. Only a choice's own options and
// answer, which have fields of their own, stay out of its details.
func TestAnApprovalShowsEveryInput(t *testing.T) {
	s := NewService(ServiceOptions{})
	details := []fact.Detail{{Key: "answer", Value: "yes"}, {Key: "option", Value: "delete"}, {Key: "title", Value: "x"}}
	for kind, want := range map[string]int{fact.AskPermission: 3, fact.AskChoice: 1} {
		raw, _ := json.Marshal(fact.Ask{Kind: kind, Open: true, Title: "Go?", Details: details})
		if got := s.askOf("semper", raw, "e1", "h", false); len(got.Details) != want {
			t.Errorf("%s: %d details, want %d", kind, len(got.Details), want)
		}
	}
}
