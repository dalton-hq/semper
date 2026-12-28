package api

import (
	"context"
	"errors"
	"testing"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/types/known/durationpb"

	semperv1 "github.com/dalton-hq/semper/gen/semper/v1"
	"github.com/dalton-hq/semper/internal/engine"
	"github.com/dalton-hq/semper/internal/provider"
)

// setAsideEnv is answerEnv (an open choice and an open secret request) with
// the writer as the local recorder, and counts every call that could reach
// the provider.
func setAsideEnv(t *testing.T, allowed func(provider.ID, string) error) (*env, map[string]string, *int) {
	t.Helper()
	writes := new(int)
	var e *env
	e, ids := answerEnvWith(t, true, allowed, func(o *ServiceOptions) {
		o.Local = LocalFunc(func(ctx context.Context, p provider.ID, botID string, c engine.CommandInput) (engine.InterruptRow, error) {
			return e.w.RecordLocal(ctx, p, botID, c)
		})
		o.Sender = SenderFunc(func(context.Context, provider.ID, string, engine.CommandInput) (engine.OutboxRow, error) {
			*writes++
			return engine.OutboxRow{}, errors.New("no sends in this test")
		})
		answer := o.Answer
		o.Answer = SenderFunc(func(ctx context.Context, p provider.ID, botID string, c engine.CommandInput) (engine.OutboxRow, error) {
			*writes++
			return answer.Send(ctx, p, botID, c)
		})
	}, &e)
	return e, ids, writes
}

func TestNotNowSnoozesForAnHourAndSendsNothing(t *testing.T) {
	e, ids, writes := setAsideEnv(t, nil)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	w := watch(t, e, ctx, uint64(e.hub.Head()))

	*e.clock = e.clock.Add(time.Minute)
	res, err := e.client.SnoozeInterrupt(ctx, connect.NewRequest(&semperv1.SnoozeInterruptRequest{InterruptId: ids["choice"]}))
	if err != nil {
		t.Fatal(err)
	}
	in := res.Msg.Interrupt
	if in.State != semperv1.InterruptState_INTERRUPT_STATE_SNOOZED || !in.SnoozedUntil.AsTime().Equal(e.clock.Add(time.Hour)) {
		t.Errorf("response = %s until %v, want snoozed for 1 h from %v", in.State, in.SnoozedUntil.AsTime(), *e.clock)
	}
	if in.Ask == nil || in.Ask.Kind != "choice" {
		t.Errorf("the snoozed interrupt lost its ask: %v", in.Ask)
	}
	for {
		m := w.nextEvent(t)
		if m.GetInterrupt() != nil {
			if m.Type != engine.EvInterruptSnoozed || m.GetInterrupt().State != semperv1.InterruptState_INTERRUPT_STATE_SNOOZED {
				t.Errorf("event = %s %v", m.Type, m.GetInterrupt().State)
			}
			break
		}
	}
	snap, err := e.client.GetSnapshot(ctx, connect.NewRequest(&semperv1.GetSnapshotRequest{}))
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, it := range snap.Msg.Interrupts {
		if it.Id == ids["choice"] {
			found = it.State == semperv1.InterruptState_INTERRUPT_STATE_SNOOZED
		}
	}
	if !found {
		t.Error("the snapshot does not list the snoozed ask as snoozed")
	}

	// A longer Not now, within the limits.
	res, err = e.client.SnoozeInterrupt(ctx, connect.NewRequest(&semperv1.SnoozeInterruptRequest{InterruptId: ids["secret"], Duration: durationpb.New(3 * time.Hour)}))
	if err != nil || !res.Msg.Interrupt.SnoozedUntil.AsTime().Equal(e.clock.Add(3*time.Hour)) {
		t.Errorf("3 h snooze = %v, %v", res, err)
	}
	if *writes != 0 || count(t, e, `SELECT COUNT(*) FROM outbox`) != 0 {
		t.Errorf("provider calls %d, outbox rows %d: Not now must stay in Semper", *writes, count(t, e, `SELECT COUNT(*) FROM outbox`))
	}
}

func TestDismissClearsInSemperAndSendsNothing(t *testing.T) {
	e, ids, writes := setAsideEnv(t, nil)
	ctx := context.Background()
	res, err := e.client.DismissInterrupt(ctx, connect.NewRequest(&semperv1.DismissInterruptRequest{InterruptId: ids["secret"]}))
	if err != nil {
		t.Fatal(err)
	}
	if in := res.Msg.Interrupt; in.State != semperv1.InterruptState_INTERRUPT_STATE_DISMISSED || in.Resolution != "dismissed" || in.ResolvedAt == nil {
		t.Errorf("response = %v", in)
	}
	snap, err := e.client.GetSnapshot(ctx, connect.NewRequest(&semperv1.GetSnapshotRequest{}))
	if err != nil {
		t.Fatal(err)
	}
	for _, it := range snap.Msg.Interrupts {
		if it.Id == ids["secret"] {
			t.Error("the snapshot still lists the dismissed ask")
		}
	}
	if *writes != 0 || count(t, e, `SELECT COUNT(*) FROM outbox`) != 0 {
		t.Errorf("provider calls %d: Dismiss must stay in Semper", *writes)
	}
}

func TestNotNowAndDismissWorkOnAgentsTheGuardrailBlocks(t *testing.T) {
	e, ids, writes := setAsideEnv(t, func(provider.ID, string) error { return errors.New("answering this agent is off in this build") })
	ctx := context.Background()
	if _, err := e.client.SnoozeInterrupt(ctx, connect.NewRequest(&semperv1.SnoozeInterruptRequest{InterruptId: ids["choice"]})); err != nil {
		t.Errorf("Not now on a blocked agent: %v, want it to work: nothing goes out", err)
	}
	if _, err := e.client.DismissInterrupt(ctx, connect.NewRequest(&semperv1.DismissInterruptRequest{InterruptId: ids["choice"]})); err != nil {
		t.Errorf("Dismiss on a blocked agent: %v", err)
	}
	if *writes != 0 {
		t.Errorf("provider calls = %d", *writes)
	}
}

func TestNotNowAndDismissRefuse(t *testing.T) {
	e, ids, _ := setAsideEnv(t, nil)
	ctx := context.Background()
	// The choice gets an answer on its way; the secret is dismissed; the provider stops answering.
	if _, err := e.client.AnswerAsk(ctx, connect.NewRequest(&semperv1.AnswerAskRequest{InterruptId: ids["choice"], Action: semperv1.AskAction_ASK_ACTION_SKIP})); err != nil {
		t.Fatal(err)
	}
	if _, err := e.client.DismissInterrupt(ctx, connect.NewRequest(&semperv1.DismissInterruptRequest{InterruptId: ids["secret"]})); err != nil {
		t.Fatal(err)
	}
	if err := e.w.RecordHealth(ctx, "testbot", "auth_expired", "the sign-in expired"); err != nil {
		t.Fatal(err)
	}
	var down string
	snap, _ := e.client.GetSnapshot(ctx, connect.NewRequest(&semperv1.GetSnapshotRequest{}))
	for _, it := range snap.Msg.Interrupts {
		if it.Kind == semperv1.InterruptKind_INTERRUPT_KIND_PROVIDER_DOWN {
			down = it.Id
		}
	}
	if down == "" {
		t.Fatal("no provider_down interrupt")
	}

	snoozeFor := func(id string, d time.Duration) *semperv1.SnoozeInterruptRequest {
		return &semperv1.SnoozeInterruptRequest{InterruptId: id, Duration: durationpb.New(d)}
	}
	snoozes := []struct {
		name string
		req  *semperv1.SnoozeInterruptRequest
		code connect.Code
	}{
		{"unknown", &semperv1.SnoozeInterruptRequest{InterruptId: "int_nope"}, connect.CodeNotFound},
		{"too short", snoozeFor(ids["choice"], time.Minute), connect.CodeInvalidArgument},
		{"too long", snoozeFor(ids["choice"], 8*24*time.Hour), connect.CodeInvalidArgument},
		{"answer on its way", &semperv1.SnoozeInterruptRequest{InterruptId: ids["choice"]}, connect.CodeFailedPrecondition},
		{"dismissed", &semperv1.SnoozeInterruptRequest{InterruptId: ids["secret"]}, connect.CodeFailedPrecondition},
		{"provider down", &semperv1.SnoozeInterruptRequest{InterruptId: down}, connect.CodeFailedPrecondition},
	}
	for _, tt := range snoozes {
		if _, err := e.client.SnoozeInterrupt(ctx, connect.NewRequest(tt.req)); connect.CodeOf(err) != tt.code {
			t.Errorf("snooze %s: %v, want %v", tt.name, err, tt.code)
		}
	}
	dismisses := []struct {
		name string
		req  *semperv1.DismissInterruptRequest
		code connect.Code
	}{
		{"unknown", &semperv1.DismissInterruptRequest{InterruptId: "int_nope"}, connect.CodeNotFound},
		{"answer on its way", &semperv1.DismissInterruptRequest{InterruptId: ids["choice"]}, connect.CodeFailedPrecondition},
		{"twice", &semperv1.DismissInterruptRequest{InterruptId: ids["secret"]}, connect.CodeFailedPrecondition},
		{"provider down", &semperv1.DismissInterruptRequest{InterruptId: down}, connect.CodeFailedPrecondition},
		{"mark met on an ask", &semperv1.DismissInterruptRequest{InterruptId: ids["choice"], MarkDutyMet: true}, connect.CodeInvalidArgument},
	}
	for _, tt := range dismisses {
		if _, err := e.client.DismissInterrupt(ctx, connect.NewRequest(tt.req)); connect.CodeOf(err) != tt.code {
			t.Errorf("dismiss %s: %v, want %v", tt.name, err, tt.code)
		}
	}
}

func TestWithoutALocalRecorderNotNowIsUnavailable(t *testing.T) {
	e, ids := answerEnv(t, true, nil)
	ctx := context.Background()
	if _, err := e.client.SnoozeInterrupt(ctx, connect.NewRequest(&semperv1.SnoozeInterruptRequest{InterruptId: ids["choice"]})); connect.CodeOf(err) != connect.CodeUnimplemented {
		t.Errorf("snooze: %v, want unimplemented", err)
	}
	if _, err := e.client.DismissInterrupt(ctx, connect.NewRequest(&semperv1.DismissInterruptRequest{InterruptId: ids["choice"]})); connect.CodeOf(err) != connect.CodeUnimplemented {
		t.Errorf("dismiss: %v, want unimplemented", err)
	}
}
