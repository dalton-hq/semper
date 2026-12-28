package connector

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
)

func TestPlatformsArePathsAndProviders(t *testing.T) {
	cases := []struct {
		p         Platform
		path      string
		auth      Auth
		back      Back
		openURL   string
		redirects map[string]bool
	}{
		{GrokBot, "/mcp", AuthKey, BackWebhook, "", nil},
		{Duet, "/mcp/duet", AuthOAuth, BackHeld, "https://claude.ai/duet", map[string]bool{
			"https://claude.ai/api/mcp/auth_callback": true, "https://claude.com/api/mcp/auth_callback": true,
			"https://evil.example/cb": false, "http://claude.ai/api/mcp/auth_callback": false, "https://claude.ai:8443/x": false,
			"https://claude.ai.evil.example/x": false, "https://u:p@claude.ai/x": false, "https://claude.ai/x#frag": false,
		}},
		{Dots, "/mcp/dots", AuthOAuth, BackEvents, "https://chatgpt.com/", map[string]bool{
			"https://chatgpt.com/connector_platform_oauth_redirect": true, "https://chatgpt.com/connector/oauth/abc": true,
			"https://claude.ai/api/mcp/auth_callback": false, "javascript:alert(1)": false,
		}},
		// Muse's callbacks: the one its published client document names
		// (muse.ai/oauth/client.json) and the one it registers with.
		{Muse, "/mcp/muse", AuthOAuth, BackHeld, "https://muse.ai/", map[string]bool{
			"https://muse.ai/api/hatch/oauth/callback": true, "https://agent.meta.ai/api/hatch/oauth/callback": true,
			"https://www.facebook.com/cb": false, "https://meta.ai/cb": false, "https://muse.ai.evil.example/cb": false,
			"http://muse.ai/api/hatch/oauth/callback": false, "http://127.0.0.1:53111/callback": false,
		}},
		// Rakazo runs where the person put it, so its callback is any https
		// address or this computer, always at the path its docs give.
		{Rakazo, "/mcp/rakazo", AuthOAuth, BackHeld, "", map[string]bool{
			"https://app.rakazo.com/mcp/oauth/callback": true, "https://bots.example.org/mcp/oauth/callback": true,
			"https://rakazo.tail1.ts.net:8443/mcp/oauth/callback": true, "http://127.0.0.1:5173/mcp/oauth/callback": true,
			"http://localhost:5173/mcp/oauth/callback": true, "http://192.168.1.20:5173/mcp/oauth/callback": false,
			"https://claude.ai/api/mcp/auth_callback": false, "https://bots.example.org/": false,
			"https://bots.example.org/mcp/oauth/callback/../../x": false, "https://bots.example.org/mcp/oauth/callback?next=x": false,
			"https://u:p@bots.example.org/mcp/oauth/callback": false, "https://bots.example.org/mcp/oauth/callback#x": false,
		}},
		{Other, "/mcp/other", AuthOAuth, BackHeld, "", map[string]bool{
			"https://any.example/cb": true, "http://127.0.0.1:53111/callback": true, "http://localhost:9/cb": true,
			"http://evil.example/cb": false, "ftp://x/y": false,
		}},
	}
	for _, c := range cases {
		t.Run(string(c.p.ID), func(t *testing.T) {
			if c.p.Path() != c.path || c.p.Auth != c.auth || c.p.Back != c.back || c.p.OpenURL != c.openURL {
				t.Fatalf("%+v", c.p)
			}
			if got, ok := ByPath(c.path); !ok || got.ID != c.p.ID {
				t.Fatalf("ByPath(%s) = %v", c.path, got.ID)
			}
			if got, ok := ByID(c.p.ID); !ok || got.Path() != c.path {
				t.Fatalf("ByID(%s)", c.p.ID)
			}
			for raw, want := range c.redirects {
				if got := c.p.AllowsRedirect(raw); got != want {
					t.Errorf("AllowsRedirect(%q) = %v, want %v", raw, got, want)
				}
			}
		})
	}
	if _, ok := ByPath("/mcp/nope"); ok {
		t.Fatal("an unknown path is no platform")
	}
	if _, ok := BySlug(""); ok {
		t.Fatal("Grok Bot signs in with its key, not OAuth")
	}
	if Dots.Resource("https://mac.tail1.ts.net") != "https://mac.tail1.ts.net/mcp/dots" || Dots.Issuer("https://mac.tail1.ts.net") != "https://mac.tail1.ts.net/oauth/dots" {
		t.Fatal("resource and issuer")
	}
}

func TestMetadataDocumentsOnlyFromThePlatformsHosts(t *testing.T) {
	cases := map[string]bool{
		"https://chatgpt.com/oauth/client.json":        true,
		"https://chatgpt.com":                          false, // no path
		"https://chatgpt.com/":                         false,
		"http://chatgpt.com/oauth/client.json":         false,
		"https://chatgpt.com:8443/oauth/client.json":   false,
		"https://evil.example/oauth/client.json":       false,
		"https://chatgpt.com.evil.example/client.json": false,
	}
	for raw, want := range cases {
		if got := Dots.AllowsMetadata(raw); got != want {
			t.Errorf("Dots.AllowsMetadata(%q) = %v, want %v", raw, got, want)
		}
	}
	for raw, want := range map[string]bool{
		"https://muse.ai/oauth/client.json":                   true,
		"https://platform.muse.ai/oauth/client-metadata.json": true,
		"https://muse.ai.evil.example/oauth/client.json":      false,
		"https://chatgpt.com/oauth/client.json":               false,
		"https://www.facebook.com/oauth/client.json":          false,
		"https://user@muse.ai/oauth/client.json":              false,
		"http://muse.ai/oauth/client.json":                    false,
	} {
		if got := Muse.AllowsMetadata(raw); got != want {
			t.Errorf("Muse.AllowsMetadata(%q) = %v, want %v", raw, got, want)
		}
	}
	for _, p := range []Platform{Rakazo, Other} {
		if p.AllowsMetadata("https://chatgpt.com/oauth/client.json") || p.AllowsMetadata("https://app.rakazo.com/oauth/client.json") {
			t.Fatalf("%s registers; Semper fetches nothing for it", p.Name)
		}
	}
}

// fakeWaker is a dot's MCP Events subscription, as the adapter sees it.
type fakeWaker struct {
	mu     sync.Mutex
	subbed map[string]bool
	woke   []string
	result WakeResult
}

func (f *fakeWaker) Subscribed(agent string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.subbed[agent]
}

func (f *fakeWaker) Wake(_ context.Context, agent string) WakeResult {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.woke = append(f.woke, agent)
	return f.result
}

func TestSendHoldsTheWordsAndWakesADot(t *testing.T) {
	ctx := context.Background()
	w := &fakeWaker{subbed: map[string]bool{"dots": true}, result: WakeResult{Sent: true}}
	a, err := New(Dots, []string{"dots", "other-dot"}, Options{Waker: w})
	if err != nil {
		t.Fatal(err)
	}
	var _ provider.HeldWaker = a
	d, err := a.Send(ctx, provider.SendRequest{BotID: "dots", Nonce: "n1", Text: "Book the table for 8"})
	if err != nil || d != provider.DeliveryHeld {
		t.Fatalf("send = %v, %v; want held", d, err)
	}
	// Nothing wakes the dot before the outbox kept the words: a dot that
	// woke at once would find nothing waiting.
	if len(w.woke) != 0 {
		t.Fatalf("woke during Send: %v", w.woke)
	}
	a.Held(ctx, "dots")
	// Without a subscription the words wait, and nothing is posted.
	if d, err := a.Send(ctx, provider.SendRequest{BotID: "other-dot", Nonce: "n2", Text: "hi"}); err != nil || d != provider.DeliveryHeld {
		t.Fatalf("send = %v, %v", d, err)
	}
	a.Held(ctx, "other-dot")
	// A second word before the dot picked up the first is one wake:
	// semper_answers hands over everything that waits.
	if err := a.AnswerAsk(ctx, provider.AnswerRequest{BotID: "dots", EntryID: "ask_1", Action: provider.AnswerCustom, Text: "yes"}); !errors.Is(err, provider.ErrHeld) {
		t.Fatalf("answer = %v, want ErrHeld", err)
	}
	a.Held(ctx, "dots")
	if fmt.Sprint(w.woke) != "[dots]" {
		t.Fatalf("woke %v", w.woke)
	}
	a.PickedUp("dots")
	if err := a.AnswerAsk(ctx, provider.AnswerRequest{BotID: "dots", EntryID: "ask_2", Action: provider.AnswerChoose, Values: []string{"8 pm"}}); !errors.Is(err, provider.ErrHeld) {
		t.Fatalf("answer = %v, want ErrHeld", err)
	}
	a.Held(ctx, "dots")
	if fmt.Sprint(w.woke) != "[dots dots]" {
		t.Fatalf("after a pickup the next word wakes it again: %v", w.woke)
	}
	if st, _ := a.SendStatus(ctx, "dots", "n1"); st != provider.DeliveryHeld {
		t.Fatalf("status %v", st)
	}
	if a.LastWake("dots").Sent != true {
		t.Fatal("the last wake is kept for Settings")
	}
	bots, _ := a.ListBots(ctx)
	if len(bots) != 2 || bots[0].ID != "dots" || !strings.Contains(bots[0].Description, "wakes it") || strings.Contains(bots[1].Description, "wakes it") {
		t.Fatalf("bots %+v", bots)
	}
}

func TestDuetHoldsEverythingAndRefusesWhatItCannotCarry(t *testing.T) {
	ctx := context.Background()
	a, err := New(Duet, nil, Options{})
	if err != nil {
		t.Fatal(err)
	}
	if !a.Saw("duet") || a.Saw("duet") {
		t.Fatal("Saw reports a new agent once")
	}
	caps := a.Capabilities()
	if !caps.Send || !caps.ListBots || caps.ReadHistory || len(caps.Asks[fact.AskChoice]) != 2 {
		t.Fatalf("caps %+v", caps)
	}
	cases := []struct {
		name string
		req  provider.SendRequest
		want string
	}{
		{"unknown agent", provider.SendRequest{BotID: "nobody", Nonce: "a", Text: "hi"}, "does not know"},
		{"a file", provider.SendRequest{BotID: "duet", Nonce: "b", Text: "hi", Attachments: []provider.Attachment{{}}}, "words only"},
		{"too long", provider.SendRequest{BotID: "duet", Nonce: "c", Text: strings.Repeat("x", MaxText+1)}, "at most"},
	}
	for _, c := range cases {
		d, err := a.Send(ctx, c.req)
		if d != provider.DeliveryRejected || err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v, %v", c.name, d, err)
		}
		if st, _ := a.SendStatus(ctx, c.req.BotID, c.req.Nonce); st != provider.DeliveryRejected {
			t.Errorf("%s: status %v", c.name, st)
		}
	}
	if d, err := a.Send(ctx, provider.SendRequest{BotID: "duet", Nonce: "d", Text: "hi"}); d != provider.DeliveryHeld || err != nil {
		t.Fatalf("send %v %v", d, err)
	}
	if err := a.AnswerAsk(ctx, provider.AnswerRequest{BotID: "duet", Action: provider.AnswerApprove}); !errors.Is(err, provider.ErrRefused) {
		t.Fatalf("approve: %v", err)
	}
	if !a.SettlesOnAccept(fact.AskChoice, provider.AnswerChoose) {
		t.Fatal("taking the answer settles the ask")
	}
	bots, _ := a.ListBots(ctx)
	if len(bots) != 1 || bots[0].Title != "Claude Duet" || !strings.Contains(bots[0].Description, "wait in Semper") {
		t.Fatalf("bots %+v", bots)
	}
}

func TestTheRemoteSwitchStopsAPlatform(t *testing.T) {
	ctx := context.Background()
	w := &fakeWaker{subbed: map[string]bool{"dots": true}, result: WakeResult{Sent: true}}
	a, _ := New(Dots, []string{"dots"}, Options{Waker: w})
	var heard []string
	a.OnStopped(func(why string) { heard = append(heard, why) })
	a.SetStops([]provider.Stop{{All: true, Message: "a bug in events"}})
	if a.Capabilities().Send {
		t.Fatal("switched off: no way back")
	}
	if _, err := a.Send(ctx, provider.SendRequest{BotID: "dots", Nonce: "x", Text: "hi"}); err == nil || !strings.Contains(err.Error(), "OpenAI dots") {
		t.Fatalf("send while off: %v", err)
	}
	a.Held(ctx, "dots")
	if len(w.woke) != 0 {
		t.Fatal("nothing is posted while off")
	}
	a.SetStops(nil)
	if len(heard) != 2 || heard[1] != "" {
		t.Fatalf("heard %q", heard)
	}
}

func TestAtMostMaxAgents(t *testing.T) {
	a, _ := New(Other, nil, Options{})
	for i := range MaxAgents {
		if !a.Saw(fmt.Sprintf("a%d", i)) {
			t.Fatalf("agent %d refused", i)
		}
	}
	if a.Knows("one-more") || a.Saw("one-more") {
		t.Fatal("past the cap")
	}
	if !a.Knows("a1") {
		t.Fatal("a known agent stays known")
	}
	if s := fmt.Sprint(a); !strings.Contains(s, "mcp-agent") {
		t.Fatalf("format %q", s)
	}
}

func TestWakeIsPacedPerAgent(t *testing.T) {
	now := time.Date(2026, 12, 13, 9, 0, 0, 0, time.UTC)
	p := NewPacer(30*time.Second, 3, func() time.Time { return now })
	if !p.Take("dots") {
		t.Fatal("first")
	}
	if p.Take("dots") {
		t.Fatal("a second wake within 30 s, before a pickup, is one wake: semper_answers hands over everything")
	}
	if !p.Take("other") {
		t.Fatal("another agent has its own pace")
	}
	p.Reset("dots") // it picked up
	if !p.Take("dots") {
		t.Fatal("after a pickup")
	}
	now = now.Add(31 * time.Second)
	if p.Take("dots") {
		t.Fatal("past the hourly cap of all wakes")
	}
	now = now.Add(time.Hour)
	if !p.Take("dots") {
		t.Fatal("an hour later")
	}
}
