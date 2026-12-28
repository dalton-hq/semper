package routines

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/dalton-hq/semper/internal/fact"
	"github.com/dalton-hq/semper/internal/provider"
	"github.com/dalton-hq/semper/internal/provider/claudeapi"
	rnorm "github.com/dalton-hq/semper/internal/provider/routines/normalize"
	"github.com/dalton-hq/semper/internal/provider/routines/routinesmock"
	"github.com/dalton-hq/semper/internal/secrets"
)

const (
	nightly = "trig_01nightly"
	triage  = "trig_01triage"
	token1  = "sk-ant-oat01-nightly-secret-0123456789"
	token2  = "sk-ant-oat01-triage-secret-9876543210"
)

var start = time.Date(2026, 11, 15, 9, 0, 0, 0, time.UTC)

func newEnv(t *testing.T) (*routinesmock.Server, *Adapter, *secrets.Registry) {
	t.Helper()
	m := routinesmock.NewServer()
	t.Cleanup(m.Close)
	m.AddRoutine(nightly, token1)
	m.AddRoutine(triage, token2)
	reg := secrets.NewRegistry()
	now := start
	a, err := New([]Routine{{ID: nightly, Name: "Nightly review", Token: token1}, {ID: triage, Name: "Alert triage", Token: token2}},
		Options{BaseURL: m.URL(), Policy: claudeapi.Policy{AllowLoopback: true}, Registry: reg, Now: func() time.Time { now = now.Add(time.Second); return now }})
	if err != nil {
		t.Fatal(err)
	}
	return m, a, reg
}

func send(a *Adapter, bot, nonce, text string) (provider.Delivery, error) {
	return a.Send(context.Background(), provider.SendRequest{BotID: bot, Text: text, Nonce: nonce})
}

func fetch(t *testing.T, a *Adapter, bot string, cur provider.Cursor) ([]fact.Fact, provider.Cursor) {
	t.Helper()
	page, err := a.Fetch(context.Background(), bot, cur, provider.FetchOptions{})
	if err != nil {
		t.Fatal(err)
	}
	var out []fact.Fact
	for _, e := range page.Entries {
		if e.Provider != ID || e.BotID != bot || e.Seq == nil {
			t.Errorf("entry %+v", e)
		}
		out = append(out, rnorm.Entry(e.JSON, start))
	}
	return out, page.Next
}

// TestRoutinesAreAgentsThatOnlyStart: each routine is an agent. Semper says
// plainly that it can only start it, and never shows it as broken or busy.
func TestRoutinesAreAgentsThatOnlyStart(t *testing.T) {
	_, a, _ := newEnv(t)
	bots, err := a.ListBots(context.Background())
	if err != nil || len(bots) != 2 {
		t.Fatalf("bots = %+v, %v", bots, err)
	}
	b := bots[0]
	if b.ID != nightly || b.Name != "Nightly review" || b.Title != "Claude Code routine" || len(b.Raw) == 0 || b.Running || b.AwaitingUser {
		t.Errorf("bot = %+v", b)
	}
	if !strings.Contains(b.Description, "Semper starts this routine with what you type") || !strings.Contains(b.Description, "cannot read") {
		t.Errorf("description = %q", b.Description)
	}
	if err := a.Connect(context.Background()); err != nil {
		t.Errorf("connect = %v", err)
	}
	if facts, _ := fetch(t, a, nightly, provider.Cursor{}); len(facts) != 0 {
		t.Errorf("a routine Semper never started has history: %+v", facts)
	}
	c := a.Capabilities()
	if !c.ListBots || !c.Send || c.ReadHistory || c.LiveStatus || c.Approvals || len(c.Asks) != 0 {
		t.Errorf("capabilities = %+v", c)
	}
}

func TestASendStartsTheRoutineWithTheText(t *testing.T) {
	m, a, _ := newEnv(t)
	if d, err := send(a, nightly, "n1", "Sentry alert SEN-4521 fired in prod."); d != provider.DeliveryAccepted || err != nil {
		t.Fatalf("send = %v, %v", d, err)
	}
	if m.Count() != 1 || m.Fires[0] != (routinesmock.Fire{Routine: nightly, Text: "Sentry alert SEN-4521 fired in prod."}) {
		t.Fatalf("fires = %+v", m.Fires)
	}
	facts, cur := fetch(t, a, nightly, provider.Cursor{})
	if len(facts) != 2 {
		t.Fatalf("facts = %+v", facts)
	}
	if facts[0].Kind != fact.UserMessage || facts[0].Text != "Sentry alert SEN-4521 fired in prod." {
		t.Errorf("prompt = %+v", facts[0])
	}
	if facts[1].Kind != fact.BotMessage || len(facts[1].Links) != 1 || facts[1].Links[0].URL != "https://claude.ai/code/session_mock0001" ||
		!strings.Contains(facts[1].Text, "Open in Claude") {
		t.Errorf("fired = %+v", facts[1])
	}
	if again, _ := fetch(t, a, nightly, cur); len(again) != 0 {
		t.Errorf("nothing new, got %+v", again)
	}
	if other, _ := fetch(t, a, triage, provider.Cursor{}); len(other) != 0 {
		t.Errorf("the other routine got %+v", other)
	}
	bots, _ := a.ListBots(context.Background())
	if bots[0].LastActivityAt.IsZero() || bots[0].Running {
		t.Errorf("after a start: %+v", bots[0])
	}
}

// TestEveryRefusalSaysWhatToDo: Claude's refusals come back in plain words,
// and none of them is retried on its own.
func TestEveryRefusalSaysWhatToDo(t *testing.T) {
	for _, tt := range []struct {
		name  string
		setup func(m *routinesmock.Server)
		text  string
		want  string
	}{
		{"paused", func(m *routinesmock.Server) { m.Pause(nightly) }, "go", "paused"},
		{"wrong token", func(m *routinesmock.Server) { m.AddRoutine(nightly, "sk-ant-oat01-rotated") }, "go", "token"},
		{"gone", func(m *routinesmock.Server) { m.AddRoutine("trig_other", "x") }, "go", ""},
		{"hourly limit", func(m *routinesmock.Server) { m.Limit(nightly, 0) }, "go", "hourly limit"},
		{"too long", func(*routinesmock.Server) {}, strings.Repeat("a", 65537), "65,536"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			m, a, _ := newEnv(t)
			tt.setup(m)
			bot := nightly
			if tt.name == "gone" {
				a.AddRoutine(Routine{ID: "trig_01gone", Name: "Gone", Token: "sk-ant-oat01-gone"})
				bot, tt.want = "trig_01gone", "does not know this routine"
			}
			d, err := send(a, bot, "n1", tt.text)
			if d != provider.DeliveryRejected || err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("send = %v, %v; want rejected with %q", d, err, tt.want)
			}
			if s, _ := a.SendStatus(context.Background(), bot, "n1"); s == provider.DeliveryNotFound || s == provider.DeliveryAccepted {
				t.Errorf("status = %v", s)
			}
			if m.Count() != 0 {
				t.Errorf("fires = %+v", m.Fires)
			}
		})
	}
}

// TestAStartIsNeverSentTwice: the fire endpoint has no idempotency key, so
// an unclear start is never sent again. Only a connection that never opened
// may be retried.
func TestAStartIsNeverSentTwice(t *testing.T) {
	ctx := context.Background()
	m, a, _ := newEnv(t)
	m.FailNext(500)
	if d, err := send(a, nightly, "n1", "one"); d != provider.DeliveryUnknown || err == nil {
		t.Fatalf("send on a 500 = %v, %v", d, err)
	}
	if s, _ := a.SendStatus(ctx, nightly, "n1"); s != provider.DeliveryUnknown {
		t.Errorf("status after a 500 = %v, want unknown", s)
	}
	m.LoseNextAnswer()
	if d, _ := send(a, nightly, "n2", "two"); d != provider.DeliveryUnknown {
		t.Fatalf("send with a lost answer = %v", d)
	}
	if s, _ := a.SendStatus(ctx, nightly, "n2"); s != provider.DeliveryUnknown {
		t.Errorf("status after a lost answer = %v, want unknown", s)
	}
	if m.Count() != 1 {
		t.Errorf("fires = %+v", m.Fires)
	}
	// After a restart Semper knows nothing about the nonce: unknown.
	_, b, _ := newEnv(t)
	if s, _ := b.SendStatus(ctx, nightly, "n2"); s != provider.DeliveryUnknown {
		t.Errorf("status after a restart = %v", s)
	}
	// A connection that never opened sent nothing: it may be sent again. (A
	// kept-alive connection that breaks is unknown: the server may have it.)
	down, c, _ := newEnv(t)
	down.Close()
	if d, _ := send(c, nightly, "n3", "three"); d == provider.DeliveryAccepted {
		t.Fatal("accepted with the server down")
	}
	if s, _ := c.SendStatus(ctx, nightly, "n3"); s != provider.DeliveryNotFound {
		t.Errorf("status after a refused connection = %v, want not found", s)
	}
}

// TestSecurityRoutineTokensStayWithTheirRoutine: each token goes only to
// Anthropic's API and only for its routine, is registered for redaction, and
// never shows in an error, a printed adapter or a raw entry.
func TestSecurityRoutineTokensStayWithTheirRoutine(t *testing.T) {
	m, a, reg := newEnv(t)
	for _, tok := range []string{token1, token2} {
		if strings.Contains(reg.Scrub(tok), tok) {
			t.Errorf("token not registered for redaction")
		}
	}
	m.AddRoutine(triage, "sk-ant-oat01-different") // the triage token no longer matches
	_, err := send(a, triage, "n1", "x")
	if err == nil {
		t.Fatal("want a refusal")
	}
	if _, err := send(a, nightly, "n2", "y"); err != nil {
		t.Fatalf("the nightly token must still work: %v", err)
	}
	page, _ := a.Fetch(context.Background(), nightly, provider.Cursor{}, provider.FetchOptions{})
	all := fmt.Sprintf("%v %+v %#v %v", err, a, a, page)
	for _, e := range page.Entries {
		all += string(e.JSON)
	}
	for _, tok := range []string{token1, token2} {
		if strings.Contains(all, tok) {
			t.Errorf("a token leaked: %s", all)
		}
	}
	if _, err := New([]Routine{{ID: nightly, Name: "x", Token: token1}}, Options{BaseURL: "https://evil.com", Registry: secrets.NewRegistry()}); !errors.Is(err, claudeapi.ErrHostNotAllowed) {
		t.Errorf("New with another host = %v", err)
	}
	if _, err := New([]Routine{{ID: "routine_1", Name: "x", Token: token1}}, Options{Registry: secrets.NewRegistry()}); err == nil {
		t.Error("New took a routine id that is not trig_")
	}
}
