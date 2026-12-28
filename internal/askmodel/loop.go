package askmodel

import (
	"context"
	"log/slog"
	"regexp"
	"slices"
	"strconv"
	"time"

	"github.com/dalton-hq/semper/internal/ask"
)

// The caps on one question (DECISIONS 159).
const (
	// MaxCalls is how many tools the model may call for one question.
	MaxCalls = 8
	// maxTurns is how many times Semper asks the model for one question:
	// the calls, the answer, and room for a turn of several calls.
	maxTurns = MaxCalls + 2
	// MaxTokens is the most one question may use, prompts and output
	// together, as the provider reports them.
	MaxTokens = 150000
	// Timeout bounds one question from the first call to the answer, and
	// LocalTimeout one for a model on this computer: it may have to load
	// first, and thinks as fast as the computer does (DECISIONS 365). Codex
	// gets as long: it starts first, and thinks as hard as its model does.
	Timeout      = 90 * time.Second
	LocalTimeout = 3 * time.Minute
)

// TimeLimit is how long a model of the kind has for a question, also in words.
func TimeLimit(where string) (time.Duration, string) {
	if where == Local || where == Codex {
		return LocalTimeout, "3 minutes"
	}
	return Timeout, "90 s"
}

// Options is one question for the model.
type Options struct {
	Model     Model
	Read      Reader
	Now       time.Time
	Loc       *time.Location
	LastVisit time.Time
	// Progress gets a line each time the model reads something.
	Progress func(string)
	// Draft gets the answer as it is written. restart drops what came before:
	// the model went back to reading.
	Draft func(restart bool, text string)
	// MaxCalls, MaxTokens and Timeout override the caps above (tests).
	MaxCalls  int
	MaxTokens int64
	Timeout   time.Duration
	Logger    *slog.Logger
}

// Answer is what the model said, and the rows it rests on.
type Answer struct {
	Text    string
	Sources []ask.Row
	Model   string // as the provider named it
	Tokens  int64
	Calls   int
}

// writtenCall is a tool call in the text of a message: {"name": "search", ...
var writtenCall = regexp.MustCompile(`\{\s*"name"\s*:\s*"([^"]+)"`)

// WrittenCall is the tool a message calls in its text, else "". Models write
// a call down now and then instead of making it: nothing happened then.
func WrittenCall(text string, tools []Tool) string {
	for _, m := range writtenCall.FindAllStringSubmatch(text, -1) {
		if slices.ContainsFunc(tools, func(t Tool) bool { return t.Name == m[1] }) {
			return m[1]
		}
	}
	return ""
}

// Ask asks the model one question. It returns an error when the model could
// not answer: the caller shows the rules' answer and Fallback's sentence.
// Nothing here writes, sends or wakes an agent: the only tools are reads.
func Ask(ctx context.Context, o Options, question string) (Answer, error) {
	if o.Loc == nil {
		o.Loc = time.UTC
	}
	if o.MaxCalls <= 0 {
		o.MaxCalls = MaxCalls
	}
	if o.MaxTokens <= 0 {
		o.MaxTokens = MaxTokens
	}
	if o.Timeout <= 0 {
		o.Timeout, _ = TimeLimit(o.Model.Where())
	}
	if o.Logger == nil {
		o.Logger = slog.New(slog.DiscardHandler)
	}
	ctx, cancel := context.WithTimeout(ctx, o.Timeout)
	defer cancel()

	tb := &toolbox{read: o.Read, now: o.Now, loc: o.Loc, lastVisit: o.LastVisit, refs: newRefs()}
	chat := o.Model.Start(systemPrompt, toolDefs(), userMessage(question, o.Now, o.Loc, o.LastVisit))
	defer Close(ctx, chat)
	filter := &draftFilter{}
	drafted := false
	if o.Draft != nil {
		filter.out = func(s string) {
			drafted = true
			o.Draft(false, s)
		}
	}
	var out Answer
	again := false // it was sent back once already
	for turn := 0; ; turn++ {
		if turn == maxTurns {
			return out, fail(FailTooMuch, "too many turns", nil)
		}
		if drafted {
			// What the model wrote before it read more was not the answer.
			o.Draft(true, "")
			drafted = false
		}
		filter.pending, filter.held, filter.mid = "", false, false
		t, err := chat.Next(ctx, filter.write)
		out.Tokens += t.Tokens
		if t.Model != "" {
			out.Model = t.Model
		}
		if err != nil {
			if ctx.Err() != nil {
				return out, ctx.Err()
			}
			return out, err
		}
		if out.Tokens > o.MaxTokens {
			return out, fail(FailTooMuch, "over the token cap", nil)
		}
		switch t.Stop {
		case StopRefusal:
			return out, fail(FailRefused, "", nil)
		case StopPause, StopOther:
			return out, fail(FailAnswer, "a turn that ended in a way Semper does not know", nil)
		case StopLength:
			// A cut-off turn may hold a half-written call: never run it.
			return out, fail(FailCutOff, "", nil)
		case StopTools:
			if len(t.Calls) == 0 {
				return out, fail(FailAnswer, "a tool turn with no call", nil)
			}
			results := make([]Result, 0, len(t.Calls))
			for _, c := range t.Calls {
				if out.Calls >= o.MaxCalls {
					results = append(results, Result{CallID: c.ID, IsError: true,
						Content: errJSON("Semper allows " + strconv.Itoa(o.MaxCalls) + " reads for one question. Answer now from what you have.")})
					continue
				}
				out.Calls++
				if o.Progress != nil {
					o.Progress(tb.progress(c))
				}
				results = append(results, tb.call(ctx, c))
			}
			chat.Answer(results, out.Calls >= o.MaxCalls)
			continue
		}
		text, rows := parseAnswer(t.Text, tb.refs)
		written := WrittenCall(text, toolDefs())
		if !again && (text == "" || written != "") {
			// Small models do this often, most of all after a tool's result
			// (DECISIONS 365).
			again = true
			if written != "" {
				chat.Say("You wrote a call to " + written + " as text, so nothing was read. Make the call itself, or answer from what you have.")
			} else {
				chat.Say("Your last message was empty, so the person sees nothing. Answer their question now, in one to four plain sentences, from what the tools returned.")
			}
			continue
		}
		if text == "" {
			return out, fail(FailAnswer, "an empty answer", nil)
		}
		out.Text, out.Sources = text, rows
		o.Logger.Info("ask: the model answered", "model", out.Model, "tokens", out.Tokens, "tool_calls", out.Calls, "sources", len(rows))
		return out, nil
	}
}
