package daemon

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	semperv1 "github.com/dalton-hq/semper/gen/semper/v1"
	"github.com/dalton-hq/semper/internal/official"
	"github.com/dalton-hq/semper/internal/provider/grokofficial"
)

// fakeRoutine is a webhook routine on loopback TLS: never Grok Bot's.
type fakeRoutine struct {
	srv  *httptest.Server
	mu   sync.Mutex
	got  []map[string]any
	auth []string
}

func newFakeRoutine(t *testing.T) *fakeRoutine {
	f := &fakeRoutine{}
	f.srv = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var b map[string]any
		json.NewDecoder(r.Body).Decode(&b)
		f.mu.Lock()
		f.got, f.auth = append(f.got, b), append(f.auth, r.Header.Get("Authorization"))
		f.mu.Unlock()
		io.WriteString(w, "ok")
	}))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeRoutine) calls() []map[string]any {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]map[string]any(nil), f.got...)
}

func mcpClient(t *testing.T, port int, key string) *mcp.ClientSession {
	t.Helper()
	c := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "1"}, nil)
	tr := &mcp.StreamableClientTransport{Endpoint: fmt.Sprintf("http://127.0.0.1:%d%s", port, official.Path),
		HTTPClient: &http.Client{Transport: bearerTransport{key}}, MaxRetries: -1}
	s, err := c.Connect(context.Background(), tr, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

func callTool(t *testing.T, s *mcp.ClientSession, name string, args map[string]any) *mcp.CallToolResult {
	t.Helper()
	res, err := s.CallTool(context.Background(), &mcp.CallToolParams{Name: name, Arguments: args})
	if err != nil || res.IsError {
		t.Fatalf("%s: %v %+v", name, err, res)
	}
	return res
}

// TestOfficialModeEndToEnd: an agent checks in and asks over MCP, the person
// answers in the app, the answer waits in Semper, and the agent picks it up.
// Another agent has a webhook routine: a message to it is one POST.
func TestOfficialModeEndToEnd(t *testing.T) {
	routine := newFakeRoutine(t)
	u, _ := url.Parse(routine.srv.URL)
	// A free port, never the default 7725: a running Semper may hold it.
	store := NewMemOfficialStore(OfficialSettings{On: true, Port: freePort(t), Agents: []OfficialAgentSettings{
		{Key: "herald", WebhookURL: routine.srv.URL + "/r/aut_1"}}}, "semper_mcp_test_key")
	store.SetWebhookKey("herald", "rk_routine_key")
	ports := make(chan int, 1)
	r := start(t, shortDir(t), func(o *Options) {
		o.Official = &OfficialOptions{Store: store,
			Adapter: grokofficial.Options{Policy: grokofficial.Policy{Domains: []string{u.Hostname()}, Port: u.Port()}, Client: routine.srv.Client()},
			Tailscale: func(context.Context) official.Tailscale {
				return official.Tailscale{Installed: true, LoggedIn: true, DNSName: "mac.tail1.ts.net"}
			},
			Listening: func(port int, _ string) { ports <- port }}
	})
	var port int
	select {
	case port = <-ports:
	case <-time.After(15 * time.Second):
		t.Fatal("the MCP server never listened")
	}
	client := apiClient(r, signIn(t, r))
	ctx := context.Background()

	setup, err := client.GetOfficialSetup(ctx, connect.NewRequest(&semperv1.GetOfficialSetupRequest{CheckTailscale: true}))
	if err != nil {
		t.Fatal(err)
	}
	st := setup.Msg.Setup
	if !st.On || int(st.Port) != port || !st.HasKey || st.ConnectorUrl != "https://mac.tail1.ts.net/mcp" || st.ServeCommand != fmt.Sprintf("tailscale serve --bg %d", port) {
		t.Errorf("setup = %+v", st)
	}

	// The app's API is not on the MCP port, and the MCP door needs its key.
	res, err := http.Post(fmt.Sprintf("http://127.0.0.1:%d/semper.v1.SemperService/GetSnapshot", port), "application/json", strings.NewReader("{}"))
	if err != nil || res.StatusCode != http.StatusNotFound {
		t.Errorf("the app's API on the MCP port: %v %v", res, err)
	}

	s := mcpClient(t, port, "semper_mcp_test_key")
	callTool(t, s, "semper_checkin", map[string]any{"agent": "blog", "run_title": "Daily post"})
	ask := callTool(t, s, "semper_ask", map[string]any{"agent": "blog", "question": "Publish it?", "options": []string{"Publish", "Hold"}})
	b, _ := json.Marshal(ask.StructuredContent)
	var out struct {
		AskID string `json:"ask_id"`
	}
	json.Unmarshal(b, &out)

	snap := waitFor(t, client, "the official agent and its ask", func(s *semperv1.GetSnapshotResponse) bool {
		for _, in := range s.Interrupts {
			if in.BotKey == "grokbot-official:blog" && in.Ask != nil {
				return hasBot(s, "grokbot-official:blog") && hasBot(s, "grokbot-official:herald")
			}
		}
		return false
	})
	var askInt *semperv1.Interrupt
	for _, in := range snap.Interrupts {
		if in.BotKey == "grokbot-official:blog" {
			askInt = in
		}
	}
	for _, bot := range snap.Bots {
		if bot.BotKey == "grokbot-official:blog" && bot.Route != "pickup" {
			t.Errorf("blog's route = %q", bot.Route)
		}
		if bot.BotKey == "grokbot-official:herald" && bot.Route != "webhook" {
			t.Errorf("herald's route = %q", bot.Route)
		}
	}
	if _, err := client.AnswerAsk(ctx, connect.NewRequest(&semperv1.AnswerAskRequest{InterruptId: askInt.Id, Action: semperv1.AskAction_ASK_ACTION_CHOOSE,
		Values: []string{"Publish"}, ClientRequestId: "a1"})); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(15 * time.Second)
	for {
		res := callTool(t, s, "semper_answers", map[string]any{"agent": "blog"})
		b, _ := json.Marshal(res.StructuredContent)
		var got struct {
			Items []struct {
				Text  string `json:"text"`
				AskID string `json:"ask_id"`
			} `json:"items"`
		}
		json.Unmarshal(b, &got)
		if len(got.Items) == 1 {
			if got.Items[0].Text != "Publish" || got.Items[0].AskID != out.AskID {
				t.Errorf("handed over %+v", got.Items)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the answer never waited for the agent")
		}
		time.Sleep(100 * time.Millisecond)
	}

	// A message to an agent with no routine waits in Semper until it picks it
	// up: the outbox keeps it as held (migration 0026 lets it).
	if _, err := client.SendPrompt(ctx, connect.NewRequest(&semperv1.SendPromptRequest{BotKey: "grokbot-official:blog", Text: "Add a summary", ClientRequestId: "h1"})); err != nil {
		t.Fatal(err)
	}
	deadline = time.Now().Add(15 * time.Second)
	for {
		res := callTool(t, s, "semper_answers", map[string]any{"agent": "blog"})
		if b, _ := json.Marshal(res.StructuredContent); strings.Contains(string(b), "Add a summary") {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the held message never reached the agent")
		}
		time.Sleep(100 * time.Millisecond)
	}

	// A message to an agent with a webhook routine is one POST with its key.
	if _, err := client.SendPrompt(ctx, connect.NewRequest(&semperv1.SendPromptRequest{BotKey: "grokbot-official:herald", Text: "Ship it", ClientRequestId: "s1"})); err != nil {
		t.Fatal(err)
	}
	deadline = time.Now().Add(15 * time.Second)
	for len(routine.calls()) == 0 {
		if time.Now().After(deadline) {
			t.Fatal("the routine never got the message")
		}
		time.Sleep(50 * time.Millisecond)
	}
	if got := routine.calls(); len(got) != 1 || got[0]["text"] != "Ship it" || got[0]["kind"] != "message" || routine.auth[0] != "Bearer rk_routine_key" {
		t.Errorf("routine got %v with %v", got, routine.auth)
	}

	// Turned off: the door closes and the key is forgotten.
	if _, err := client.TurnOffOfficial(ctx, connect.NewRequest(&semperv1.TurnOffOfficialRequest{})); err != nil {
		t.Fatal(err)
	}
	if k, _ := store.Key(); k != "" {
		t.Error("the key was kept")
	}
	if _, err := http.Post(fmt.Sprintf("http://127.0.0.1:%d%s", port, official.Path), "application/json", strings.NewReader("{}")); err == nil {
		t.Error("the MCP server still answers")
	}
	// On again: a new key, shown once.
	on, err := client.SetUpOfficial(ctx, connect.NewRequest(&semperv1.SetUpOfficialRequest{}))
	if err != nil || !strings.HasPrefix(on.Msg.Key, official.KeyPrefix) || on.Msg.Key == "semper_mcp_test_key" {
		t.Fatalf("on again = %+v, %v", on, err)
	}
	again, _ := client.GetOfficialSetup(ctx, connect.NewRequest(&semperv1.GetOfficialSetupRequest{}))
	if b, _ := json.Marshal(again.Msg); strings.Contains(string(b), on.Msg.Key) {
		t.Error("the key was shown twice")
	}
}

func TestTheDemoScoutReportsThroughTheServer(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	opt := OfficialDemo(ctx, nil)
	ports := make(chan int, 1)
	inner := opt.Listening
	opt.Listening = func(port int, key string) { ports <- port; _ = inner }
	r := start(t, shortDir(t), func(o *Options) { o.Official = opt })
	port := <-ports
	go runScout(ctx, port, DemoOfficialKey, nil, 20*time.Millisecond)
	client := apiClient(r, signIn(t, r))
	waitFor(t, client, "scout's report and ask", func(s *semperv1.GetSnapshotResponse) bool {
		for _, in := range s.Interrupts {
			if in.BotKey == "grokbot-official:scout" && in.Ask != nil && len(in.Ask.Options) == 3 {
				return true
			}
		}
		return false
	})
}

// TestTheDemoStartsScoutItself: the demo's other agents open the door before
// official mode has its key, and scout still gets in, as it is started.
func TestTheDemoStartsScoutItself(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	r := start(t, shortDir(t), func(o *Options) { o.Official = OfficialDemo(ctx, nil) })
	client := apiClient(r, signIn(t, r))
	waitFor(t, client, "scout's first run", func(s *semperv1.GetSnapshotResponse) bool {
		return slices.ContainsFunc(append(s.OpenRuns, s.RecentRuns...), func(r *semperv1.Run) bool { return r.BotKey == "grokbot-official:scout" })
	})
}

// TestTheRemoteSwitchForOfficialModeStopsItsServerAndItsSends: a release
// line naming grokbot-official switches official mode off: its MCP server
// stops listening and nothing goes to a routine, until a later release drops
// the line, or while the person has the version check off. A line naming
// another provider leaves official mode alone (DECISIONS 181).
func TestTheRemoteSwitchForOfficialModeStopsItsServerAndItsSends(t *testing.T) {
	routine := newFakeRoutine(t)
	u, _ := url.Parse(routine.srv.URL)
	// A free port, never the default 7725: a running Semper may hold it.
	store := NewMemOfficialStore(OfficialSettings{On: true, Port: freePort(t), Agents: []OfficialAgentSettings{
		{Key: "herald", WebhookURL: routine.srv.URL + "/r/aut_1"}}}, "semper_mcp_test_key")
	store.SetWebhookKey("herald", "rk_routine_key")
	ports := make(chan int, 4)
	vs := &fakeVersions{enabled: true}
	r := start(t, shortDir(t), func(o *Options) {
		o.Versions = vs
		o.Official = &OfficialOptions{Store: store,
			Adapter:   grokofficial.Options{Policy: grokofficial.Policy{Domains: []string{u.Hostname()}, Port: u.Port()}, Client: routine.srv.Client()},
			Listening: func(port int, _ string) { ports <- port }}
	})
	var port int
	select {
	case port = <-ports:
	case <-time.After(15 * time.Second):
		t.Fatal("the MCP server never listened")
	}
	client := apiClient(r, signIn(t, r))
	ctx := context.Background()
	official := func() *semperv1.ProviderStatus {
		res, err := client.GetProviderStatus(ctx, connect.NewRequest(&semperv1.GetProviderStatusRequest{}))
		if err != nil {
			t.Fatal(err)
		}
		for _, p := range res.Msg.Providers {
			if p.Provider == "grokbot-official" {
				return p
			}
		}
		return nil
	}
	door := func() (int, error) {
		res, err := http.Post(fmt.Sprintf("http://127.0.0.1:%d/mcp", port), "application/json", strings.NewReader("{}"))
		if err != nil {
			return 0, err
		}
		res.Body.Close()
		return res.StatusCode, nil
	}
	send := func(id string) {
		t.Helper()
		if _, err := client.SendPrompt(ctx, connect.NewRequest(&semperv1.SendPromptRequest{BotKey: "grokbot-official:herald", Text: "Ship it", ClientRequestId: id})); err != nil {
			t.Fatal(err)
		}
	}
	waitFor(t, client, "herald", func(s *semperv1.GetSnapshotResponse) bool { return hasBot(s, "grokbot-official:herald") })

	// Another provider's line is not official mode's, and one Semper cannot
	// stop shows no stop.
	vs.hear(map[string]string{"openai-dots": "not this one", "claude": "not ours to stop here"})
	if st := official(); st == nil || st.Health == semperv1.ProviderHealth_PROVIDER_HEALTH_STOPPED || len(st.Stops) > 0 {
		t.Fatalf("official mode after another line = %+v", st)
	}
	if code, err := door(); err != nil || code != http.StatusUnauthorized {
		t.Fatalf("the MCP door after another line = %d, %v; want it listening (401 without a key)", code, err)
	}
	send("s1")
	waitStatus(t, "the message reached the routine", func() bool { return len(routine.calls()) == 1 })

	// Its own line: the server stops and nothing goes out.
	vs.hear(map[string]string{"grokbot-official": "Grok Bot asked us to pause"})
	st := official()
	if st == nil || st.Health != semperv1.ProviderHealth_PROVIDER_HEALTH_STOPPED || st.Reason != "remote" || len(st.Stops) != 1 ||
		st.Stops[0].Message != "Grok Bot asked us to pause" || st.Stops[0].CanAllowAgain {
		t.Fatalf("official mode's status = %+v", st)
	}
	waitStatus(t, "the MCP server stopped listening", func() bool { _, err := door(); return err != nil })
	send("s2")
	time.Sleep(400 * time.Millisecond)
	if n := len(routine.calls()); n != 1 {
		t.Fatalf("%d requests reached the routine, want only the one from before the switch", n)
	}
	if _, err := client.AllowProviderAgain(ctx, connect.NewRequest(&semperv1.AllowProviderAgainRequest{Provider: "grokbot-official", Scope: "all"})); err == nil {
		t.Error("the person turned the remote switch back on")
	}

	// The person turns the check off: the switch cannot reach this Semper, so it does not apply.
	if _, err := client.SetVersionCheck(ctx, connect.NewRequest(&semperv1.SetVersionCheckRequest{Enabled: false})); err != nil {
		t.Fatal(err)
	}
	waitStatus(t, "the switch no longer applies", func() bool {
		st := official()
		_, err := door()
		return st.Health != semperv1.ProviderHealth_PROVIDER_HEALTH_STOPPED && len(st.Stops) == 0 && err == nil
	})
	// On again: it applies again, until a release drops the line.
	if _, err := client.SetVersionCheck(ctx, connect.NewRequest(&semperv1.SetVersionCheckRequest{Enabled: true})); err != nil {
		t.Fatal(err)
	}
	if st := official(); st.Reason != "remote" {
		t.Fatalf("status with the check on again = %v %q", st.Health, st.Reason)
	}

	// A later release drops the line: the server listens again, on the same port.
	vs.hear(map[string]string{})
	waitStatus(t, "official mode back on", func() bool {
		st := official()
		code, err := door()
		return st != nil && st.Health != semperv1.ProviderHealth_PROVIDER_HEALTH_STOPPED && len(st.Stops) == 0 && err == nil && code == http.StatusUnauthorized
	})
	send("s3")
	waitStatus(t, "sends go again", func() bool { return len(routine.calls()) == 2 })
}
