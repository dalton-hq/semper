package api

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"connectrpc.com/connect"

	semperv1 "github.com/dalton-hq/semper/gen/semper/v1"
	"github.com/dalton-hq/semper/internal/devices"
	"github.com/dalton-hq/semper/internal/engine"
	"github.com/dalton-hq/semper/internal/engine/enginetest"
	"github.com/dalton-hq/semper/internal/provider"
)

// controlEnv is the control plane's test bed (DECISIONS 204 to 209): one
// agent, Helper, at work in a run with two commands to allow
// (t1s7, t1s8), a whole email draft (t1s2) and a Slack connect request
// (t1s4); a Claude agent, research, at work; and a Hermes agent, ops,
// idle. Every write is recorded locally. Nothing reaches a provider.
func controlEnv(t *testing.T, caps func(provider.ID) provider.Capabilities) (*env, map[string]string) {
	t.Helper()
	var e *env
	e = newEnv(t, time.Date(2026, 11, 15, 9, 0, 0, 0, time.UTC), func(o *ServiceOptions) {
		o.Answer = SenderFunc(func(ctx context.Context, p provider.ID, botID string, c engine.CommandInput) (engine.OutboxRow, error) {
			return e.w.RecordAnswer(ctx, p, botID, c)
		})
		o.Act = SenderFunc(func(ctx context.Context, p provider.ID, botID string, c engine.CommandInput) (engine.OutboxRow, error) {
			return e.w.RecordAction(ctx, p, botID, c)
		})
		o.Sender = SenderFunc(func(ctx context.Context, p provider.ID, botID string, c engine.CommandInput) (engine.OutboxRow, error) {
			return e.w.RecordSend(ctx, p, botID, c)
		})
		o.Local = LocalFunc(func(ctx context.Context, p provider.ID, botID string, c engine.CommandInput) (engine.InterruptRow, error) {
			return e.w.RecordLocal(ctx, p, botID, c)
		})
		o.Capabilities = caps
		o.Providers = []ProviderInfo{{ID: "testbot", CredentialSource: "mock"}, {ID: "claude", CredentialSource: "keychain"}, {ID: "hermes", CredentialSource: "keychain"}}
	})
	*e.clock = time.Date(2026, 11, 15, 8, 0, 0, 0, time.UTC)
	ctx := context.Background()
	daily := provider.Routine{ID: "r-daily", Name: "Daily digest", Schedule: "0 9 * * *", TimeZone: "UTC", State: provider.RoutineActive,
		Actions: []string{provider.RoutineRunNow, provider.RoutinePause}}
	off := provider.Routine{ID: "r-off", Name: "Weekly", State: provider.RoutinePaused, Actions: []string{provider.RoutineResume}}
	if err := e.w.RecordRoster(ctx, "testbot", []provider.Bot{
		{ID: "bot-a", Name: "Helper", Running: true, Routines: []provider.Routine{daily, off}, Raw: json.RawMessage(`{"id":"bot-a"}`)},
	}); err != nil {
		t.Fatal(err)
	}
	if err := e.w.RecordRoster(ctx, "claude", []provider.Bot{
		{ID: "agent_1", Name: "research", Running: true, Raw: json.RawMessage(`{"id":"agent_1","tools":[` +
			`{"type":"agent_toolset_20260401","default_config":{"permission_policy":{"type":"always_allow"}},` +
			`"configs":[{"name":"bash","permission_policy":{"type":"always_ask"}},{"name":"web_fetch","enabled":false}]},` +
			`{"type":"mcp_toolset","mcp_server_name":"github"}]}`)},
	}); err != nil {
		t.Fatal(err)
	}
	if err := e.w.RecordRoster(ctx, "hermes", []provider.Bot{{ID: "hermes-agent", Name: "ops", Raw: json.RawMessage(`{"id":"hermes-agent"}`)}}); err != nil {
		t.Fatal(err)
	}
	if err := e.w.RecordPage(ctx, "testbot", "bot-a", provider.Page{Entries: []provider.RawEntry{
		promptEntry("t0u", "Clean up the build"),
		sayEntry("t1s1", 2, "Cleaning up."),
		askEntry("t1s2", 3, draftAsk()),
		askEntry("t1s4", 5, connectSlack),
		askEntry("t1s7", 8, permission("r1", "rm -rf build")),
		askEntry("t1s8", 9, permission("r2", "npm run build")),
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
		ids["run"] = in.RunId
		ids["hash:"+in.GetAsk().GetEntryId()] = in.GetAsk().GetEntryHash()
	}
	return e, ids
}

// controlCaps: Helper can do everything, Claude and Hermes can stop
// (DECISIONS 204).
func controlCaps(p provider.ID) provider.Capabilities {
	switch p {
	case "claude":
		return provider.Capabilities{Stop: true, Asks: map[string][]string{"permission": {provider.AnswerApprove, provider.AnswerDeny, provider.AnswerChange}}}
	case "hermes":
		return provider.Capabilities{Stop: true, Routines: true, Asks: map[string][]string{"permission": {provider.AnswerApprove, provider.AnswerDeny}}}
	}
	return allCaps(p)
}

// TestHistoryListsWhatThePersonDidAndWhereFrom: every answer, dismissal,
// stop and send, newest first, with when, which agent, what was shown,
// where it came from and its place in the thread (DECISIONS 207).
func TestHistoryListsWhatThePersonDidAndWhereFrom(t *testing.T) {
	e, ids := controlEnv(t, controlCaps)
	ctx := context.Background()

	*e.clock = time.Date(2026, 11, 15, 8, 10, 0, 0, time.UTC)
	if _, err := e.client.SendPrompt(ctx, connect.NewRequest(&semperv1.SendPromptRequest{BotKey: "testbot:bot-a", Text: "Ship the release notes",
		Client: semperv1.Client_CLIENT_BROWSER})); err != nil {
		t.Fatal(err)
	}
	*e.clock = time.Date(2026, 11, 15, 8, 11, 0, 0, time.UTC)
	if _, err := e.client.AnswerAsk(ctx, connect.NewRequest(&semperv1.AnswerAskRequest{InterruptId: ids["t1s7"], Action: semperv1.AskAction_ASK_ACTION_APPROVE,
		EntryHash: ids["hash:t1s7"], Client: semperv1.Client_CLIENT_DESKTOP})); err != nil {
		t.Fatal(err)
	}
	*e.clock = time.Date(2026, 11, 15, 8, 12, 0, 0, time.UTC)
	if _, err := e.client.DismissInterrupt(ctx, connect.NewRequest(&semperv1.DismissInterruptRequest{InterruptId: ids["t1s4"], Client: semperv1.Client_CLIENT_BROWSER})); err != nil {
		t.Fatal(err)
	}
	*e.clock = time.Date(2026, 11, 15, 8, 13, 0, 0, time.UTC)
	if _, err := e.client.StopRun(ctx, connect.NewRequest(&semperv1.StopRunRequest{BotKey: "claude:agent_1", Client: semperv1.Client_CLIENT_CLI})); err != nil {
		t.Fatal(err)
	}

	res, err := e.client.ListHistory(ctx, connect.NewRequest(&semperv1.ListHistoryRequest{}))
	if err != nil {
		t.Fatal(err)
	}
	got := res.Msg.Entries
	if len(got) != 4 {
		t.Fatalf("got %d entries, want 4: %v", len(got), got)
	}
	stop, dismiss, answer, send := got[0], got[1], got[2], got[3]
	check := func(name string, h *semperv1.HistoryEntry, kind semperv1.HistoryKind, bot, agent, what, shown string, client semperv1.Client, at time.Time) {
		t.Helper()
		if h.Kind != kind || h.BotKey != bot || h.AgentName != agent || h.What != what || h.Shown != shown || h.Client != client || !h.At.AsTime().Equal(at) {
			t.Errorf("%s = %v, want %s %s %s %q %q %s at %v", name, h, kind, bot, agent, what, shown, client, at)
		}
	}
	check("stop", stop, semperv1.HistoryKind_HISTORY_KIND_STOP, "claude:agent_1", "research", "Stop", "", semperv1.Client_CLIENT_CLI, time.Date(2026, 11, 15, 8, 13, 0, 0, time.UTC))
	check("dismiss", dismiss, semperv1.HistoryKind_HISTORY_KIND_DISMISS, "testbot:bot-a", "Helper", "Dismiss", "Allow Slack", semperv1.Client_CLIENT_BROWSER, time.Date(2026, 11, 15, 8, 12, 0, 0, time.UTC))
	check("answer", answer, semperv1.HistoryKind_HISTORY_KIND_ANSWER, "testbot:bot-a", "Helper", "Approve once", "Run: rm -rf build", semperv1.Client_CLIENT_DESKTOP, time.Date(2026, 11, 15, 8, 11, 0, 0, time.UTC))
	check("send", send, semperv1.HistoryKind_HISTORY_KIND_SEND, "testbot:bot-a", "Helper", "Send", "Ship the release notes", semperv1.Client_CLIENT_BROWSER, time.Date(2026, 11, 15, 8, 10, 0, 0, time.UTC))
	if answer.RunId != ids["run"] || answer.EntryId != "t1s7" || answer.InterruptId != ids["t1s7"] || answer.State != semperv1.ActionState_ACTION_STATE_QUEUED {
		t.Errorf("answer's place = run %q entry %q ask %q, state %s", answer.RunId, answer.EntryId, answer.InterruptId, answer.State)
	}
	if dismiss.RunId != ids["run"] || dismiss.State != semperv1.ActionState_ACTION_STATE_UNSPECIFIED {
		t.Errorf("a dismissal stays in Semper and links its run: %v", dismiss)
	}

	for _, tt := range []struct {
		name string
		req  *semperv1.ListHistoryRequest
		want []semperv1.HistoryKind
	}{
		{"by kind", &semperv1.ListHistoryRequest{Kinds: []semperv1.HistoryKind{semperv1.HistoryKind_HISTORY_KIND_ANSWER, semperv1.HistoryKind_HISTORY_KIND_STOP}},
			[]semperv1.HistoryKind{semperv1.HistoryKind_HISTORY_KIND_STOP, semperv1.HistoryKind_HISTORY_KIND_ANSWER}},
		{"by agent", &semperv1.ListHistoryRequest{BotKey: "claude:agent_1"}, []semperv1.HistoryKind{semperv1.HistoryKind_HISTORY_KIND_STOP}},
		{"words in what was shown", &semperv1.ListHistoryRequest{Query: "RM -RF"}, []semperv1.HistoryKind{semperv1.HistoryKind_HISTORY_KIND_ANSWER}},
		{"words in the agent's name", &semperv1.ListHistoryRequest{Query: "research"}, []semperv1.HistoryKind{semperv1.HistoryKind_HISTORY_KIND_STOP}},
		{"words in what was done", &semperv1.ListHistoryRequest{Query: "approve"}, []semperv1.HistoryKind{semperv1.HistoryKind_HISTORY_KIND_ANSWER}},
		{"nothing matches", &semperv1.ListHistoryRequest{Query: "nothing like this"}, nil},
	} {
		t.Run(tt.name, func(t *testing.T) {
			res, err := e.client.ListHistory(ctx, connect.NewRequest(tt.req))
			if err != nil {
				t.Fatal(err)
			}
			var kinds []semperv1.HistoryKind
			for _, h := range res.Msg.Entries {
				kinds = append(kinds, h.Kind)
			}
			if len(kinds) != len(tt.want) {
				t.Fatalf("got %v, want %v", kinds, tt.want)
			}
			for i := range kinds {
				if kinds[i] != tt.want[i] {
					t.Fatalf("got %v, want %v", kinds, tt.want)
				}
			}
		})
	}

	page, err := e.client.ListHistory(ctx, connect.NewRequest(&semperv1.ListHistoryRequest{Limit: 3}))
	if err != nil || len(page.Msg.Entries) != 3 || page.Msg.NextBeforeSeq == 0 {
		t.Fatalf("first page = %v, %v", page, err)
	}
	rest, err := e.client.ListHistory(ctx, connect.NewRequest(&semperv1.ListHistoryRequest{Limit: 3, BeforeSeq: page.Msg.NextBeforeSeq}))
	if err != nil || len(rest.Msg.Entries) != 1 || rest.Msg.Entries[0].Kind != semperv1.HistoryKind_HISTORY_KIND_SEND || rest.Msg.NextBeforeSeq != 0 {
		t.Fatalf("second page = %v, %v", rest, err)
	}
	if _, err := e.client.ListHistory(ctx, connect.NewRequest(&semperv1.ListHistoryRequest{Limit: 201})); connect.CodeOf(err) != connect.CodeInvalidArgument {
		t.Errorf("a page of 201 = %v, want invalid", err)
	}
}

// TestAnAnsweredAskSaysItWasYouAndWhereFrom: an answer that went from Semper
// says when and from where; one answered elsewhere says nothing of the kind
// (DECISIONS 207).
func TestAnAnsweredAskSaysItWasYouAndWhereFrom(t *testing.T) {
	e, ids := controlEnv(t, controlCaps)
	ctx := context.Background()
	*e.clock = time.Date(2026, 11, 15, 2, 14, 0, 0, time.UTC)
	if _, err := e.client.AnswerAsk(ctx, connect.NewRequest(&semperv1.AnswerAskRequest{InterruptId: ids["t1s7"], Action: semperv1.AskAction_ASK_ACTION_DENY,
		EntryHash: ids["hash:t1s7"], Client: semperv1.Client_CLIENT_DESKTOP})); err != nil {
		t.Fatal(err)
	}
	run, err := e.client.GetRun(ctx, connect.NewRequest(&semperv1.GetRunRequest{RunId: ids["run"]}))
	if err != nil {
		t.Fatal(err)
	}
	var mine, other *semperv1.Ask
	for _, m := range run.Msg.Messages {
		switch m.GetAsk().GetEntryId() {
		case "t1s7":
			mine = m.Ask
		case "t1s8":
			other = m.Ask
		}
	}
	by := mine.GetAnsweredBy()
	if by == nil || by.Client != semperv1.Client_CLIENT_DESKTOP || by.Action != semperv1.AskAction_ASK_ACTION_DENY ||
		!by.At.AsTime().Equal(time.Date(2026, 11, 15, 2, 14, 0, 0, time.UTC)) {
		t.Errorf("answered by = %v", by)
	}
	if other.GetAnsweredBy() != nil {
		t.Errorf("an ask nobody answered from Semper says %v", other.AnsweredBy)
	}
}

// TestAnAskTheProviderNoLongerHadSaysSo: the provider answered that it no
// longer has the ask (DECISIONS 286). The ask leaves Needs you, and the
// thread says what happened in the provider's words, on the answer: refused,
// never approved.
func TestAnAskTheProviderNoLongerHadSaysSo(t *testing.T) {
	e, ids := controlEnv(t, controlCaps)
	ctx := context.Background()
	if _, err := e.client.AnswerAsk(ctx, connect.NewRequest(&semperv1.AnswerAskRequest{InterruptId: ids["t1s7"], Action: semperv1.AskAction_ASK_ACTION_APPROVE,
		EntryHash: ids["hash:t1s7"], Client: semperv1.Client_CLIENT_DESKTOP, ClientRequestId: "g1"})); err != nil {
		t.Fatal(err)
	}
	row, ok, err := engine.OutboxByRequestID(ctx, e.db.Reader(), "g1")
	if err != nil || !ok {
		t.Fatalf("row = %v %v", ok, err)
	}
	words := "testbot no longer has this request: it was answered or expired there, so your answer changed nothing. Open it in testbot to see how it ended."
	row.State, row.LastError, row.Gone = engine.OutboxFailed, words, true
	if err := e.w.UpdateOutbox(ctx, row, engine.SendRejected); err != nil {
		t.Fatal(err)
	}
	snap, err := e.client.GetSnapshot(ctx, connect.NewRequest(&semperv1.GetSnapshotRequest{}))
	if err != nil {
		t.Fatal(err)
	}
	for _, in := range snap.Msg.Interrupts {
		if in.Id == ids["t1s7"] {
			t.Errorf("the ask is still in Needs you: %v", in)
		}
	}
	run, err := e.client.GetRun(ctx, connect.NewRequest(&semperv1.GetRunRequest{RunId: ids["run"]}))
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range run.Msg.Messages {
		if m.GetAsk().GetEntryId() != "t1s7" {
			continue
		}
		by := m.Ask.GetAnsweredBy()
		if by.GetState() != semperv1.ActionState_ACTION_STATE_REJECTED || by.GetGone() != words {
			t.Errorf("answered by = %v, want refused, with the words", by)
		}
		return
	}
	t.Error("the ask's message is gone from the thread")
}

// TestTheSocketIsAlwaysTheTerminal: whatever a call on the control socket
// says, it came from the CLI.
func TestTheSocketIsAlwaysTheTerminal(t *testing.T) {
	ctx := context.Background()
	if got := clientOf(ctx, semperv1.Client_CLIENT_DESKTOP); got != engine.ClientDesktop {
		t.Errorf("the app's word = %q", got)
	}
	if got := clientOf(ctx, semperv1.Client(99)); got != "" {
		t.Errorf("an unknown client = %q, want none", got)
	}
	if got := clientOf(FromTerminal(ctx), semperv1.Client_CLIENT_DESKTOP); got != engine.ClientCLI {
		t.Errorf("on the socket = %q, want the terminal", got)
	}
}

// TestTheDeviceDoorIsAlwaysTheDevice: whatever a paired device's request
// says, the record names the device by its key (DECISIONS 207, 223): a
// phone that says "the desktop app" is the phone, with its id.
func TestTheDeviceDoorIsAlwaysTheDevice(t *testing.T) {
	for _, tt := range []struct {
		platform, want string
		wantClient     semperv1.Client
	}{
		{engine.DevicePlatformIOS, engine.ClientPhone, semperv1.Client_CLIENT_PHONE},
		{engine.DevicePlatformAndroid, engine.ClientPhone, semperv1.Client_CLIENT_PHONE},
		{"macos", engine.ClientComputer, semperv1.Client_CLIENT_COMPUTER},
	} {
		t.Run(tt.platform, func(t *testing.T) {
			ctx := devices.WithCaller(context.Background(), &devices.Caller{Device: &engine.DeviceRow{ID: "dev_1", Platform: tt.platform}})
			c := engine.CommandInput{Kind: engine.CommandAnswer, Client: clientOf(ctx, semperv1.Client_CLIENT_DESKTOP)}
			stamp(ctx, &c)
			if c.Client != tt.want || c.DeviceID != "dev_1" {
				t.Errorf("client %q, device %q; want %q, dev_1", c.Client, c.DeviceID, tt.want)
			}
			if got := clientOfWords[c.Client]; got != tt.wantClient {
				t.Errorf("in the history = %v, want %v", got, tt.wantClient)
			}
		})
	}
	// Not on the device door: what the app said stands, with no device.
	c := engine.CommandInput{Client: clientOf(context.Background(), semperv1.Client_CLIENT_BROWSER)}
	stamp(context.Background(), &c)
	if c.Client != engine.ClientBrowser || c.DeviceID != "" {
		t.Errorf("this computer: client %q, device %q", c.Client, c.DeviceID)
	}
}

// TestStopAllReviewListsWhoWorksAndWhatSemperCanDo: the review lists every
// agent working now, whether Semper can stop it and, where it cannot, why
// and where to go; and each routine Semper could pause (DECISIONS 204).
func TestStopAllReviewListsWhoWorksAndWhatSemperCanDo(t *testing.T) {
	noStop := func(p provider.ID) provider.Capabilities {
		c := controlCaps(p)
		if p == "testbot" {
			c = provider.Capabilities{DeepLinks: true, Routines: true}
		}
		return c
	}
	for _, tt := range []struct {
		name    string
		caps    func(provider.ID) provider.Capabilities
		helper  bool
		whyNot  string
		routine bool
	}{
		{"every provider stops", controlCaps, true, "", true},
		{"a provider with no Stop", noStop, false, "Semper cannot stop it. Open testbot.", true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			e, _ := controlEnv(t, tt.caps)
			res, err := e.client.PreviewStopAll(context.Background(), connect.NewRequest(&semperv1.PreviewStopAllRequest{}))
			if err != nil {
				t.Fatal(err)
			}
			got := map[string]*semperv1.StopTarget{}
			for _, s := range res.Msg.Targets {
				got[s.BotKey] = s
			}
			if len(got) != 2 || got["testbot:bot-a"] == nil || got["claude:agent_1"] == nil {
				t.Fatalf("targets = %v, want Helper and research, not the idle ops", res.Msg.Targets)
			}
			h := got["testbot:bot-a"]
			if h.CanStop != tt.helper || h.WhyNot != tt.whyNot {
				t.Errorf("Helper = can stop %v, why %q; want %v, %q", h.CanStop, h.WhyNot, tt.helper, tt.whyNot)
			}
			if !got["claude:agent_1"].CanStop {
				t.Error("research cannot be stopped")
			}
			if len(h.Routines) != 1 || h.Routines[0].RoutineId != "r-daily" || h.Routines[0].Name != "Daily digest" {
				t.Errorf("Helper's routines = %v, want only the daily one, which is on", h.Routines)
			}
			if res.Msg.At == nil {
				t.Error("the list has no time")
			}
		})
	}
}

// TestStopAllListsAnAgentMidRunWhoseQuestionWaits: an agent in the middle
// of a run counts as working for Stop all whatever its light. Writer is not
// running on the roster, and its run waits on a question, so its light is
// Needs you; it is still listed, with its run, and can be stopped.
func TestStopAllListsAnAgentMidRunWhoseQuestionWaits(t *testing.T) {
	e, _ := controlEnv(t, controlCaps)
	ctx := context.Background()
	if err := e.w.RecordRoster(ctx, "testbot", []provider.Bot{
		{ID: "bot-a", Name: "Helper", Running: true, Raw: json.RawMessage(`{"id":"bot-a"}`)},
		{ID: "bot-b", Name: "Writer", Raw: json.RawMessage(`{"id":"bot-b"}`)},
	}); err != nil {
		t.Fatal(err)
	}
	at := time.UnixMilli(entryStart)
	if err := e.w.RecordPage(ctx, "testbot", "bot-b", provider.Page{Entries: []provider.RawEntry{
		enginetest.Raw("bot-b", 1, at, enginetest.Prompt("w0u", "Draft the post")),
		enginetest.Raw("bot-b", 2, at.Add(time.Second), enginetest.Ask("w1s1", permission("w1", "git push"))),
	}}); err != nil {
		t.Fatal(err)
	}
	snap, err := e.client.GetSnapshot(ctx, connect.NewRequest(&semperv1.GetSnapshotRequest{}))
	if err != nil {
		t.Fatal(err)
	}
	for _, b := range snap.Msg.Bots {
		if b.BotKey == "testbot:bot-b" && (b.Health != semperv1.BotHealth_BOT_HEALTH_NEEDS_YOU || b.Running) {
			t.Fatalf("Writer = health %v, running %v; the test wants Needs you and not running", b.Health, b.Running)
		}
	}
	res, err := e.client.PreviewStopAll(ctx, connect.NewRequest(&semperv1.PreviewStopAllRequest{}))
	if err != nil {
		t.Fatal(err)
	}
	var w *semperv1.StopTarget
	for _, s := range res.Msg.Targets {
		if s.BotKey == "testbot:bot-b" {
			w = s
		}
	}
	if w == nil {
		t.Fatalf("targets = %v, want Writer: its run is in progress though a question waits", res.Msg.Targets)
	}
	if w.RunId == "" || !w.CanStop {
		t.Errorf("Writer = run %q, can stop %v; want its open run and a stop", w.RunId, w.CanStop)
	}
}

// TestStopAllStopsExactlyTheListedAgents: one Stop per listed agent, one
// pause per ticked routine, each a command of its own tied together, with
// where it came from; nothing for an agent not listed (DECISIONS 204).
func TestStopAllStopsExactlyTheListedAgents(t *testing.T) {
	e, _ := controlEnv(t, controlCaps)
	ctx := context.Background()
	req := &semperv1.StopAgentsRequest{ClientRequestId: "stop-all-1", Client: semperv1.Client_CLIENT_DESKTOP, Agents: []*semperv1.StopAgent{
		{BotKey: "testbot:bot-a", PauseRoutineIds: []string{"r-daily"}},
		{BotKey: "claude:agent_1"},
	}}
	res, err := e.client.StopAgents(ctx, connect.NewRequest(req))
	if err != nil {
		t.Fatal(err)
	}
	rs := res.Msg.Results
	if len(rs) != 2 || rs[0].BotKey != "testbot:bot-a" || rs[1].BotKey != "claude:agent_1" {
		t.Fatalf("results = %v", rs)
	}
	for _, r := range rs {
		if r.Stop.GetState() != semperv1.ActionState_ACTION_STATE_QUEUED || r.Stop.Verb != semperv1.Verb_VERB_STOP || r.Stop.ClientRequestId == "" {
			t.Errorf("%s: stop = %v, want queued", r.BotKey, r.Stop)
		}
	}
	if len(rs[0].Pauses) != 1 || rs[0].Pauses[0].State != semperv1.ActionState_ACTION_STATE_QUEUED || rs[0].Pauses[0].RoutineId != "r-daily" ||
		rs[0].Pauses[0].RoutineAction != semperv1.RoutineAction_ROUTINE_ACTION_PAUSE {
		t.Errorf("pauses = %v", rs[0].Pauses)
	}
	if rs[0].Stop.ClientRequestId == rs[1].Stop.ClientRequestId {
		t.Error("two stops share one request id")
	}

	h, err := e.client.ListHistory(ctx, connect.NewRequest(&semperv1.ListHistoryRequest{}))
	if err != nil {
		t.Fatal(err)
	}
	if len(h.Msg.Entries) != 3 {
		t.Fatalf("history = %v, want two stops and a pause", h.Msg.Entries)
	}
	together := h.Msg.Entries[0].TogetherId
	for _, x := range h.Msg.Entries {
		if x.TogetherId == "" || x.TogetherId != together || x.Client != semperv1.Client_CLIENT_DESKTOP {
			t.Errorf("%v: not tied to the one Stop all, or not from the desktop app", x)
		}
	}

	again, err := e.client.StopAgents(ctx, connect.NewRequest(req))
	if err != nil {
		t.Fatal(err)
	}
	if again.Msg.Results[0].Stop.ClientRequestId != rs[0].Stop.ClientRequestId {
		t.Errorf("the same request again = %v, want the first results", again.Msg.Results)
	}
	if n := count(t, e, `SELECT COUNT(*) FROM inputs WHERE kind = 'command'`); n != 3 {
		t.Errorf("commands = %d after the same request twice, want 3", n)
	}
}

func TestStopAllRefusesWhatItCannotStop(t *testing.T) {
	e, _ := controlEnv(t, controlCaps)
	ctx := context.Background()
	for _, bad := range []*semperv1.StopAgentsRequest{
		{},
		{Agents: []*semperv1.StopAgent{{BotKey: "claude:agent_1"}, {BotKey: "claude:agent_1"}}},
		{Agents: []*semperv1.StopAgent{{BotKey: "no-key"}}},
	} {
		if _, err := e.client.StopAgents(ctx, connect.NewRequest(bad)); connect.CodeOf(err) != connect.CodeInvalidArgument {
			t.Errorf("%v = %v, want invalid", bad.Agents, err)
		}
	}
	res, err := e.client.StopAgents(ctx, connect.NewRequest(&semperv1.StopAgentsRequest{Agents: []*semperv1.StopAgent{
		{BotKey: "testbot:bot-a", PauseRoutineIds: []string{"r-off"}},
		{BotKey: "testbot:nobody"},
	}}))
	if err != nil {
		t.Fatal(err)
	}
	rs := res.Msg.Results
	if rs[0].Stop.State != semperv1.ActionState_ACTION_STATE_QUEUED {
		t.Errorf("Helper = %v, want stopped though its routine cannot pause", rs[0].Stop)
	}
	if len(rs[0].Pauses) != 1 || rs[0].Pauses[0].State != semperv1.ActionState_ACTION_STATE_REJECTED || rs[0].Pauses[0].Error == "" {
		t.Errorf("a paused routine paused again = %v, want refused with why", rs[0].Pauses)
	}
	if rs[1].Stop.State != semperv1.ActionState_ACTION_STATE_REJECTED || rs[1].Stop.Error == "" {
		t.Errorf("an agent Semper does not know = %v, want refused with why", rs[1].Stop)
	}
}

// TestApproveARunsAsksAtOnce: two or more approve-or-deny asks of one run,
// each answered exactly as shown, all or none, tied together (DECISIONS 206).
func TestApproveARunsAsksAtOnce(t *testing.T) {
	e, ids := controlEnv(t, controlCaps)
	ctx := context.Background()
	shown := func(entries ...string) []*semperv1.AskShown {
		var out []*semperv1.AskShown
		for _, en := range entries {
			out = append(out, &semperv1.AskShown{InterruptId: ids[en], EntryHash: ids["hash:"+en]})
		}
		return out
	}
	for _, bad := range []struct {
		name string
		req  *semperv1.AnswerAsksRequest
		code connect.Code
	}{
		{"one ask", &semperv1.AnswerAsksRequest{Asks: shown("t1s7"), Action: semperv1.AskAction_ASK_ACTION_APPROVE}, connect.CodeInvalidArgument},
		{"a choice is not a yes or no", &semperv1.AnswerAsksRequest{Asks: shown("t1s7", "t1s8"), Action: semperv1.AskAction_ASK_ACTION_CHOOSE}, connect.CodeInvalidArgument},
		{"the same ask twice", &semperv1.AnswerAsksRequest{Asks: shown("t1s7", "t1s7"), Action: semperv1.AskAction_ASK_ACTION_APPROVE}, connect.CodeInvalidArgument},
		{"without the version shown", &semperv1.AnswerAsksRequest{Asks: []*semperv1.AskShown{{InterruptId: ids["t1s7"]}, {InterruptId: ids["t1s8"]}},
			Action: semperv1.AskAction_ASK_ACTION_APPROVE}, connect.CodeInvalidArgument},
		{"a draft takes no approve", &semperv1.AnswerAsksRequest{Asks: shown("t1s7", "t1s2"), Action: semperv1.AskAction_ASK_ACTION_APPROVE}, connect.CodeFailedPrecondition},
		{"a connect request has no deny", &semperv1.AnswerAsksRequest{Asks: shown("t1s7", "t1s4"), Action: semperv1.AskAction_ASK_ACTION_APPROVE}, connect.CodeFailedPrecondition},
		{"one changed since it was shown", &semperv1.AnswerAsksRequest{Asks: []*semperv1.AskShown{{InterruptId: ids["t1s7"], EntryHash: ids["hash:t1s7"]},
			{InterruptId: ids["t1s8"], EntryHash: "old"}}, Action: semperv1.AskAction_ASK_ACTION_APPROVE}, connect.CodeFailedPrecondition},
	} {
		if _, err := e.client.AnswerAsks(ctx, connect.NewRequest(bad.req)); connect.CodeOf(err) != bad.code {
			t.Errorf("%s = %v, want %s", bad.name, err, bad.code)
		}
	}
	if n := count(t, e, `SELECT COUNT(*) FROM inputs WHERE kind = 'command'`); n != 0 {
		t.Fatalf("a refused batch recorded %d commands, want none: all or none", n)
	}

	req := &semperv1.AnswerAsksRequest{Asks: shown("t1s7", "t1s8"), Action: semperv1.AskAction_ASK_ACTION_APPROVE, ClientRequestId: "both-1",
		Client: semperv1.Client_CLIENT_BROWSER}
	res, err := e.client.AnswerAsks(ctx, connect.NewRequest(req))
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Msg.Answers) != 2 {
		t.Fatalf("answers = %v", res.Msg.Answers)
	}
	for i, a := range res.Msg.Answers {
		if a.Status.Action != semperv1.AskAction_ASK_ACTION_APPROVE || a.Status.State != semperv1.ActionState_ACTION_STATE_QUEUED ||
			a.Interrupt.Id != req.Asks[i].InterruptId || a.Interrupt.State != semperv1.InterruptState_INTERRUPT_STATE_RESOLVING {
			t.Errorf("answer %d = %v", i, a)
		}
	}
	h, err := e.client.ListHistory(ctx, connect.NewRequest(&semperv1.ListHistoryRequest{}))
	if err != nil {
		t.Fatal(err)
	}
	if len(h.Msg.Entries) != 2 || h.Msg.Entries[0].TogetherId == "" || h.Msg.Entries[0].TogetherId != h.Msg.Entries[1].TogetherId ||
		h.Msg.Entries[0].What != "Approve once" || h.Msg.Entries[0].Client != semperv1.Client_CLIENT_BROWSER {
		t.Errorf("history = %v, want two approvals tied together", h.Msg.Entries)
	}
	if _, err := e.client.AnswerAsks(ctx, connect.NewRequest(req)); err != nil {
		t.Errorf("the same request again = %v, want the first result", err)
	}
	if n := count(t, e, `SELECT COUNT(*) FROM inputs WHERE kind = 'command'`); n != 2 {
		t.Errorf("commands = %d after the same request twice, want 2", n)
	}
}
