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

// stopSteps: Stop all on the lab's Hermes, from the terminal (the control
// socket), and the History it leaves.
func (e *e2e) stopSteps(ctx context.Context) {
	r := e.r
	var targets []*semperv1.StopTarget
	if !r.check("stop all preview", func() (string, error) {
		// A run that stays working: Hermes asks "which" and waits up to 90 s.
		send, err := e.app.SendPrompt(ctx, connectrpc.NewRequest(&semperv1.SendPromptRequest{BotKey: hermesAgent,
			Text: "Lab check: which of the two notes should I read first?", ClientRequestId: newID(), Client: semperv1.Client_CLIENT_BROWSER}))
		if err != nil {
			return "", err
		}
		if send.Msg.Error != "" {
			return "", errors.New(send.Msg.Error)
		}
		err = poll(ctx, 30*time.Second, func() (bool, error) {
			res, err := e.app.PreviewStopAll(ctx, connectrpc.NewRequest(&semperv1.PreviewStopAllRequest{}))
			if err != nil {
				return false, err
			}
			targets = res.Msg.Targets
			for _, t := range targets {
				if t.BotKey == hermesAgent && t.CanStop {
					return true, nil
				}
			}
			return false, nil
		})
		if err != nil {
			return "", fmt.Errorf("the Hermes mock never showed as working: %w", err)
		}
		var words []string
		for _, t := range targets {
			w := t.BotKey + " can stop"
			if !t.CanStop {
				w = t.BotKey + " cannot: " + t.WhyNot
			}
			words = append(words, w)
		}
		return fmt.Sprintf("%d working: %s", len(targets), strings.Join(words, "; ")), nil
	}) {
		r.skipped("stop all", "nothing to stop")
		e.history(ctx)
		return
	}
	r.check("stop all", func() (string, error) {
		var stop []*semperv1.StopAgent
		for _, t := range targets {
			if t.CanStop {
				stop = append(stop, &semperv1.StopAgent{BotKey: t.BotKey, RunId: t.RunId})
			}
		}
		res, err := e.socket.StopAgents(ctx, connectrpc.NewRequest(&semperv1.StopAgentsRequest{Agents: stop, ClientRequestId: "lab-stop-" + newID(),
			Client: semperv1.Client_CLIENT_CLI}))
		if err != nil {
			return "", err
		}
		err = poll(ctx, 30*time.Second, func() (bool, error) {
			pv, err := e.app.PreviewStopAll(ctx, connectrpc.NewRequest(&semperv1.PreviewStopAllRequest{}))
			if err != nil {
				return false, err
			}
			for _, t := range pv.Msg.Targets {
				if t.BotKey == hermesAgent && t.CanStop {
					return false, nil
				}
			}
			return true, nil
		})
		if err != nil {
			return "", fmt.Errorf("the Hermes mock still works after the Stop: %w", err)
		}
		return fmt.Sprintf("from the terminal: %d Stop sent, and Hermes is no longer working", len(res.Msg.Results)), nil
	})
	e.history(ctx)
}

// history lists what the person did, and where each came from.
func (e *e2e) history(ctx context.Context) {
	var entries []*semperv1.HistoryEntry
	if !e.r.check("history", func() (string, error) {
		res, err := e.app.ListHistory(ctx, connectrpc.NewRequest(&semperv1.ListHistoryRequest{Limit: 30}))
		if err != nil {
			return "", err
		}
		entries = res.Msg.Entries
		seen := map[semperv1.Client]bool{}
		for _, h := range entries {
			seen[h.Client] = true
		}
		var missing []string
		for c, words := range map[semperv1.Client]string{semperv1.Client_CLIENT_PHONE: "phone", semperv1.Client_CLIENT_CLI: "terminal",
			semperv1.Client_CLIENT_BROWSER: "browser"} {
			if !seen[c] {
				missing = append(missing, words)
			}
		}
		if len(missing) > 0 && e.phone != nil && e.phone.ask != nil {
			return "", fmt.Errorf("%d entries, none from the %s", len(entries), strings.Join(missing, " or "))
		}
		return fmt.Sprintf("%d entries, newest first:", len(entries)), nil
	}) {
		return
	}
	for _, h := range entries {
		at := ""
		if h.At != nil {
			at = h.At.AsTime().Local().Format("15:04:05")
		}
		agent := h.AgentName
		if agent == "" {
			agent = h.BotKey
		}
		fmt.Fprintf(e.r.out, "      %s  %-8s %-22s from %-9s %s\n", at, kindWords(h.Kind), agent, clientWords(h.Client), oneLine(h.What, h.Shown))
	}
}

func kindWords(k semperv1.HistoryKind) string {
	return strings.ToLower(strings.TrimPrefix(k.String(), "HISTORY_KIND_"))
}

func clientWords(c semperv1.Client) string {
	switch c {
	case semperv1.Client_CLIENT_CLI:
		return "terminal"
	case semperv1.Client_CLIENT_UNSPECIFIED:
		return "not said"
	}
	return strings.ToLower(strings.TrimPrefix(c.String(), "CLIENT_"))
}

func oneLine(what, shown string) string {
	s := what
	if shown != "" {
		s += ": " + strings.ReplaceAll(shown, "\n", " ")
	}
	if len(s) > 80 {
		s = s[:79] + "…"
	}
	return s
}
