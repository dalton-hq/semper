package localbot

import (
	"context"
	"crypto/rand"
	"fmt"
	"io"
	"os"
	"os/exec"
	"slices"
	"strings"
	"time"

	"github.com/dalton-hq/semper/internal/official"
	"github.com/dalton-hq/semper/internal/provider/grokofficial/normalize"
	"github.com/dalton-hq/semper/internal/suggest"
)

// ListenOptions is a bot that is a command: each time the person writes to
// it, the command runs with their words on its input, and what it prints is
// the bot's answer.
type ListenOptions struct {
	Bot     string
	Command []string
	// Remember gives the command the chat so far with each message, for a
	// program that keeps nothing between two runs.
	Remember bool
	Env      []string
	Stderr   io.Writer
	// Signals are what this program is told (Stops): they go on to a
	// command at work. Nil: the end of ctx interrupts it.
	Signals <-chan os.Signal
}

// Listen hands the person's words to the command until ctx ends. One message
// at a time, the oldest first. Each chat in Semper stays a chat. Semper
// refuses a second listener of the same bot: each would miss half of it.
func (c *Client) Listen(ctx context.Context, o ListenOptions) error {
	fmt.Fprintf(o.Stderr, "semper: %s listens. Write to it in Semper. Ctrl-C stops it.\n", o.Bot)
	return c.stay(ctx, ear{bot: o.Bot, id: rand.Text()}, o.Stderr, func(w official.Waits) (bool, error) {
		if !w.Known {
			if err := c.hello(ctx, o.Bot); err != nil {
				return false, err
			}
		}
		for {
			w, err := c.Waits(ctx, o.Bot) // what waits now: the line may be old
			if err != nil {
				return false, err
			}
			// An answer in a script's chat is for the script that asked.
			i := slices.IndexFunc(w.Waiting, func(x official.WaitingIn) bool { return !x.Script })
			if i < 0 {
				return false, nil
			}
			if err := c.handle(ctx, o, w.Waiting[i]); err != nil {
				return false, err
			}
		}
	})
}

// hello is a new bot's first word, so that it is in the app to write to.
func (c *Client) hello(ctx context.Context, bot string) error {
	chat, err := c.CheckIn(ctx, bot, map[string]any{"run_title": "Hello"})
	if err != nil {
		return err
	}
	return c.Report(ctx, bot, chat, Report{Status: normalize.StatusDone, Summary: "I am here. Write to me in Semper, and I answer."})
}

func (c *Client) handle(ctx context.Context, o ListenOptions, w official.WaitingIn) error {
	in := map[string]any{"run_title": clip(line(w.First), 80)}
	if w.Chat != "" {
		in["chat"] = w.Chat
	}
	var before []official.Line
	if o.Remember && w.Chat != "" {
		var err error
		if before, err = c.History(ctx, o.Bot, w.Chat); err != nil {
			return err
		}
	}
	chat, err := c.CheckIn(ctx, o.Bot, in)
	if err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err // told to stop: the words wait for the next listener
	}
	items, err := c.Take(ctx, o.Bot, chat)
	if err != nil {
		return err
	}
	if len(items) == 0 {
		return c.Report(ctx, o.Bot, chat, Report{Status: normalize.StatusDone, Summary: "Nothing waited."})
	}

	ideas := false
	for i, it := range items {
		if strings.Contains(it.Text, suggest.ToolLine) {
			// A command has no Semper tool to call: it writes its ideas as
			// lines, and they are handed over for it below.
			items[i].Text, ideas = strings.ReplaceAll(it.Text, suggest.ToolLine, suggest.FormatLine), true
		}
	}

	out, errs := &tail{max: 1 << 20}, &tail{max: tailKept}
	cmd := exec.Command(o.Command[0], o.Command[1:]...)
	// It speaks in this chat, also when semper bot run runs this listener.
	cmd.Env = append(append([]string{}, o.Env...), EnvBot+"="+o.Bot, EnvChat+"="+chat, EnvRun+"=", EnvReported+"=")
	cmd.Stdin = strings.NewReader(input(items, before))
	cmd.Stdout, cmd.Stderr = out, io.MultiWriter(o.Stderr, errs)
	began := time.Now()
	fmt.Fprintf(o.Stderr, "semper: you wrote: %s\n", clip(line(items[0].Text), 120))
	end, stopped, rerr := runUntil(ctx, cmd, o.Signals, func(done <-chan struct{}) {
		for {
			select {
			case <-done:
				return
			case <-time.After(stillRunning):
				_ = c.Report(ctx, o.Bot, chat, Report{Status: normalize.StatusWorking, Summary: "Still at it after " + took(time.Since(began)) + "."})
			}
		}
	})
	said := clean(out.String())
	rep := Report{Status: normalize.StatusDone}
	switch {
	case rerr != nil:
		rep.Status, rep.Summary = normalize.StatusFailed, "Its command did not start: "+startWhy(rerr)
		fmt.Fprintln(o.Stderr, "semper:", startWords(o.Command, rerr))
	case stopped && (end.cutShort(clean(errs.String())) || end.Code == 0 && said == ""):
		rep.Status, rep.Summary, rep.Details = normalize.StatusFailed, "It was stopped before it could answer.", clip(said, normalize.MaxDetails)
	case end.Code != 0:
		rep.Status, rep.Summary = normalize.StatusFailed, fmt.Sprintf("Its command ended with exit code %d, and it did not say why.", end.Code)
		if l := lastLine(clean(errs.String())); l != "" {
			rep.Summary = failedLine(l, end.Code)
		}
		rep.Details = clip(said, normalize.MaxDetails)
	case said == "":
		rep.Summary = "Done. It had nothing to say."
	default:
		rep.Summary, rep.Details = answerParts(said)
	}
	rep.Summary = clip(rep.Summary, normalize.MaxSummary)
	if tasks := suggest.Read(said); ideas && len(tasks) > 0 {
		if _, err := c.Call(context.WithoutCancel(ctx), "semper_suggest", map[string]any{"agent": o.Bot, "chat": chat, "tasks": tasks}); err != nil {
			fmt.Fprintln(o.Stderr, "semper: its ideas did not reach Suggested:", err)
		}
	}
	if err := c.tell(ctx, o.Bot, chat, rep, o.Stderr); err != nil {
		fmt.Fprintln(o.Stderr, "semper: Semper did not get this answer:\n"+said)
		return err
	}
	fmt.Fprintf(o.Stderr, "semper: %s answered in %s.\n", o.Bot, took(time.Since(began)))
	return ctx.Err()
}

// input is what the command reads: the person's words, and with Remember the
// chat before them.
func input(items []Item, before []official.Line) string {
	var words []string
	for _, it := range items {
		if it.Kind == "answer" && it.Question != "" {
			words = append(words, fmt.Sprintf("Your question: %s\nMy answer: %s", it.Question, it.Text)+it.DetailLines())
		} else {
			words = append(words, it.Text)
		}
	}
	now := strings.Join(words, "\n\n") + "\n"
	if len(before) == 0 {
		return now
	}
	var b strings.Builder
	b.WriteString("Our chat so far:\n\n")
	for _, l := range before {
		who := "Me"
		if l.From == "bot" {
			who = "You"
		}
		fmt.Fprintf(&b, "%s: %s\n\n", who, l.Text)
	}
	b.WriteString("My new message:\n\n" + now)
	return b.String()
}
