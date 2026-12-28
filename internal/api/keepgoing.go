package api

import (
	"context"
	"errors"
	"fmt"
	"time"

	"connectrpc.com/connect"

	semperv1 "github.com/dalton-hq/semper/gen/semper/v1"
	"github.com/dalton-hq/semper/internal/devices"
	"github.com/dalton-hq/semper/internal/engine"
	"github.com/dalton-hq/semper/internal/provider"
	"github.com/dalton-hq/semper/internal/provider/connector"
)

// Keep going (DECISIONS 288 to 293): for an agent
// the person switched on, Semper starts its next task when a run ends,
// nudges a run that stopped moving, and tells it to go on past a question
// nobody answered. The reducer decides each step; the daemon sends the ones
// that are ready through KeepGoingSend. Nothing here answers an ask.

// KeepGoingRecorder records the switch (the writer's RecordKeepGoing) and a
// step that could not go (RecordKeepGoingInput).
type KeepGoingRecorder interface {
	RecordKeepGoing(ctx context.Context, p provider.ID, botID string, c engine.CommandInput) (engine.KeepGoingRow, error)
	RecordKeepGoingInput(ctx context.Context, p provider.ID, botID string, in engine.KeepGoingInput) error
}

// RouteKeepGoingPickup says the next task waits in Semper until the agent
// calls semper_answers: Semper cannot start a connector agent's run.
const RouteKeepGoingPickup = "pickup"

var keepGoingKind = map[string]semperv1.KeepGoingStepKind{
	engine.StepStart:      semperv1.KeepGoingStepKind_KEEP_GOING_STEP_KIND_START,
	engine.StepSuggest:    semperv1.KeepGoingStepKind_KEEP_GOING_STEP_KIND_SUGGEST,
	engine.StepRetry:      semperv1.KeepGoingStepKind_KEEP_GOING_STEP_KIND_RETRY,
	engine.StepNudge:      semperv1.KeepGoingStepKind_KEEP_GOING_STEP_KIND_NUDGE,
	engine.StepUnanswered: semperv1.KeepGoingStepKind_KEEP_GOING_STEP_KIND_UNANSWERED,
	engine.StepNote:       semperv1.KeepGoingStepKind_KEEP_GOING_STEP_KIND_NOTE,
}

var keepGoingState = map[string]semperv1.KeepGoingStepState{
	engine.StepPlanned: semperv1.KeepGoingStepState_KEEP_GOING_STEP_STATE_PLANNED,
	engine.StepReady:   semperv1.KeepGoingStepState_KEEP_GOING_STEP_STATE_READY,
	engine.StepSent:    semperv1.KeepGoingStepState_KEEP_GOING_STEP_STATE_SENT,
	engine.StepDone:    semperv1.KeepGoingStepState_KEEP_GOING_STEP_STATE_DONE,
	engine.StepFailed:  semperv1.KeepGoingStepState_KEEP_GOING_STEP_STATE_FAILED,
	engine.StepDropped: semperv1.KeepGoingStepState_KEEP_GOING_STEP_STATE_DROPPED,
}

var keepGoingOff = map[string]semperv1.KeepGoingOff{
	engine.KeepGoingOffStop:    semperv1.KeepGoingOff_KEEP_GOING_OFF_STOP,
	engine.KeepGoingOffStopAll: semperv1.KeepGoingOff_KEEP_GOING_OFF_STOP_ALL,
	engine.KeepGoingOffErrors:  semperv1.KeepGoingOff_KEEP_GOING_OFF_ERRORS,
	engine.KeepGoingOffCannot:  semperv1.KeepGoingOff_KEEP_GOING_OFF_CANNOT,
}

var keepGoingRest = map[string]semperv1.KeepGoingRest{
	engine.RestCap:      semperv1.KeepGoingRest_KEEP_GOING_REST_CAP,
	engine.RestNoTasks:  semperv1.KeepGoingRest_KEEP_GOING_REST_NO_TASKS,
	engine.RestOwnWords: semperv1.KeepGoingRest_KEEP_GOING_REST_OWN_WORDS,
	engine.RestNoAnswer: semperv1.KeepGoingRest_KEEP_GOING_REST_NO_ANSWER,
}

// keepGoingWhat is what a Keep going send says in the history: Semper sent
// it, and why.
var keepGoingWhat = map[string]string{
	engine.StepStart:      "Keep going: next task",
	engine.StepSuggest:    "Keep going: Suggest tasks",
	engine.StepRetry:      "Keep going: try again",
	engine.StepNudge:      "Keep going: no progress",
	engine.StepUnanswered: "Keep going: no answer yet",
}

func toKeepGoingStep(p provider.ID, s *engine.KeepGoingStep) *semperv1.KeepGoingStep {
	if s == nil {
		return nil
	}
	out := &semperv1.KeepGoingStep{Id: s.ID, Kind: keepGoingKind[s.Kind], State: keepGoingState[s.State], DueAt: ts(s.DueAt),
		SentAt: tsPtr(s.SentAt), SuggestionId: s.SuggestionID, Title: s.Title, Nonce: s.Nonce, RunId: s.RunID, Error: s.Why}
	if out.Error == "" {
		out.Error = refusalWords(p, s.Error)
	}
	return out
}

// toKeepGoing is one agent's Keep going as the app shows it, at now: the
// starts counted on the person's day, why Semper cannot keep it going, and
// how its next task reaches it.
func toKeepGoing(k engine.KeepGoingRow, cannot string, now time.Time) *semperv1.KeepGoing {
	out := &semperv1.KeepGoing{BotKey: BotKey(k.Provider, k.BotID), On: k.On && cannot == "", Cap: int32(k.Cap), TimeZone: k.TimeZone,
		StartsToday: int32(k.StartsOn(now)), Off: keepGoingOff[k.Off], OffDetail: k.OffDetail, Rest: keepGoingRest[k.Rest],
		RestUntil: tsPtr(k.RestUntil), Step: toKeepGoingStep(k.Provider, k.Step), Poke: toKeepGoingStep(k.Provider, k.Poke), Errors: int32(k.Errors),
		StuckSince: tsPtr(k.StuckSince), StuckRunId: k.StuckRun, ChangedAt: ts(k.ChangedAt), Cannot: cannot}
	if !k.On {
		out.Rest, out.RestUntil, out.StuckSince, out.StuckRunId = 0, nil, nil, ""
	}
	if k.ChangedAt.IsZero() {
		out.ChangedAt = nil
	}
	if engine.Echoes(k.Provider) {
		out.Route = RouteKeepGoingPickup
	}
	return out
}

// keepGoingFor is an agent's Keep going. One that listens now (DECISIONS 353)
// takes its next task at once: nothing waits for it to check in.
func (s *Service) keepGoingFor(k engine.KeepGoingRow, b engine.BotRow, now time.Time) *semperv1.KeepGoing {
	out := toKeepGoing(k, s.keepGoingCannot(b), now)
	if toBotRoute(b) == connector.RouteListening {
		out.Route = ""
	}
	return out
}

// keepGoingCannot says why Semper cannot keep an agent going, or "".
func (s *Service) keepGoingCannot(b engine.BotRow) string {
	caps := s.caps(b.Provider)
	switch {
	case b.Gone:
		return "This agent is gone from " + appName(b.Provider) + "."
	case b.IsGroup:
		return "This is a group chat: turn Keep going on for one of its agents."
	case !caps.Send:
		return "Semper cannot send to this agent, so it cannot start its next task."
	}
	return ""
}

// keepGoingAll is every agent's Keep going for the snapshot: the saved row,
// or the defaults for an agent never switched on.
func (s *Service) keepGoingAll(ctx context.Context, q engine.Queryer, bots []engine.BotRow, now time.Time) ([]*semperv1.KeepGoing, error) {
	rows, err := engine.KeepGoingRows(ctx, q)
	if err != nil {
		return nil, internal("keep going", err)
	}
	byKey := map[string]engine.KeepGoingRow{}
	for _, k := range rows {
		byKey[engine.BotKeyOf(k.Provider, k.BotID)] = k
	}
	var out []*semperv1.KeepGoing
	for _, b := range bots {
		k, ok := byKey[engine.BotKeyOf(b.Provider, b.BotID)]
		if !ok {
			k = engine.KeepGoingRow{Provider: b.Provider, BotID: b.BotID, Cap: engine.KeepGoingCap, TimeZone: "UTC"}
		}
		out = append(out, s.keepGoingFor(k, b, now))
	}
	return out, nil
}

// SetKeepGoing turns Keep going on or off for one agent, or sets its cap or
// time zone. Turning it on lets Semper start the agent's next task when it
// is idle, up to the cap a day.
func (s *Service) SetKeepGoing(ctx context.Context, req *connect.Request[semperv1.SetKeepGoingRequest]) (*connect.Response[semperv1.SetKeepGoingResponse], error) {
	if s.opt.KeepGoing == nil {
		return nil, refuse(connect.CodeUnimplemented, "Keep going is not available in this Semper.")
	}
	m := req.Msg
	p, botID, ok := SplitBotKey(m.BotKey)
	if !ok {
		return nil, invalid("bot_key must be provider:bot id")
	}
	// Turning it on, or changing the cap, is standing consent to send in the
	// person's name: given on this computer, like a hook (DECISIONS 293). A
	// phone may turn it off, the same as Stop.
	if devices.CallerFrom(ctx) != nil && (m.On || m.Cap != 0) {
		return nil, connect.NewError(connect.CodePermissionDenied,
			devices.Refusal("Turn Keep going on, or change its cap, on the computer that runs Semper. You can turn it off here."))
	}
	if m.Cap != 0 && (m.Cap < 1 || m.Cap > engine.KeepGoingMaxCap) {
		return nil, invalid(fmt.Sprintf("Pick a cap from 1 to %d starts a day.", engine.KeepGoingMaxCap))
	}
	if m.TimeZone != "" {
		if _, err := time.LoadLocation(m.TimeZone); err != nil || m.TimeZone == "Local" {
			return nil, invalid("Semper does not know the time zone " + fmt.Sprintf("%q", m.TimeZone) + ".")
		}
	}
	b, found, err := engine.BotByID(ctx, steady{s.opt.Reader}, p, botID)
	if err != nil {
		return nil, internal("agent", err)
	}
	if !found {
		return nil, refuse(connect.CodeNotFound, "That agent is not in Semper.")
	}
	if why := s.keepGoingCannot(b); why != "" && m.On {
		return nil, failedPrecondition(why)
	}
	c := engine.CommandInput{Kind: engine.CommandKeepGoing, KeepGoing: &engine.KeepGoingCommand{On: m.On, Cap: int(m.Cap), TimeZone: m.TimeZone},
		Client: clientOf(ctx, m.Client)}
	stamp(ctx, &c)
	row, err := s.opt.KeepGoing.RecordKeepGoing(ctx, p, botID, c)
	if err != nil {
		return nil, internal("keep going", err)
	}
	return connect.NewResponse(&semperv1.SetKeepGoingResponse{KeepGoing: s.keepGoingFor(row, b, s.opt.Now())}), nil
}

// keepGoingAllOff turns Keep going off for every agent: Stop all does, so
// nothing starts again by itself after the person stopped everything.
func (s *Service) keepGoingAllOff(ctx context.Context, client, together string) error {
	if s.opt.KeepGoing == nil {
		return nil
	}
	c := engine.CommandInput{Kind: engine.CommandKeepGoing, KeepGoing: &engine.KeepGoingCommand{AllOff: true}, Client: client, TogetherID: together}
	stamp(ctx, &c)
	_, err := s.opt.KeepGoing.RecordKeepGoing(ctx, "", "", c)
	return err
}

// KeepGoingSend sends one ready step for the daemon. A step that cannot go
// is recorded with why, and Keep going turns off for a step that starts
// work: it would fail the same way again. A step that went stale meanwhile
// (turned off, the agent busy) is not an error.
func (s *Service) KeepGoingSend(ctx context.Context, k engine.KeepGoingRow, step engine.KeepGoingStep) error {
	if s.opt.Sender == nil || s.opt.KeepGoing == nil {
		return errors.New("sending is not available in this Semper")
	}
	why, err := s.keepGoingSendProblem(ctx, k.Provider, k.BotID)
	if err != nil {
		return err
	}
	if why != "" {
		return s.opt.KeepGoing.RecordKeepGoingInput(ctx, k.Provider, k.BotID, engine.KeepGoingInput{StepID: step.ID, Why: why})
	}
	c := engine.CommandInput{Kind: engine.CommandSend, Nonce: engine.FireNonce(step.ID), ClientRequestID: step.ID, Text: step.Text,
		KeepGoingStep: step.ID, KeepGoingKind: step.Kind}
	switch step.Kind {
	case engine.StepSuggest:
		c.Suggest = true
	case engine.StepStart:
		c.SuggestionID = step.SuggestionID
	}
	_, err = s.opt.Sender.Send(ctx, k.Provider, k.BotID, c)
	if errors.Is(err, engine.ErrKeepGoingStale) {
		return nil
	}
	return err
}

// keepGoingSendProblem says why Semper cannot send a Keep going step to the
// agent now, or "": the same checks as a hook's send, the dev guardrail
// (DECISIONS 016) included.
func (s *Service) keepGoingSendProblem(ctx context.Context, p provider.ID, botID string) (string, error) {
	b, ok, err := engine.BotByID(ctx, steady{s.opt.Reader}, p, botID)
	switch {
	case err != nil:
		return "", err
	case !ok:
		return "That agent is not in Semper.", nil
	}
	if why := s.keepGoingCannot(b); why != "" {
		return why, nil
	}
	if s.opt.SendAllowed != nil {
		if err := s.opt.SendAllowed(p, botID); err != nil {
			return err.Error(), nil
		}
	}
	return "", nil
}
