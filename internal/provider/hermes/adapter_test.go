package hermes

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/dalton-hq/semper/internal/fact"
	"github.com/dalton-hq/semper/internal/provider"
	"github.com/dalton-hq/semper/internal/provider/endpoint"
	"github.com/dalton-hq/semper/internal/provider/hermes/hermesmock"
	hnorm "github.com/dalton-hq/semper/internal/provider/hermes/normalize"
	"github.com/dalton-hq/semper/internal/provider/providertest"
	"github.com/dalton-hq/semper/internal/secrets"
)

// fakeClock is shared by the mock and the adapter, so a test decides when an
// agent answers and when an approval times out.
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

// harness drives the adapter against hermesmock for providertest.Run. Every
// bot is a profile under /p/<id> with its own key; Append writes into one
// session per bot.
type harness struct {
	t     *testing.T
	m     *hermesmock.Server
	clock *fakeClock
	a     *Adapter
	// profile is where a profile's API server is: on loopback by default.
	profile func(id string) endpoint.Endpoint
}

func newHarness(t *testing.T) providertest.Harness {
	m := hermesmock.NewServer()
	t.Cleanup(m.Close)
	return newHarnessOn(t, m, func(id string) endpoint.Endpoint {
		ep, err := endpoint.Parse(m.ProfileURL(id))
		if err != nil {
			t.Fatal(err)
		}
		return ep
	})
}

func newHarnessOn(t *testing.T, m *hermesmock.Server, profile func(id string) endpoint.Endpoint) *harness {
	clock := &fakeClock{t: time.Date(2026, 11, 15, 9, 0, 0, 0, time.UTC)}
	m.Clock = clock.Now
	return &harness{t: t, m: m, clock: clock, a: New(nil, Options{Registry: secrets.NewRegistry(), Now: clock.Now}), profile: profile}
}

func (h *harness) Provider() provider.Provider { return h.a }

func (h *harness) AddBot(id, name string) {
	key := "hk-" + id + "-0123456789abcdef"
	h.m.AddProfile(id, name, key)
	h.a.AddProfile(Profile{ID: id, Endpoint: h.profile(id), Key: key, SessionID: "semper-" + id})
}

func (h *harness) Append(botID string, n int) []string {
	var ids []string
	for i := 0; i < n; i++ {
		h.clock.Add(time.Second)
		role := "user"
		if i%2 == 1 {
			role = "assistant"
		}
		id := h.m.AddMessage(botID, "chat-"+botID, "telegram", hermesmock.Message{Role: role, Content: fmt.Sprintf("line %d", i)})
		ids = append(ids, fmt.Sprintf("m%d", id))
	}
	return ids
}

func (h *harness) Change(botID, entryID string) {
	var id int64
	fmt.Sscanf(entryID, "m%d", &id)
	h.m.Edit(botID, id, "changed")
}

// ExpireSession does nothing: Hermes signs in with a fixed key, so there is
// no session to expire or refresh.
func (h *harness) ExpireSession() {}

func (h *harness) FailNext(status int) { h.m.FailNext(status) }

func TestContract(t *testing.T) {
	providertest.Run(t, newHarness)
}

// env is one default profile on the mock, with the adapter connected.
type env struct {
	t     *testing.T
	m     *hermesmock.Server
	clock *fakeClock
	a     *Adapter
	reg   *secrets.Registry
	cur   provider.Cursor
}

const botID = "hermes-agent"

func newEnv(t *testing.T) *env {
	t.Helper()
	m := hermesmock.NewServer()
	t.Cleanup(m.Close)
	ep, err := endpoint.Parse(m.URL())
	if err != nil {
		t.Fatal(err)
	}
	return newEnvOn(t, m, ep, Options{})
}

// newEnvOn connects the adapter to the mock's default profile at ep. o's
// registry and clock are filled in.
func newEnvOn(t *testing.T, m *hermesmock.Server, ep endpoint.Endpoint, o Options) *env {
	t.Helper()
	clock := &fakeClock{t: time.Date(2026, 11, 15, 9, 0, 0, 0, time.UTC)}
	m.Clock, m.ReplyAfter = clock.Now, 2*time.Second
	m.AddProfile("default", "hermes-agent", hermesmock.Key)
	o.Registry, o.Now = secrets.NewRegistry(), clock.Now
	a := New([]Profile{{ID: botID, Endpoint: ep, Key: hermesmock.Key, SessionID: "semper-test"}}, o)
	if err := a.Connect(context.Background()); err != nil {
		t.Fatal(err)
	}
	return &env{t: t, m: m, clock: clock, a: a, reg: o.Registry}
}

// fetch reads what is new and normalizes it, keeping the cursor.
func (e *env) fetch(ensure ...string) []fact.Fact {
	e.t.Helper()
	page, err := e.a.Fetch(context.Background(), botID, e.cur, provider.FetchOptions{EnsureIDs: ensure})
	if err != nil {
		e.t.Fatal(err)
	}
	e.cur = page.Next
	var out []fact.Fact
	for _, en := range page.Entries {
		if en.Provider != ID || en.BotID != botID {
			e.t.Errorf("entry %+v is not hermes/%s", en, botID)
		}
		out = append(out, hnorm.Entry(en.JSON, e.clock.Now()))
	}
	return out
}

func (e *env) send(nonce, text string) {
	e.t.Helper()
	d, err := e.a.Send(context.Background(), provider.SendRequest{BotID: botID, Text: text, Nonce: nonce})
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

func TestRosterAndLiveStatus(t *testing.T) {
	e := newEnv(t)
	bots, err := e.a.ListBots(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(bots) != 1 || bots[0].ID != botID || bots[0].Name != "Hermes" || bots[0].Running || len(bots[0].Raw) == 0 {
		t.Fatalf("bots = %+v", bots)
	}
	before := bots[0].NewestEntryID
	e.send("n1", "Please clean the build folder.")
	e.clock.Add(3 * time.Second)
	bots, _ = e.a.ListBots(context.Background())
	if b := bots[0]; !b.Running || !b.AwaitingUser || b.NewestEntryID == before {
		t.Errorf("after an approval: %+v, want running, waiting on you, and a new newest entry", b)
	}
}

func TestASendIsARunInSemperSessionWithTheNonceAsItsKey(t *testing.T) {
	e := newEnv(t)
	e.send("n1", "hello there")
	e.send("n1", "hello there") // the same nonce again: Hermes replays, one run
	if n := e.m.Runs("default"); n != 1 {
		t.Errorf("runs = %d, want 1", n)
	}
	if d, err := e.a.SendStatus(context.Background(), botID, "n1"); err != nil || d != provider.DeliveryAccepted {
		t.Errorf("status = %v, %v", d, err)
	}
	e.clock.Add(3 * time.Second)
	facts := e.fetch()
	if got := texts(facts); got != "hello there | Done. Mock Hermes read: hello there" {
		t.Errorf("thread = %q", got)
	}
	if facts[0].Trigger != fact.TriggerUser {
		t.Errorf("trigger = %s", facts[0].Trigger)
	}
}

// TestAfterARestartAnUnknownSendIsResentWithItsKey: an adapter that never saw
// the nonce says NotFound, because Hermes advertises an idempotency ledger;
// the outbox resends with the same key and Hermes replays the first run.
func TestAfterARestartAnUnknownSendIsResentWithItsKey(t *testing.T) {
	e := newEnv(t)
	e.send("n1", "hello")
	fresh := New(e.a.Profiles(), Options{Registry: e.reg, Now: e.clock.Now})
	if err := fresh.Connect(context.Background()); err != nil {
		t.Fatal(err)
	}
	if d, _ := fresh.SendStatus(context.Background(), botID, "n1"); d != provider.DeliveryNotFound {
		t.Fatalf("status = %v, want not found", d)
	}
	if d, err := fresh.Send(context.Background(), provider.SendRequest{BotID: botID, Text: "hello", Nonce: "n1"}); err != nil || d != provider.DeliveryAccepted {
		t.Fatalf("resend = %v, %v", d, err)
	}
	if n := e.m.Runs("default"); n != 1 {
		t.Errorf("runs = %d, want 1: the resend was replayed", n)
	}
	// Without an advertised ledger, an unknown send is never resent blind.
	fresh.profiles[0].idempotent = false
	if d, _ := fresh.SendStatus(context.Background(), botID, "n2"); d != provider.DeliveryUnknown {
		t.Errorf("status without a ledger = %v, want unknown", d)
	}
}

func approvalFlow(t *testing.T) (*env, *fact.Ask, string) {
	t.Helper()
	return approvalFlowOn(t, newEnv(t))
}

// approvalFlowOn sends a prompt that asks for approval and reads the ask.
func approvalFlowOn(t *testing.T, e *env) (*env, *fact.Ask, string) {
	t.Helper()
	e.fetch()
	e.send("n1", "Please clean the build folder.")
	e.clock.Add(3 * time.Second)
	facts := e.fetch()
	as := asks(facts)
	if len(as) != 1 {
		t.Fatalf("asks = %d in %q", len(as), texts(facts))
	}
	a := as[0]
	var entryID string
	for _, f := range facts {
		if f.Ask != nil {
			entryID = f.EntryID
		}
	}
	if a.Kind != fact.AskPermission || !a.Open || !a.Resolvable || a.Title != "Run: rm -rf ./build && npm run build" || a.Generation == nil {
		t.Fatalf("ask = %+v", a)
	}
	if a.ExpiresAt == nil || !a.ExpiresAt.Equal(e.clock.Now().Add(300*time.Second)) {
		t.Errorf("expires at = %v, want 300 s after Semper saw it", a.ExpiresAt)
	}
	return e, a, entryID
}

func answer(e *env, a *fact.Ask, entryID, action string, values []string, text string) error {
	return e.a.AnswerAsk(context.Background(), provider.AnswerRequest{BotID: botID, EntryID: entryID, AskKind: a.Kind,
		Action: action, Values: values, Text: text, RunID: a.RunID, RequestID: a.RequestID, Generation: a.Generation})
}

func TestApproveSendsOnceOnly(t *testing.T) {
	e, a, id := approvalFlow(t)
	if err := answer(e, a, id, provider.AnswerApprove, nil, ""); err != nil {
		t.Fatal(err)
	}
	if fmt.Sprint(e.m.Choices) != "[once]" {
		t.Errorf("choices sent = %v, want only once", e.m.Choices)
	}
	facts := e.fetch(id)
	got := asks(facts)
	if len(got) != 1 || got[0].Open || got[0].Status != "approved" || got[0].Answer != "Approved once" {
		t.Errorf("after approve: %+v", got)
	}
	if !strings.Contains(texts(facts), "terminal ran after an approval") || !strings.Contains(texts(facts), "Rebuilt.") {
		t.Errorf("thread = %q", texts(facts))
	}
	// Answering again is refused: Hermes says it is no longer pending.
	if err := answer(e, a, id, provider.AnswerApprove, nil, ""); !errors.Is(err, provider.ErrRefused) {
		t.Errorf("second answer = %v, want refused", err)
	}
}

func TestDenyIsSentAsDeny(t *testing.T) {
	e, a, id := approvalFlow(t)
	if err := answer(e, a, id, provider.AnswerDeny, nil, ""); err != nil {
		t.Fatal(err)
	}
	facts := e.fetch(id)
	if got := asks(facts); len(got) != 1 || got[0].Status != "denied" || got[0].Answer != "Denied" {
		t.Errorf("after deny: %+v", got)
	}
	if fmt.Sprint(e.m.Choices) != "[deny]" || !strings.Contains(texts(facts), "Blocked: You denied this command") {
		t.Errorf("choices %v, thread %q", e.m.Choices, texts(facts))
	}
}

// TestNoStandingPermission: Semper never sends session or always, whatever it
// is asked (PROVIDERS 5.4, DECISIONS 058).
func TestNoStandingPermission(t *testing.T) {
	e, a, id := approvalFlow(t)
	for _, action := range []string{"session", "always", "approve_always", ""} {
		if err := answer(e, a, id, action, nil, ""); !errors.Is(err, provider.ErrRefused) {
			t.Errorf("%q = %v, want refused", action, err)
		}
	}
	if len(e.m.Choices) != 0 {
		t.Errorf("choices sent = %v, want none", e.m.Choices)
	}
}

// TestAnApprovalNobodyAnswersExpires: Hermes denies it after its timeout,
// and the ask comes back closed as expired.
func TestAnApprovalNobodyAnswersExpires(t *testing.T) {
	e, _, id := approvalFlow(t)
	e.clock.Add(301 * time.Second)
	facts := e.fetch(id)
	if got := asks(facts); len(got) != 1 || got[0].Open || got[0].Status != "expired" {
		t.Errorf("after the timeout: %+v", got)
	}
	if !strings.Contains(texts(facts), "Blocked: No answer within 5 minutes") {
		t.Errorf("thread = %q", texts(facts))
	}
}

// TestAfterARestartAnOpenApprovalIsFoundAgain: the open ask's entry id names
// its run, so a fresh adapter re-reads it when the poller asks for it.
func TestAfterARestartAnOpenApprovalIsFoundAgain(t *testing.T) {
	e, a, id := approvalFlow(t)
	fresh := New(e.a.Profiles(), Options{Registry: e.reg, Now: e.clock.Now})
	page, err := fresh.Fetch(context.Background(), botID, e.cur, provider.FetchOptions{EnsureIDs: []string{id}})
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Entries) != 1 || page.Entries[0].EntryID != id {
		t.Fatalf("entries = %+v, want the open ask", page.Entries)
	}
	if err := fresh.AnswerAsk(context.Background(), provider.AnswerRequest{BotID: botID, EntryID: id, AskKind: a.Kind,
		Action: provider.AnswerApprove, RunID: a.RunID, RequestID: a.RequestID, Generation: a.Generation}); err != nil {
		t.Errorf("approve after restart: %v", err)
	}
}

func TestClarify(t *testing.T) {
	e2 := newEnv(t)
	e2.fetch()
	e2.send("n1", "which one should I use?")
	e2.clock.Add(3 * time.Second)
	facts := e2.fetch()
	as := asks(facts)
	if len(as) != 1 || as[0].Kind != fact.AskChoice || !as[0].AllowCustom || len(as[0].Options) != 2 {
		t.Fatalf("clarify = %+v", as)
	}
	var id string
	for _, f := range facts {
		if f.Ask != nil {
			id = f.EntryID
		}
	}
	if err := answer(e2, as[0], id, provider.AnswerChoose, []string{"Staging"}, ""); err != nil {
		t.Fatal(err)
	}
	after := e2.fetch(id)
	if got := asks(after); len(got) != 1 || got[0].Status != "answered" || got[0].Answer != "Staging" {
		t.Errorf("after answer: %+v", got)
	}
	if !strings.Contains(texts(after), "Going with Staging.") {
		t.Errorf("thread = %q", texts(after))
	}
}

// TestOtherSurfacesAreReadOnly: a Telegram chat and a cron job show in the
// thread; Semper's sends go only to its own session.
func TestOtherSurfacesAreReadOnly(t *testing.T) {
	e := newEnv(t)
	e.m.AddMessage("default", "20261115_081500_a1b2c3", "telegram", hermesmock.Message{Role: "user", Content: "morning"})
	e.clock.Add(time.Second)
	e.m.AddMessage("default", "cron_daily_20261115_090001", "cron", hermesmock.Message{Role: "user", Content: "Write the daily report."})
	facts := e.fetch()
	if len(facts) != 2 || facts[0].Trigger != fact.TriggerUser || facts[1].Trigger != fact.TriggerSchedule {
		t.Fatalf("facts = %+v", facts)
	}
	e.send("n1", "hi")
	var raw struct {
		Session struct{ ID string } `json:"session"`
		Via     string              `json:"via"`
	}
	page, _ := e.a.Fetch(context.Background(), botID, e.cur, provider.FetchOptions{})
	if len(page.Entries) == 0 {
		t.Fatal("no entries after the send")
	}
	json.Unmarshal(page.Entries[0].JSON, &raw)
	if raw.Session.ID != "semper-test" || raw.Via != "semper" {
		t.Errorf("send landed in %+v", raw)
	}
}

// TestAnEditedRowIsReadAgain: Hermes rewrites recent rows in place; the
// adapter returns the new version when it reads that session again.
func TestAnEditedRowIsReadAgain(t *testing.T) {
	e := newEnv(t)
	id := e.m.AddMessage("default", "s1", "cli", hermesmock.Message{Role: "user", Content: "draft"})
	e.fetch()
	e.m.Edit("default", id, "final")
	e.clock.Add(time.Second)
	e.m.AddMessage("default", "s1", "cli", hermesmock.Message{Role: "assistant", Content: "ok"})
	if got := texts(e.fetch()); got != "final | ok" {
		t.Errorf("after the edit = %q, want the edited row again, then the new one", got)
	}
}

func TestErrorsAreMapped(t *testing.T) {
	e := newEnv(t)
	for _, tt := range []struct {
		status int
		want   error
	}{{401, provider.ErrAuthExpired}, {429, provider.ErrRateLimited}, {503, provider.ErrUnavailable}} {
		e.m.FailNext(tt.status)
		if _, err := e.a.ListBots(context.Background()); !errors.Is(err, tt.want) {
			t.Errorf("%d: %v, want %v", tt.status, err, tt.want)
		}
	}
	// A refused send changed nothing and says why.
	e.m.FailNext(400)
	if d, err := e.a.Send(context.Background(), provider.SendRequest{BotID: botID, Text: "x", Nonce: "n9"}); d != provider.DeliveryRejected || err == nil {
		t.Errorf("400 send = %v, %v", d, err)
	}
	// A busy Hermes did not take the run: the outbox checks, then resends with the key.
	e.m.FailNext(429)
	if d, err := e.a.Send(context.Background(), provider.SendRequest{BotID: botID, Text: "x", Nonce: "n10"}); d != provider.DeliveryUnknown || !errors.Is(err, provider.ErrRateLimited) {
		t.Errorf("429 send = %v, %v", d, err)
	}
}

func TestCapabilities(t *testing.T) {
	c := New(nil, Options{}).Capabilities()
	// Hermes takes no words with an approval, and a message waits behind it (DECISIONS 167).
	if c.DeepLinks || c.AskReplies || c.Replies || !c.Send || !c.Approvals || !c.LiveStatus {
		t.Errorf("caps = %+v", c)
	}
	if fmt.Sprint(c.Asks["permission"]) != "[approve deny]" || fmt.Sprint(c.Asks["choice"]) != "[choose custom skip]" {
		t.Errorf("asks = %v", c.Asks)
	}
}

// TestALongSessionStopsAtTheCursor: reading a long session stops at the
// cursor, so new rows in it never look like a gap.
func TestALongSessionStopsAtTheCursor(t *testing.T) {
	e := newEnv(t)
	for i := 0; i < 300; i++ {
		e.m.AddMessage("default", "long", "cli", hermesmock.Message{Role: "user", Content: fmt.Sprintf("old %d", i)})
	}
	e.fetch()
	e.clock.Add(time.Second)
	for i := 0; i < 3; i++ {
		e.m.AddMessage("default", "long", "cli", hermesmock.Message{Role: "user", Content: fmt.Sprintf("new %d", i)})
	}
	page, err := e.a.Fetch(context.Background(), botID, e.cur, provider.FetchOptions{PageSize: 50, MaxWalk: 100})
	if err != nil {
		t.Fatal(err)
	}
	if page.GapWalk || len(page.Entries) != 3 {
		t.Errorf("gap %v, entries %d; want no gap and the 3 new rows", page.GapWalk, len(page.Entries))
	}
}

// TestASetApprovalTimeoutIsTheDeadline: when the person told Semper the
// profile's approvals.timeout, the ask's deadline uses it.
func TestASetApprovalTimeoutIsTheDeadline(t *testing.T) {
	e := newEnv(t)
	e.m.ApprovalTimeout = 10 * time.Minute
	prof := e.a.Profiles()[0]
	prof.ApprovalTimeout = 10 * time.Minute
	e.a.AddProfile(prof)
	e.fetch()
	e.send("n1", "Please clean the build folder.")
	e.clock.Add(3 * time.Second)
	as := asks(e.fetch())
	if len(as) != 1 || as[0].ExpiresAt == nil || !as[0].ExpiresAt.Equal(e.clock.Now().Add(10*time.Minute)) {
		t.Fatalf("asks = %+v, want a deadline 10 min out", as)
	}
	if !hasDetail(as[0], "expires", "Hermes denies it if nobody answers within 10 min (approvals.timeout, as you told Semper).") {
		t.Errorf("details = %+v", as[0].Details)
	}
}

func hasDetail(a *fact.Ask, key, value string) bool {
	for _, d := range a.Details {
		if d.Key == key && d.Value == value {
			return true
		}
	}
	return false
}
