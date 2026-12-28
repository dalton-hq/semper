package api

import (
	"context"
	"errors"
	"fmt"
	"time"

	"connectrpc.com/connect"

	semperv1 "github.com/dalton-hq/semper/gen/semper/v1"
	"github.com/dalton-hq/semper/internal/engine"
	"github.com/dalton-hq/semper/internal/provider"
)

// Not now (SnoozeInterrupt) and Dismiss (DismissInterrupt), DECISIONS 026.
// Both are local commands: recorded as inputs, so a replay rebuilds them, and
// never sent anywhere. Not now never sends a deny, and Dismiss never answers
// an ask in the provider. The dev guardrail does not apply: nothing goes out.

const (
	// NotNow is how long Not now hides an item when the request names no duration.
	NotNow    = time.Hour
	minSnooze = 5 * time.Minute
	maxSnooze = 7 * 24 * time.Hour
)

// Local records a command that stays in Semper and returns the interrupt after it.
type Local interface {
	Record(ctx context.Context, p provider.ID, botID string, c engine.CommandInput) (engine.InterruptRow, error)
}

// LocalFunc is a Local.
type LocalFunc func(ctx context.Context, p provider.ID, botID string, c engine.CommandInput) (engine.InterruptRow, error)

func (f LocalFunc) Record(ctx context.Context, p provider.ID, botID string, c engine.CommandInput) (engine.InterruptRow, error) {
	return f(ctx, p, botID, c)
}

// setAsideTarget finds the interrupt Not now or Dismiss acts on, or says why
// not. markMet: the request marks a missed deadline as done.
func (s *Service) setAsideTarget(ctx context.Context, id string, markMet bool) (engine.InterruptRow, error) {
	if s.opt.Local == nil {
		return engine.InterruptRow{}, connect.NewError(connect.CodeUnimplemented, errors.New("setting items aside is not available in this Semper"))
	}
	in, ok, err := engine.InterruptByID(ctx, steady{s.opt.Reader}, id)
	failed := func(msg string) error { return connect.NewError(connect.CodeFailedPrecondition, errors.New(msg)) }
	switch {
	case err != nil:
		return in, internal("interrupt", err)
	case !ok:
		return in, connect.NewError(connect.CodeNotFound, fmt.Errorf("nothing waits with id %s", id))
	case markMet && in.Kind != engine.KindMissedDuty:
		return in, connect.NewError(connect.CodeInvalidArgument, errors.New("only a missed deadline can be marked as done"))
	case in.Kind == engine.KindProviderDown:
		return in, failed("This clears by itself when " + appName(in.Provider) + " answers again.")
	case in.State == engine.IntResolving:
		return in, failed("An answer to this is already on its way.")
	case in.State != engine.IntOpen && in.State != engine.IntSnoozed:
		return in, failed("This no longer waits for you.")
	}
	return in, nil
}

// recordSetAside records the command and converts the interrupt it left.
func (s *Service) recordSetAside(ctx context.Context, in engine.InterruptRow, c engine.CommandInput) (*semperv1.Interrupt, error) {
	stamp(ctx, &c)
	row, err := s.opt.Local.Record(ctx, in.Provider, in.BotID, c)
	if err != nil {
		return nil, internal("record "+c.Kind, err)
	}
	return s.interrupt(ctx, steady{s.opt.Reader}, row), nil
}

// SnoozeInterrupt hides an item for a while (Not now): 1 h unless the request
// says otherwise, 5 min to 7 days. The timers reactor brings it back.
func (s *Service) SnoozeInterrupt(ctx context.Context, req *connect.Request[semperv1.SnoozeInterruptRequest]) (*connect.Response[semperv1.SnoozeInterruptResponse], error) {
	d := NotNow
	if req.Msg.Duration != nil {
		d = req.Msg.Duration.AsDuration()
		if d < minSnooze || d > maxSnooze {
			return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("snooze for 5 minutes to 7 days"))
		}
	}
	in, err := s.setAsideTarget(ctx, req.Msg.InterruptId, false)
	if err != nil {
		return nil, err
	}
	out, err := s.recordSetAside(ctx, in, engine.CommandInput{Kind: engine.CommandSnooze, InterruptID: in.ID, Duration: d,
		Client: clientOf(ctx, req.Msg.Client), Shown: in.Title})
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&semperv1.SnoozeInterruptResponse{Interrupt: out}), nil
}

// DismissInterrupt clears an item in Semper. With mark_duty_met, a missed
// deadline counts as done (its window waived).
func (s *Service) DismissInterrupt(ctx context.Context, req *connect.Request[semperv1.DismissInterruptRequest]) (*connect.Response[semperv1.DismissInterruptResponse], error) {
	in, err := s.setAsideTarget(ctx, req.Msg.InterruptId, req.Msg.MarkDutyMet)
	if err != nil {
		return nil, err
	}
	// A hook's match that waits is settled by Send or Drop: a Dismiss would
	// leave it waiting with no item (DECISIONS 218).
	if in.Kind == engine.KindHook && in.Hook != nil && (in.Hook.Face == engine.HookFaceConfirm || in.Hook.Face == engine.HookFaceHeld) {
		return nil, refuse(connect.CodeFailedPrecondition, "Send it or drop it: it waits for your choice.")
	}
	out, err := s.recordSetAside(ctx, in, engine.CommandInput{Kind: engine.CommandDismiss, InterruptID: in.ID, MarkDutyMet: req.Msg.MarkDutyMet,
		Client: clientOf(ctx, req.Msg.Client), Shown: in.Title})
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&semperv1.DismissInterruptResponse{Interrupt: out}), nil
}
