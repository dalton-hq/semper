package main

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	connectrpc "connectrpc.com/connect"

	semperv1 "github.com/dalton-hq/semper/gen/semper/v1"
)

// ownBotSteps: a Semper bot from start to end (DECISIONS 339 to 345), on the
// lab's made-up model and tracker. The person makes it, writes to it, and
// approves the one call that changes something. Archived at the end, so the
// next run of the test makes its own.
func (e *e2e) ownBotSteps(ctx context.Context) {
	var bot *semperv1.SemperBot
	if !e.r.check("a Semper bot", func() (string, error) {
		setup, err := e.app.ListSemperBots(ctx, connectrpc.NewRequest(&semperv1.ListSemperBotsRequest{}))
		if err != nil {
			return "", err
		}
		var uses []string
		for _, c := range setup.Msg.Connectors {
			if c.State == semperv1.BotConnectorState_BOT_CONNECTOR_STATE_READY {
				uses = append(uses, c.Id)
			}
		}
		if len(uses) != 1 {
			return "", fmt.Errorf("%d connectors are ready, want the lab's tracker alone", len(uses))
		}
		res, err := e.app.SaveSemperBot(ctx, connectrpc.NewRequest(&semperv1.SaveSemperBotRequest{Bot: &semperv1.SemperBot{
			Name: "lab check " + newID()[:6], Job: "Look after the issues in Tracker.", ConnectorIds: uses}}))
		if err != nil {
			return "", err
		}
		bot = res.Msg.Bot
		return fmt.Sprintf("%s is made, with %s", bot.Name, setup.Msg.Connectors[0].Name), nil
	}) {
		return
	}
	e.r.check("its approval", func() (string, error) {
		send, err := e.app.SendPrompt(ctx, connectrpc.NewRequest(&semperv1.SendPromptRequest{BotKey: bot.BotKey, Text: "What is open?",
			ClientRequestId: newID(), Client: semperv1.Client_CLIENT_BROWSER}))
		if err != nil {
			return "", err
		}
		if send.Msg.Error != "" {
			return "", errors.New(send.Msg.Error)
		}
		var ask *semperv1.Interrupt
		// The made-up tracker closes its issue once: after that the bot has nothing to ask.
		done, err := e.ownBotReported(ctx, bot.BotKey, func(in *semperv1.Interrupt) { ask = in })
		if err != nil {
			return "", err
		}
		if ask == nil {
			return fmt.Sprintf("nothing to approve, and it reported: %q", done.Summary), nil
		}
		return fmt.Sprintf("%q waited in the Inbox, ran once after Approve, and it reported: %q", ask.Title, done.Summary), nil
	})
	e.r.check("archive it", func() (string, error) {
		_, err := e.app.ArchiveSemperBot(ctx, connectrpc.NewRequest(&semperv1.ArchiveSemperBotRequest{BotId: bot.Id, Archived: true}))
		return "it stopped, and its chats stay", err
	})
}

// ownBotReported approves what the bot asks, once, and waits for its report.
func (e *e2e) ownBotReported(ctx context.Context, key string, asked func(*semperv1.Interrupt)) (*semperv1.Run, error) {
	answered := map[string]bool{}
	var done *semperv1.Run
	err := poll(ctx, 40*time.Second, func() (bool, error) {
		snap, err := e.app.GetSnapshot(ctx, connectrpc.NewRequest(&semperv1.GetSnapshotRequest{}))
		if err != nil {
			return false, err
		}
		for _, in := range snap.Msg.Interrupts {
			if in.BotKey != key || in.State != semperv1.InterruptState_INTERRUPT_STATE_OPEN || in.Ask == nil || answered[in.Id] {
				continue
			}
			answered[in.Id] = true
			asked(in)
			if _, err := e.app.AnswerAsk(ctx, connectrpc.NewRequest(&semperv1.AnswerAskRequest{InterruptId: in.Id, EntryHash: in.Ask.EntryHash,
				Action: semperv1.AskAction_ASK_ACTION_APPROVE, ClientRequestId: newID(), Client: semperv1.Client_CLIENT_BROWSER})); err != nil {
				return true, err
			}
		}
		runs, err := e.app.ListRuns(ctx, connectrpc.NewRequest(&semperv1.ListRunsRequest{BotKey: key}))
		if err != nil {
			return false, err
		}
		for _, r := range runs.Msg.Runs {
			if r.ClosedAt == nil {
				continue
			}
			if r.State != semperv1.RunState_RUN_STATE_SUCCEEDED || strings.TrimSpace(r.Summary) == "" {
				return true, fmt.Errorf("its run ended as %v, with %q", r.State, r.Summary)
			}
			done = r
			return true, nil
		}
		return false, nil
	})
	if err != nil {
		return nil, fmt.Errorf("it did not report: %w", err)
	}
	return done, nil
}
