package api

import (
	"context"
	"errors"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/types/known/durationpb"
	"google.golang.org/protobuf/types/known/timestamppb"

	semperv1 "github.com/dalton-hq/semper/gen/semper/v1"
	"github.com/dalton-hq/semper/internal/duty"
	"github.com/dalton-hq/semper/internal/engine"
	"github.com/dalton-hq/semper/internal/provider"
)

// Deadlines (duties) in the API (ARCHITECTURE 8.4 and 12). Creating, changing
// and deleting one is a command input, so a replay rebuilds it.

const (
	recentWindows = 20 // proto Duty.recent_windows
	previewDue    = 5  // proto Duty.next_due and PreviewDutySchedule
)

// DutyRecorder records a duty command: the writer's RecordDuty.
type DutyRecorder interface {
	RecordDuty(ctx context.Context, p provider.ID, botID string, c engine.CommandInput) error
}

// DutyRecorderFunc is a DutyRecorder.
type DutyRecorderFunc func(ctx context.Context, p provider.ID, botID string, c engine.CommandInput) error

func (f DutyRecorderFunc) RecordDuty(ctx context.Context, p provider.ID, botID string, c engine.CommandInput) error {
	return f(ctx, p, botID, c)
}

var dutyExpect = map[string]semperv1.DutyExpect{
	duty.ExpectReceiptOK: semperv1.DutyExpect_DUTY_EXPECT_RECEIPT_OK, duty.ExpectAnyActivity: semperv1.DutyExpect_DUTY_EXPECT_ANY_ACTIVITY,
}

var windowState = map[string]semperv1.DutyWindowState{
	engine.WindowPending: semperv1.DutyWindowState_DUTY_WINDOW_STATE_PENDING, engine.WindowMet: semperv1.DutyWindowState_DUTY_WINDOW_STATE_MET,
	engine.WindowMissed: semperv1.DutyWindowState_DUTY_WINDOW_STATE_MISSED, engine.WindowWaived: semperv1.DutyWindowState_DUTY_WINDOW_STATE_WAIVED,
}

// toDuty converts a duty with its recent windows, oldest first, and its next
// due times from now (none while paused).
func toDuty(d engine.DutyRow, windows []engine.DutyWindowRow, now time.Time) *semperv1.Duty {
	out := &semperv1.Duty{
		Id: d.ID, BotKey: BotKey(d.Provider, d.BotID), Name: d.Name, Schedule: d.Schedule, TimeZone: d.TimeZone,
		Grace: durationpb.New(d.Grace), Lookback: durationpb.New(d.Lookback), Expect: dutyExpect[d.Expect], Paused: d.Paused,
		RecentWindows: []*semperv1.DutyWindow{}, NextDue: []*timestamppb.Timestamp{},
	}
	for _, w := range windows {
		out.RecentWindows = append(out.RecentWindows, &semperv1.DutyWindow{DueAt: ts(w.DueAt), State: windowState[w.State], RunId: w.RunID})
	}
	if d.Paused {
		return out
	}
	if due, _, err := duty.Preview(d.Schedule, d.TimeZone, now, previewDue); err == nil {
		for _, t := range due {
			out.NextDue = append(out.NextDue, timestamppb.New(t))
		}
	}
	return out
}

// dutyWithWindows reads one duty's windows and converts it.
func dutyWithWindows(ctx context.Context, q engine.Queryer, d engine.DutyRow, now time.Time) (*semperv1.Duty, error) {
	windows, err := engine.RecentWindows(ctx, q, d.ID, recentWindows)
	if err != nil {
		return nil, err
	}
	return toDuty(d, windows, now), nil
}

// duties reads every duty with its windows.
func duties(ctx context.Context, q engine.Queryer, now time.Time) ([]*semperv1.Duty, error) {
	rows, err := engine.AllDuties(ctx, q)
	if err != nil {
		return nil, internal("duties", err)
	}
	out := []*semperv1.Duty{}
	for _, d := range rows {
		pd, err := dutyWithWindows(ctx, q, d, now)
		if err != nil {
			return nil, internal("duty windows", err)
		}
		out = append(out, pd)
	}
	return out, nil
}

// dutyEntity is the duty an event changed, for WatchEvents. A removed duty
// goes out as it was, without windows.
func (s *Service) dutyEntity(ctx context.Context, e engine.Event) *semperv1.Duty {
	q := steady{s.opt.Reader}
	now := s.opt.Now()
	if e.Duty != nil && e.Type == engine.EvDutyRemoved {
		return toDuty(*e.Duty, nil, now)
	}
	id := ""
	switch {
	case e.Duty != nil:
		id = e.Duty.ID
	case e.Window != nil:
		id = e.Window.DutyID
	}
	d, ok, err := engine.DutyByID(ctx, q, id)
	if err != nil || !ok {
		s.opt.Logger.Warn("duty event without its duty", "seq", e.Seq, "duty", id, "err", err)
		return nil
	}
	out, err := dutyWithWindows(ctx, q, d, now)
	if err != nil {
		s.opt.Logger.Warn("duty event without its windows", "seq", e.Seq, "err", err)
		return toDuty(d, nil, now)
	}
	return out
}

// ListDuties returns every duty with its recent windows and next due times.
func (s *Service) ListDuties(ctx context.Context, _ *connect.Request[semperv1.ListDutiesRequest]) (*connect.Response[semperv1.ListDutiesResponse], error) {
	out, err := duties(ctx, steady{s.opt.Reader}, s.opt.Now())
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&semperv1.ListDutiesResponse{Duties: out}), nil
}

func refuse(code connect.Code, msg string) error { return connect.NewError(code, duty.Problem(msg)) }

func errNoDuties() error {
	return refuse(connect.CodeUnimplemented, "Deadlines cannot be changed in this Semper.")
}

// UpsertDuty checks a duty and records it as a command. create_only refuses
// an id that exists, so adding a deadline never overwrites one.
func (s *Service) UpsertDuty(ctx context.Context, req *connect.Request[semperv1.UpsertDutyRequest]) (*connect.Response[semperv1.UpsertDutyResponse], error) {
	if s.opt.Duties == nil {
		return nil, errNoDuties()
	}
	m := req.Msg.Duty
	if m == nil {
		return nil, refuse(connect.CodeInvalidArgument, "Send the deadline to save.")
	}
	q := steady{s.opt.Reader}
	now := s.opt.Now()
	p, botID, ok := SplitBotKey(m.BotKey)
	if !ok {
		return nil, refuse(connect.CodeInvalidArgument, "Pick the agent the deadline is for.")
	}
	bot, ok, err := engine.BotByID(ctx, q, p, botID)
	switch {
	case err != nil:
		return nil, internal("agent", err)
	case !ok:
		return nil, refuse(connect.CodeNotFound, "Semper does not know the agent "+m.BotKey+".")
	case bot.IsGroup:
		return nil, refuse(connect.CodeFailedPrecondition, "A deadline is for one agent, not a group chat.")
	case bot.Gone:
		return nil, refuse(connect.CodeFailedPrecondition, "This agent is gone from "+appName(bot.Provider)+", so it cannot have a deadline.")
	}

	spec := duty.Spec{ID: m.Id, Name: m.Name, Schedule: m.Schedule, TimeZone: m.TimeZone,
		Grace: duty.DefaultGrace, Lookback: duty.DefaultLookback, Expect: duty.ExpectReceiptOK}
	if m.Grace != nil {
		spec.Grace = m.Grace.AsDuration()
	}
	if m.Lookback != nil {
		spec.Lookback = m.Lookback.AsDuration()
	}
	if m.Expect == semperv1.DutyExpect_DUTY_EXPECT_ANY_ACTIVITY {
		spec.Expect = duty.ExpectAnyActivity
	}
	if err := spec.Check(now); err != nil {
		var problem duty.Problem
		if errors.As(err, &problem) {
			return nil, connect.NewError(connect.CodeInvalidArgument, problem)
		}
		return nil, internal("check the deadline", err)
	}
	if cur, ok, err := engine.DutyByID(ctx, q, m.Id); err != nil {
		return nil, internal("duty", err)
	} else if ok && req.Msg.CreateOnly {
		return nil, refuse(connect.CodeAlreadyExists, "A deadline with the id "+m.Id+" exists already: pick another id.")
	} else if ok && (cur.Provider != p || cur.BotID != botID) {
		return nil, refuse(connect.CodeFailedPrecondition, "The id "+m.Id+" belongs to a deadline of another agent: pick another id.")
	}

	sched, _ := duty.Parse(spec.Schedule) // checked above
	c := engine.CommandInput{Kind: engine.CommandDutyUpsert, Duty: &engine.DutyCommand{
		ID: spec.ID, Name: spec.Name, Schedule: sched.String(), TimeZone: spec.TimeZone, GraceMs: spec.Grace.Milliseconds(),
		LookbackMs: spec.Lookback.Milliseconds(), Expect: spec.Expect, Paused: m.Paused,
	}}
	if err := s.opt.Duties.RecordDuty(ctx, p, botID, c); err != nil {
		return nil, internal("save the deadline", err)
	}
	d, ok, err := engine.DutyByID(ctx, q, m.Id)
	if err != nil || !ok {
		return nil, internal("read the deadline back", errors.Join(err, engine.ErrNotFound))
	}
	out, err := dutyWithWindows(ctx, q, d, now)
	if err != nil {
		return nil, internal("duty windows", err)
	}
	return connect.NewResponse(&semperv1.UpsertDutyResponse{Duty: out}), nil
}

// DeleteDuty records the removal of a duty, with its windows and its open
// missed interrupts.
func (s *Service) DeleteDuty(ctx context.Context, req *connect.Request[semperv1.DeleteDutyRequest]) (*connect.Response[semperv1.DeleteDutyResponse], error) {
	if s.opt.Duties == nil {
		return nil, errNoDuties()
	}
	d, ok, err := engine.DutyByID(ctx, steady{s.opt.Reader}, req.Msg.DutyId)
	switch {
	case err != nil:
		return nil, internal("duty", err)
	case !ok:
		return nil, refuse(connect.CodeNotFound, "There is no deadline with the id "+req.Msg.DutyId+".")
	}
	c := engine.CommandInput{Kind: engine.CommandDutyDelete, Duty: &engine.DutyCommand{ID: d.ID}}
	if err := s.opt.Duties.RecordDuty(ctx, d.Provider, d.BotID, c); err != nil {
		return nil, internal("delete the deadline", err)
	}
	return connect.NewResponse(&semperv1.DeleteDutyResponse{}), nil
}

// PreviewDutySchedule shows the next 5 due times and the schedule in words.
// A schedule that cannot work is an answer, not an RPC error: the form shows
// the sentence while the person types.
func (s *Service) PreviewDutySchedule(_ context.Context, req *connect.Request[semperv1.PreviewDutyScheduleRequest]) (*connect.Response[semperv1.PreviewDutyScheduleResponse], error) {
	out := &semperv1.PreviewDutyScheduleResponse{NextDue: []*timestamppb.Timestamp{}}
	due, desc, err := duty.Preview(req.Msg.Schedule, req.Msg.TimeZone, s.opt.Now(), previewDue)
	if err != nil {
		out.Error = err.Error()
		return connect.NewResponse(out), nil
	}
	out.Description = desc
	for _, t := range due {
		out.NextDue = append(out.NextDue, timestamppb.New(t))
	}
	return connect.NewResponse(out), nil
}
