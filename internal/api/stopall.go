package api

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"slices"
	"sort"
	"time"

	"connectrpc.com/connect"

	semperv1 "github.com/dalton-hq/semper/gen/semper/v1"
	"github.com/dalton-hq/semper/internal/engine"
	"github.com/dalton-hq/semper/internal/provider"
)

// Stop all (DECISIONS 204). The review lists every agent working now and
// what Semper can do for each: one the provider says is running, one at
// work, and one in the middle of a run whatever its light, so an agent whose
// question waits mid-run is stopped too (DECISIONS 270). The person's click, after the Undo window,
// stops exactly that list: one Stop per agent where the provider takes one,
// one pause per routine they ticked. It never means "all from now on": an
// agent that starts after the review is not in the list.

// maxStopAll is the most agents one Stop all names.
const maxStopAll = 100

// PreviewStopAll lists the agents working now.
func (s *Service) PreviewStopAll(ctx context.Context, _ *connect.Request[semperv1.PreviewStopAllRequest]) (*connect.Response[semperv1.PreviewStopAllResponse], error) {
	q := steady{s.opt.Reader}
	bots, err := engine.AllBots(ctx, q)
	if err != nil {
		return nil, internal("agents", err)
	}
	runs, err := engine.OpenRuns(ctx, q)
	if err != nil {
		return nil, internal("runs", err)
	}
	runOf := map[string]engine.RunRow{}
	for _, r := range runs {
		runOf[r.ID] = r
	}
	var working []engine.BotRow
	for _, b := range bots {
		if !b.IsGroup && !b.Gone && workingNow(b) && s.reads(b.Provider) {
			working = append(working, b)
		}
	}
	// Needs you first, then the newest activity, as the sidebar's Active.
	sort.SliceStable(working, func(i, j int) bool {
		ni, nj := working[i].Health == engine.HealthNeedsYou, working[j].Health == engine.HealthNeedsYou
		if ni != nj {
			return ni
		}
		return lastActivity(working[i]).After(lastActivity(working[j]))
	})
	out := &semperv1.PreviewStopAllResponse{At: ts(s.opt.Now())}
	for _, b := range working {
		t := &semperv1.StopTarget{BotKey: BotKey(b.Provider, b.BotID), RunId: b.OpenRunID, CanStop: s.caps(b.Provider).Stop,
			Name: b.Name, AppName: appName(b.Provider)}
		if r, ok := runOf[b.OpenRunID]; ok {
			t.Doing = r.Summary
		}
		if !t.CanStop {
			t.WhyNot = "Semper cannot stop it. Open " + appName(b.Provider) + "."
		} else if err := s.guard(b.Provider, b.BotID); err != nil {
			t.CanStop, t.WhyNot = false, connect.NewError(connect.CodePermissionDenied, err).Message()
		}
		if s.caps(b.Provider).Routines {
			for _, r := range b.Routines {
				if r.State == provider.RoutineActive && slices.Contains(r.Actions, provider.RoutinePause) {
					sched := r.Schedule
					if sched == "" {
						sched = r.ScheduleNote
					}
					t.Routines = append(t.Routines, &semperv1.StopRoutine{RoutineId: r.ID, Name: r.Name, Schedule: sched})
				}
			}
		}
		out.Targets = append(out.Targets, t)
	}
	return connect.NewResponse(out), nil
}

// workingNow is an agent Stop all lists: running on the provider's roster,
// at work, or with a run in progress whatever its light (Needs you, Missed or
// Degraded while a run is open).
func workingNow(b engine.BotRow) bool {
	return b.Running || b.OpenRunID != "" || b.Health == engine.HealthWorking
}

func lastActivity(b engine.BotRow) time.Time {
	if b.LastActivityAt != nil {
		return *b.LastActivityAt
	}
	return time.Time{}
}

// StopAgents stops exactly the agents the review listed.
func (s *Service) StopAgents(ctx context.Context, req *connect.Request[semperv1.StopAgentsRequest]) (*connect.Response[semperv1.StopAgentsResponse], error) {
	m := req.Msg
	if s.opt.Act == nil {
		return nil, connect.NewError(connect.CodeUnimplemented, errors.New("this is not available in this Semper"))
	}
	if len(m.Agents) == 0 || len(m.Agents) > maxStopAll {
		return nil, invalid("name 1 to 100 agents to stop, as the review listed them")
	}
	if len(m.ClientRequestId) > maxClientRequestID {
		return nil, invalid("client_request_id is too long")
	}
	seen := map[string]bool{}
	for _, a := range m.Agents {
		if _, _, ok := SplitBotKey(a.BotKey); !ok {
			return nil, invalid("bot_key must be provider:bot id")
		}
		if seen[a.BotKey] {
			return nil, invalid("each agent once")
		}
		seen[a.BotKey] = true
	}
	together := "stop-all:" + m.ClientRequestId
	if m.ClientRequestId == "" {
		n, err := newNonce()
		if err != nil {
			return nil, internal("nonce", err)
		}
		together = "stop-all:" + n
	}
	client := clientOf(ctx, m.Client)
	// Stop all turns Keep going off for every agent first, so nothing
	// starts again by itself (DECISIONS 289).
	if err := s.keepGoingAllOff(ctx, client, together); err != nil {
		return nil, internal("keep going off", err)
	}
	q := steady{s.opt.Reader}
	out := &semperv1.StopAgentsResponse{}
	for _, a := range m.Agents {
		r := &semperv1.StopResult{BotKey: a.BotKey}
		out.Results = append(out.Results, r)
		crid := partID(m.ClientRequestId, "stop", a.BotKey)
		p, botID, err := s.agentFor(ctx, a.BotKey, crid)
		if err == nil {
			r.Stop, err = s.stop(ctx, p, botID, a.RunId, engine.CommandInput{ClientRequestID: crid, Client: client, TogetherID: together})
		}
		if err != nil {
			r.Stop = refusedStatus(a.BotKey, semperv1.Verb_VERB_STOP, err)
			r.Stop.RunId = a.RunId
		}
		if len(a.PauseRoutineIds) == 0 {
			continue
		}
		var b engine.BotRow
		if p != "" {
			b, _, _ = engine.BotByID(ctx, q, p, botID)
		}
		for _, id := range a.PauseRoutineIds {
			st, err := s.pause(ctx, p, botID, b, id, engine.CommandInput{ClientRequestID: partID(m.ClientRequestId, "pause", a.BotKey+"/"+id),
				Client: client, TogetherID: together})
			if err != nil {
				st = refusedStatus(a.BotKey, semperv1.Verb_VERB_ROUTINE, err)
				st.RoutineId, st.RoutineAction = id, semperv1.RoutineAction_ROUTINE_ACTION_PAUSE
			}
			r.Pauses = append(r.Pauses, st)
		}
	}
	return connect.NewResponse(out), nil
}

// pause records one routine's pause as part of a Stop all: the routine must
// be the agent's, on, and one Semper can pause now.
func (s *Service) pause(ctx context.Context, p provider.ID, botID string, b engine.BotRow, routineID string, c engine.CommandInput) (*semperv1.ActionStatus, error) {
	i := slices.IndexFunc(b.Routines, func(r provider.Routine) bool { return r.ID == routineID })
	switch {
	case p == "" || i < 0:
		return nil, failedPrecondition("Semper does not know this routine.")
	case !slices.Contains(b.Routines[i].Actions, provider.RoutinePause):
		return nil, failedPrecondition("Semper cannot pause this routine now. It may be paused already.")
	case !s.caps(p).Routines:
		return nil, failedPrecondition("Semper is not reading " + appName(p) + " right now, so it cannot pause its routines.")
	}
	if err := s.guard(p, botID); err != nil {
		return nil, err
	}
	c.Kind, c.RoutineID, c.RoutineName, c.Action, c.Shown = engine.CommandRoutine, routineID, b.Routines[i].Name, provider.RoutinePause, b.Routines[i].Name
	return s.act(ctx, p, botID, c)
}

// refusedStatus is an action Semper refused before recording anything, with
// the reason in the person's words.
func refusedStatus(botKey string, verb semperv1.Verb, err error) *semperv1.ActionStatus {
	msg := err.Error()
	var ce *connect.Error
	if errors.As(err, &ce) {
		msg = ce.Message()
	}
	return &semperv1.ActionStatus{BotKey: botKey, Verb: verb, State: semperv1.ActionState_ACTION_STATE_REJECTED, Error: msg}
}

// partID is the request id of one part of a request done together: the
// same request id twice gives the same parts. Empty stays empty.
func partID(requestID, part, key string) string {
	if requestID == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(part + "\x00" + key))
	id := requestID + ":" + part + ":" + hex.EncodeToString(sum[:8])
	if len(id) > maxClientRequestID {
		whole := sha256.Sum256([]byte(id))
		id = hex.EncodeToString(whole[:])
	}
	return id
}
