package api

import (
	"context"
	"math"

	"connectrpc.com/connect"

	semperv1 "github.com/dalton-hq/semper/gen/semper/v1"
	"github.com/dalton-hq/semper/internal/engine"
	"github.com/dalton-hq/semper/internal/provider"
)

// Updates (DECISIONS 149): what changed in the tools Semper connects to and in
// each agent's setup. Information only: nothing here is an ask, and nothing
// is sent to an agent.

// UpdatesRecorder records how far the person looked (the writer's RecordUpdatesSeen).
type UpdatesRecorder interface {
	RecordUpdatesSeen(ctx context.Context, through int64) (engine.UpdatesSeenRow, error)
}

// UpdatesRecorderFunc is an UpdatesRecorder.
type UpdatesRecorderFunc func(ctx context.Context, through int64) (engine.UpdatesSeenRow, error)

func (f UpdatesRecorderFunc) RecordUpdatesSeen(ctx context.Context, through int64) (engine.UpdatesSeenRow, error) {
	return f(ctx, through)
}

var updateKinds = map[string]semperv1.UpdateKind{
	engine.UpdateVersion:         semperv1.UpdateKind_UPDATE_KIND_VERSION,
	engine.UpdateAdded:           semperv1.UpdateKind_UPDATE_KIND_ADDED,
	engine.UpdateRenamed:         semperv1.UpdateKind_UPDATE_KIND_RENAMED,
	engine.UpdateTitle:           semperv1.UpdateKind_UPDATE_KIND_TITLE,
	engine.UpdateDescription:     semperv1.UpdateKind_UPDATE_KIND_DESCRIPTION,
	engine.UpdateLook:            semperv1.UpdateKind_UPDATE_KIND_LOOK,
	engine.UpdateHidden:          semperv1.UpdateKind_UPDATE_KIND_HIDDEN,
	engine.UpdateShown:           semperv1.UpdateKind_UPDATE_KIND_SHOWN,
	engine.UpdateMembers:         semperv1.UpdateKind_UPDATE_KIND_MEMBERS,
	engine.UpdateGone:            semperv1.UpdateKind_UPDATE_KIND_GONE,
	engine.UpdateBack:            semperv1.UpdateKind_UPDATE_KIND_BACK,
	engine.UpdateRoutineAdded:    semperv1.UpdateKind_UPDATE_KIND_ROUTINE_ADDED,
	engine.UpdateRoutineRemoved:  semperv1.UpdateKind_UPDATE_KIND_ROUTINE_REMOVED,
	engine.UpdateRoutineRenamed:  semperv1.UpdateKind_UPDATE_KIND_ROUTINE_RENAMED,
	engine.UpdateRoutinePaused:   semperv1.UpdateKind_UPDATE_KIND_ROUTINE_PAUSED,
	engine.UpdateRoutineResumed:  semperv1.UpdateKind_UPDATE_KIND_ROUTINE_RESUMED,
	engine.UpdateRoutineSchedule: semperv1.UpdateKind_UPDATE_KIND_ROUTINE_SCHEDULE,
	engine.UpdateRoutinePrompt:   semperv1.UpdateKind_UPDATE_KIND_ROUTINE_PROMPT,
}

func toUpdate(u engine.UpdateRow, seenThrough int64) *semperv1.Update {
	out := &semperv1.Update{Id: u.ID, Provider: string(u.Provider), Kind: updateKinds[u.Kind], Subject: u.Subject,
		From: u.From, To: u.To, At: ts(u.At), Seq: uint64(max(u.InputSeq, 0)), Seen: u.InputSeq <= seenThrough}
	if u.BotID != "" {
		out.BotKey = BotKey(u.Provider, u.BotID)
	}
	for _, id := range u.Added {
		out.AddedBotKeys = append(out.AddedBotKeys, BotKey(u.Provider, id))
	}
	for _, id := range u.Removed {
		out.RemovedBotKeys = append(out.RemovedBotKeys, BotKey(u.Provider, id))
	}
	return out
}

// ListUpdates lists updates newest first: everything, one agent's, or one
// tool's own. The first version Semper saw of a tool is how it is, not a
// change, so it is not listed.
func (s *Service) ListUpdates(ctx context.Context, req *connect.Request[semperv1.ListUpdatesRequest]) (*connect.Response[semperv1.ListUpdatesResponse], error) {
	m := req.Msg
	f := engine.UpdateFilter{Provider: provider.ID(m.Provider), ToolsOnly: m.ToolsOnly, Limit: int(m.Limit)}
	if m.BeforeSeq > 0 {
		f.BeforeSeq = int64(min(m.BeforeSeq, math.MaxInt64))
	}
	if m.BotKey != "" {
		p, id, ok := SplitBotKey(m.BotKey)
		if !ok {
			return nil, refuse(connect.CodeInvalidArgument, "Say which agent, as provider:id.")
		}
		f.Provider, f.BotID = p, id
	}
	var out *semperv1.ListUpdatesResponse
	err := readTx(ctx, s.opt.Reader, func(tx engine.Queryer) error {
		seen, _, err := engine.UpdatesSeenState(ctx, tx)
		if err != nil {
			return internal("updates seen", err)
		}
		rows, err := engine.Updates(ctx, tx, f)
		if err != nil {
			return internal("updates", err)
		}
		out = &semperv1.ListUpdatesResponse{SeenThroughSeq: uint64(seen.ThroughSeq)}
		for _, u := range rows {
			out.Updates = append(out.Updates, toUpdate(u, seen.ThroughSeq))
		}
		return nil
	})
	if err != nil {
		return nil, asConnect("updates", err)
	}
	return connect.NewResponse(out), nil
}

// MarkUpdatesSeen moves the seen mark forward to an update the person saw.
// It never moves back, and never past the newest update.
func (s *Service) MarkUpdatesSeen(ctx context.Context, req *connect.Request[semperv1.MarkUpdatesSeenRequest]) (*connect.Response[semperv1.MarkUpdatesSeenResponse], error) {
	if s.opt.Updates == nil {
		return nil, refuse(connect.CodeUnimplemented, "This Semper cannot keep what you saw.")
	}
	through := int64(min(req.Msg.ThroughSeq, math.MaxInt64))
	seen, err := s.opt.Updates.RecordUpdatesSeen(ctx, through)
	if err != nil {
		return nil, internal("mark updates seen", err)
	}
	return connect.NewResponse(&semperv1.MarkUpdatesSeenResponse{SeenThroughSeq: uint64(max(seen.ThroughSeq, 0))}), nil
}

// withVersion adds a tool's version to its status.
func withVersion(st *semperv1.ProviderStatus, v engine.UpdateRow, ok bool) {
	if !ok {
		return
	}
	st.Version, st.VersionSince, st.PreviousVersion = v.To, ts(v.At), v.From
}

// unseenUpdates counts the updates after the person's seen mark.
func unseenUpdates(ctx context.Context, q engine.Queryer) (uint32, error) {
	_, n, err := engine.UpdatesSeenState(ctx, q)
	if err != nil {
		return 0, internal("unseen updates", err)
	}
	return uint32(min(n, math.MaxUint32)), nil
}
