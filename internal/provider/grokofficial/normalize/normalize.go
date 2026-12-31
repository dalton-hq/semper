// Package normalize turns one call an agent made to Semper's MCP server into
// one fact (official mode, DECISIONS 175). Pure and versioned like the other
// normalizers (ARCHITECTURE 5). Every platform of the Semper connector
// (Grok Bot, Claude Duet, OpenAI dots, Meta Muse, Rakazo, another MCP agent,
// DECISIONS 198) writes the same calls, so this one normalizer serves each provider.
//
// In official mode Semper never reads Grok Bot. Its agents call Semper's
// tools, and each call is one raw entry, written by Semper's MCP server:
//
//   - "checkin": a run starts. A bot message, so it opens a run.
//   - "report": a run's report: done, failed or blocked closes or holds the
//     run as a receipt would (DESIGN 6); working only says where it is.
//   - "ask": a question for the person, with options or not. An open choice.
//   - "approval": one thing the agent wants to do, and does only if the person
//     says yes (DECISIONS 408).
//   - "answers": the agent picked up the messages Semper held for it.
//   - "suggest": tasks the agent suggests it could take on next, a note
//     carrying them (DECISIONS 260).
//   - "gone": runs of a script Semper did not keep while it was closed: a note.
//
// Everything in an entry is the agent's own word, so it is untrusted text:
// sanitized, capped and checked again here, whatever the server checked.
// Anything else becomes an Unknown fact, never an error.
package normalize

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/dalton-hq/semper/internal/fact"
	"github.com/dalton-hq/semper/internal/receipt"
	"github.com/dalton-hq/semper/internal/suggest"
)

// Version changes whenever Entry's output changes.
// 2: an ask, or a blocked report, with in_app carries the in_app detail
// (DECISIONS 202). Entries without it give the same facts as version 1.
// 3: a "suggest" call is a note with its tasks (DECISIONS 260); version 2
// kept it as an unknown entry. Every other entry gives the same facts.
// 4: a call names the chat it is from, a check-in says what the person asked
// for, and a report can carry a fuller account (DECISIONS 334, 335). Entries
// without them give the same facts.
// 5: an ask can end at a time, or be taken back by the program that asked
// (DECISIONS 354). Entries without that give the same facts.
// 6: a call can name its run, and a "gone" call counts runs that are not here
// (DECISIONS 384, 385). Entries without them give the same facts.
// 7: an "approval" call is an approve-or-deny ask (DECISIONS 408); version 6
// kept it as an unknown entry. Every other entry gives the same facts.
const Version = 7

// Normalizer is this package as the engine sees it.
var Normalizer = fact.Normalizer{Version: Version, Entry: Entry}

// Entry kinds, as Semper's MCP server writes them.
const (
	KindCheckIn  = "checkin"
	KindReport   = "report"
	KindAsk      = "ask"
	KindApproval = "approval"
	KindAnswers  = "answers"
	KindSuggest  = "suggest"
	// KindGone is Semper's own word, never an agent's: runs of a script that
	// ended while Semper was closed and that it did not keep (DECISIONS 385).
	KindGone = "gone"
)

// Report statuses an agent can give.
const (
	StatusDone    = "done"
	StatusFailed  = "failed"
	StatusBlocked = "blocked"
	StatusWorking = "working"
)

// Caps on what an agent reports, in characters. The MCP server refuses more;
// the normalizer cuts what still comes, so an old entry never breaks a replay.
const (
	MaxRunTitle = 200
	MaxSummary  = 280 // a receipt's summary (DESIGN 6.1)
	MaxQuestion = 1000
	MaxAction   = 280 // what an approval is for, in one line
	MaxOptions  = 10
	MaxOption   = 200
	MaxLinks    = 20 // a receipt's artifacts
	MaxTitle    = 200
	MaxURL      = 2048
	MaxDeadline = 48
	MaxTasks    = suggest.MaxTasks // a semper_suggest call
	MaxAsked    = 2000             // what the person asked for, at a check-in
	MaxDetails  = 6000             // a report's fuller account, or what exactly an approval is for
)

// DetailInApp is the ask's detail for an agent that also waits for the
// person in its own app (DECISIONS 202).
const DetailInApp = "in_app"

// DetailWhat is an approval's detail for what exactly the agent will do: the
// whole message, the full command, every change (DECISIONS 408).
const DetailWhat = "what"

// DetailUrgency is an ask's detail for how urgent the agent says it is.
const DetailUrgency = "urgency"

// Urgencies an ask can carry.
var Urgencies = []string{"low", "normal", "high"}

// Call is one entry: one tool call, as Semper's MCP server records it.
type Call struct {
	Kind  string `json:"kind"`
	ID    string `json:"id"`
	Agent string `json:"agent"`
	AtMS  int64  `json:"at_ms"`

	// Chat is the agent's chat the call is from, by the id Semper gave it at
	// its check-in (DECISIONS 334). ChatTitle and Job are on the check-in that
	// started the chat: Semper's server writes them, never the agent.
	Chat      string `json:"chat,omitempty"`
	ChatTitle string `json:"chat_title,omitempty"`
	Job       bool   `json:"job,omitempty"`

	// NoWords: the program that called reads nothing the person writes, such
	// as a script `semper bot run` started (DECISIONS 353). Semper's door
	// says so, never the program's own arguments.
	NoWords bool `json:"no_words,omitempty"`

	// Run is the run the call is from, by the id `semper bot run` gave it
	// (DECISIONS 384): only a program on this computer names one.
	Run string `json:"run,omitempty"`

	RunTitle string `json:"run_title,omitempty"` // checkin
	// Asked: what the person asked for in the agent's own app (DECISIONS 335).
	Asked string `json:"asked,omitempty"`

	Status  string `json:"status,omitempty"` // report
	Summary string `json:"summary,omitempty"`
	// Details: what it did, in more than a line (DECISIONS 335). On an
	// approval, what exactly it will do (DECISIONS 408).
	Details  string `json:"details,omitempty"`
	Deadline string `json:"deadline,omitempty"`
	Links    []Link `json:"links,omitempty"`

	Question string   `json:"question,omitempty"` // ask
	Options  []string `json:"options,omitempty"`
	Urgency  string   `json:"urgency,omitempty"`
	// Action is the one thing an approval is for (DECISIONS 408).
	Action string `json:"action,omitempty"` // approval
	// InApp: the agent also waits for the person in its own app, such as an
	// approval card in Claude Duet or ChatGPT (DECISIONS 202).
	InApp bool `json:"in_app,omitempty"`
	// ExpiresMS is when the agent goes on without an answer, and Closed that
	// it stopped waiting (DECISIONS 354): the same entry again, closed.
	ExpiresMS int64 `json:"expires_ms,omitempty"`
	Closed    bool  `json:"closed,omitempty"`

	Delivered []string `json:"delivered,omitempty"` // answers: entry ids handed over

	Tasks []Task `json:"tasks,omitempty"` // suggest

	Gone       int `json:"gone,omitempty"`        // gone: how many runs
	GoneFailed int `json:"gone_failed,omitempty"` // and how many of them failed
}

// Task is one task an agent suggests through semper_suggest.
type Task struct {
	Title string `json:"title"`
	Why   string `json:"why,omitempty"`
	For   string `json:"for,omitempty" jsonschema:"only when the task is for another of the person's agents: its name, as the person calls it"`
}

// Link is one thing a run made or changed, as the agent reports it.
type Link struct {
	URL   string `json:"url"`
	Title string `json:"title,omitempty"`
}

var (
	minTime = time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC)
	maxTime = time.Date(2100, 1, 1, 0, 0, 0, 0, time.UTC)
	keyRe   = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,47}$`)
	slugRe  = regexp.MustCompile(`^[a-z0-9-]{1,48}$`)
	chatRe  = regexp.MustCompile(`^[a-z0-9]{4,24}$`)
	runRe   = regexp.MustCompile(`^[a-z0-9]{8,40}$`)

	// manyLines are empty lines in a row, whatever kind of space they are made of.
	manyLines = regexp.MustCompile(`\n[\p{Zs}\t]*\n(?:[\p{Zs}\t]*\n)+`)
)

// ErrAgentKey says what an agent's Semper id must look like.
var ErrAgentKey = errors.New("agent must be your Semper id: lowercase letters, digits, - or _, up to 48 characters, starting with a letter or digit, like blog")

// AgentKey is the Semper id an agent gave, trimmed and in lower case, or
// ErrAgentKey. It is the agent's key in Semper: one name, one agent.
func AgentKey(s string) (string, error) {
	k := strings.ToLower(strings.TrimSpace(s))
	if !keyRe.MatchString(k) {
		return "", ErrAgentKey
	}
	return k, nil
}

// DeadlineID reports whether s can name a deadline (DESIGN 6.1: a duty id).
func DeadlineID(s string) bool { return slugRe.MatchString(s) && s != "null" }

// CleanURL is an http(s) address with a host and no user info, trimmed, or
// false: the only links Semper keeps from a report.
func CleanURL(raw string) (string, bool) {
	s := strings.TrimSpace(raw)
	if s == "" || len(s) > MaxURL {
		return "", false
	}
	u, err := url.Parse(s)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil || u.Hostname() == "" {
		return "", false
	}
	return s, true
}

// Text is one line of untrusted text as Semper keeps it: control characters
// and terminal escapes removed, trimmed, cut to max characters.
func Text(s string, max int) string {
	s = strings.TrimSpace(fact.Sanitize(s))
	if utf8.RuneCountInString(s) <= max {
		return s
	}
	r := []rune(s)
	return strings.TrimSpace(string(r[:max-1])) + "…"
}

// Block is untrusted text of more than one line as Semper keeps it: control
// characters and terminal escapes removed, at most one empty line in a row,
// trimmed, cut to max characters.
func Block(s string, max int) string {
	s = strings.TrimSpace(manyLines.ReplaceAllString(fact.Sanitize(strings.ReplaceAll(s, "\r\n", "\n")), "\n\n"))
	if utf8.RuneCountInString(s) <= max {
		return s
	}
	return strings.TrimSpace(string([]rune(s)[:max-1])) + "…"
}

// ChatID reports whether s can be a chat's id in Semper.
func ChatID(s string) bool { return chatRe.MatchString(s) }

// Entry normalizes one raw entry. seenAt is used when the entry has no time.
func Entry(raw json.RawMessage, seenAt time.Time) fact.Fact {
	f := fact.Fact{Kind: fact.KindUnknown, Role: fact.RoleOther, At: seenAt.UTC(), AtSource: fact.AtSeen}
	var c Call
	if json.Unmarshal(raw, &c) != nil {
		var head struct {
			ID string `json:"id"`
		}
		if json.Unmarshal(raw, &head) == nil {
			f.EntryID = head.ID
		}
		return f
	}
	f.EntryID = c.ID
	if at := time.UnixMilli(c.AtMS).UTC(); c.AtMS > 0 && !at.Before(minTime) && at.Before(maxTime) {
		f.At, f.AtSource = at, fact.AtEntry
	}
	if ChatID(c.Chat) {
		f.Chat = &fact.Chat{ID: c.Chat, Title: Text(c.ChatTitle, MaxRunTitle), Job: c.Job, Writable: !c.NoWords}
	}
	if runRe.MatchString(c.Run) {
		f.RunKey = c.Run
	}
	switch c.Kind {
	case KindCheckIn:
		f.Kind, f.Role = fact.BotMessage, fact.RoleBot
		f.Asked = Block(c.Asked, MaxAsked)
		f.Text = "Checked in."
		if title := Text(c.RunTitle, MaxRunTitle); title != "" {
			f.Text = "Checked in: " + title
		}
		if c.NoWords {
			f.Text = "Started." // a script: its chat has its name
		}
	case KindReport:
		report(&f, c)
	case KindAsk:
		ask(&f, c)
	case KindApproval:
		approval(&f, c)
	case KindAnswers:
		f.Kind, f.Role = fact.SystemNote, fact.RoleSystem
		for _, id := range c.Delivered {
			if id != "" {
				f.Delivered = append(f.Delivered, id)
			}
		}
		n := len(f.Delivered)
		word := "messages"
		if n == 1 {
			word = "message"
		}
		f.Text = fmt.Sprintf("Picked up %d %s from Semper.", n, word)
	case KindSuggest:
		suggested(&f, c)
	case KindGone:
		f.Kind, f.Role, f.Text = fact.SystemNote, fact.RoleSystem, goneWords(c.Gone, c.GoneFailed)
	}
	return f
}

// goneWords says how many runs are not here, and how they went.
func goneWords(n, failed int) string {
	n = max(n, 1)
	failed = min(max(failed, 0), n)
	ok, runs, went := n-failed, fmt.Sprintf("%d older runs are", n), ""
	switch {
	case n == 1 && failed == 1:
		runs, went = "1 older run is", "It failed."
	case n == 1:
		runs, went = "1 older run is", "It went well."
	case failed == 0:
		went = "They went well."
	case ok == 0:
		went = "They failed."
	default:
		went = fmt.Sprintf("%d went well, %d failed.", ok, failed)
	}
	return "This job ran more often while Semper was closed than Semper keeps. " + runs + " not here. " + went
}

// suggested keeps up to MaxTasks tasks as text: a title of at most 120
// characters, a why of at most 280 and who it is for when that is another
// agent; a task with no title is left out.
func suggested(f *fact.Fact, c Call) {
	f.Kind, f.Role = fact.SystemNote, fact.RoleSystem
	for _, t := range c.Tasks {
		title := suggest.Text(t.Title, suggest.MaxTitle)
		if title == "" {
			continue
		}
		other := suggest.Text(t.For, suggest.MaxFor)
		if suggest.Key(other) == suggest.Key(c.Agent) {
			other = "" // its own name: the task is its own
		}
		f.Suggestions = append(f.Suggestions, fact.Suggestion{Title: title, Why: suggest.Text(t.Why, suggest.MaxWhy), For: other})
		if len(f.Suggestions) == MaxTasks {
			break
		}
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

func report(f *fact.Fact, c Call) {
	f.Kind, f.Role = fact.BotMessage, fact.RoleBot
	summary := Text(c.Summary, MaxSummary)
	if summary == "" {
		summary = "Reported with no summary."
	}
	var arts []receipt.Artifact
	for _, l := range c.Links {
		u, ok := CleanURL(l.URL)
		if !ok || len(arts) == MaxLinks {
			continue
		}
		arts = append(arts, receipt.Artifact{Kind: "link", URL: u, Title: Text(l.Title, MaxTitle)})
	}
	var status receipt.Status
	switch c.Status {
	case StatusDone:
		status = receipt.StatusOK
	case StatusFailed:
		status = receipt.StatusFailed
	case StatusBlocked:
		status = receipt.StatusBlocked
	case StatusWorking:
		f.Text = summary
		for _, a := range arts {
			f.Links = append(f.Links, fact.Link{URL: a.URL, Title: a.Title})
		}
		account(f, c)
		return
	default:
		// A status Semper does not know: kept as the agent's words, never guessed.
		f.Text = summary
		account(f, c)
		return
	}
	plain := summary
	if p := fact.PlainLine(summary); p != "" && !c.NoWords {
		plain = p // the run's line; the message keeps the marks, and so does a script's output
	}
	rc := &receipt.Receipt{V: 1, Status: status, Summary: plain, Artifacts: arts}
	if d := strings.TrimSpace(c.Deadline); DeadlineID(d) {
		rc.Duty = &d
	}
	if status == receipt.StatusBlocked {
		needs := plain
		rc.Needs = &needs
		if c.InApp {
			f.NeedsDetails = []fact.Detail{{Key: DetailInApp, Value: "yes"}}
		}
	}
	f.Text, f.Receipt = summary, rc
	account(f, c)
}

// account adds a report's fuller account under its one line, which stays the
// run's summary (DECISIONS 335).
func account(f *fact.Fact, c Call) {
	if d := Block(c.Details, MaxDetails); d != "" && d != f.Text {
		f.Text += "\n\n" + d
	}
}

func ask(f *fact.Fact, c Call) {
	f.Kind, f.Role = fact.BotMessage, fact.RoleBot
	q := Text(c.Question, MaxQuestion)
	if q == "" {
		q = "Asks you something, and did not say what."
	}
	a := &fact.Ask{Kind: fact.AskChoice, Open: !c.Closed, Resolvable: !c.Closed, AllowCustom: true, Title: q, RequestID: c.ID}
	seen := map[string]bool{}
	for _, o := range c.Options {
		label := Text(o, MaxOption)
		if label == "" || seen[label] || len(a.Options) == MaxOptions {
			continue
		}
		seen[label] = true
		a.Options = append(a.Options, fact.Option{Label: label, Value: label})
	}
	waits(a, c)
	if c.InApp {
		a.Details = append(a.Details, fact.Detail{Key: DetailInApp, Value: "yes"})
	}
	f.Text, f.Ask = q, a
}

// Approval is what an approval is for, as the person reads it (DECISIONS
// 408): the one thing, on a single line so nothing hides beneath it, and what
// exactly. whole says that the entry names a thing and nothing was cut.
func (c Call) Approval() (action, what string, whole bool) {
	if c.Kind != KindApproval {
		return "", "", false
	}
	line, block := strings.Join(strings.Fields(fact.Sanitize(c.Action)), " "), Block(c.Details, math.MaxInt)
	action, what = Text(line, MaxAction), Block(block, MaxDetails)
	return action, what, action != "" && action == line && what == block
}

// approval is one thing the agent does only if the person says yes. One that
// is not here whole takes no yes: nobody approves what they were not shown.
func approval(f *fact.Fact, c Call) {
	f.Kind, f.Role = fact.BotMessage, fact.RoleApproval
	action, what, whole := c.Approval()
	a := &fact.Ask{Kind: fact.AskPermission, Title: action, Open: !c.Closed, Resolvable: !c.Closed && whole, RequestID: c.ID,
		Truncated: action != "" && !whole}
	if action == "" {
		a.Title = "Asks for your approval, and did not say what for."
	}
	if what != "" {
		a.Details = append(a.Details, fact.Detail{Key: DetailWhat, Value: what})
	}
	waits(a, c)
	f.Text, f.Ask = a.Title, a
}

// waits adds how long the agent waits, and how urgent it says it is.
func waits(a *fact.Ask, c Call) {
	if at := time.UnixMilli(c.ExpiresMS).UTC(); c.ExpiresMS > 0 && !at.Before(minTime) && at.Before(maxTime) {
		a.ExpiresAt = &at
	}
	if slices.Contains(Urgencies, c.Urgency) {
		a.Details = append(a.Details, fact.Detail{Key: DetailUrgency, Value: c.Urgency})
	}
}
