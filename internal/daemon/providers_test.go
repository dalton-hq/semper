package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect"

	semperv1 "github.com/dalton-hq/semper/gen/semper/v1"
	"github.com/dalton-hq/semper/internal/api"
	"github.com/dalton-hq/semper/internal/provider"
	"github.com/dalton-hq/semper/internal/provider/hermes/hermesmock"
)

// fakeProvider is a second provider with one agent and one entry, so a test
// can see two providers polled side by side.
type fakeProvider struct {
	id  provider.ID
	bot string

	mu    sync.Mutex
	sends []provider.SendRequest
}

func (f *fakeProvider) ID() provider.ID { return f.id }
func (f *fakeProvider) Capabilities() provider.Capabilities {
	return provider.Capabilities{ListBots: true, ReadHistory: true, Send: true}
}
func (f *fakeProvider) Connect(context.Context) error { return nil }
func (f *fakeProvider) ListBots(context.Context) ([]provider.Bot, error) {
	return []provider.Bot{{ID: f.bot, Name: "Night owl", Raw: json.RawMessage(`{}`)}}, nil
}
func (f *fakeProvider) Fetch(_ context.Context, botID string, cur provider.Cursor, _ provider.FetchOptions) (provider.Page, error) {
	if !cur.Empty() {
		return provider.Page{Next: cur}, nil
	}
	seq := int64(1)
	raw := json.RawMessage(fmt.Sprintf(`{"id":"%s-1","text":"hello"}`, botID))
	e := provider.RawEntry{Provider: f.id, BotID: botID, EntryID: botID + "-1", Seq: &seq, JSON: raw}
	return provider.Page{Entries: []provider.RawEntry{e}, Next: provider.Cursor{LastEntryID: e.EntryID, LastSeq: &seq}}, nil
}
func (f *fakeProvider) Send(_ context.Context, req provider.SendRequest) (provider.Delivery, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.sends = append(f.sends, req)
	return provider.DeliveryAccepted, nil
}
func (f *fakeProvider) SendStatus(context.Context, string, string) (provider.Delivery, error) {
	return provider.DeliveryAccepted, nil
}
func (f *fakeProvider) sent() []provider.SendRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]provider.SendRequest(nil), f.sends...)
}

// waitFor polls the snapshot until ok holds.
func waitFor(t *testing.T, client interface {
	GetSnapshot(context.Context, *connect.Request[semperv1.GetSnapshotRequest]) (*connect.Response[semperv1.GetSnapshotResponse], error)
}, what string, ok func(*semperv1.GetSnapshotResponse) bool) *semperv1.GetSnapshotResponse {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for {
		snap, err := client.GetSnapshot(context.Background(), connect.NewRequest(&semperv1.GetSnapshotRequest{}))
		if err != nil {
			t.Fatal(err)
		}
		if ok(snap.Msg) {
			return snap.Msg
		}
		if time.Now().After(deadline) {
			t.Fatalf("after 15 s: %s; bots %d, providers %v", what, len(snap.Msg.Bots), snap.Msg.Providers)
		}
		time.Sleep(100 * time.Millisecond)
	}
}

func hasBot(s *semperv1.GetSnapshotResponse, key string) bool {
	for _, b := range s.Bots {
		if b.BotKey == key {
			return true
		}
	}
	return false
}

func providerOK(s *semperv1.GetSnapshotResponse, id string) bool {
	for _, p := range s.Providers {
		if p.Provider == id && p.Health == semperv1.ProviderHealth_PROVIDER_HEALTH_OK {
			return true
		}
	}
	return false
}

// TestTwoProvidersRunSideBySide: Claude and a second provider are read at
// the same time, each with its own poller and its own status, and a send
// goes to the provider that owns the agent.
func TestTwoProvidersRunSideBySide(t *testing.T) {
	other := &fakeProvider{id: "other", bot: "o1"}
	r := start(t, shortDir(t), func(o *Options) {
		o.Providers = append(o.Providers, ProviderSpec{Provider: other, CredentialSource: "keychain", Address: "http://127.0.0.1:8642"})
	})
	client := apiClient(r, signIn(t, r))
	snap := waitFor(t, client, "bots and an ok status from both providers", func(s *semperv1.GetSnapshotResponse) bool {
		return hasBot(s, supportBot) && hasBot(s, "other:o1") && providerOK(s, "claude") && providerOK(s, "other")
	})
	for _, p := range snap.Providers {
		if p.Provider == "other" && (p.CredentialSource != "keychain" || p.Address != "http://127.0.0.1:8642") {
			t.Errorf("other's status = %+v, want its own source and address", p)
		}
	}

	if _, err := client.SendPrompt(context.Background(), connect.NewRequest(&semperv1.SendPromptRequest{BotKey: "other:o1", Text: "status?", ClientRequestId: "r1"})); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(10 * time.Second)
	for len(other.sent()) == 0 {
		if time.Now().After(deadline) {
			t.Fatal("the send never reached the provider that owns the agent")
		}
		time.Sleep(50 * time.Millisecond)
	}
	if s := other.sent()[0]; s.BotID != "o1" || s.Text != "status?" {
		t.Errorf("send = %+v", s)
	}
}

// followingProvider follows its agent live: once asked, it says the agent
// changed, as Hermes does when an approval appears.
type followingProvider struct {
	fakeProvider
	wake    chan struct{}
	started chan struct{}
	stopped chan struct{}

	fmu     sync.Mutex
	fetched int
}

func (f *followingProvider) Fetch(ctx context.Context, botID string, cur provider.Cursor, o provider.FetchOptions) (provider.Page, error) {
	f.fmu.Lock()
	f.fetched++
	f.fmu.Unlock()
	return f.fakeProvider.Fetch(ctx, botID, cur, o)
}

func (f *followingProvider) fetches() int {
	f.fmu.Lock()
	defer f.fmu.Unlock()
	return f.fetched
}

func (f *followingProvider) Follow(ctx context.Context, changed func(botID string)) {
	close(f.started)
	for {
		select {
		case <-f.wake:
			changed(f.bot)
		case <-ctx.Done():
			close(f.stopped)
			return
		}
	}
}

// TestAFollowerRunsBesideItsPoller: a provider that follows its agents live
// runs while the provider runs, a change it reports is read at once, and it
// stops with the provider (DECISIONS 099).
func TestAFollowerRunsBesideItsPoller(t *testing.T) {
	f := &followingProvider{fakeProvider: fakeProvider{id: "live", bot: "l1"}, wake: make(chan struct{}),
		started: make(chan struct{}), stopped: make(chan struct{})}
	r := start(t, shortDir(t), func(o *Options) {
		o.Providers = append(o.Providers, ProviderSpec{Provider: f, CredentialSource: "keychain"})
	})
	client := apiClient(r, signIn(t, r))
	waitFor(t, client, "the live agent", func(s *semperv1.GetSnapshotResponse) bool { return hasBot(s, "live:l1") })
	select {
	case <-f.started:
	case <-time.After(5 * time.Second):
		t.Fatal("Follow never started")
	}
	time.Sleep(300 * time.Millisecond) // the first reads are done; the agent is cold now
	before := f.fetches()
	f.wake <- struct{}{}
	deadline := time.Now().Add(5 * time.Second)
	for f.fetches() == before {
		if time.Now().After(deadline) {
			t.Fatal("a change the follower reported was not read")
		}
		time.Sleep(20 * time.Millisecond)
	}
	r.cancel()
	select {
	case <-f.stopped:
	case <-time.After(5 * time.Second):
		t.Fatal("Follow did not stop with the daemon")
	}
}

// fakeConnector stands in for the CLI's Hermes connector: it checks the key
// and hands back the provider to start.
type fakeConnector struct {
	prov    provider.Provider
	gone    []provider.ID
	refuse  bool
	lastKey string
}

func (c *fakeConnector) Connect(_ context.Context, req api.ConnectRequest) (ProviderSpec, error) {
	c.lastKey = req.APIKey
	if c.refuse {
		return ProviderSpec{}, errors.New("Hermes refused the key " + req.APIKey)
	}
	return ProviderSpec{Provider: c.prov, CredentialSource: "keychain", Address: req.BaseURL, Workspace: req.WorkspaceID}, nil
}

func (c *fakeConnector) Disconnect(_ context.Context, p provider.ID, _ string) (*ProviderSpec, error) {
	c.gone = append(c.gone, p)
	return nil, nil
}

// TestConnectingAProviderStartsItWithoutARestart: ConnectProvider starts
// polling at once, and DisconnectProvider stops it and forgets the key.
func TestConnectingAProviderStartsItWithoutARestart(t *testing.T) {
	conn := &fakeConnector{prov: &fakeProvider{id: "hermes", bot: "default"}}
	r := start(t, shortDir(t), func(o *Options) { o.Connector = conn })
	client := apiClient(r, signIn(t, r))

	res, err := client.ConnectProvider(context.Background(), connect.NewRequest(&semperv1.ConnectProviderRequest{
		Provider: "hermes", BaseUrl: "http://127.0.0.1:8642", ApiKey: "hk-test-key-1234"}))
	if err != nil {
		t.Fatal(err)
	}
	if res.Msg.Status.GetProvider() != "hermes" || res.Msg.Status.GetAddress() != "http://127.0.0.1:8642" {
		t.Errorf("status = %+v", res.Msg.Status)
	}
	waitFor(t, client, "the connected provider's agent", func(s *semperv1.GetSnapshotResponse) bool {
		return hasBot(s, "hermes:default") && providerOK(s, "hermes")
	})

	if _, err := client.DisconnectProvider(context.Background(), connect.NewRequest(&semperv1.DisconnectProviderRequest{Provider: "hermes"})); err != nil {
		t.Fatal(err)
	}
	if len(conn.gone) != 1 || conn.gone[0] != "hermes" {
		t.Errorf("disconnected = %v, want hermes", conn.gone)
	}
	st, err := client.GetProviderStatus(context.Background(), connect.NewRequest(&semperv1.GetProviderStatusRequest{}))
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range st.Msg.Providers {
		if p.Provider == "hermes" && p.CredentialSource != "" {
			t.Errorf("hermes still runs after disconnect: %+v", p)
		}
	}
}

// TestSecurityConnectNeverEchoesTheKey: a refusal names what went wrong but
// never the key, even when the connector's error carries it.
func TestSecurityConnectNeverEchoesTheKey(t *testing.T) {
	const key = "hk-very-secret-5678"
	conn := &fakeConnector{refuse: true}
	r := start(t, shortDir(t), func(o *Options) { o.Connector = conn })
	client := apiClient(r, signIn(t, r))
	_, err := client.ConnectProvider(context.Background(), connect.NewRequest(&semperv1.ConnectProviderRequest{
		Provider: "hermes", BaseUrl: "http://127.0.0.1:8642", ApiKey: key}))
	if err == nil {
		t.Fatal("want a refusal")
	}
	if strings.Contains(err.Error(), key) {
		t.Errorf("error %q carries the key", err)
	}
	if !strings.Contains(err.Error(), "refused the key") {
		t.Errorf("error %q does not say what happened", err)
	}
}

// TestConnectChecksTheHermesAddress: the address policy is checked before
// anything is sent anywhere (DECISIONS 059, 109). Plain http to another
// machine is refused with what to do; https to another machine is handed on,
// normalized; an address with a password is refused without repeating it.
func TestConnectChecksTheHermesAddress(t *testing.T) {
	conn := &fakeConnector{prov: &fakeProvider{id: "hermes", bot: "default"}}
	r := start(t, shortDir(t), func(o *Options) { o.Connector = conn })
	client := apiClient(r, signIn(t, r))
	for _, tt := range []struct{ base, want string }{
		{"http://example.com:8642", "Use an https address for a Hermes on another machine. Tailscale Serve or a reverse proxy gives you one."},
		{"https://me:hunter2@hermes.example.com", "Semper cannot use that Hermes address: user names and passwords do not belong in the address."},
		{"ftp://127.0.0.1:8642", "Semper cannot use that Hermes address: use http or https."},
	} {
		_, err := client.ConnectProvider(context.Background(), connect.NewRequest(&semperv1.ConnectProviderRequest{
			Provider: "hermes", BaseUrl: tt.base, ApiKey: "hk-test-key-1234"}))
		if connect.CodeOf(err) != connect.CodeInvalidArgument || !strings.Contains(err.Error(), tt.want) {
			t.Errorf("%s: err = %v, want invalid argument saying %q", tt.base, err, tt.want)
		}
		if err != nil && strings.Contains(err.Error(), "hunter2") {
			t.Errorf("%s: the error repeats the password", tt.base)
		}
		if conn.lastKey != "" {
			t.Errorf("%s: the connector was called", tt.base)
		}
	}
	res, err := client.ConnectProvider(context.Background(), connect.NewRequest(&semperv1.ConnectProviderRequest{
		Provider: "hermes", BaseUrl: " https://Hermes.Example.com:443/ ", ApiKey: "hk-test-key-1234"}))
	if err != nil {
		t.Fatal(err)
	}
	if got := res.Msg.Status.GetAddress(); got != "https://hermes.example.com" {
		t.Errorf("address = %q, want the https address, normalized", got)
	}
}

// TestHermesEndToEndOnTheMock: Hermes runs beside Claude. A prompt that
// needs a command run raises an approval with Hermes's deadline, offers
// approve (once) and deny only, and Approve closes it as approved.
func TestHermesEndToEndOnTheMock(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	h, hm, err := NewHermesMock(ctx, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(hm.Close)
	hm.ReplyAfter = 200 * time.Millisecond
	r := start(t, shortDir(t), func(o *Options) {
		o.Providers = append(o.Providers, ProviderSpec{Provider: h, CredentialSource: "mock", Address: hm.URL()})
	})
	client := apiClient(r, signIn(t, r))
	waitFor(t, client, "the Hermes agent and its history", func(s *semperv1.GetSnapshotResponse) bool {
		return hasBot(s, "hermes:hermes-agent") && hasBot(s, supportBot) && providerOK(s, "hermes")
	})

	if _, err := client.SendPrompt(ctx, connect.NewRequest(&semperv1.SendPromptRequest{BotKey: "hermes:hermes-agent",
		Text: "Please clean the build folder and rebuild.", ClientRequestId: "h1"})); err != nil {
		t.Fatal(err)
	}
	var ask *semperv1.Interrupt
	waitFor(t, client, "the approval", func(s *semperv1.GetSnapshotResponse) bool {
		for _, in := range s.Interrupts {
			if in.BotKey == "hermes:hermes-agent" && in.GetAsk().GetKind() == "permission" {
				ask = in
				return true
			}
		}
		return false
	})
	if fmt.Sprint(ask.Ask.Actions) != "[ASK_ACTION_APPROVE ASK_ACTION_DENY]" || ask.DeadlineAt == nil || ask.Ask.Prompt != "Run: rm -rf ./build && npm run build" {
		t.Fatalf("ask = %v", ask)
	}
	if left := time.Until(ask.DeadlineAt.AsTime()); left < 290*time.Second || left > 301*time.Second {
		t.Errorf("deadline in %v, want about 300 s", left)
	}
	if _, err := client.AnswerAsk(ctx, connect.NewRequest(&semperv1.AnswerAskRequest{InterruptId: ask.Id, EntryHash: ask.Ask.EntryHash,
		Action: semperv1.AskAction_ASK_ACTION_APPROVE, ClientRequestId: "a1"})); err != nil {
		t.Fatal(err)
	}
	waitFor(t, client, "the approval to close", func(s *semperv1.GetSnapshotResponse) bool {
		for _, in := range s.Interrupts {
			if in.Id == ask.Id {
				return false
			}
		}
		return true
	})
	if fmt.Sprint(hm.Choices) != "[once]" {
		t.Errorf("choices Hermes got = %v, want only once", hm.Choices)
	}
}

// TestHermesJobsEndToEndOnTheMock: Hermes's cron jobs are the agent's
// routines, and Run now reaches Hermes once, for that job.
func TestHermesJobsEndToEndOnTheMock(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	h, hm, err := NewHermesMock(ctx, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(hm.Close)
	r := start(t, shortDir(t), func(o *Options) {
		o.Providers = []ProviderSpec{{Provider: h, CredentialSource: "mock", Address: hm.URL()}}
	})
	client := apiClient(r, signIn(t, r))
	const bot = "hermes:hermes-agent"
	daily := func(s *semperv1.GetSnapshotResponse) *semperv1.Routine {
		for _, b := range s.Bots {
			for _, rt := range b.Routines {
				if b.BotKey == bot && rt.Id == hermesmock.DemoDailyJob {
					return rt
				}
			}
		}
		return nil
	}
	snap := waitFor(t, client, "the daily job as a routine", func(s *semperv1.GetSnapshotResponse) bool { return daily(s) != nil })
	rt := daily(snap)
	if rt.Name != "Daily report" || rt.Schedule != "0 7 * * *" || fmt.Sprint(rt.Actions) != "[ROUTINE_ACTION_RUN_NOW ROUTINE_ACTION_PAUSE]" {
		t.Fatalf("routine = %v", rt)
	}
	if _, err := client.ActOnRoutine(ctx, connect.NewRequest(&semperv1.ActOnRoutineRequest{BotKey: bot, RoutineId: hermesmock.DemoDailyJob,
		Action: semperv1.RoutineAction_ROUTINE_ACTION_RUN_NOW, ClientRequestId: "j1"})); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(10 * time.Second)
	for len(hm.JobCalls()) == 0 {
		if time.Now().After(deadline) {
			t.Fatal("Run now never reached Hermes")
		}
		time.Sleep(50 * time.Millisecond)
	}
	time.Sleep(300 * time.Millisecond)
	if got := hm.JobCalls(); fmt.Sprint(got) != "[run "+hermesmock.DemoDailyJob+"]" {
		t.Errorf("calls Hermes got = %v, want one run", got)
	}
}

// TestClaudeEndToEndOnTheMock: Claude Managed Agents runs beside the others.
// A prompt that needs a command run makes the agent wait for a tool
// confirmation; Semper shows approve and deny only, with no deadline, and
// Approve sends allow for that one call.
func TestClaudeEndToEndOnTheMock(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	c, cm, err := NewClaudeMock(ctx, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(cm.Close)
	cm.ReplyAfter = 200 * time.Millisecond
	r := start(t, shortDir(t), func(o *Options) {
		o.Providers = []ProviderSpec{{Provider: c, CredentialSource: "mock"}}
	})
	client := apiClient(r, signIn(t, r))
	const bot = "claude:agent_01demorelease"
	waitFor(t, client, "the Claude agents", func(s *semperv1.GetSnapshotResponse) bool {
		return hasBot(s, bot) && hasBot(s, "claude:agent_01demosupport") && providerOK(s, "claude")
	})
	if _, err := client.SendPrompt(ctx, connect.NewRequest(&semperv1.SendPromptRequest{BotKey: bot,
		Text: "Please clean the build folder and rebuild.", ClientRequestId: "c1"})); err != nil {
		t.Fatal(err)
	}
	var ask *semperv1.Interrupt
	waitFor(t, client, "the tool confirmation", func(s *semperv1.GetSnapshotResponse) bool {
		for _, in := range s.Interrupts {
			if in.BotKey == bot && in.GetAsk().GetKind() == "permission" {
				ask = in
				return true
			}
		}
		return false
	})
	if fmt.Sprint(ask.Ask.Actions) != "[ASK_ACTION_APPROVE ASK_ACTION_DENY ASK_ACTION_CHANGE]" || ask.DeadlineAt != nil || ask.Ask.Prompt != "Run: rm -rf ./build && npm run build" {
		t.Fatalf("ask = %v", ask)
	}
	if len(cm.Confirmations) != 0 {
		t.Fatalf("Semper answered on its own: %v", cm.Confirmations)
	}
	if _, err := client.AnswerAsk(ctx, connect.NewRequest(&semperv1.AnswerAskRequest{InterruptId: ask.Id, EntryHash: ask.Ask.EntryHash,
		Action: semperv1.AskAction_ASK_ACTION_APPROVE, ClientRequestId: "a1"})); err != nil {
		t.Fatal(err)
	}
	waitFor(t, client, "the confirmation to close", func(s *semperv1.GetSnapshotResponse) bool {
		for _, in := range s.Interrupts {
			if in.Id == ask.Id {
				return false
			}
		}
		return true
	})
	if fmt.Sprint(cm.Confirmations) != "[allow]" {
		t.Errorf("confirmations Claude got = %v, want one allow", cm.Confirmations)
	}
}

// TestRoutineEndToEndOnTheMock: a routine is an agent; sending to it starts
// it once with the text, and the thread links to the session in Claude.
func TestRoutineEndToEndOnTheMock(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ra, rm, err := NewRoutinesMock()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(rm.Close)
	r := start(t, shortDir(t), func(o *Options) {
		o.Providers = []ProviderSpec{{Provider: ra, CredentialSource: "mock"}}
	})
	client := apiClient(r, signIn(t, r))
	const bot = "claude-routines:trig_01demoreview"
	waitFor(t, client, "the routines", func(s *semperv1.GetSnapshotResponse) bool {
		return hasBot(s, bot) && hasBot(s, "claude-routines:trig_01demotriage") && providerOK(s, "claude-routines")
	})
	if _, err := client.SendPrompt(ctx, connect.NewRequest(&semperv1.SendPromptRequest{BotKey: bot,
		Text: "Review PR 42 first.", ClientRequestId: "r1"})); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(10 * time.Second)
	for {
		runs, err := client.ListRuns(ctx, connect.NewRequest(&semperv1.ListRunsRequest{BotKey: bot}))
		if err != nil {
			t.Fatal(err)
		}
		found := false
		for _, run := range runs.Msg.Runs {
			got, err := client.GetRun(ctx, connect.NewRequest(&semperv1.GetRunRequest{RunId: run.Id}))
			if err != nil {
				t.Fatal(err)
			}
			for _, m := range got.Msg.Messages {
				found = found || strings.Contains(m.Text, "[Open in Claude](https://claude.ai/code/session_mock0001)")
			}
		}
		if found {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the start and its link never showed in the thread")
		}
		time.Sleep(50 * time.Millisecond)
	}
	if rm.Count() != 1 || rm.Fires[0].Text != "Review PR 42 first." {
		t.Errorf("fires = %+v, want one start with the text", rm.Fires)
	}
}

// TestClaudeRoutinesEndToEndOnTheMock: the nightly deployment is a routine of
// its agent with its runs, the scheduled run links to the run its session
// started, and Run now goes to Claude once and shows up as a new run.
func TestClaudeRoutinesEndToEndOnTheMock(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	c, cm, err := NewClaudeMock(ctx, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(cm.Close)
	cm.ReplyAfter = 200 * time.Millisecond
	r := start(t, shortDir(t), func(o *Options) {
		o.Providers = []ProviderSpec{{Provider: c, CredentialSource: "mock"}}
	})
	client := apiClient(r, signIn(t, r))
	const bot = "claude:agent_01demorelease"
	nightly := func(s *semperv1.GetSnapshotResponse) *semperv1.Routine {
		for _, b := range s.Bots {
			for _, rt := range b.Routines {
				if b.BotKey == bot && rt.Id == "depl_01demonightly" {
					return rt
				}
			}
		}
		return nil
	}
	waitFor(t, client, "the nightly routine with its linked run", func(s *semperv1.GetSnapshotResponse) bool {
		rt := nightly(s)
		return rt != nil && len(rt.Runs) == 2 && rt.Runs[0].RunId != "" && rt.Runs[1].State == semperv1.RoutineRunState_ROUTINE_RUN_STATE_FAILED
	})
	if _, err := client.ActOnRoutine(ctx, connect.NewRequest(&semperv1.ActOnRoutineRequest{BotKey: bot, RoutineId: "depl_01demonightly",
		Action: semperv1.RoutineAction_ROUTINE_ACTION_RUN_NOW, ClientRequestId: "r1"})); err != nil {
		t.Fatal(err)
	}
	waitFor(t, client, "the run Run now started", func(s *semperv1.GetSnapshotResponse) bool {
		rt := nightly(s)
		return rt != nil && len(rt.Runs) == 3 && rt.Runs[0].Trigger == semperv1.RunTrigger_RUN_TRIGGER_USER && rt.Runs[0].RunId != ""
	})
	if got := cm.Actions(); fmt.Sprint(got) != "[run depl_01demonightly]" {
		t.Errorf("calls Claude got = %v, want one run", got)
	}
}

// TestClaudeWorkspaceAtConnect: the workspace Console links open in is read
// from an id or a Console address, refused before the connector runs when it
// is neither, and shown on the provider's status (DECISIONS 103).
func TestClaudeWorkspaceAtConnect(t *testing.T) {
	ctx := context.Background()
	conn := &fakeConnector{prov: &fakeProvider{id: "claude", bot: "agent_01a"}}
	r := start(t, shortDir(t), func(o *Options) { o.Connector = conn })
	client := apiClient(r, signIn(t, r))

	_, err := client.ConnectProvider(ctx, connect.NewRequest(&semperv1.ConnectProviderRequest{Provider: "claude", ApiKey: "sk-ant-test-key", WorkspaceId: "prod"}))
	if connect.CodeOf(err) != connect.CodeInvalidArgument || !strings.Contains(err.Error(), "starts with wrkspc_") || conn.lastKey != "" {
		t.Fatalf("a bad workspace = %v, connector called: %v", err, conn.lastKey != "")
	}
	res, err := client.ConnectProvider(ctx, connect.NewRequest(&semperv1.ConnectProviderRequest{Provider: "claude", ApiKey: "sk-ant-test-key",
		WorkspaceId: " https://platform.claude.com/workspaces/wrkspc_01team/sessions/sesn_01a "}))
	if err != nil {
		t.Fatal(err)
	}
	if res.Msg.Status.WorkspaceId != "wrkspc_01team" {
		t.Errorf("status = %+v", res.Msg.Status)
	}
	snap := waitFor(t, client, "the claude provider", func(s *semperv1.GetSnapshotResponse) bool { return providerOK(s, "claude") })
	for _, p := range snap.Providers {
		if p.Provider == "claude" && p.WorkspaceId != "wrkspc_01team" {
			t.Errorf("snapshot status = %+v", p)
		}
	}
}

// TestClaudeDesktopTurnsOnWithoutAKey: Claude Desktop's local tasks take no
// key and no address; sending either is refused before the connector runs.
func TestClaudeDesktopTurnsOnWithoutAKey(t *testing.T) {
	conn := &fakeConnector{prov: &fakeProvider{id: "claude-desktop", bot: "daily-review"}}
	r := start(t, shortDir(t), func(o *Options) { o.Connector = conn })
	client := apiClient(r, signIn(t, r))
	ctx := context.Background()
	for _, bad := range []*semperv1.ConnectProviderRequest{
		{Provider: "claude-desktop", ApiKey: "sk-anything"},
		{Provider: "claude-desktop", BaseUrl: "/Users/me/.claude"},
	} {
		if _, err := client.ConnectProvider(ctx, connect.NewRequest(bad)); connect.CodeOf(err) != connect.CodeInvalidArgument {
			t.Errorf("%+v: err = %v", bad, err)
		}
	}
	res, err := client.ConnectProvider(ctx, connect.NewRequest(&semperv1.ConnectProviderRequest{Provider: "claude-desktop"}))
	if err != nil {
		t.Fatal(err)
	}
	if res.Msg.Status.Provider != "claude-desktop" {
		t.Errorf("status = %+v", res.Msg.Status)
	}
	waitFor(t, client, "the local task", func(s *semperv1.GetSnapshotResponse) bool { return hasBot(s, "claude-desktop:daily-review") })
	if _, err := client.DisconnectProvider(ctx, connect.NewRequest(&semperv1.DisconnectProviderRequest{Provider: "claude-desktop"})); err != nil {
		t.Fatal(err)
	}
	if fmt.Sprint(conn.gone) != "[claude-desktop]" {
		t.Errorf("disconnected = %v", conn.gone)
	}
}
