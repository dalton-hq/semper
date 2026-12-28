package api

import (
	"context"
	"fmt"
	"slices"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/types/known/timestamppb"

	semperv1 "github.com/dalton-hq/semper/gen/semper/v1"
	"github.com/dalton-hq/semper/internal/engine"
	"github.com/dalton-hq/semper/internal/provider"
)

// Routines on the wire (DECISIONS 086, 089). Every provider fills the same
// shape on the roster: a Claude Code routine, a Claude scheduled deployment, a
// Claude Desktop local task. ActOnRoutine is the one way to run, pause or
// resume one.

var routineState = map[string]semperv1.RoutineState{
	provider.RoutineActive: semperv1.RoutineState_ROUTINE_STATE_ACTIVE, provider.RoutinePaused: semperv1.RoutineState_ROUTINE_STATE_PAUSED,
	provider.RoutineUnknown: semperv1.RoutineState_ROUTINE_STATE_UNKNOWN,
}

var routineAction = map[string]semperv1.RoutineAction{
	provider.RoutineRunNow: semperv1.RoutineAction_ROUTINE_ACTION_RUN_NOW, provider.RoutinePause: semperv1.RoutineAction_ROUTINE_ACTION_PAUSE,
	provider.RoutineResume: semperv1.RoutineAction_ROUTINE_ACTION_RESUME,
}

var routineRunState = map[string]semperv1.RoutineRunState{
	provider.RunStarted: semperv1.RoutineRunState_ROUTINE_RUN_STATE_STARTED, provider.RunFailed: semperv1.RoutineRunState_ROUTINE_RUN_STATE_FAILED,
	provider.RunSeen: semperv1.RoutineRunState_ROUTINE_RUN_STATE_SEEN,
}

// routineTrigger: a run started by hand (Claude says manual) is a person's.
var routineTrigger = map[string]semperv1.RunTrigger{
	"schedule": semperv1.RunTrigger_RUN_TRIGGER_SCHEDULE, "manual": semperv1.RunTrigger_RUN_TRIGGER_USER,
}

func toRoutines(rs []provider.Routine) []*semperv1.Routine {
	out := make([]*semperv1.Routine, 0, len(rs))
	for _, r := range rs {
		pr := &semperv1.Routine{Id: r.ID, Name: r.Name, Description: r.Description, Prompt: r.Prompt, Schedule: r.Schedule, TimeZone: r.TimeZone,
			ScheduleNote: r.ScheduleNote, State: routineState[r.State], PausedReason: r.PausedReason, CannotStart: r.CannotStart, OpenUrl: r.OpenURL}
		if pr.State == semperv1.RoutineState_ROUTINE_STATE_UNSPECIFIED {
			pr.State = semperv1.RoutineState_ROUTINE_STATE_UNKNOWN
		}
		if r.NextRunAt != nil {
			pr.NextRunAt = timestamppb.New(*r.NextRunAt)
		}
		if r.LastRunAt != nil {
			pr.LastRunAt = timestamppb.New(*r.LastRunAt)
		}
		for _, a := range r.Actions {
			if pa, ok := routineAction[a]; ok {
				pr.Actions = append(pr.Actions, pa)
			}
		}
		for _, run := range r.Runs {
			trig, ok := routineTrigger[run.Trigger]
			if !ok {
				trig = semperv1.RunTrigger_RUN_TRIGGER_UNKNOWN
			}
			pr.Runs = append(pr.Runs, &semperv1.RoutineRun{Id: run.ID, At: ts(run.At), Trigger: trig, State: routineRunState[run.State],
				RunId: run.RunID, Error: run.Error, Inferred: run.Inferred})
		}
		out = append(out, pr)
	}
	return out
}

// bot converts a bot row and keeps only the routine actions Semper can take
// now: none when it cannot queue them, when the provider is not running
// here, or when the dev guardrail refuses the agent. The app offers only
// what would go through.
func (s *Service) bot(b engine.BotRow, openInterrupts int, compliance float64) *semperv1.Bot {
	out := toBot(b, openInterrupts, compliance)
	if !b.Gone && !s.reads(b.Provider) {
		out.Health, out.Running, out.OpenRunId = semperv1.BotHealth_BOT_HEALTH_NOT_CONNECTED, false, ""
	}
	if len(out.Routines) == 0 {
		return out
	}
	why := s.whyNoRoutineActions(b.Provider, b.BotID)
	if why == "" {
		return out
	}
	for _, r := range out.Routines {
		if len(r.Actions) > 0 && r.CannotStart == "" {
			r.CannotStart = why
		}
		r.Actions = nil
	}
	return out
}

// whyNoRoutineActions says why Semper cannot act on an agent's routines now,
// or "" when it can.
func (s *Service) whyNoRoutineActions(p provider.ID, botID string) string {
	switch {
	case s.opt.Act == nil:
		return "This Semper cannot act on routines. Use " + appName(p) + "."
	case !s.caps(p).Routines:
		return "Semper is not reading " + appName(p) + " right now, so it cannot act on its routines. Look in Settings."
	}
	if s.opt.SendAllowed != nil {
		if err := s.opt.SendAllowed(p, botID); err != nil {
			return sentence(err.Error())
		}
	}
	return ""
}

// sentence starts a line with a capital and ends it with a period.
func sentence(s string) string {
	if s == "" {
		return s
	}
	r := []rune(s)
	if r[0] >= 'a' && r[0] <= 'z' {
		r[0] -= 'a' - 'A'
	}
	if last := r[len(r)-1]; last != '.' && last != '!' && last != '?' {
		r = append(r, '.')
	}
	return string(r)
}

// ActOnRoutine records one routine action a person clicked: Run now, Pause
// or Resume, held for the Undo window in the app. It answers once the action
// is recorded; delivery shows up as action.* events, and the next roster read
// shows the change. Nothing here is ever sent on its own, and it is refused
// in words before any call when the routine does not offer the action.
func (s *Service) ActOnRoutine(ctx context.Context, req *connect.Request[semperv1.ActOnRoutineRequest]) (*connect.Response[semperv1.ActOnRoutineResponse], error) {
	m := req.Msg
	action := ""
	for a, pa := range routineAction {
		if pa == m.Action {
			action = a
		}
	}
	if action == "" {
		return nil, invalid("say what to do: run now, pause or resume")
	}
	q := steady{s.opt.Reader}
	if m.ClientRequestId != "" && len(m.ClientRequestId) <= maxClientRequestID { // the same request again: the first result
		if r, ok, err := engine.OutboxByRequestID(ctx, q, m.ClientRequestId); err == nil && ok {
			return connect.NewResponse(&semperv1.ActOnRoutineResponse{Status: statusOfRow(r)}), nil
		}
	}
	p, botID, err := s.agentFor(ctx, m.BotKey, m.ClientRequestId)
	if err != nil {
		return nil, err
	}
	b, _, err := engine.BotByID(ctx, q, p, botID)
	if err != nil {
		return nil, internal("agent", err)
	}
	i := slices.IndexFunc(b.Routines, func(r provider.Routine) bool { return r.ID == m.RoutineId })
	if i < 0 {
		return nil, connect.NewError(connect.CodeNotFound, fmt.Errorf("%s has no routine %s", b.Name, m.RoutineId))
	}
	r := b.Routines[i]
	if !slices.Contains(r.Actions, action) {
		switch {
		case r.CannotStart != "":
			return nil, failedPrecondition(r.CannotStart)
		case action == provider.RoutineResume:
			return nil, failedPrecondition("This routine is not paused.")
		case action == provider.RoutinePause && r.State == provider.RoutinePaused:
			return nil, failedPrecondition("This routine is already paused.")
		}
		return nil, failedPrecondition("Semper cannot do that for this routine. Use " + appName(p) + ".")
	}
	if !s.caps(p).Routines {
		return nil, failedPrecondition("Semper is not reading " + appName(p) + " right now, so it cannot act on its routines. Look in Settings.")
	}
	if err := s.guard(p, botID); err != nil {
		return nil, err
	}
	st, err := s.act(ctx, p, botID, engine.CommandInput{Kind: engine.CommandRoutine, ClientRequestID: m.ClientRequestId,
		RoutineID: r.ID, RoutineName: r.Name, Action: action, Client: clientOf(ctx, m.Client), Shown: r.Name})
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&semperv1.ActOnRoutineResponse{Status: st}), nil
}
