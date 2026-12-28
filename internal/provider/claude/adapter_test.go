package claude

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/dalton-hq/semper/internal/fact"
	"github.com/dalton-hq/semper/internal/provider"
	"github.com/dalton-hq/semper/internal/provider/claude/claudemock"
	cnorm "github.com/dalton-hq/semper/internal/provider/claude/normalize"
	"github.com/dalton-hq/semper/internal/provider/claudeapi"
	"github.com/dalton-hq/semper/internal/provider/providertest"
	"github.com/dalton-hq/semper/internal/secrets"
)

// fakeClock is shared by the mock and the test, so a test decides when an
// agent answers.
type fakeClock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *fakeClock) Add(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = c.t.Add(d)
}

func newMock(t *testing.T) (*claudemock.Server, *fakeClock) {
	t.Helper()
	m := claudemock.NewServer(claudemock.Key)
	t.Cleanup(m.Close)
	clock := &fakeClock{t: time.Date(2026, 11, 15, 9, 0, 0, 0, time.UTC)}
	m.Clock, m.ReplyAfter = clock.Now, 2*time.Second
	return m, clock
}

func newAdapter(t *testing.T, m *claudemock.Server, o Options) *Adapter {
	t.Helper()
	o.BaseURL, o.Policy = m.URL(), claudeapi.Policy{AllowLoopback: true}
	if o.Registry == nil {
		o.Registry = secrets.NewRegistry()
	}
	a, err := New(claudemock.Key, o)
	if err != nil {
		t.Fatal(err)
	}
	return a
}

// harness drives the adapter against claudemock for providertest.Run. Every
// bot is an agent with one session; Append writes into it.
type harness struct {
	t     *testing.T
	m     *claudemock.Server
	clock *fakeClock
	a     *Adapter
}

func newHarness(t *testing.T) providertest.Harness {
	m, clock := newMock(t)
	return &harness{t: t, m: m, clock: clock, a: newAdapter(t, m, Options{})}
}

func (h *harness) Provider() provider.Provider { return h.a }

func (h *harness) AddBot(id, name string) {
	h.m.AddAgent(id, name, "")
	h.m.AddSession("sesn_"+id, id, "chat", "")
}

func (h *harness) Append(botID string, n int) []string {
	var ids []string
	for i := 0; i < n; i++ {
		h.clock.Add(time.Second)
		typ := "user.message"
		if i%2 == 1 {
			typ = "agent.message"
		}
		id := h.m.AddEvent("sesn_"+botID, map[string]any{"type": typ, "content": []any{map[string]any{"type": "text", "text": fmt.Sprintf("line %d", i)}}})
		ids = append(ids, "sesn_"+botID+":"+id)
	}
	return ids
}

func (h *harness) Change(botID, entryID string) {
	session, event, _ := strings.Cut(entryID, ":")
	h.m.Edit(session, event, "changed")
}

// ExpireSession does nothing: Claude signs in with a fixed API key, so there
// is no session to expire or refresh.
func (h *harness) ExpireSession() {}

func (h *harness) FailNext(status int) { h.m.FailNext(status) }

func TestContract(t *testing.T) {
	providertest.Run(t, newHarness)
}

// env is one agent on the mock, with an environment, and the adapter.
type env struct {
	t     *testing.T
	m     *claudemock.Server
	clock *fakeClock
	a     *Adapter
	cur   provider.Cursor
}

const agentID = "agent_01builder"

func newEnv(t *testing.T) *env {
	t.Helper()
	m, clock := newMock(t)
	m.AddAgent(agentID, "Builder", "Builds and ships the web app.")
	m.AddEnvironment("env_01cloud")
	return &env{t: t, m: m, clock: clock, a: newAdapter(t, m, Options{})}
}

// fetch reads what is new and normalizes it, keeping the cursor.
func (e *env) fetch(ensure ...string) []fact.Fact {
	e.t.Helper()
	page, err := e.a.Fetch(context.Background(), agentID, e.cur, provider.FetchOptions{EnsureIDs: ensure})
	if err != nil {
		e.t.Fatal(err)
	}
	e.cur = page.Next
	var out []fact.Fact
	for _, en := range page.Entries {
		if en.Provider != ID || en.BotID != agentID {
			e.t.Errorf("entry %+v is not claude/%s", en, agentID)
		}
		out = append(out, cnorm.Entry(en.JSON, e.clock.Now()))
	}
	return out
}

func (e *env) send(nonce, text string) {
	e.t.Helper()
	d, err := e.a.Send(context.Background(), provider.SendRequest{BotID: agentID, Text: text, Nonce: nonce})
	if err != nil || d != provider.DeliveryAccepted {
		e.t.Fatalf("send = %v, %v", d, err)
	}
}

func asks(facts []fact.Fact) []*fact.Ask {
	var out []*fact.Ask
	for _, f := range facts {
		if f.Ask != nil {
			out = append(out, f.Ask)
		}
	}
	return out
}

func texts(facts []fact.Fact) string {
	var out []string
	for _, f := range facts {
		out = append(out, f.Text)
	}
	return strings.Join(out, " | ")
}

func TestRosterLiveStatusAndSchedules(t *testing.T) {
	e := newEnv(t)
	e.m.AddDeployment("depl_01nightly", agentID, "Nightly build", "0 2 * * *", "Asia/Jerusalem", false)
	e.m.AddDeployment("depl_01weekly", agentID, "Weekly report", "0 9 * * 1", "UTC", true)
	bots, err := e.a.ListBots(context.Background())
	if err != nil || len(bots) != 1 {
		t.Fatalf("bots = %+v, %v", bots, err)
	}
	b := bots[0]
	if b.ID != agentID || b.Name != "Builder" || b.Title != "claude-opus-5-5" || len(b.Raw) == 0 || b.Running || b.AwaitingUser {
		t.Errorf("bot = %+v", b)
	}
	if b.Description != "Builds and ships the web app." || len(b.Routines) != 2 {
		t.Errorf("description = %q, routines = %+v", b.Description, b.Routines)
	}

	e.send("n1", "Clean the build folder and rebuild.")
	if bots, _ = e.a.ListBots(context.Background()); !bots[0].Running {
		t.Errorf("after a send the agent is not running: %+v", bots[0])
	}
	e.clock.Add(3 * time.Second)
	e.fetch()
	bots, _ = e.a.ListBots(context.Background())
	if !bots[0].AwaitingUser || bots[0].Running || bots[0].NewestEntryID == b.NewestEntryID {
		t.Errorf("while the ask waits: %+v", bots[0])
	}
}

// TestASendStartsSemperConversationThenReusesIt: the first send makes Semper's own
// session with the message in it; later sends are user messages in the same
// session, so the agent keeps the conversation.
func TestASendStartsSemperConversationThenReusesIt(t *testing.T) {
	e := newEnv(t)
	e.send("n1", "What changed today?")
	e.send("n2", "And yesterday?")
	if e.m.Created != 1 || len(e.m.Messages) != 2 {
		t.Fatalf("created %d sessions, %d messages", e.m.Created, len(e.m.Messages))
	}
	sessions := e.m.Sessions(agentID)
	if len(sessions) != 1 {
		t.Fatalf("sessions = %v", sessions)
	}
	e.clock.Add(3 * time.Second)
	got := texts(e.fetch())
	for _, want := range []string{"What changed today?", "And yesterday?", "Done. Mock Claude read: And yesterday?"} {
		if !strings.Contains(got, want) {
			t.Errorf("thread %q lacks %q", got, want)
		}
	}
	for _, noise := range []string{"Finished its turn.", "span", "thinking"} {
		if strings.Contains(got, noise) {
			t.Errorf("thread %q carries noise %q", got, noise)
		}
	}
	// A fresh adapter (after a restart) finds the same conversation.
	b := newAdapter(t, e.m, Options{})
	if d, err := b.Send(context.Background(), provider.SendRequest{BotID: agentID, Text: "Third", Nonce: "n3"}); err != nil || d != provider.DeliveryAccepted {
		t.Fatalf("send after restart = %v, %v", d, err)
	}
	if e.m.Created != 1 {
		t.Errorf("a restart started a second conversation")
	}
}

func TestTheConversationUsesTheEnvironmentOrSaysWhichIsMissing(t *testing.T) {
	m, _ := newMock(t)
	m.AddAgent(agentID, "Builder", "")
	m.AddEnvironment("env_a")
	m.AddEnvironment("env_b")
	a := newAdapter(t, m, Options{})
	d, err := a.Send(context.Background(), provider.SendRequest{BotID: agentID, Text: "hi", Nonce: "n1"})
	if d != provider.DeliveryRejected || err == nil || !strings.Contains(err.Error(), "semper claude connect --environment") || m.Created != 0 {
		t.Fatalf("send with two environments = %v, %v", d, err)
	}
	a = newAdapter(t, m, Options{EnvironmentID: "env_b"})
	if d, err := a.Send(context.Background(), provider.SendRequest{BotID: agentID, Text: "hi", Nonce: "n2"}); d != provider.DeliveryAccepted || err != nil {
		t.Fatalf("send with a default environment = %v, %v", d, err)
	}
}

// TestNothingIsAllowedAutomatically: reading an agent that waits for a tool
// confirmation never answers it. Approve sends allow for that one call.
func TestNothingIsAllowedAutomatically(t *testing.T) {
	e := newEnv(t)
	e.send("n1", "Clean the build folder and rebuild.")
	e.clock.Add(3 * time.Second)
	got := asks(e.fetch())
	for i := 0; i < 3; i++ {
		e.a.ListBots(context.Background())
		e.fetch()
	}
	if len(got) != 1 || len(e.m.Confirmations) != 0 {
		t.Fatalf("asks = %d, confirmations sent = %v", len(got), e.m.Confirmations)
	}
	a := got[0]
	if a.Kind != fact.AskPermission || !a.Open || !a.Resolvable || a.Title != "Run: rm -rf ./build && npm run build" || a.ExpiresAt != nil {
		t.Fatalf("ask = %+v", a)
	}
	err := e.a.AnswerAsk(context.Background(), provider.AnswerRequest{BotID: agentID, AskKind: fact.AskPermission,
		Action: provider.AnswerApprove, RunID: a.RunID, RequestID: a.RequestID})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(e.m.Confirmations, ",") != "allow" {
		t.Errorf("confirmations = %v, want one allow", e.m.Confirmations)
	}
	facts := e.fetch()
	closed := asks(facts)
	if len(closed) != 1 || closed[0].Open || closed[0].Status != "approved" || closed[0].Answer != "Allowed once" {
		t.Errorf("after approve: %+v", closed)
	}
	if got := texts(facts); !strings.Contains(got, "Allowed bash once") || !strings.Contains(got, "Rebuilt.") {
		t.Errorf("thread = %q", got)
	}
}

func TestDenySendsDeny(t *testing.T) {
	e := newEnv(t)
	e.send("n1", "deploy it")
	e.clock.Add(3 * time.Second)
	a := asks(e.fetch())[0]
	if err := e.a.AnswerAsk(context.Background(), provider.AnswerRequest{BotID: agentID, AskKind: fact.AskPermission,
		Action: provider.AnswerDeny, RunID: a.RunID, RequestID: a.RequestID}); err != nil {
		t.Fatal(err)
	}
	if strings.Join(e.m.Confirmations, ",") != "deny" {
		t.Errorf("confirmations = %v", e.m.Confirmations)
	}
	if closed := asks(e.fetch()); len(closed) != 1 || closed[0].Status != "denied" {
		t.Errorf("after deny: %+v", closed)
	}
}

// TestAskForChangesDeniesWithTheWords: Change is a deny whose deny_message
// is what the person typed; Claude gives it to the agent as the refused
// call's result, so it can try again another way (DECISIONS 167).
func TestAskForChangesDeniesWithTheWords(t *testing.T) {
	e := newEnv(t)
	e.send("n1", "deploy it")
	e.clock.Add(3 * time.Second)
	a := asks(e.fetch())[0]
	if err := e.a.AnswerAsk(context.Background(), provider.AnswerRequest{BotID: agentID, AskKind: fact.AskPermission,
		Action: provider.AnswerChange, Text: "Run it with --dry-run first", RunID: a.RunID, RequestID: a.RequestID}); err != nil {
		t.Fatal(err)
	}
	if strings.Join(e.m.Confirmations, ",") != "deny" {
		t.Errorf("confirmations = %v, want one deny", e.m.Confirmations)
	}
	facts := e.fetch()
	if closed := asks(facts); len(closed) != 1 || closed[0].Status != "denied" {
		t.Errorf("after change: %+v", closed)
	}
	if got := texts(facts); !strings.Contains(got, ": Run it with --dry-run first") {
		t.Errorf("thread = %q, want the words with the deny", got)
	}
}

// TestOnlyAllowOrDeny: Semper refuses every other action, and an ask without
// its ids, before calling Claude.
func TestOnlyAllowOrDeny(t *testing.T) {
	e := newEnv(t)
	for _, req := range []provider.AnswerRequest{
		{BotID: agentID, AskKind: fact.AskPermission, Action: provider.AnswerChoose, Values: []string{"always"}, RunID: "sesn_1", RequestID: "sevt_1"},
		{BotID: agentID, AskKind: fact.AskPermission, Action: provider.AnswerCustom, Text: "allow", RunID: "sesn_1", RequestID: "sevt_1"},
		{BotID: agentID, AskKind: fact.AskChoice, Action: provider.AnswerApprove, RunID: "sesn_1", RequestID: "sevt_1"},
		{BotID: agentID, AskKind: fact.AskPermission, Action: provider.AnswerApprove},
		{BotID: agentID, AskKind: fact.AskPermission, Action: provider.AnswerChange, Text: "  ", RunID: "sesn_1", RequestID: "sevt_1"},
	} {
		if err := e.a.AnswerAsk(context.Background(), req); !errors.Is(err, provider.ErrRefused) {
			t.Errorf("%+v = %v, want ErrRefused", req, err)
		}
	}
	if len(e.m.Confirmations) != 0 {
		t.Errorf("sent %v", e.m.Confirmations)
	}
}

func TestASendWhileAnAskWaitsIsRefused(t *testing.T) {
	e := newEnv(t)
	e.send("n1", "build it")
	e.clock.Add(3 * time.Second)
	e.fetch()
	d, err := e.a.Send(context.Background(), provider.SendRequest{BotID: agentID, Text: "hurry", Nonce: "n2"})
	if d != provider.DeliveryRejected || err == nil || !strings.Contains(err.Error(), "waits for your answer") {
		t.Errorf("send = %v, %v", d, err)
	}
	if len(e.m.Messages) != 1 {
		t.Errorf("messages = %v", e.m.Messages)
	}
}

// TestAnUnknownSendIsNeverSentTwice: Claude has no idempotency key, so an
// unclear send is resent only when Semper knows nothing went out (a 429 or a
// refused connection), and confirmed when its message is found.
func TestAnUnknownSendIsNeverSentTwice(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	e.send("n0", "start")

	e.m.FailNext(500)
	if d, err := e.a.Send(ctx, provider.SendRequest{BotID: agentID, Text: "second", Nonce: "n1"}); d != provider.DeliveryUnknown || err == nil {
		t.Fatalf("send on a 500 = %v, %v", d, err)
	}
	if d, _ := e.a.SendStatus(ctx, agentID, "n1"); d != provider.DeliveryUnknown {
		t.Errorf("status after a 500 = %v, want unknown (never resent)", d)
	}

	e.m.FailNext(429)
	if d, _ := e.a.Send(ctx, provider.SendRequest{BotID: agentID, Text: "third", Nonce: "n2"}); d == provider.DeliveryAccepted {
		t.Fatal("a 429 was accepted")
	}
	if d, _ := e.a.SendStatus(ctx, agentID, "n2"); d != provider.DeliveryNotFound {
		t.Errorf("status after a 429 = %v, want not found (safe to resend)", d)
	}

	// The message arrived but the answer was lost: Semper finds it.
	e.m.LoseNextAnswer()
	if d, _ := e.a.Send(ctx, provider.SendRequest{BotID: agentID, Text: "fourth", Nonce: "n3"}); d == provider.DeliveryAccepted {
		t.Fatal("a lost answer was accepted")
	}
	if d, _ := e.a.SendStatus(ctx, agentID, "n3"); d != provider.DeliveryAccepted {
		t.Errorf("status of a message that arrived = %v, want accepted", d)
	}

	// After a restart Semper knows nothing about n9: unknown, never resent.
	b := newAdapter(t, e.m, Options{})
	if d, _ := b.SendStatus(ctx, agentID, "n9"); d != provider.DeliveryUnknown {
		t.Errorf("status of an unknown nonce after a restart = %v", d)
	}
	if got := strings.Join(e.m.Messages, ","); got != "start,fourth" {
		t.Errorf("messages = %s", got)
	}
}

func TestAfterARestartAnOpenAskIsFoundAgain(t *testing.T) {
	e := newEnv(t)
	e.send("n1", "build it")
	e.clock.Add(3 * time.Second)
	facts := e.fetch()
	var askEntry string
	for _, f := range facts {
		if f.Ask != nil {
			askEntry = f.EntryID
		}
	}
	b := newAdapter(t, e.m, Options{})
	page, err := b.Fetch(context.Background(), agentID, e.cur, provider.FetchOptions{EnsureIDs: []string{askEntry}})
	if err != nil {
		t.Fatal(err)
	}
	var found *fact.Ask
	for _, en := range page.Entries {
		if f := cnorm.Entry(en.JSON, e.clock.Now()); f.EntryID == askEntry {
			found = f.Ask
		}
	}
	if found == nil || !found.Open || !found.Resolvable {
		t.Fatalf("ask after restart = %+v", found)
	}
	if bots, _ := b.ListBots(context.Background()); !bots[0].AwaitingUser {
		t.Errorf("after a restart the agent does not wait for you: %+v", bots[0])
	}
}

func TestAnAskEndsWhenTheSessionEnds(t *testing.T) {
	e := newEnv(t)
	e.send("n1", "build it")
	e.clock.Add(3 * time.Second)
	e.fetch()
	e.m.SetStatus(e.m.Sessions(agentID)[0], "terminated")
	e.clock.Add(time.Second)
	facts := e.fetch()
	closed := asks(facts)
	if len(closed) != 1 || closed[0].Open || closed[0].Status != "ended" || !strings.Contains(texts(facts), "The session ended.") {
		t.Errorf("after the session ended: %+v %q", closed, texts(facts))
	}
	// The next send starts a new conversation.
	e.send("n2", "start over")
	if e.m.Created != 2 {
		t.Errorf("created = %d, want a new conversation", e.m.Created)
	}
}

func TestScheduledSessionsAreScheduledRuns(t *testing.T) {
	e := newEnv(t)
	e.m.AddSession("sesn_01night", agentID, "Nightly build", "depl_01nightly")
	e.clock.Add(time.Second)
	e.m.AddEvent("sesn_01night", map[string]any{"type": "user.message", "content": []any{map[string]any{"type": "text", "text": "Run the nightly build."}}})
	facts := e.fetch()
	if len(facts) != 1 || facts[0].Trigger != fact.TriggerSchedule {
		t.Errorf("facts = %+v", facts)
	}
}

func TestErrorsAreMapped(t *testing.T) {
	ctx := context.Background()
	for _, tt := range []struct {
		status int
		want   error
	}{{401, provider.ErrAuthExpired}, {403, provider.ErrAuthExpired}, {429, provider.ErrRateLimited}, {500, provider.ErrUnavailable}, {529, provider.ErrUnavailable}} {
		e := newEnv(t)
		e.m.FailNext(tt.status)
		if _, err := e.a.ListBots(ctx); !errors.Is(err, tt.want) {
			t.Errorf("%d: err = %v, want %v", tt.status, err, tt.want)
		}
	}
	m, _ := newMock(t)
	a, err := New("sk-ant-wrong-key-0000000000", Options{BaseURL: m.URL(), Policy: claudeapi.Policy{AllowLoopback: true}, Registry: secrets.NewRegistry()})
	if err != nil {
		t.Fatal(err)
	}
	if err := a.Connect(ctx); !errors.Is(err, provider.ErrAuthExpired) {
		t.Errorf("connect with a wrong key = %v", err)
	}
}

func TestCapabilities(t *testing.T) {
	c := newEnv(t).a.Capabilities()
	// A message waits behind an open tool call, so asks take words only as a deny (DECISIONS 167).
	if !c.ListBots || !c.ReadHistory || !c.Send || !c.Approvals || !c.LiveStatus || !c.Routines || c.DeepLinks || c.AskReplies || c.Replies {
		t.Errorf("capabilities = %+v", c)
	}
	if got := fmt.Sprint(c.Asks); got != "map[permission:[approve deny change]]" {
		t.Errorf("asks = %s", got)
	}
}

// TestASendAfterTheConversationEndedStartsANewOne: when Semper's session ended
// and no read noticed yet, the refused send checks the session and starts a
// new conversation instead of failing.
func TestASendAfterTheConversationEndedStartsANewOne(t *testing.T) {
	e := newEnv(t)
	e.send("n1", "hello")
	e.m.SetStatus(e.m.Sessions(agentID)[0], "terminated")
	e.send("n2", "hello again")
	if e.m.Created != 2 || len(e.m.Messages) != 2 {
		t.Errorf("created %d sessions, messages %v", e.m.Created, e.m.Messages)
	}
}

func TestAConversationFromBeforeTheRenameIsStillSemper(t *testing.T) {
	// Semper marks its own conversation, and the send that started it, with
	// metadata on the session, kept by Anthropic. A session made under a
	// former name keeps that name's keys (DECISIONS 070).
	saveKeys, saveNonces := formerMetaKeys, formerMetaNonces
	t.Cleanup(func() { formerMetaKeys, formerMetaNonces = saveKeys, saveNonces })
	formerMetaKeys = append(formerMetaKeys, "old")
	formerMetaNonces = append(formerMetaNonces, "old_nonce")

	ctx := context.Background()
	e := newEnv(t)
	se := e.m.AddSession("sesn_01before", agentID, "Old", "")
	se.Metadata = map[string]string{"old": metaConversation, "old_nonce": "n7"}

	// A send made before the rename is found by its nonce, never sent again.
	if d, _ := e.a.SendStatus(ctx, agentID, "n7"); d != provider.DeliveryAccepted {
		t.Errorf("status of a send from before the rename = %v, want accepted", d)
	}
	// A new send goes into that conversation, not a new one.
	e.send("n8", "Still there?")
	if e.m.Created != 0 {
		t.Errorf("started %d new conversations, want the old one reused", e.m.Created)
	}
	// Its rows still read as Semper's own conversation.
	page, err := e.a.Fetch(ctx, agentID, provider.Cursor{}, provider.FetchOptions{})
	if err != nil {
		t.Fatal(err)
	}
	var marked bool
	for _, en := range page.Entries {
		marked = marked || strings.Contains(string(en.JSON), `"via":"semper"`)
	}
	if !marked {
		t.Error("the old conversation's rows are not marked as Semper's own")
	}
}

func TestTheShippedFormerMetadataKeys(t *testing.T) {
	if !contains(formerMetaKeys, "orus") || !contains(formerMetaNonces, "orus_nonce") { // rename:keep
		t.Errorf("former keys = %v %v", formerMetaKeys, formerMetaNonces)
	}
}

func contains(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}

// TestModelUsageIsRecorded: span.model_request_end is kept, so its run can
// say what it used (DECISIONS 217). Its start and the other spans are not.
func TestModelUsageIsRecorded(t *testing.T) {
	e := newEnv(t)
	e.send("n1", "What changed today?")
	e.clock.Add(3 * time.Second)
	var usage []fact.Fact
	for _, f := range e.fetch() {
		if f.Kind == fact.UsageReport {
			usage = append(usage, f)
		}
	}
	if len(usage) == 0 {
		t.Fatal("no usage report: span.model_request_end was dropped")
	}
	for _, f := range usage {
		if f.Tokens == nil || *f.Tokens != (fact.Tokens{Input: 10, Output: 20}) || f.Text != "" {
			t.Errorf("usage = %+v %q", f.Tokens, f.Text)
		}
	}
}

// TestATurnThatFailedIsRead: how a turn ended badly reaches Semper with its
// reason, and an ordinary end stays unread (DECISIONS 378).
func TestATurnThatFailedIsRead(t *testing.T) {
	for word, want := range map[string]string{
		"overload": "The model is overloaded",
		"budget":   "This session reached its budget. Raise it in Claude to go on",
		"refuse":   "Claude refused this: This request may help someone attack a system",
		"thank":    "",
	} {
		e := newEnv(t)
		e.send("n1", "Please "+word+" this.")
		e.clock.Add(3 * time.Second)
		why := ""
		for _, f := range e.fetch() {
			if f.TurnFailed && why == "" {
				why = f.FailedWhy
			}
		}
		if why != want {
			t.Errorf("%s: failed because %q, want %q", word, why, want)
		}
	}
}
