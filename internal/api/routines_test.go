package api

import (
	"context"
	"errors"
	"testing"
	"time"

	"connectrpc.com/connect"

	semperv1 "github.com/dalton-hq/semper/gen/semper/v1"
	"github.com/dalton-hq/semper/internal/engine"
	"github.com/dalton-hq/semper/internal/provider"
)

// routineEnv has a Claude agent with a nightly deployment (Run now and Pause
// on offer) and a Claude Desktop task Semper cannot start.
func routineEnv(t *testing.T, canAct bool, allowed func(provider.ID, string) error) (*env, *int) {
	t.Helper()
	var e *env
	queued := 0
	e = newEnv(t, time.Date(2026, 11, 15, 9, 0, 0, 0, time.UTC), func(o *ServiceOptions) {
		o.Act = SenderFunc(func(ctx context.Context, p provider.ID, botID string, c engine.CommandInput) (engine.OutboxRow, error) {
			queued++
			return e.w.RecordAction(ctx, p, botID, c)
		})
		o.Capabilities = func(provider.ID) provider.Capabilities { return provider.Capabilities{Routines: canAct} }
		o.SendAllowed = allowed
	})
	*e.clock = time.Date(2026, 11, 15, 8, 0, 0, 0, time.UTC)
	next := time.Date(2026, 11, 16, 2, 0, 0, 0, time.UTC)
	ctx := context.Background()
	if err := e.w.RecordRoster(ctx, "claude", []provider.Bot{{ID: "agent_1", Name: "Builder", Routines: []provider.Routine{{
		ID: "depl_01nightly", Name: "Nightly build", Schedule: "0 2 * * *", TimeZone: "UTC", State: provider.RoutineActive, NextRunAt: &next,
		Actions: []string{provider.RoutineRunNow, provider.RoutinePause}, OpenURL: "https://platform.claude.com/workspaces/default/deployments",
		Runs: []provider.RoutineRun{
			{ID: "drun_2", At: time.Date(2026, 11, 15, 2, 0, 0, 0, time.UTC), Trigger: "schedule", State: provider.RunFailed, Error: "its environment was archived"},
			{ID: "drun_1", At: time.Date(2026, 11, 14, 2, 0, 0, 0, time.UTC), Trigger: "manual", State: provider.RunStarted, SessionID: "sesn_1", RunID: "run_x"},
		},
	}}}}); err != nil {
		t.Fatal(err)
	}
	if err := e.w.RecordRoster(ctx, "claude-desktop", []provider.Bot{{ID: "daily-review", Name: "daily-review", Routines: []provider.Routine{{
		ID: "daily-review", Name: "daily-review", ScheduleNote: "Set in Claude Desktop", State: provider.RoutineUnknown,
		CannotStart: "Claude Desktop starts local tasks on its own. Semper cannot start them.",
		Runs:        []provider.RoutineRun{{ID: "s1", At: time.Date(2026, 11, 15, 7, 0, 0, 0, time.UTC), State: provider.RunSeen, SessionID: "s1", Inferred: true}},
	}}}}); err != nil {
		t.Fatal(err)
	}
	return e, &queued
}

func botByKey(t *testing.T, e *env, key string) *semperv1.Bot {
	t.Helper()
	snap, err := e.client.GetSnapshot(context.Background(), connect.NewRequest(&semperv1.GetSnapshotRequest{}))
	if err != nil {
		t.Fatal(err)
	}
	for _, b := range snap.Msg.Bots {
		if b.BotKey == key {
			return b
		}
	}
	t.Fatalf("no bot %s", key)
	return nil
}

// TestBotsCarryTheirRoutines: the snapshot shows each routine with its
// schedule, state, actions and runs, as the roster said.
func TestBotsCarryTheirRoutines(t *testing.T) {
	e, _ := routineEnv(t, true, nil)
	b := botByKey(t, e, "claude:agent_1")
	if len(b.Routines) != 1 {
		t.Fatalf("routines = %+v", b.Routines)
	}
	r := b.Routines[0]
	if r.Id != "depl_01nightly" || r.Name != "Nightly build" || r.Schedule != "0 2 * * *" || r.TimeZone != "UTC" ||
		r.State != semperv1.RoutineState_ROUTINE_STATE_ACTIVE || r.NextRunAt.AsTime() != time.Date(2026, 11, 16, 2, 0, 0, 0, time.UTC) ||
		len(r.Actions) != 2 || r.Actions[0] != semperv1.RoutineAction_ROUTINE_ACTION_RUN_NOW || r.Actions[1] != semperv1.RoutineAction_ROUTINE_ACTION_PAUSE ||
		r.OpenUrl == "" {
		t.Errorf("routine = %+v", r)
	}
	if len(r.Runs) != 2 {
		t.Fatalf("runs = %+v", r.Runs)
	}
	failed, started := r.Runs[0], r.Runs[1]
	if failed.State != semperv1.RoutineRunState_ROUTINE_RUN_STATE_FAILED || failed.Error != "its environment was archived" ||
		failed.Trigger != semperv1.RunTrigger_RUN_TRIGGER_SCHEDULE || failed.RunId != "" {
		t.Errorf("failed run = %+v", failed)
	}
	if started.State != semperv1.RoutineRunState_ROUTINE_RUN_STATE_STARTED || started.RunId != "run_x" || started.Trigger != semperv1.RunTrigger_RUN_TRIGGER_USER {
		t.Errorf("started run = %+v", started)
	}

	d := botByKey(t, e, "claude-desktop:daily-review").Routines[0]
	if d.State != semperv1.RoutineState_ROUTINE_STATE_UNKNOWN || d.ScheduleNote != "Set in Claude Desktop" || len(d.Actions) != 0 ||
		d.CannotStart == "" || !d.Runs[0].Inferred || d.Runs[0].State != semperv1.RoutineRunState_ROUTINE_RUN_STATE_SEEN {
		t.Errorf("local task = %+v", d)
	}
}

// TestActOnRoutineQueuesOnce: an action is recorded once per client request
// id, and its status names the routine.
func TestActOnRoutineQueuesOnce(t *testing.T) {
	e, queued := routineEnv(t, true, nil)
	ctx := context.Background()
	req := &semperv1.ActOnRoutineRequest{BotKey: "claude:agent_1", RoutineId: "depl_01nightly",
		Action: semperv1.RoutineAction_ROUTINE_ACTION_RUN_NOW, ClientRequestId: "req-1"}
	res, err := e.client.ActOnRoutine(ctx, connect.NewRequest(req))
	if err != nil {
		t.Fatal(err)
	}
	st := res.Msg.Status
	if st.RoutineId != "depl_01nightly" || st.RoutineAction != semperv1.RoutineAction_ROUTINE_ACTION_RUN_NOW ||
		st.State != semperv1.ActionState_ACTION_STATE_QUEUED || st.BotKey != "claude:agent_1" || st.ClientRequestId != "req-1" {
		t.Errorf("status = %+v", st)
	}
	if _, err := e.client.ActOnRoutine(ctx, connect.NewRequest(req)); err != nil {
		t.Fatal(err)
	}
	if *queued != 1 {
		t.Errorf("queued = %d, want 1 for the same request twice", *queued)
	}
	if n := count(t, e, `SELECT count(*) FROM outbox WHERE kind = 'action'`); n != 1 {
		t.Errorf("outbox rows = %d", n)
	}
}

// TestActOnRoutineRefusesWhatItShouldNotSend: nothing is queued for an
// action the routine does not offer, an unknown routine, a provider that
// cannot act, or an agent the dev guardrail blocks.
func TestActOnRoutineRefusesWhatItShouldNotSend(t *testing.T) {
	ctx := context.Background()
	e, queued := routineEnv(t, true, nil)
	for _, tt := range []struct {
		name string
		req  *semperv1.ActOnRoutineRequest
		code connect.Code
	}{
		{"no action", &semperv1.ActOnRoutineRequest{BotKey: "claude:agent_1", RoutineId: "depl_01nightly"}, connect.CodeInvalidArgument},
		{"a bad bot key", &semperv1.ActOnRoutineRequest{BotKey: "nope", RoutineId: "depl_01nightly", Action: semperv1.RoutineAction_ROUTINE_ACTION_PAUSE}, connect.CodeInvalidArgument},
		{"an unknown agent", &semperv1.ActOnRoutineRequest{BotKey: "claude:agent_9", RoutineId: "depl_01nightly", Action: semperv1.RoutineAction_ROUTINE_ACTION_PAUSE}, connect.CodeNotFound},
		{"an unknown routine", &semperv1.ActOnRoutineRequest{BotKey: "claude:agent_1", RoutineId: "depl_nope", Action: semperv1.RoutineAction_ROUTINE_ACTION_PAUSE}, connect.CodeNotFound},
		{"resume an active routine", &semperv1.ActOnRoutineRequest{BotKey: "claude:agent_1", RoutineId: "depl_01nightly", Action: semperv1.RoutineAction_ROUTINE_ACTION_RESUME}, connect.CodeFailedPrecondition},
		{"start a local task", &semperv1.ActOnRoutineRequest{BotKey: "claude-desktop:daily-review", RoutineId: "daily-review", Action: semperv1.RoutineAction_ROUTINE_ACTION_RUN_NOW}, connect.CodeFailedPrecondition},
	} {
		if _, err := e.client.ActOnRoutine(ctx, connect.NewRequest(tt.req)); connect.CodeOf(err) != tt.code {
			t.Errorf("%s: err = %v, want %v", tt.name, err, tt.code)
		}
	}
	_, err := e.client.ActOnRoutine(ctx, connect.NewRequest(&semperv1.ActOnRoutineRequest{BotKey: "claude-desktop:daily-review", RoutineId: "daily-review",
		Action: semperv1.RoutineAction_ROUTINE_ACTION_RUN_NOW}))
	var ce *connect.Error
	if !errors.As(err, &ce) || ce.Message() != "Claude Desktop starts local tasks on its own. Semper cannot start them." {
		t.Errorf("a local task says why: %v", err)
	}

	off, offQueued := routineEnv(t, false, nil)
	if _, err := off.client.ActOnRoutine(ctx, connect.NewRequest(&semperv1.ActOnRoutineRequest{BotKey: "claude:agent_1", RoutineId: "depl_01nightly",
		Action: semperv1.RoutineAction_ROUTINE_ACTION_PAUSE})); connect.CodeOf(err) != connect.CodeFailedPrecondition {
		t.Errorf("a provider that is not running = %v", err)
	}
	blocked, blockedQueued := routineEnv(t, true, func(provider.ID, string) error { return errors.New("dev builds write only to allowed agents") })
	if _, err := blocked.client.ActOnRoutine(ctx, connect.NewRequest(&semperv1.ActOnRoutineRequest{BotKey: "claude:agent_1", RoutineId: "depl_01nightly",
		Action: semperv1.RoutineAction_ROUTINE_ACTION_RUN_NOW})); connect.CodeOf(err) != connect.CodePermissionDenied {
		t.Errorf("the guardrail = %v", err)
	}
	if *queued+*offQueued+*blockedQueued != 0 {
		t.Errorf("queued %d, %d, %d; want nothing", *queued, *offQueued, *blockedQueued)
	}
	// Neither offers what it would refuse.
	for name, env := range map[string]*env{"not running": off, "guarded": blocked} {
		if r := botByKey(t, env, "claude:agent_1").Routines[0]; len(r.Actions) != 0 || r.CannotStart == "" {
			t.Errorf("%s: %v, want no actions and why", name, r)
		}
	}
}

// TestRoutineActionEventsNameTheRoutine: an action's result reaches watchers
// with its routine.
func TestRoutineActionEventsNameTheRoutine(t *testing.T) {
	st := toActionStatus(engine.ActionRow{ClientRequestID: "req-1", RoutineID: "depl_01nightly", Provider: "claude", BotID: "agent_1",
		Action: provider.RoutinePause, State: engine.ActionRejected, Error: "Claude no longer has this deployment", Verb: engine.CommandRoutine})
	if st.RoutineId != "depl_01nightly" || st.RoutineAction != semperv1.RoutineAction_ROUTINE_ACTION_PAUSE || st.Verb != semperv1.Verb_VERB_ROUTINE ||
		st.State != semperv1.ActionState_ACTION_STATE_REJECTED || st.Action != semperv1.AskAction_ASK_ACTION_UNSPECIFIED {
		t.Errorf("status = %+v", st)
	}
}
