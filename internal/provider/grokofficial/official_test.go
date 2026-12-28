package grokofficial

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/dalton-hq/semper/internal/provider"
)

func newAdapter(t *testing.T, rt *routine, agents ...Agent) *Adapter {
	t.Helper()
	now := t0
	o := Options{Now: func() time.Time { return now }}
	if rt != nil {
		o.Policy, o.Client = rt.policy(), rt.srv.Client()
	}
	a, err := New(agents, []string{"seen-before"}, o)
	if err != nil {
		t.Fatal(err)
	}
	return a
}

func TestRosterIsEveryAgentSemperKnows(t *testing.T) {
	rt := newRoutine(t)
	a := newAdapter(t, rt, Agent{Key: "blog", AppID: "bot_abc123", WebhookURL: rt.url("/r/aut_1"), WebhookKey: "k"})
	if !a.Saw("scout") || a.Saw("scout") {
		t.Error("Saw reports a new agent once")
	}
	bots, err := a.ListBots(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	var keys []string
	for _, b := range bots {
		keys = append(keys, b.ID)
	}
	if strings.Join(keys, ",") != "blog,scout,seen-before" {
		t.Fatalf("roster = %v", keys)
	}
	blog, scout := bots[0], bots[1]
	var raw struct {
		AppID string `json:"app_id"`
		Route string `json:"route"`
	}
	json.Unmarshal(blog.Raw, &raw)
	if blog.Name != "blog" || raw.AppID != "bot_abc123" || raw.Route != RouteWebhook || !strings.Contains(blog.Description, "starts a run") {
		t.Errorf("blog = %+v, raw %+v", blog, raw)
	}
	json.Unmarshal(scout.Raw, &raw)
	if raw.Route != RoutePickup || !strings.Contains(scout.Description, "wait in Semper") {
		t.Errorf("scout = %+v", scout)
	}
	if bots[0].Running || !bots[0].LastActivityAt.IsZero() {
		t.Error("Semper never claims an official agent is running: only its reports say so")
	}
	// Reading history is a no-op: the reports come through Semper's MCP server.
	page, err := a.Fetch(context.Background(), "blog", provider.Cursor{}, provider.FetchOptions{})
	if err != nil || len(page.Entries) != 0 {
		t.Errorf("fetch = %+v, %v", page, err)
	}
}

func TestSendWithoutAWebhookIsHeld(t *testing.T) {
	a := newAdapter(t, nil)
	a.Saw("scout")
	d, err := a.Send(context.Background(), provider.SendRequest{BotID: "scout", Text: "hi", Nonce: "n1"})
	if d != provider.DeliveryHeld || err != nil {
		t.Errorf("send = %v, %v; want held", d, err)
	}
	if err := a.AnswerAsk(context.Background(), provider.AnswerRequest{BotID: "scout", EntryID: "a1", Action: provider.AnswerCustom, Text: "x"}); !errors.Is(err, provider.ErrHeld) {
		t.Errorf("answer = %v, want held", err)
	}
	if !a.SettlesOnAccept("choice", provider.AnswerChoose) || !a.SettlesOnAccept("choice", provider.AnswerCustom) {
		t.Error("an answer closes its ask once Semper takes it: no read shows it")
	}
}

func TestSendWithAWebhookStartsARunOnce(t *testing.T) {
	rt := newRoutine(t)
	a := newAdapter(t, rt, Agent{Key: "blog", WebhookURL: rt.url("/r/aut_1"), WebhookKey: "k"})
	d, err := a.Send(context.Background(), provider.SendRequest{BotID: "blog", Text: "Use the site repo", Nonce: "n1"})
	if d != provider.DeliveryAccepted || err != nil || rt.calls() != 1 {
		t.Fatalf("send = %v, %v after %d calls", d, err, rt.calls())
	}
	if rt.got[0]["kind"] != "message" || rt.got[0]["text"] != "Use the site repo" {
		t.Errorf("body = %v", rt.got[0])
	}
	if d, _ := a.SendStatus(context.Background(), "blog", "n1"); d != provider.DeliveryAccepted {
		t.Errorf("status = %v", d)
	}

	if err := a.AnswerAsk(context.Background(), provider.AnswerRequest{BotID: "blog", EntryID: "a1", AskKind: "choice",
		Action: provider.AnswerChoose, Values: []string{"Publish"}}); err != nil {
		t.Fatal(err)
	}
	if b := rt.got[1]; b["kind"] != "answer" || b["text"] != "Publish" || b["ask_id"] != "a1" {
		t.Errorf("answer body = %v", b)
	}
}

func TestAnUnclearWebhookCallIsNeverSentAgain(t *testing.T) {
	rt := newRoutine(t)
	rt.status = 500
	a := newAdapter(t, rt, Agent{Key: "blog", WebhookURL: rt.url("/r/aut_1"), WebhookKey: "k"})
	d, err := a.Send(context.Background(), provider.SendRequest{BotID: "blog", Text: "x", Nonce: "n1"})
	if d != provider.DeliveryUnknown || err == nil {
		t.Errorf("send = %v, %v", d, err)
	}
	if d, _ := a.SendStatus(context.Background(), "blog", "n1"); d != provider.DeliveryUnknown {
		t.Errorf("status = %v, want unknown: no idempotency key, so never again", d)
	}
	err = a.AnswerAsk(context.Background(), provider.AnswerRequest{BotID: "blog", EntryID: "a1", Action: provider.AnswerCustom, Text: "x"})
	if err == nil || errors.Is(err, provider.ErrRefused) {
		t.Errorf("answer = %v, want unclear", err)
	}
	rt.status = 401
	err = a.AnswerAsk(context.Background(), provider.AnswerRequest{BotID: "blog", EntryID: "a1", Action: provider.AnswerCustom, Text: "x"})
	if !errors.Is(err, provider.ErrRefused) || !strings.Contains(err.Error(), "key") {
		t.Errorf("answer = %v, want refused in words", err)
	}
}

func TestTheLimiterRefusesBeforeAnyCall(t *testing.T) {
	rt := newRoutine(t)
	a := newAdapter(t, rt, Agent{Key: "blog", WebhookURL: rt.url("/r/aut_1"), WebhookKey: "k"})
	a.limiter = NewLimiter(5, 2)
	for i := range 2 {
		if d, err := a.Send(context.Background(), provider.SendRequest{BotID: "blog", Text: "x", Nonce: fmt.Sprint(i)}); d != provider.DeliveryAccepted {
			t.Fatalf("send %d = %v, %v", i, d, err)
		}
	}
	d, err := a.Send(context.Background(), provider.SendRequest{BotID: "blog", Text: "x", Nonce: "n3"})
	if d != provider.DeliveryRejected || err == nil || !strings.Contains(err.Error(), "60 min") || rt.calls() != 2 {
		t.Errorf("third send = %v, %v after %d calls; want refused with when, no call", d, err, rt.calls())
	}
	if d, _ := a.SendStatus(context.Background(), "blog", "n3"); d != provider.DeliveryRejected {
		t.Errorf("status = %v", d)
	}
}

func TestATooLongMessageAndFilesAreRefused(t *testing.T) {
	a := newAdapter(t, nil)
	a.Saw("scout")
	if d, err := a.Send(context.Background(), provider.SendRequest{BotID: "scout", Text: strings.Repeat("x", MaxText+1), Nonce: "n1"}); d != provider.DeliveryRejected || err == nil {
		t.Errorf("long = %v, %v", d, err)
	}
	files := []provider.Attachment{{Data: []byte("x")}}
	if d, err := a.Send(context.Background(), provider.SendRequest{BotID: "scout", Text: "x", Nonce: "n2", Attachments: files}); d != provider.DeliveryRejected || err == nil {
		t.Errorf("files = %v, %v", d, err)
	}
	if a.Capabilities().Attach.WhyNot == "" {
		t.Error("the composer must say why files cannot go")
	}
	if d, _ := a.Send(context.Background(), provider.SendRequest{BotID: "nobody", Text: "x", Nonce: "n3"}); d != provider.DeliveryRejected {
		t.Errorf("unknown agent = %v", d)
	}
}

func TestSetAgentChecksTheWebhookAndShareLink(t *testing.T) {
	a := newAdapter(t, nil)
	if err := a.SetAgent(Agent{Key: "blog", WebhookURL: "https://evil.example/r/x", WebhookKey: "k"}); err == nil {
		t.Error("a webhook off Grok Bot's host was taken")
	}
	if err := a.SetAgent(Agent{Key: "blog", WebhookURL: "https://hooks.cursor.com/r/aut_1"}); err == nil {
		t.Error("a webhook with no key was taken")
	}
	if err := a.SetAgent(Agent{Key: "Bad Name"}); err == nil {
		t.Error("a bad key was taken")
	}
	if err := a.SetAgent(Agent{Key: "blog", AppID: "bot_1", WebhookURL: "https://hooks.cursor.com/r/aut_1", WebhookKey: "k"}); err != nil {
		t.Fatal(err)
	}
	if got := fmt.Sprint(a); strings.Contains(got, "k]") || !strings.Contains(got, "redacted") {
		t.Errorf("printed adapter = %s", got)
	}
}

func TestShareLink(t *testing.T) {
	for in, want := range map[string]string{
		"https://grokbot.example/b/bot_abc123":  "bot_abc123",
		"https://grokbot.example/b/bot_abc123/": "bot_abc123",
		"grokbot://app/v1/prompt?id=bot_abc123": "bot_abc123",
		"bot_abc123":                            "bot_abc123",
		"  bot_abc123 ":                         "bot_abc123",
		"javascript:alert(1)":                   "",
		"https://grokbot.example/b/bad%20id":    "",
		"":                                      "",
	} {
		got, err := ShareLinkID(in)
		if got != want || (err == nil) != (want != "") {
			t.Errorf("ShareLinkID(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
}

// TestTheRemoteSwitchStopsEveryWebhookSend: when the latest Semper release
// switches official mode off (semper-provider-off: grokbot-official,
// DECISIONS 181), nothing goes to a routine, the person reads why, and the
// daemon hears of the change so it can stop the MCP server too.
func TestTheRemoteSwitchStopsEveryWebhookSend(t *testing.T) {
	rt := newRoutine(t)
	a := newAdapter(t, rt, Agent{Key: "blog", WebhookURL: rt.url("/r/aut_1"), WebhookKey: "k"})
	var _ provider.Halter = a
	var heard []string
	a.OnStopped(func(why string) { heard = append(heard, why) })
	ctx := context.Background()

	const why = "The Semper team switched Grok Bot's official mode off for every Semper: Grok Bot asked us to pause."
	a.SetStops([]provider.Stop{{Cause: provider.StopRemote, All: true, Message: "Grok Bot asked us to pause"}})
	if a.StoppedWhy() != why || len(heard) != 1 || heard[0] != why {
		t.Fatalf("stopped = %q, heard %q", a.StoppedWhy(), heard)
	}
	d, err := a.Send(ctx, provider.SendRequest{BotID: "blog", Text: "Ship it", Nonce: "n1"})
	if d != provider.DeliveryRejected || !errors.Is(err, provider.ErrStopped) || err.Error() != why {
		t.Errorf("send while switched off = %v, %v; want rejected with %q", d, err, why)
	}
	err = a.AnswerAsk(ctx, provider.AnswerRequest{BotID: "blog", EntryID: "ask_1", Action: provider.AnswerChoose, Values: []string{"Publish"}})
	if !errors.Is(err, provider.ErrStopped) {
		t.Errorf("answer while switched off = %v", err)
	}
	// An agent without a routine: its words are not kept for a pickup that cannot come.
	a.Saw("scout")
	if d, err := a.Send(ctx, provider.SendRequest{BotID: "scout", Text: "hi", Nonce: "n2"}); d != provider.DeliveryRejected || !errors.Is(err, provider.ErrStopped) {
		t.Errorf("a send to hold while switched off = %v, %v", d, err)
	}
	if c := a.Capabilities(); c.Send || len(c.Asks) > 0 {
		t.Errorf("capabilities while switched off = %+v, want no send and no answer", c)
	}
	if rt.calls() != 0 {
		t.Fatalf("%d requests reached the routine while switched off", rt.calls())
	}

	// The same stop again changes nothing and is not heard twice.
	a.SetStops([]provider.Stop{{Cause: provider.StopRemote, All: true, Message: "Grok Bot asked us to pause"}})
	if len(heard) != 1 {
		t.Errorf("heard %q for no change", heard)
	}
	// A later release drops the line: sends go again.
	a.SetStops(nil)
	if a.StoppedWhy() != "" || len(heard) != 2 || heard[1] != "" {
		t.Fatalf("after the line is gone: %q, heard %q", a.StoppedWhy(), heard)
	}
	if d, err := a.Send(ctx, provider.SendRequest{BotID: "blog", Text: "Ship it", Nonce: "n3"}); d != provider.DeliveryAccepted || err != nil {
		t.Errorf("send after = %v, %v", d, err)
	}
	if rt.calls() != 1 {
		t.Errorf("requests = %d, want 1", rt.calls())
	}
	// Without a reason the sentence still ends well.
	a.SetStops([]provider.Stop{{Cause: provider.StopRemote, All: true}})
	if got := a.StoppedWhy(); got != "The Semper team switched Grok Bot's official mode off for every Semper." {
		t.Errorf("without a reason = %q", got)
	}
}
