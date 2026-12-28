package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	connectrpc "connectrpc.com/connect"

	semperv1 "github.com/dalton-hq/semper/gen/semper/v1"
	"github.com/dalton-hq/semper/internal/suggest"
)

// labTasks is what planner, the Duet stand-in, suggests when asked.
var labTasks = []map[string]string{
	{"title": "Write up the review notes", "why": "The notes in the shared folder have no summary yet."},
	{"title": "Book the review room", "why": "Thursday has one room free."},
}

// suggestionOf finds an agent's suggestion by its title.
func suggestionOf(list []*semperv1.Suggestion, botKey, title string) *semperv1.Suggestion {
	for _, s := range list {
		if s.BotKey == botKey && s.Title == title {
			return s
		}
	}
	return nil
}

// suggested is Suggested tasks end to end (DECISIONS 260): the person sends
// Suggest tasks, planner picks it up with semper_answers and answers through
// semper_suggest, and the person starts the first suggestion, whose message
// waits in Semper until planner picks it up too. Nothing starts on its own.
func (e *e2e) suggested(ctx context.Context, c *connectorRun) bool {
	return e.r.check("suggested", func() (string, error) {
		snapshot := func() (*semperv1.GetSnapshotResponse, error) {
			res, err := e.app.GetSnapshot(ctx, connectrpc.NewRequest(&semperv1.GetSnapshotRequest{}))
			if err != nil {
				return nil, err
			}
			return res.Msg, nil
		}
		handed := func(words string) error {
			return poll(ctx, 20*time.Second, func() (bool, error) {
				res, err := e.callTool(ctx, c.session, "semper_answers", map[string]any{"agent": labAgent})
				if err != nil {
					return false, err
				}
				b, _ := json.Marshal(res.StructuredContent)
				return strings.Contains(string(b), words), nil
			})
		}
		ask, err := e.app.SendPrompt(ctx, connectrpc.NewRequest(&semperv1.SendPromptRequest{BotKey: labBotKey, Text: suggest.Prompt(true),
			Suggest: true, ClientRequestId: newID(), Client: semperv1.Client_CLIENT_BROWSER}))
		if err != nil {
			return "", err
		}
		if ask.Msg.Error != "" {
			return "", errors.New(ask.Msg.Error)
		}
		if err := handed(suggest.ToolLine); err != nil {
			return "", fmt.Errorf("semper_answers never handed Suggest tasks over: %w", err)
		}
		if _, err := e.callTool(ctx, c.session, "semper_suggest", map[string]any{"agent": labAgent, "tasks": labTasks}); err != nil {
			return "", err
		}
		first := labTasks[0]["title"]
		var s *semperv1.Suggestion
		err = poll(ctx, 20*time.Second, func() (bool, error) {
			snap, err := snapshot()
			if err != nil {
				return false, err
			}
			s = suggestionOf(snap.Suggestions, labBotKey, first)
			return s != nil && s.State == semperv1.SuggestionState_SUGGESTION_STATE_OPEN, nil
		})
		if err != nil {
			return "", fmt.Errorf("the suggestions never reached Suggested: %w", err)
		}
		if s.Source != semperv1.SuggestionSource_SUGGESTION_SOURCE_TOOL {
			return "", fmt.Errorf("%q came from %v, want the tool", first, s.Source)
		}
		start := suggest.StartText(s.Title, s.Why)
		res, err := e.app.SendPrompt(ctx, connectrpc.NewRequest(&semperv1.SendPromptRequest{BotKey: labBotKey, Text: start,
			SuggestionId: s.Id, ClientRequestId: newID(), Client: semperv1.Client_CLIENT_BROWSER}))
		if err != nil {
			return "", err
		}
		if res.Msg.Error != "" {
			return "", errors.New(res.Msg.Error)
		}
		err = poll(ctx, 20*time.Second, func() (bool, error) {
			snap, err := snapshot()
			if err != nil {
				return false, err
			}
			got := suggestionOf(snap.Suggestions, labBotKey, first)
			return got != nil && got.State == semperv1.SuggestionState_SUGGESTION_STATE_STARTED, nil
		})
		if err != nil {
			return "", fmt.Errorf("the suggestion %q never showed started: %w", first, err)
		}
		if err := handed(suggest.StartPrefix + first); err != nil {
			return "", fmt.Errorf("semper_answers never handed Start over: %w", err)
		}
		return fmt.Sprintf("planner answered Suggest tasks through semper_suggest with %d tasks; Start sent %q back and semper_answers handed it over", len(labTasks), first), nil
	})
}
