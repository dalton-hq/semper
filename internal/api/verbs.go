package api

import (
	"context"
	"errors"
	"fmt"

	"connectrpc.com/connect"

	semperv1 "github.com/dalton-hq/semper/gen/semper/v1"
	"github.com/dalton-hq/semper/internal/engine"
	"github.com/dalton-hq/semper/internal/provider"
	"github.com/dalton-hq/semper/internal/receipt"
)

// The verbs that act on an agent beyond sending and answering: Stop and a
// rating (DECISIONS 077 to 079); the routine actions are in routines.go. Each
// is a person's click, held with Undo in the app, recorded as a command input
// with an outbox row, and delivered once: never retried when unclear.

// verbsOf lists what Semper can do for a provider's agents now.
func verbsOf(c provider.Capabilities) []semperv1.Verb {
	if c.Stop {
		return []semperv1.Verb{semperv1.Verb_VERB_STOP}
	}
	return nil
}

func invalid(msg string) error { return connect.NewError(connect.CodeInvalidArgument, errors.New(msg)) }

func failedPrecondition(msg string) error {
	return connect.NewError(connect.CodeFailedPrecondition, errors.New(msg))
}

// agentFor checks a bot key names one agent Semper can act on: not a group,
// not gone, and allowed by the dev guardrail.
func (s *Service) agentFor(ctx context.Context, key, clientRequestID string) (provider.ID, string, error) {
	if s.opt.Act == nil {
		return "", "", connect.NewError(connect.CodeUnimplemented, errors.New("this is not available in this Semper"))
	}
	p, botID, ok := SplitBotKey(key)
	if !ok {
		return "", "", invalid("bot_key must be provider:bot id")
	}
	if len(clientRequestID) > maxClientRequestID {
		return "", "", invalid(fmt.Sprintf("client_request_id is longer than %d", maxClientRequestID))
	}
	bot, ok, err := engine.BotByID(ctx, steady{s.opt.Reader}, p, botID)
	switch {
	case err != nil:
		return "", "", internal("agent", err)
	case !ok:
		return "", "", connect.NewError(connect.CodeNotFound, fmt.Errorf("no agent %s", key))
	case bot.IsGroup:
		return "", "", failedPrecondition("This is a group chat. Pick one of its agents.")
	case bot.Gone:
		return "", "", failedPrecondition("This agent is gone from " + appName(p) + ".")
	}
	return p, botID, nil
}

// guard is the dev guardrail for one agent (DECISIONS 016).
func (s *Service) guard(p provider.ID, botID string) error {
	if s.opt.SendAllowed != nil {
		if err := s.opt.SendAllowed(p, botID); err != nil {
			return connect.NewError(connect.CodePermissionDenied, err)
		}
	}
	return nil
}

// act records a verb and returns its first status for the same request id.
func (s *Service) act(ctx context.Context, p provider.ID, botID string, c engine.CommandInput) (*semperv1.ActionStatus, error) {
	if c.ClientRequestID != "" { // the same request again: the first result
		if r, ok, err := engine.OutboxByRequestID(ctx, steady{s.opt.Reader}, c.ClientRequestID); err == nil && ok {
			return statusOfRow(r), nil
		}
	}
	nonce, err := newNonce()
	if err != nil {
		return nil, internal("nonce", err)
	}
	c.Nonce = nonce
	stamp(ctx, &c)
	row, err := s.opt.Act.Send(ctx, p, botID, c)
	if err != nil {
		return nil, internal("queue "+c.Kind, err)
	}
	return statusOfRow(row), nil
}

// StopRun stops the turn an agent is running now (DECISIONS 078).
func (s *Service) StopRun(ctx context.Context, req *connect.Request[semperv1.StopRunRequest]) (*connect.Response[semperv1.StopRunResponse], error) {
	m := req.Msg
	p, botID, err := s.agentFor(ctx, m.BotKey, m.ClientRequestId)
	if err != nil {
		return nil, err
	}
	st, err := s.stop(ctx, p, botID, m.RunId, engine.CommandInput{ClientRequestID: m.ClientRequestId, Client: clientOf(ctx, m.Client)})
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&semperv1.StopRunResponse{Status: st}), nil
}

// stop checks one Stop and records it: the run must be the agent's, the
// provider must take a Stop, and the dev guardrail must allow it. c carries
// the request id, where it came from and what it was given with; the rest is
// filled in here, with what the run showed when the person stopped it.
func (s *Service) stop(ctx context.Context, p provider.ID, botID, runID string, c engine.CommandInput) (*semperv1.ActionStatus, error) {
	if runID != "" {
		run, ok, err := engine.RunByID(ctx, steady{s.opt.Reader}, runID)
		if err != nil {
			return nil, internal("run", err)
		}
		if !ok || run.Provider != p || run.BotID != botID {
			return nil, invalid("that run is not this agent's")
		}
		c.Shown = run.Summary
	}
	if !s.caps(p).Stop {
		return nil, failedPrecondition("Semper cannot stop this agent from here yet. Stop it in " + appName(p) + ".")
	}
	if err := s.guard(p, botID); err != nil {
		return nil, err
	}
	c.Kind, c.OnRun = engine.CommandStop, runID
	return s.act(ctx, p, botID, c)
}

var ratingOf = map[semperv1.RunRating]string{
	semperv1.RunRating_RUN_RATING_GOOD: provider.RatingGood, semperv1.RunRating_RUN_RATING_NOT_GOOD: provider.RatingNotGood,
}

// RateRun records a rating on a run (DECISIONS 077). It is kept in Semper and
// goes to no provider.
func (s *Service) RateRun(ctx context.Context, req *connect.Request[semperv1.RateRunRequest]) (*connect.Response[semperv1.RateRunResponse], error) {
	m := req.Msg
	if s.opt.Act == nil {
		return nil, connect.NewError(connect.CodeUnimplemented, errors.New("ratings are not available in this Semper"))
	}
	rating, ok := ratingOf[m.Rating]
	if !ok {
		return nil, invalid("rate it good or not good")
	}
	if len(m.ClientRequestId) > maxClientRequestID {
		return nil, invalid(fmt.Sprintf("client_request_id is longer than %d", maxClientRequestID))
	}
	q := steady{s.opt.Reader}
	run, ok, err := engine.RunByID(ctx, q, m.RunId)
	switch {
	case err != nil:
		return nil, internal("run", err)
	case !ok:
		return nil, connect.NewError(connect.CodeNotFound, fmt.Errorf("no run %s", m.RunId))
	}
	if run.Rating != rating { // else already so: nothing to record
		entry, err := engine.LastAgentEntry(ctx, q, run.ID)
		if err != nil {
			return nil, internal("the run's last message", err)
		}
		c := engine.CommandInput{Kind: engine.CommandRate, OnRun: run.ID, Rating: rating, EntryID: entry}
		if c.Nonce, err = newNonce(); err != nil {
			return nil, internal("nonce", err)
		}
		stamp(ctx, &c)
		if _, err := s.opt.Act.Send(ctx, run.Provider, run.BotID, c); err != nil {
			return nil, internal("record the rating", err)
		}
	}
	now, _, err := engine.RunByID(ctx, q, run.ID)
	if err != nil {
		return nil, internal("run", err)
	}
	arts, _ := engine.ArtifactsOfRun(ctx, q, run.ID)
	return connect.NewResponse(&semperv1.RateRunResponse{Run: toRun(now, arts)}), nil
}

// PreviewReceiptSkill shows the Run receipt skill, with its hash and the line
// that tells an agent to use it (DESIGN 6.2). The person adds
// it in the agent's own app.
func (s *Service) PreviewReceiptSkill(context.Context, *connect.Request[semperv1.PreviewReceiptSkillRequest]) (*connect.Response[semperv1.PreviewReceiptSkillResponse], error) {
	return connect.NewResponse(&semperv1.PreviewReceiptSkillResponse{Markdown: receipt.Skill(), ContentSha256: receipt.SkillSHA256(),
		InstructionLine: receipt.InstructionLine("")}), nil
}
