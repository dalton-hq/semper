package api

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"connectrpc.com/connect"

	semperv1 "github.com/dalton-hq/semper/gen/semper/v1"
	"github.com/dalton-hq/semper/internal/devices"
	"github.com/dalton-hq/semper/internal/engine"
	"github.com/dalton-hq/semper/internal/provider"
	"github.com/dalton-hq/semper/internal/suggest"
)

// kgRecorder is the writer as the KeepGoingRecorder, read once the env exists.
type kgRecorder struct{ e **env }

func (r kgRecorder) RecordKeepGoing(ctx context.Context, p provider.ID, botID string, c engine.CommandInput) (engine.KeepGoingRow, error) {
	return (*r.e).w.RecordKeepGoing(ctx, p, botID, c)
}

func (r kgRecorder) RecordKeepGoingInput(ctx context.Context, p provider.ID, botID string, in engine.KeepGoingInput) error {
	return (*r.e).w.RecordKeepGoingInput(ctx, p, botID, in)
}

// keepGoingEnv: Testbot (blog, research, a group, a gone agent and one the
// dev guardrail refuses), Hermes, Claude Duet through the connector and Claude
// Desktop (takes no message).
func keepGoingEnv(t *testing.T) *env {
	t.Helper()
	var e *env
	e = newEnv(t, time.Date(2026, 11, 13, 9, 0, 0, 0, time.UTC), func(o *ServiceOptions) {
		o.Sender = SenderFunc(func(ctx context.Context, p provider.ID, botID string, c engine.CommandInput) (engine.OutboxRow, error) {
			return e.w.RecordSend(ctx, p, botID, c)
		})
		o.Act = SenderFunc(func(ctx context.Context, p provider.ID, botID string, c engine.CommandInput) (engine.OutboxRow, error) {
			return e.w.RecordAction(ctx, p, botID, c)
		})
		o.KeepGoing = kgRecorder{&e}
		o.Capabilities = func(p provider.ID) provider.Capabilities {
			switch p {
			case "testbot", "hermes", "claude-duet":
				return provider.Capabilities{Send: true, Stop: p == "testbot"}
			}
			return provider.Capabilities{}
		}
		o.SendAllowed = func(_ provider.ID, botID string) error {
			if botID == "test-only" {
				return errors.New("this dev build sends only to the agents you allow")
			}
			return nil
		}
	})
	*e.clock = time.Date(2026, 11, 13, 8, 0, 0, 0, time.UTC)
	ctx := context.Background()
	raw := json.RawMessage(`{}`)
	rosters := map[provider.ID][]provider.Bot{
		"testbot": {{ID: "blog", Name: "blog", Raw: raw}, {ID: "research", Name: "research", Raw: raw},
			{ID: "team", Name: "team", IsGroup: true, MemberIDs: []string{"blog"}, Raw: raw}, {ID: "test-only", Name: "test-only", Raw: raw},
			{ID: "oldie", Name: "oldie", Raw: raw}},
		"hermes":         {{ID: "builder", Name: "builder", Raw: raw}},
		"claude-duet":    {{ID: "planner", Name: "planner", Raw: raw}},
		"claude-desktop": {{ID: "local", Name: "local", Raw: raw}},
	}
	for p, bots := range rosters {
		if err := e.w.RecordRoster(ctx, p, bots); err != nil {
			t.Fatal(err)
		}
	}
	// oldie leaves Testbot.
	if err := e.w.RecordRoster(ctx, "testbot", rosters["testbot"][:4]); err != nil {
		t.Fatal(err)
	}
	return e
}

func setKG(e *env, req *semperv1.SetKeepGoingRequest) (*semperv1.KeepGoing, error) {
	res, err := e.client.SetKeepGoing(context.Background(), connect.NewRequest(req))
	if err != nil {
		return nil, err
	}
	return res.Msg.KeepGoing, nil
}

func snapKG(t *testing.T, e *env) map[string]*semperv1.KeepGoing {
	t.Helper()
	snap, err := e.client.GetSnapshot(context.Background(), connect.NewRequest(&semperv1.GetSnapshotRequest{}))
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]*semperv1.KeepGoing{}
	for _, k := range snap.Msg.KeepGoing {
		out[k.BotKey] = k
	}
	return out
}

func TestSetKeepGoingChecksWhatItIsGiven(t *testing.T) {
	e := keepGoingEnv(t)
	for _, tt := range []struct {
		name string
		req  *semperv1.SetKeepGoingRequest
		want connect.Code
	}{
		{"no key", &semperv1.SetKeepGoingRequest{BotKey: "blog", On: true}, connect.CodeInvalidArgument},
		{"a cap too big", &semperv1.SetKeepGoingRequest{BotKey: "testbot:blog", On: true, Cap: 51}, connect.CodeInvalidArgument},
		{"a cap below one", &semperv1.SetKeepGoingRequest{BotKey: "testbot:blog", On: true, Cap: -1}, connect.CodeInvalidArgument},
		{"an unknown zone", &semperv1.SetKeepGoingRequest{BotKey: "testbot:blog", On: true, TimeZone: "Mars/Base"}, connect.CodeInvalidArgument},
		{"the machine's zone", &semperv1.SetKeepGoingRequest{BotKey: "testbot:blog", On: true, TimeZone: "Local"}, connect.CodeInvalidArgument},
		{"an unknown agent", &semperv1.SetKeepGoingRequest{BotKey: "testbot:nobody", On: true}, connect.CodeNotFound},
		{"a group chat", &semperv1.SetKeepGoingRequest{BotKey: "testbot:team", On: true}, connect.CodeFailedPrecondition},
		{"a gone agent", &semperv1.SetKeepGoingRequest{BotKey: "testbot:oldie", On: true}, connect.CodeFailedPrecondition},
		{"Claude Desktop", &semperv1.SetKeepGoingRequest{BotKey: "claude-desktop:local", On: true}, connect.CodeFailedPrecondition},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if _, err := setKG(e, tt.req); connect.CodeOf(err) != tt.want {
				t.Fatalf("err = %v, want %v", err, tt.want)
			}
		})
	}
	// Off is always allowed.
	if k, err := setKG(e, &semperv1.SetKeepGoingRequest{BotKey: "testbot:team"}); err != nil || k.On {
		t.Errorf("off on a group = %+v, %v", k, err)
	}
}

// A phone may turn Keep going off; turning it on, or changing its cap, is
// standing consent, given on the computer that runs Semper (DECISIONS 293).
func TestSetKeepGoingThroughTheDeviceDoorOnlyTurnsItOff(t *testing.T) {
	e := keepGoingEnv(t)
	if _, err := setKG(e, &semperv1.SetKeepGoingRequest{BotKey: "testbot:blog", On: true}); err != nil {
		t.Fatal(err)
	}
	phone := devices.WithCaller(context.Background(), &devices.Caller{Device: &engine.DeviceRow{ID: "dev_1", Platform: engine.DevicePlatformIOS}})
	for _, tt := range []struct {
		name string
		req  *semperv1.SetKeepGoingRequest
	}{
		{"on", &semperv1.SetKeepGoingRequest{BotKey: "testbot:blog", On: true}},
		{"off with a new cap", &semperv1.SetKeepGoingRequest{BotKey: "testbot:blog", Cap: 20}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			_, err := e.svc.SetKeepGoing(phone, connect.NewRequest(tt.req))
			if connect.CodeOf(err) != connect.CodePermissionDenied {
				t.Fatalf("err = %v, want permission denied", err)
			}
		})
	}
	res, err := e.svc.SetKeepGoing(phone, connect.NewRequest(&semperv1.SetKeepGoingRequest{BotKey: "testbot:blog"}))
	if err != nil || res.Msg.KeepGoing.On {
		t.Fatalf("off from a phone = %+v, %v", res, err)
	}
}

func TestSetKeepGoingTurnsItOnAndTheSnapshotShowsEveryAgent(t *testing.T) {
	e := keepGoingEnv(t)
	k, err := setKG(e, &semperv1.SetKeepGoingRequest{BotKey: "testbot:blog", On: true, Cap: 5, TimeZone: "Asia/Jerusalem",
		Client: semperv1.Client_CLIENT_DESKTOP})
	if err != nil {
		t.Fatal(err)
	}
	if !k.On || k.Cap != 5 || k.TimeZone != "Asia/Jerusalem" || k.Route != "" || k.Cannot != "" {
		t.Fatalf("keep going = %+v", k)
	}
	// Idle: its next task is on its way at once, Suggest tasks (no open suggestion).
	if k.Step == nil || k.Step.Kind != semperv1.KeepGoingStepKind_KEEP_GOING_STEP_KIND_SUGGEST ||
		k.Step.State != semperv1.KeepGoingStepState_KEEP_GOING_STEP_STATE_READY {
		t.Errorf("step = %+v", k.Step)
	}
	all := snapKG(t, e)
	if got := all["testbot:blog"]; got == nil || !got.On || got.Cap != 5 {
		t.Errorf("blog = %+v", got)
	}
	if got := all["testbot:research"]; got == nil || got.On || got.Cap != engine.KeepGoingCap || got.TimeZone != "UTC" {
		t.Errorf("research (never switched) = %+v", got)
	}
	if got := all["claude-duet:planner"]; got == nil || got.Route != RouteKeepGoingPickup || got.Cannot != "" {
		t.Errorf("planner = %+v, want the pickup route", got)
	}
	if got := all["hermes:builder"]; got == nil || got.Route != "" {
		t.Errorf("builder = %+v", got)
	}
	for _, key := range []string{"testbot:team", "claude-desktop:local"} {
		if got := all[key]; got == nil || got.Cannot == "" {
			t.Errorf("%s = %+v, want why it cannot", key, got)
		}
	}
}

func TestKeepGoingSendIsASendMarkedAsSempers(t *testing.T) {
	e := keepGoingEnv(t)
	ctx := context.Background()
	if _, err := setKG(e, &semperv1.SetKeepGoingRequest{BotKey: "testbot:blog", On: true}); err != nil {
		t.Fatal(err)
	}
	row, ok, err := engine.KeepGoingOf(ctx, e.db.Reader(), "testbot", "blog")
	if err != nil || !ok || len(row.Ready()) != 1 {
		t.Fatalf("row = %+v, %v, %v", row, ok, err)
	}
	step := row.Ready()[0]
	if err := e.svc.KeepGoingSend(ctx, row, step); err != nil {
		t.Fatal(err)
	}
	send, ok, err := engine.SendByNonce(ctx, e.db.Reader(), engine.FireNonce(step.ID))
	if err != nil || !ok || send.KeepGoing != engine.StepSuggest || !send.Suggest || send.Text != suggest.Prompt(false) {
		t.Fatalf("send = %+v, %v, %v", send, ok, err)
	}
	// The same step again: stale, and nothing more is sent.
	if err := e.svc.KeepGoingSend(ctx, row, step); err != nil {
		t.Errorf("again = %v, want nil", err)
	}
	h, err := e.client.ListHistory(ctx, connect.NewRequest(&semperv1.ListHistoryRequest{}))
	if err != nil {
		t.Fatal(err)
	}
	var whats []string
	for _, x := range h.Msg.Entries {
		whats = append(whats, x.What)
	}
	if len(whats) != 1 || whats[0] != "Keep going: Suggest tasks" {
		t.Errorf("history = %q", whats)
	}
	if k := snapKG(t, e)["testbot:blog"]; k.StartsToday != 1 || k.Step.State != semperv1.KeepGoingStepState_KEEP_GOING_STEP_STATE_SENT {
		t.Errorf("after the send = %+v", k)
	}
}

// TestKeepGoingSendRespectsTheDevGuardrail: refused, it says why and turns off.
func TestKeepGoingSendRespectsTheDevGuardrail(t *testing.T) {
	e := keepGoingEnv(t)
	ctx := context.Background()
	if _, err := setKG(e, &semperv1.SetKeepGoingRequest{BotKey: "testbot:test-only", On: true}); err != nil {
		t.Fatal(err)
	}
	row, _, _ := engine.KeepGoingOf(ctx, e.db.Reader(), "testbot", "test-only")
	if err := e.svc.KeepGoingSend(ctx, row, row.Ready()[0]); err != nil {
		t.Fatal(err)
	}
	if _, ok, _ := engine.SendByNonce(ctx, e.db.Reader(), engine.FireNonce(row.Step.ID)); ok {
		t.Fatal("the guardrail let a send through")
	}
	k := snapKG(t, e)["testbot:test-only"]
	if k.On || k.Off != semperv1.KeepGoingOff_KEEP_GOING_OFF_CANNOT || k.OffDetail != "this dev build sends only to the agents you allow" {
		t.Errorf("after the refusal = %+v", k)
	}
}

// TestStopAllTurnsKeepGoingOffForEveryAgent, the ones it does not stop too.
func TestStopAllTurnsKeepGoingOffForEveryAgent(t *testing.T) {
	e := keepGoingEnv(t)
	ctx := context.Background()
	for _, key := range []string{"testbot:blog", "hermes:builder"} {
		if _, err := setKG(e, &semperv1.SetKeepGoingRequest{BotKey: key, On: true}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := e.client.StopAgents(ctx, connect.NewRequest(&semperv1.StopAgentsRequest{ClientRequestId: "sa1",
		Agents: []*semperv1.StopAgent{{BotKey: "testbot:research"}}})); err != nil {
		t.Fatal(err)
	}
	all := snapKG(t, e)
	for _, key := range []string{"testbot:blog", "hermes:builder"} {
		if k := all[key]; k.On || k.Off != semperv1.KeepGoingOff_KEEP_GOING_OFF_STOP_ALL {
			t.Errorf("%s = %+v, want off by Stop all", key, k)
		}
	}
}

// TestSempersOwnSendsAreFoundInHistory: a send Semper made by itself is in
// History under its own words, found by them, and a refusal says why in
// words, never as the backend's raw line (DECISIONS 288, 294).
func TestSempersOwnSendsAreFoundInHistory(t *testing.T) {
	e := keepGoingEnv(t)
	ctx := context.Background()
	if _, err := setKG(e, &semperv1.SetKeepGoingRequest{BotKey: "testbot:blog", On: true}); err != nil {
		t.Fatal(err)
	}
	row, ok, err := engine.KeepGoingOf(ctx, e.db.Reader(), "testbot", "blog")
	if err != nil || !ok || len(row.Ready()) != 1 {
		t.Fatalf("row = %+v, %v, %v", row, ok, err)
	}
	step := row.Ready()[0]
	if err := e.svc.KeepGoingSend(ctx, row, step); err != nil {
		t.Fatal(err)
	}
	out, ok, err := engine.OutboxByRequestID(ctx, e.db.Reader(), step.ID)
	if err != nil || !ok {
		t.Fatalf("outbox = %v %v", ok, err)
	}
	out.State, out.LastError = engine.OutboxFailed, "the provider refused: SendMessage: HTTP 400: Error"
	if err := e.w.UpdateOutbox(ctx, out, engine.SendRejected); err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{"keep going", "suggest", "did not accept"} {
		h, err := e.client.ListHistory(ctx, connect.NewRequest(&semperv1.ListHistoryRequest{Query: q}))
		if err != nil {
			t.Fatal(err)
		}
		if len(h.Msg.Entries) != 1 {
			t.Fatalf("History for %q = %d entries, want Semper's send", q, len(h.Msg.Entries))
		}
		x := h.Msg.Entries[0]
		if x.What != "Keep going: Suggest tasks" || x.Kind != semperv1.HistoryKind_HISTORY_KIND_SEND || x.State != semperv1.ActionState_ACTION_STATE_REJECTED ||
			x.Note != "testbot did not accept this, so nothing changed. Check it in testbot." || x.BotKey != "testbot:blog" {
			t.Errorf("History for %q = %+v", q, x)
		}
	}
	if h, err := e.client.ListHistory(ctx, connect.NewRequest(&semperv1.ListHistoryRequest{Query: "HTTP"})); err != nil || len(h.Msg.Entries) != 0 {
		t.Errorf("the raw line is still what History finds: %v %v", h, err)
	}
}
