package api

import (
	"context"
	"errors"
	"strings"
	"time"

	"connectrpc.com/connect"

	semperv1 "github.com/dalton-hq/semper/gen/semper/v1"
	"github.com/dalton-hq/semper/internal/engine"
	"github.com/dalton-hq/semper/internal/provider"
	"github.com/dalton-hq/semper/internal/suggest"
)

// Suggested tasks (DECISIONS 260): the person asks an agent to suggest tasks
// it could take on next, and the agent answers with semper_suggest or with
// lines Semper reads from its reply. Asking and starting are sends; dismissing
// is a local command. Nothing here starts a task on its own.

// startedFor is how long a started suggestion stays in the snapshot.
const startedFor = 7 * 24 * time.Hour

// SuggestionRecorder records a Dismiss (the writer's RecordSuggestionDismiss).
type SuggestionRecorder interface {
	RecordSuggestionDismiss(ctx context.Context, c engine.CommandInput) (engine.SuggestionRow, error)
}

// SuggestionRecorderFunc is a SuggestionRecorder.
type SuggestionRecorderFunc func(ctx context.Context, c engine.CommandInput) (engine.SuggestionRow, error)

func (f SuggestionRecorderFunc) RecordSuggestionDismiss(ctx context.Context, c engine.CommandInput) (engine.SuggestionRow, error) {
	return f(ctx, c)
}

var suggestionState = map[string]semperv1.SuggestionState{
	engine.SuggestionOpen:      semperv1.SuggestionState_SUGGESTION_STATE_OPEN,
	engine.SuggestionStarted:   semperv1.SuggestionState_SUGGESTION_STATE_STARTED,
	engine.SuggestionDismissed: semperv1.SuggestionState_SUGGESTION_STATE_DISMISSED,
}

var suggestionSource = map[string]semperv1.SuggestionSource{
	engine.SuggestFromTool:  semperv1.SuggestionSource_SUGGESTION_SOURCE_TOOL,
	engine.SuggestFromReply: semperv1.SuggestionSource_SUGGESTION_SOURCE_REPLY,
}

var suggestAskState = map[string]semperv1.SuggestAskState{
	engine.AskAsked:    semperv1.SuggestAskState_SUGGEST_ASK_STATE_ASKED,
	engine.AskRead:     semperv1.SuggestAskState_SUGGEST_ASK_STATE_READ,
	engine.AskOwnWords: semperv1.SuggestAskState_SUGGEST_ASK_STATE_OWN_WORDS,
	engine.AskNotSent:  semperv1.SuggestAskState_SUGGEST_ASK_STATE_NOT_SENT,
}

func toSuggestion(s engine.SuggestionRow) *semperv1.Suggestion {
	out := &semperv1.Suggestion{Id: s.ID, BotKey: BotKey(s.Provider, s.BotID), Title: s.Title, Why: s.Why,
		Source: suggestionSource[s.Source], State: suggestionState[s.State], At: ts(s.At), RunId: s.RunID, EntryId: s.EntryID,
		Author: s.Author, StartRunId: s.StartRunID, StartError: s.StartError, ForAgent: s.For}
	if s.StartedAt != nil {
		out.StartedAt = ts(*s.StartedAt)
	}
	return out
}

func toSuggestAsk(a engine.SuggestAskRow) *semperv1.SuggestAsk {
	return &semperv1.SuggestAsk{Nonce: a.Nonce, BotKey: BotKey(a.Provider, a.BotID), RunId: a.RunID,
		State: suggestAskState[a.State], Found: int32(a.Found), At: ts(a.AskedAt)}
}

// suggestions reads what the snapshot shows: open suggestions and those
// started in the last week, and each agent's newest ask.
func suggestions(ctx context.Context, q engine.Queryer, now time.Time) ([]*semperv1.Suggestion, []*semperv1.SuggestAsk, error) {
	rows, err := engine.ListSuggestions(ctx, q, now.Add(-startedFor))
	if err != nil {
		return nil, nil, internal("suggestions", err)
	}
	asks, err := engine.LatestSuggestAsks(ctx, q)
	if err != nil {
		return nil, nil, internal("suggest asks", err)
	}
	var out []*semperv1.Suggestion
	for _, s := range rows {
		out = append(out, toSuggestion(s))
	}
	var outAsks []*semperv1.SuggestAsk
	for _, a := range asks {
		outAsks = append(outAsks, toSuggestAsk(a))
	}
	return out, outAsks, nil
}

// UsesSuggestTool reports whether an agent answers Suggest tasks with the
// semper_suggest tool: one that reports to Semper through the connector. The
// others write lines Semper reads from their reply.
func UsesSuggestTool(p provider.ID) bool { return engine.Echoes(p) }

// checkSuggestSend checks a send's suggestion parts: a Suggest tasks send
// holds the words for that agent's kind; a Start names an open suggestion of
// the agent it goes to, or one for another agent, which goes to the agent the
// person picks (DECISIONS 307).
func checkSuggestSend(ctx context.Context, q engine.Queryer, p provider.ID, botID string, m *semperv1.SendPromptRequest) error {
	switch {
	case m.Suggest && m.SuggestionId != "":
		return refuse(connect.CodeInvalidArgument, "A message asks for suggestions or starts one, not both.")
	case m.Suggest:
		if !strings.Contains(m.Text, suggest.Prompt(UsesSuggestTool(p))) {
			return refuse(connect.CodeInvalidArgument, "This message does not ask for suggestions the way this agent answers. Use Suggest tasks.")
		}
	case m.SuggestionId != "":
		s, ok, err := engine.SuggestionByID(ctx, q, m.SuggestionId)
		switch {
		case err != nil:
			return internal("suggestion", err)
		case !ok:
			return refuse(connect.CodeNotFound, "There is no such suggestion.")
		case s.For == "" && (s.Provider != p || s.BotID != botID):
			return refuse(connect.CodeInvalidArgument, "This suggestion is another agent's. Start it from its own agent.")
		case s.State == engine.SuggestionStarted:
			return refuse(connect.CodeFailedPrecondition, "This suggestion was started already.")
		case s.State != engine.SuggestionOpen:
			return refuse(connect.CodeFailedPrecondition, "This suggestion was dismissed.")
		}
	}
	return nil
}

// DismissSuggestion dismisses one open suggestion. It sends nothing.
func (s *Service) DismissSuggestion(ctx context.Context, req *connect.Request[semperv1.DismissSuggestionRequest]) (*connect.Response[semperv1.DismissSuggestionResponse], error) {
	if s.opt.Suggestions == nil {
		return nil, refuse(connect.CodeUnimplemented, "Suggestions cannot be dismissed in this Semper.")
	}
	id := req.Msg.SuggestionId
	if id == "" {
		return nil, refuse(connect.CodeInvalidArgument, "Say which suggestion to dismiss.")
	}
	c := engine.CommandInput{Kind: engine.CommandSuggestionDismiss, SuggestionID: id, Client: clientOf(ctx, req.Msg.Client)}
	stamp(ctx, &c)
	row, err := s.opt.Suggestions.RecordSuggestionDismiss(ctx, c)
	switch {
	case errors.Is(err, engine.ErrNotFound):
		return nil, refuse(connect.CodeNotFound, "There is no such suggestion.")
	case errors.Is(err, engine.ErrSuggestionClosed) && row.State == engine.SuggestionStarted:
		return nil, refuse(connect.CodeFailedPrecondition, "This suggestion was started already.")
	case errors.Is(err, engine.ErrSuggestionClosed):
		return nil, refuse(connect.CodeFailedPrecondition, "This suggestion was dismissed already.")
	case err != nil:
		return nil, internal("dismiss the suggestion", err)
	}
	return connect.NewResponse(&semperv1.DismissSuggestionResponse{Suggestion: toSuggestion(row)}), nil
}
