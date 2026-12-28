package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"time"

	connectrpc "connectrpc.com/connect"

	semperv1 "github.com/dalton-hq/semper/gen/semper/v1"
)

// localBotSteps: the person's own bots on this computer (DECISIONS 353), with
// the very command the app gives them: a script that reports, a script that
// asks and goes on with the answer, an app that asks and comes back later, and
// a command that answers messages.
func (e *e2e) localBotSteps(ctx context.Context) {
	var command string
	bot := func(ctx context.Context, args ...string) (*exec.Cmd, *bytes.Buffer) {
		c := exec.CommandContext(ctx, command, append([]string{"bot"}, args...)...)
		c.Env = append(os.Environ(), "SEMPER_HOME="+e.l.home)
		var out bytes.Buffer
		c.Stdout = &out
		return c, &out
	}
	name := "lab-" + newID()[:6]
	if !e.r.check("your own script", func() (string, error) {
		setup, err := e.app.GetOwnBotSetup(ctx, connectrpc.NewRequest(&semperv1.GetOwnBotSetupRequest{}))
		if err != nil {
			return "", err
		}
		command = setup.Msg.Command
		run, out := bot(ctx, "run", name, "--", "sh", "-c", "echo 'Copied 312 files'")
		if err := run.Run(); err != nil || out.String() != "Copied 312 files\n" {
			return "", fmt.Errorf("semper bot run: %v, %q", err, out)
		}
		done, err := e.localRun(ctx, name, 10*time.Second)
		if err != nil {
			return "", err
		}
		if done.Summary != "Copied 312 files" {
			return "", fmt.Errorf("it reported %q", done.Summary)
		}
		return fmt.Sprintf("one line in front of it, no key, and it reported: %q", done.Summary), nil
	}) {
		return
	}
	e.r.check("its question", func() (string, error) {
		ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
		defer cancel()
		asker := name + "-ask"
		ask, out := bot(ctx, "ask", asker, "Ship version 12?", "--option", "Yes", "--option", "Wait")
		if err := ask.Start(); err != nil {
			return "", err
		}
		if err := e.answerLocal(ctx, asker, "Yes"); err != nil {
			cancel()
			return "", errors.Join(err, ask.Wait())
		}
		if err := ask.Wait(); err != nil || out.String() != "Yes\n" {
			return "", fmt.Errorf("semper bot ask: %v, %q", err, out)
		}
		return "it waited in the Inbox, and the script went on with \"Yes\"", nil
	})
	e.r.check("an app that comes back later", func() (string, error) {
		ctx, cancel := context.WithTimeout(ctx, 40*time.Second)
		defer cancel()
		app := name + "-app"
		ask := func(question string) (string, error) {
			c, out := bot(ctx, "ask", app, question, "--option", "Refund", "--option", "Leave them", "--no-wait", "--urgent", "--within", "2h")
			err := c.Run()
			return strings.TrimSpace(out.String()), err
		}
		id, err := ask("Refund the three orders?")
		if err != nil {
			return "", err
		}
		if err := e.answerLocal(ctx, app, "Refund"); err != nil {
			return "", err
		}
		get, out := bot(ctx, "answers", app, "--json", "--wait", "20s")
		var items []struct {
			AskID string `json:"ask_id"`
			Text  string `json:"text"`
		}
		if err := errors.Join(get.Run(), json.Unmarshal(out.Bytes(), &items)); err != nil || len(items) != 1 || items[0].AskID != id || items[0].Text != "Refund" {
			return "", fmt.Errorf("semper bot answers: %v, %q", err, out)
		}
		if id, err = ask("Order more boxes?"); err != nil {
			return "", err
		}
		back, _ := bot(ctx, "take-back", app, id)
		if err := back.Run(); err != nil {
			return "", fmt.Errorf("semper bot take-back: %w", err)
		}
		if in, err := e.localAsk(ctx, app); err != nil || in != nil {
			return "", fmt.Errorf("a question it took back is still in the Inbox: %v, %v", in, err)
		}
		if _, err := e.localRun(ctx, app, 10*time.Second); err != nil {
			return "", err
		}
		return "it asked and went on, got \"Refund\" later, and took its second question back", nil
	})
	e.r.check("a command to talk to", func() (string, error) {
		ctx, cancel := context.WithTimeout(ctx, 40*time.Second)
		defer cancel()
		talker := name + "-talk"
		listen, _ := bot(ctx, "listen", talker, "--", "sh", "-c", "echo 'You wrote:'; cat")
		if err := listen.Start(); err != nil {
			return "", err
		}
		defer func() { _ = listen.Process.Signal(syscall.SIGINT); _ = listen.Wait() }()
		if _, err := e.localRun(ctx, talker, 10*time.Second); err != nil {
			return "", err // its hello
		}
		began := time.Now()
		send, err := e.app.SendPrompt(ctx, connectrpc.NewRequest(&semperv1.SendPromptRequest{BotKey: "local:" + talker, Text: "What is new?",
			ClientRequestId: newID(), Client: semperv1.Client_CLIENT_BROWSER}))
		if err != nil {
			return "", err
		}
		if send.Msg.Error != "" {
			return "", errors.New(send.Msg.Error)
		}
		err = poll(ctx, 15*time.Second, func() (bool, error) {
			run, err := e.localRun(ctx, talker, 0)
			if err != nil {
				return false, err
			}
			got, err := e.app.GetRun(ctx, connectrpc.NewRequest(&semperv1.GetRunRequest{RunId: run.Id}))
			if err != nil {
				return false, err
			}
			for _, m := range got.Msg.Messages {
				if strings.Contains(m.Text, "You wrote:") && strings.Contains(m.Text, "What is new?") {
					return true, nil
				}
			}
			return false, errors.New("no answer to the message")
		})
		return fmt.Sprintf("it answered in %v", time.Since(began).Round(100*time.Millisecond)), err
	})
}

// localAsk is the question one of the person's own bots has in the Inbox, or nil.
func (e *e2e) localAsk(ctx context.Context, name string) (*semperv1.Interrupt, error) {
	snap, err := e.app.GetSnapshot(ctx, connectrpc.NewRequest(&semperv1.GetSnapshotRequest{}))
	if err != nil {
		return nil, err
	}
	for _, in := range snap.Msg.Interrupts {
		if in.BotKey == "local:"+name && in.Ask != nil {
			return in, nil
		}
	}
	return nil, nil
}

// answerLocal waits for that question and answers it, as you do in the Inbox.
func (e *e2e) answerLocal(ctx context.Context, name, option string) error {
	return poll(ctx, 15*time.Second, func() (bool, error) {
		in, err := e.localAsk(ctx, name)
		if err != nil || in == nil {
			return false, errors.Join(err, errors.New("its question is not in the Inbox"))
		}
		_, err = e.app.AnswerAsk(ctx, connectrpc.NewRequest(&semperv1.AnswerAskRequest{InterruptId: in.Id, EntryHash: in.Ask.EntryHash,
			Action: semperv1.AskAction_ASK_ACTION_CHOOSE, Values: []string{option}, ClientRequestId: newID(), Client: semperv1.Client_CLIENT_BROWSER}))
		return true, err
	})
}

// localRun waits for the newest run of one of the person's own bots to end well.
func (e *e2e) localRun(ctx context.Context, name string, limit time.Duration) (done *semperv1.Run, err error) {
	err = poll(ctx, limit, func() (bool, error) {
		runs, err := e.app.ListRuns(ctx, connectrpc.NewRequest(&semperv1.ListRunsRequest{BotKey: "local:" + name}))
		if err != nil || len(runs.Msg.Runs) == 0 {
			return false, errors.Join(err, fmt.Errorf("%s has no run", name))
		}
		done = runs.Msg.Runs[0]
		if done.ClosedAt == nil {
			return false, fmt.Errorf("%s still works", name)
		}
		if done.State != semperv1.RunState_RUN_STATE_SUCCEEDED {
			return true, fmt.Errorf("its run ended as %v, with %q", done.State, done.Summary)
		}
		return true, nil
	})
	return done, err
}
