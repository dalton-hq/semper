package localbot

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"time"

	"github.com/dalton-hq/semper/internal/official"
	"github.com/dalton-hq/semper/internal/provider/grokofficial/normalize"
)

// ErrNoAnswer means that the person did not answer in time.
var ErrNoAnswer = errors.New("no answer in time")

// ErrDismissed means that the person dismissed the question.
var ErrDismissed = errors.New("you dismissed the question")

// ErrOver means that the question ended in some other way.
var ErrOver = errors.New("the question is over in Semper")

// AskOptions is one question.
type AskOptions struct {
	Bot string
	// Chat is the run the question is from. Empty: it is a chat of its own.
	Chat, Question, Urgency string
	Options                 []string
	// Within is how long to wait: zero waits as long as it takes.
	Within time.Duration
	// NoWait asks and returns the question's id.
	NoWait bool
	Stderr io.Writer
}

// Ask asks the person a question in Semper, waits, and returns what they
// answered: that question's answer, and nothing else they wrote. When the
// time is over it is ErrNoAnswer, and when ctx ends the question is taken
// back: nobody waits for it any more.
func (c *Client) Ask(ctx context.Context, o AskOptions) (string, error) {
	chat, own := o.Chat, o.Chat == ""
	if own {
		var err error
		if chat, err = c.CheckIn(ctx, o.Bot, map[string]any{"run_title": clip(line(o.Question), 80)}); err != nil {
			return "", err
		}
	}
	args := map[string]any{"agent": o.Bot, "chat": chat, "question": o.Question}
	if len(o.Options) > 0 {
		args["options"] = o.Options
	}
	if o.Urgency != "" {
		args["urgency"] = o.Urgency
	}
	if o.Within > 0 {
		args["expires_in"] = max(1, int(o.Within.Round(time.Second).Seconds()))
	}
	res, err := c.Call(ctx, "semper_ask", args)
	if err != nil {
		return "", err
	}
	var asked struct {
		ID string `json:"ask_id"`
	}
	if err := json.Unmarshal(res.Data, &asked); err != nil || asked.ID == "" {
		return "", errors.New("read Semper's answer: no question in it")
	}
	// Never "failed": that would leave a card in the Inbox for a question that
	// is over, and the words say what happened.
	end := func(summary string) {
		if own { // the chat was only this question: it is over
			_ = c.Report(context.WithoutCancel(ctx), o.Bot, chat, Report{Status: normalize.StatusDone, Summary: clip(summary, normalize.MaxSummary)})
		}
	}
	if o.NoWait { // nothing runs from here on, so nothing is left "working"
		end("Asked you, and went on.")
		return asked.ID, nil
	}
	answer, err := c.answerTo(ctx, o, asked.ID)
	switch {
	case err == nil:
		end("Got your answer and went on.")
	case errors.Is(err, ErrNoAnswer):
		end("No answer in " + took(o.Within) + ", so it went on without one.")
	case errors.Is(err, ErrDismissed):
		end("You dismissed the question, so it went on without an answer.")
	case errors.Is(err, ErrOver):
		end("The question ended without an answer.")
	case ctx.Err() != nil:
		_ = c.Close(context.WithoutCancel(ctx), o.Bot, asked.ID)
		end("It stopped before you answered.")
	}
	return answer, err
}

func (c *Client) answerTo(ctx context.Context, o AskOptions, ask string) (answer string, err error) {
	wctx := ctx
	if o.Within > 0 {
		var cancel context.CancelFunc
		wctx, cancel = context.WithTimeout(ctx, o.Within)
		defer cancel()
	}
	look := func() (over bool, err error) {
		a, err := c.Answer(ctx, o.Bot, ask)
		switch {
		case err != nil:
			return false, err
		case a.State == official.AskAnswered:
			answer = a.Text
			return true, nil
		case a.State != official.AskOver:
			return false, nil
		case a.Why == "dismissed":
			return true, ErrDismissed
		case a.Why == "expired":
			return true, ErrNoAnswer
		}
		return true, ErrOver
	}
	var ended error // how it ended without an answer
	err = c.stay(wctx, ear{bot: o.Bot, once: true}, o.Stderr, func(official.Waits) (bool, error) {
		over, err := look()
		if over {
			ended = err
			return true, nil
		}
		return false, err
	})
	switch {
	case ended != nil:
		return "", ended
	case err == nil:
		return answer, nil
	case wctx.Err() != nil && ctx.Err() == nil:
		// The time is over. An answer given in its last moment counts.
		if over, err := look(); over && err == nil {
			return answer, nil
		}
		return "", ErrNoAnswer
	}
	return "", err
}

// WhileWanted is a context for a program that waits for an answer: it ends
// with the script that started it, which nobody else tells it about.
func WhileWanted(ctx context.Context, out io.Writer) (context.Context, func()) {
	ctx, cancel := context.WithCancel(ctx)
	parent := os.Getppid()
	go func() {
		tick := time.NewTicker(time.Second)
		defer tick.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-tick.C:
				if orphaned(parent, out) {
					cancel()
					return
				}
			}
		}
	}()
	return ctx, cancel
}

// WaitFor hands over what waits for a bot in any chat, and waits for up to
// within when nothing does. With an error it still returns what it got: it
// was handed over once. Picking words up starts work in their chat, and this
// is all the work there is: it ends here, but not in inChat, the run this
// program is in, which says itself how it went.
func (c *Client) WaitFor(ctx context.Context, bot, inChat string, within time.Duration, stderr io.Writer) (got []Item, err error) {
	defer func() {
		words := map[string]string{} // by chat
		for _, it := range got {
			switch {
			case it.Chat == "" || it.Chat == inChat:
			case it.Kind == "answer":
				words[it.Chat] = "Got your answer and went on."
			case words[it.Chat] == "":
				words[it.Chat] = "Got your message and went on."
			}
		}
		for chat, summary := range words {
			_ = c.Report(context.WithoutCancel(ctx), bot, chat, Report{Status: normalize.StatusDone, Summary: summary})
		}
	}()
	takeAll := func(w official.Waits) error {
		for _, x := range w.Waiting {
			items, err := c.Take(ctx, bot, x.Chat)
			if err != nil {
				return err
			}
			got = append(got, items...)
		}
		return nil
	}
	w, err := c.Waits(ctx, bot)
	if err != nil {
		return nil, err
	}
	if err := takeAll(w); err != nil || len(got) > 0 || within <= 0 {
		return got, err
	}
	wctx, cancel := context.WithTimeout(ctx, within)
	defer cancel()
	err = c.stay(wctx, ear{bot: bot}, stderr, func(w official.Waits) (bool, error) {
		err := takeAll(w)
		return len(got) > 0, err
	})
	if len(got) > 0 || wctx.Err() != nil && ctx.Err() == nil {
		return got, nil
	}
	return got, err
}

// again is how long to wait before Semper is asked again after it closed.
var again = []time.Duration{time.Second, 2 * time.Second, 5 * time.Second}

// stay hears for as long as it takes: when Semper closes, or a call goes
// wrong, it tries again. Only what Semper refuses from the start ends it, and
// a second listener: those do not get better by themselves.
func (c *Client) stay(ctx context.Context, e ear, stderr io.Writer, on func(official.Waits) (bool, error)) error {
	worked, tries, told := false, 0, ""
	for {
		var inside error // what went wrong after the line was open
		err := c.hear(ctx, e, func(w official.Waits) (bool, error) {
			if told != "" && stderr != nil {
				fmt.Fprintln(stderr, "semper: Semper answers again.")
			}
			told = ""
			done, err := on(w)
			if inside = err; err == nil {
				worked, tries = true, 0
			}
			return done, err
		})
		switch {
		case err == nil:
			return nil
		case ctx.Err() != nil:
			return errors.Join(err, ctx.Err())
		case final(err) && (inside == nil || !worked):
			return err
		}
		words := inWords(err) + " Trying again."
		if errors.Is(err, ErrClosed) {
			words = "Semper is closed. Waiting for it to open."
		}
		if words != told && stderr != nil {
			fmt.Fprintln(stderr, "semper: "+words)
		}
		told = words
		wait := again[min(tries, len(again)-1)]
		tries++
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(wait):
		}
	}
}
