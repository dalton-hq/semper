// Package normalize turns one raw entry of a Semper bot into one fact, and
// says what such an entry is: internal/bots writes them (DECISIONS 339, 343).
// It is pure and versioned, like every provider's normalizer: the reducer
// runs it during replay, with no network and no clock.
//
// The entries of one bot:
//
//   - "message": words of the person, of the schedule, or of the bot.
//   - "step": tools the bot called without a word, or how a call ended.
//   - "ask": a question, or a tool call that waits for the person's click.
//     Written again when it is answered.
//   - "suggest": tasks the bot suggests.
//   - "usage": what one model turn used.
//   - "note": why a run did not go on: a cap, a failure, a stop, a skipped time.
//
// Anything else becomes an Unknown fact, never an error.
package normalize

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/dalton-hq/semper/internal/fact"
	"github.com/dalton-hq/semper/internal/suggest"
)

// Version changes whenever Entry's output changes: a newer one needs a replay.
const Version = 1

// Normalizer is this package as the engine sees it.
var Normalizer = fact.Normalizer{Version: Version, Entry: FactOf}

// Kinds of entries.
const (
	KindMessage = "message"
	KindStep    = "step"
	KindAsk     = "ask"
	KindSuggest = "suggest"
	KindUsage   = "usage"
	KindNote    = "note"
)

// Who a message is from.
const (
	FromPerson   = "person"
	FromSchedule = "schedule"
	FromBot      = "bot"
)

// How a run ended, on its last entry.
const (
	EndDone    = "done"
	EndFailed  = "failed"
	EndStopped = "stopped" // the person stopped it
)

// Kinds of asks.
const (
	AskQuestion   = "question"
	AskPermission = "permission"
)

// How an ask ended. An open one has none.
const (
	Answered = "answered"
	Skipped  = "skipped"
	Approved = "approved"
	Denied   = "denied"
	Ended    = "expired" // the run was stopped before the person answered
)

// Entry is one entry as internal/bots writes it.
type Entry struct {
	ID   string `json:"id"` // "<session>:<n>"
	Kind string `json:"kind"`
	AtMS int64  `json:"at_ms"`
	Chat Chat   `json:"chat"`

	From    string `json:"from,omitempty"` // message
	Text    string `json:"text,omitempty"`
	Nonce   string `json:"nonce,omitempty"`    // a message from Semper: its send
	ReplyTo string `json:"reply_to,omitempty"` // the entry a person's message answers
	Routine string `json:"routine,omitempty"`  // the schedule's name, on what a scheduled run says

	// Files are what the person attached (their names: the bytes are in
	// Semper's attachments folder), and ReadBy the kind of model they went to.
	Files  []fact.Attachment `json:"files,omitempty"`
	ReadBy string            `json:"read_by,omitempty"`

	// End says the run ended with this entry, and Why it failed, in words.
	End string `json:"end,omitempty"`
	Why string `json:"why,omitempty"`

	Steps  []Step       `json:"steps,omitempty"`
	Ask    *Ask         `json:"ask,omitempty"`
	Tasks  []Task       `json:"tasks,omitempty"`
	Tokens *fact.Tokens `json:"tokens,omitempty"`
}

// Chat is the bot's chat the entry is from (DECISIONS 334).
type Chat struct {
	ID    string `json:"id"`
	Title string `json:"title,omitempty"`
	Job   bool   `json:"job,omitempty"` // the scheduled runs
}

// Step is one tool call, or how it ended. Never what the tool answered.
type Step struct {
	Tool   string `json:"tool"`
	Target string `json:"target,omitempty"`
	CallID string `json:"call_id"`
	Result bool   `json:"result,omitempty"`
	Failed bool   `json:"failed,omitempty"`
}

// Ask is what the bot waits on the person for.
type Ask struct {
	Kind    string   `json:"kind"`
	Title   string   `json:"title"`
	Options []string `json:"options,omitempty"` // a question's answers to pick from
	// Fields are what a tool call would send, whole: the person approves
	// exactly this.
	Fields []Field `json:"fields,omitempty"`
	State  string  `json:"state,omitempty"` // empty while it is open
	Answer string  `json:"answer,omitempty"`
}

// Field is one input of a tool call: its name and its value in words.
type Field struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

// Task is one task a bot suggests.
type Task struct {
	Title string `json:"title"`
	Why   string `json:"why,omitempty"`
	For   string `json:"for,omitempty"`
}

const maxNote = 400

// Entry times outside 2000 to 2100 are not trusted.
var (
	minTime = time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC)
	maxTime = time.Date(2100, 1, 1, 0, 0, 0, 0, time.UTC)
)

// FactOf normalizes one raw entry. seenAt is when Semper first read it, used
// when the entry has no time of its own.
func FactOf(raw json.RawMessage, seenAt time.Time) fact.Fact {
	f := fact.Fact{Kind: fact.KindUnknown, Role: fact.RoleOther, At: seenAt.UTC(), AtSource: fact.AtSeen}
	var e Entry
	if json.Unmarshal(raw, &e) != nil {
		return f
	}
	f.EntryID = e.ID
	if at := time.UnixMilli(e.AtMS).UTC(); !at.Before(minTime) && at.Before(maxTime) {
		f.At, f.AtSource = at, fact.AtEntry
	}
	if e.Chat.ID != "" {
		f.Chat = &fact.Chat{ID: e.Chat.ID, Title: cut(line(e.Chat.Title), 200), Job: e.Chat.Job, Writable: true}
	}
	f.Routine = cut(line(e.Routine), 120)
	switch e.Kind {
	case KindMessage:
		message(&f, e)
	case KindStep:
		f.Kind, f.Role, f.Text = fact.SystemNote, fact.RoleSystem, stepWords(e.Steps)
		f.ToolSteps = steps(e.Steps)
	case KindAsk:
		ask(&f, e)
	case KindSuggest:
		suggested(&f, e)
	case KindUsage:
		f.Kind, f.Role, f.Tokens = fact.UsageReport, fact.RoleSystem, e.Tokens
	case KindNote:
		f.Kind, f.Role, f.Text = fact.SystemNote, fact.RoleSystem, cut(fact.Sanitize(e.Text), maxNote)
	default:
		return f
	}
	if e.End != "" {
		f.TurnEnded = true
		if e.End == EndFailed {
			f.TurnFailed, f.FailedWhy = true, cut(strings.TrimSuffix(line(e.Why), "."), maxNote)
		}
	}
	return f
}

func message(f *fact.Fact, e Entry) {
	f.Text, f.ReplyToID = fact.Sanitize(e.Text), e.ReplyTo
	switch e.From {
	case FromPerson:
		f.Kind, f.Role, f.Trigger, f.ClientNonce = fact.UserMessage, fact.RoleUser, fact.TriggerUser, e.Nonce
		f.Attachments = e.Files
	case FromSchedule:
		f.Kind, f.Role, f.Trigger = fact.UserMessage, fact.RoleUser, fact.TriggerSchedule
	default:
		f.Kind, f.Role = fact.BotMessage, fact.RoleBot
		f.Links = fact.Links(f.Text)
		f.ToolSteps = steps(e.Steps)
		f.IsReport = e.End == EndDone && f.Text != ""
	}
}

func steps(list []Step) []fact.ToolStep {
	out := make([]fact.ToolStep, 0, len(list))
	for _, s := range list {
		out = append(out, fact.ToolStep{Tool: line(s.Tool), Target: line(s.Target), CallID: s.CallID, Result: s.Result, Failed: s.Failed})
	}
	return out
}

func stepWords(list []Step) string {
	var used []string
	for _, s := range list {
		name := line(s.Tool)
		switch {
		case s.Failed:
			return name + " failed"
		case s.Result:
			return name + " finished"
		}
		used = append(used, name)
	}
	return cut("Used "+strings.Join(used, ", "), maxNote)
}

func ask(f *fact.Fact, e Entry) {
	f.Kind, f.Role = fact.BotMessage, fact.RoleBot
	q := e.Ask
	if q == nil {
		q = &Ask{Kind: AskQuestion}
	}
	title := strings.TrimSpace(fact.Sanitize(q.Title))
	if title == "" {
		title = "Asks you something, and did not say what."
	}
	a := &fact.Ask{Kind: fact.AskChoice, Title: title, Open: q.State == "", Resolvable: q.State == "", RequestID: e.ID,
		Answer: strings.TrimSpace(fact.Sanitize(q.Answer))}
	if !a.Open {
		a.Status = q.State
	}
	if q.Kind == AskPermission {
		f.Role, a.Kind = fact.RoleApproval, fact.AskPermission
		for _, d := range q.Fields {
			a.Details = append(a.Details, fact.Detail{Key: line(d.Name), Value: fact.Sanitize(d.Value)})
		}
	} else {
		a.AllowCustom = true
		for _, o := range q.Options {
			a.Options = append(a.Options, fact.Option{Label: line(o), Value: o})
		}
	}
	f.Text, f.Ask = title, a
}

// suggested keeps up to suggest.MaxTasks tasks, as for every agent (DECISIONS 260).
func suggested(f *fact.Fact, e Entry) {
	f.Kind, f.Role = fact.SystemNote, fact.RoleSystem
	for _, t := range e.Tasks {
		title := suggest.Text(t.Title, suggest.MaxTitle)
		if title == "" || len(f.Suggestions) == suggest.MaxTasks {
			continue
		}
		f.Suggestions = append(f.Suggestions, fact.Suggestion{Title: title, Why: suggest.Text(t.Why, suggest.MaxWhy), For: suggest.Text(t.For, suggest.MaxFor)})
	}
	switch n := len(f.Suggestions); n {
	case 0:
		f.Text = "Suggested nothing."
	case 1:
		f.Text = "Suggested 1 task."
	default:
		f.Text = fmt.Sprintf("Suggested %d tasks.", n)
	}
}

// line is text as one line.
func line(s string) string { return strings.Join(strings.Fields(fact.Sanitize(s)), " ") }

func cut(s string, n int) string {
	if utf8.RuneCountInString(s) > n {
		return string([]rune(s)[:n-1]) + "…"
	}
	return s
}
