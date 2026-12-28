// Package normalize turns one raw Hermes Agent entry into one fact. It is
// pure and versioned: the reducer runs it during
// replay, with no network and no clock (ARCHITECTURE 5).
//
// The entries are what the Hermes adapter records (docs/HERMES_API.md 2):
//
//   - "message": one row of GET /api/sessions/{id}/messages, untouched under
//     "message", with its session's id, source and title, and "via":"semper" for
//     the session Semper talks in.
//   - "ask": one pending control of GET /v1/runs/{id} (an approval or a
//     clarify) of a run Semper started, untouched under "prompt", with the run,
//     when Semper first saw it, Hermes's default timeout and what became of it.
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
	"github.com/dalton-hq/semper/internal/receipt"
)

// Version changes whenever Entry's output changes. A newer version needs a
// replay (ARCHITECTURE 6.5). 5: links carry the words they were linked with
// and their line (DECISIONS 152). 6: the person's message in Semper's own
// session says Semper sent it, so its send finds its run (DECISIONS 184).
// 7: tool calls and tool rows carry their steps (DECISIONS 215). 8: a failed
// turn says it failed, a scheduled job says its name, and a job with nothing
// to say reads as words (DECISIONS 322). 9: an entry names its chat: its
// session, or the scheduled job whose sessions they are (DECISIONS 334).
// 10: a run Hermes's own shutdown cut off failed (DECISIONS 378).
const Version = 10

// Normalizer is this package as the engine sees it.
var Normalizer = fact.Normalizer{Version: Version, Entry: Entry}

// Entry times outside 2000 to 2100 are not trusted.
var (
	minTime = time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC)
	maxTime = time.Date(2100, 1, 1, 0, 0, 0, 0, time.UTC)
)

const (
	maxDetail = 2048 // longest detail value kept
	maxNote   = 280  // longest system note
	maxVia    = 40   // longest session source kept
	maxJob    = 120  // longest job name kept
	maxTitle  = 200  // longest session title kept
)

// Entry normalizes one raw entry. seenAt is when Semper first saw it, used when
// the entry has no time of its own.
func Entry(raw json.RawMessage, seenAt time.Time) fact.Fact {
	f := fact.Fact{Kind: fact.KindUnknown, Role: fact.RoleOther, At: seenAt.UTC(), AtSource: fact.AtSeen}
	m := obj(raw)
	if m == nil {
		return f
	}
	f.EntryID = str(m["id"])
	switch str(m["kind"]) {
	case "message":
		message(&f, m)
	case "ask":
		ask(&f, m)
	case "run_end":
		runEnd(&f, m)
	}
	return f
}

// runEnd is how a run Semper started ended when it did not complete
// (docs/HERMES_API.md 2.3): a note that ends the turn. Hermes gives the reason
// only on the run's live stream (run.failed), so a run whose end Semper read
// instead says it does not know why. The time is Hermes's, from the event,
// else when Semper learned of it.
func runEnd(f *fact.Fact, m map[string]json.RawMessage) {
	ev := obj(m["event"])
	f.Chat = ownChat(m)
	f.At, f.AtSource = seenAt(m, f.At)
	if secs, ok := number(ev["timestamp"]); ok {
		if at := time.UnixMilli(int64(secs * 1000)).UTC(); !at.Before(minTime) && at.Before(maxTime) {
			f.At, f.AtSource = at, fact.AtEntry
		}
	}
	why := firstLine(fact.Sanitize(str(ev["error"])))
	if why == "" {
		why = strings.ReplaceAll(fact.Sanitize(str(ev["turn_exit_reason"])), "_", " ")
	}
	if why != "" && !strings.HasSuffix(why, ".") {
		why += "."
	}
	var text string
	switch status := fact.Sanitize(str(m["status"])); {
	case status == "failed" && why != "":
		text = "Run failed: " + why
	case status == "failed" && str(m["followed"]) == "lost":
		text = "Run failed. Semper lost its live view of this run, so it does not know why."
	case status == "failed":
		text = "Run failed. Semper was not following it live, so it does not know why."
	case status == "cancelled" && why != "":
		text = "Run stopped in Hermes: " + why
	case status == "cancelled":
		text = "Run stopped in Hermes."
	case status == "interrupted" && why != "":
		text = "Run interrupted: " + why
	case status == "interrupted":
		text = "Run interrupted in Hermes."
	default:
		text = "Run ended in Hermes: " + status + "."
	}
	note(f, text)
	f.TurnEnded = true
	// "interrupted" is Hermes shutting down or restarting under the run. A
	// person's stop is "cancelled".
	if status := str(m["status"]); status == "failed" || status == "interrupted" {
		f.TurnFailed, f.FailedWhy = true, cut(strings.TrimSuffix(why, "."), maxNote)
	}
}

// What a scheduled job may answer besides words, as the prompt Hermes gives
// every job says: nothing to deliver, or a run to record as failed.
const (
	jobSilent = "[SILENT]"
	jobFailed = "[CRON_FAILURE]"
)

// jobName is the job a cron session belongs to. Hermes titles the session
// "<job> · Dec 24 07:33"; a title without a time is taken whole.
func jobName(session map[string]json.RawMessage) string {
	title := strings.TrimSpace(fact.Sanitize(str(session["title"])))
	if i := strings.LastIndex(title, " · "); i > 0 {
		if _, err := time.Parse("Jan 2 15:04", title[i+len(" · "):]); err == nil {
			title = title[:i]
		}
	}
	return cut(title, maxJob)
}

// chatOf is the chat a session is (DECISIONS 334). Hermes opens a session for
// every run of a scheduled job: the job is the chat, by its name. The person
// can only write in the session Semper opened: Hermes refuses the others.
func chatOf(session map[string]json.RawMessage, source string, own bool) *fact.Chat {
	if name := jobName(session); source == "cron" && name != "" {
		return &fact.Chat{ID: "job:" + strings.ToLower(name), Title: name, Job: true}
	}
	id := str(session["id"])
	if id == "" {
		return nil
	}
	if source == "cron" { // not named yet: a chat of its own until it is
		return &fact.Chat{ID: id, Job: true}
	}
	return &fact.Chat{ID: id, Title: cut(strings.TrimSpace(fact.Sanitize(str(session["title"]))), maxTitle), Writable: own}
}

// ownChat is the chat of an entry about a run Semper started: always in the
// session Semper opened.
func ownChat(m map[string]json.RawMessage) *fact.Chat {
	id := str(m["session_id"])
	if id == "" {
		return nil
	}
	return &fact.Chat{ID: id, Writable: true}
}

// jobReply reads a job's answer: its two tokens become words and marks.
func jobReply(f *fact.Fact) {
	text := strings.TrimSpace(f.Text)
	if text == jobSilent {
		f.Text = "Nothing new to report."
		return
	}
	if rest, ok := strings.CutPrefix(text, jobFailed); ok {
		f.Text = strings.TrimSpace(rest)
		if f.Text == "" {
			f.Text = "The job says it failed."
		}
		f.TurnFailed, f.FailedWhy = true, cut(strings.TrimSuffix(firstLine(f.Text), "."), maxNote)
	}
}

// seenAt is when Semper first saw an entry it made itself (seen_at_ms), or
// the fallback; always a "seen" time.
func seenAt(m map[string]json.RawMessage, fallback time.Time) (time.Time, string) {
	if ms, ok := integer(m["seen_at_ms"]); ok {
		if at := time.UnixMilli(ms).UTC(); !at.Before(minTime) && at.Before(maxTime) {
			return at, fact.AtSeen
		}
	}
	return fallback, fact.AtSeen
}

// message is one transcript row (docs/HERMES_API.md 2.1).
func message(f *fact.Fact, m map[string]json.RawMessage) {
	if n, ok := integer(m["seq"]); ok {
		f.Seq = &n
	}
	msg := obj(m["message"])
	if msg == nil {
		return
	}
	if secs, ok := number(msg["timestamp"]); ok {
		at := time.UnixMilli(int64(secs * 1000)).UTC()
		if !at.Before(minTime) && at.Before(maxTime) {
			f.At, f.AtSource = at, fact.AtEntry
		}
	}
	session := obj(m["session"])
	source := str(session["source"])
	display := str(msg["display_kind"])
	text := contentText(msg["content"])
	// Only Semper starts turns in its own session, so every user row there is
	// a prompt Semper sent, whatever its display kind: Hermes stores the prompt
	// of a run started through its API as internal_notification (seen live).
	own := str(m["via"]) != ""
	if !own {
		f.Via = cut(strings.TrimSpace(fact.Sanitize(source)), maxVia)
	}
	if source == "cron" {
		f.Routine = jobName(session)
	}
	f.Chat = chatOf(session, source, own)

	switch role := str(msg["role"]); {
	case display == "hidden":
		note(f, "Hermes hid this row.")
	case role == "user" && (display == "" || display == "steer" || own):
		f.Kind, f.Role, f.Text = fact.UserMessage, fact.RoleUser, text
		f.Trigger = fact.TriggerUser
		f.FromSemper = own
		if source == "cron" {
			f.Trigger = fact.TriggerSchedule // a scheduled job, not a person
		}
	case role == "assistant" && display == "" && strings.TrimSpace(text) != "":
		f.Kind, f.Role = fact.BotMessage, fact.RoleBot
		r := receipt.Parse(text)
		f.Text, f.Receipt, f.ReceiptError = r.Text, r.Receipt, r.ParseError
		if source == "cron" {
			jobReply(f)
		}
		f.Links = fact.Links(f.Text)
		// Seen live: the last row of a turn says "stop"; rows mid turn say "tool_calls".
		f.TurnEnded = str(msg["finish_reason"]) == "stop"
		f.ToolSteps = toolCalls(msg["tool_calls"])
	case role == "assistant" && display == "":
		if names := toolNames(msg["tool_calls"]); len(names) > 0 {
			note(f, "Used "+strings.Join(names, ", "))
			f.ToolSteps = toolCalls(msg["tool_calls"])
		} else {
			note(f, "Hermes wrote an empty reply.")
		}
	case role == "tool":
		name := fact.Sanitize(str(msg["tool_name"]))
		words, failed := toolNote(name, text)
		note(f, words)
		if name == "" {
			name = "A tool"
		}
		f.ToolSteps = []fact.ToolStep{{Tool: name, CallID: str(msg["tool_call_id"]), Result: true, Failed: failed}}
	case role == "system":
		note(f, "System prompt: "+firstLine(text))
	case role == "user" || role == "assistant":
		// failed_turn, content_refused, internal_notification, process_complete...
		note(f, firstLine(text))
		f.TurnFailed = role == "assistant" && display == "failed_turn"
		f.TurnEnded = f.TurnFailed
	}
}

func note(f *fact.Fact, text string) {
	f.Kind, f.Role = fact.SystemNote, fact.RoleSystem
	f.Text = cut(fact.Sanitize(text), maxNote)
}

// contentText reads a message's content: a string, or OpenAI-style parts
// where images become "[image]".
func contentText(v json.RawMessage) string {
	if s := str(v); s != "" {
		return fact.Sanitize(s)
	}
	var parts []string
	for _, p := range list(v) {
		pm := obj(p)
		switch str(pm["type"]) {
		case "text", "input_text", "output_text":
			if t := str(pm["text"]); t != "" {
				parts = append(parts, t)
			}
		case "image_url", "input_image", "image":
			parts = append(parts, "[image]")
		}
	}
	return fact.Sanitize(strings.Join(parts, "\n"))
}

func toolNames(v json.RawMessage) []string {
	var out []string
	seen := map[string]bool{}
	for _, c := range list(v) {
		name := fact.Sanitize(str(obj(obj(c)["function"])["name"]))
		if name != "" && !seen[name] {
			seen[name] = true
			out = append(out, name)
		}
	}
	return out
}

// toolCalls are an assistant row's tool calls as steps: each call's tool,
// what its arguments touched, and its id (the OpenAI shape, arguments as a
// JSON string; docs/HERMES_API.md 4.4).
func toolCalls(v json.RawMessage) []fact.ToolStep {
	var out []fact.ToolStep
	for _, c := range list(v) {
		cm := obj(c)
		fn := obj(cm["function"])
		name := fact.Sanitize(str(fn["name"]))
		if name == "" {
			continue
		}
		out = append(out, fact.ToolStep{Tool: name, Target: fact.StepTarget(fn["arguments"]), CallID: str(cm["id"])})
	}
	return out
}

// toolNote says how a tool call ended, never its output: a blocked approval in
// Hermes's own words, a clarify answer, a failure with its exit code. failed
// says the call did not do what it was asked: blocked, an exit code, an error.
func toolNote(name, content string) (text string, failed bool) {
	if name == "" {
		name = "A tool"
	}
	r := obj(json.RawMessage(content))
	errText := str(r["error"])
	switch {
	case str(r["status"]) == "blocked" || strings.HasPrefix(errText, "BLOCKED:"):
		if s := str(r["user_summary"]); s != "" {
			return "Blocked: " + s, true
		}
		return "Blocked: " + firstSentence(strings.TrimSpace(strings.TrimPrefix(errText, "BLOCKED:"))), true
	case name == "clarify" && r["responses"] != nil:
		var parts []string
		for _, x := range list(r["responses"]) {
			xm := obj(x)
			q, a := str(xm["question"]), str(xm["user_response"])
			switch str(xm["status"]) {
			case "answered":
				parts = append(parts, "Answered: "+q+" "+a)
			case "skipped":
				parts = append(parts, "Skipped: "+q)
			default:
				parts = append(parts, "No answer: "+q)
			}
		}
		return strings.Join(parts, "; "), false
	case str(r["approval"]) != "":
		return name + " ran after an approval", false
	}
	if code, ok := integer(r["exit_code"]); ok && code != 0 {
		return fmt.Sprintf("%s failed (exit code %d)", name, code), true
	}
	if errText != "" {
		return name + " failed: " + firstSentence(errText), true
	}
	return name + " finished", false
}

// Defaults Hermes applies when nobody answers: approvals.timeout (300 s) and
// clarify.timeout (90 s). The API does not send them (docs/HERMES_API.md 4.4).
const (
	DefaultApprovalTimeout = 300 * time.Second
	DefaultClarifyTimeout  = 90 * time.Second
)

// ask is one pending control of a run Semper started (docs/HERMES_API.md 4).
func ask(f *fact.Fact, m map[string]json.RawMessage) {
	f.Kind, f.Role = fact.BotMessage, fact.RoleApproval
	f.Chat = ownChat(m)
	if ms, ok := integer(m["seen_at_ms"]); ok {
		at := time.UnixMilli(ms).UTC()
		if !at.Before(minTime) && at.Before(maxTime) {
			f.At = at // still "seen": the time Semper first saw the prompt
		}
	}
	p := obj(m["prompt"])
	state := str(m["state"])
	a := &fact.Ask{Open: state == "pending", RunID: str(m["run_id"]), RequestID: str(p["prompt_id"])}
	if !a.Open {
		a.Status = state
	}
	if g, ok := integer(p["execution_generation"]); ok {
		a.Generation = &g
	}
	identified := validID(a.RunID) && validID(a.RequestID) && a.Generation != nil
	timeout, hasTimeout := integer(m["timeout_s"])

	switch str(p["kind"]) {
	case "clarify":
		a.Kind = fact.AskChoice
		a.Title = fact.Sanitize(str(p["question"]))
		a.AllowCustom = identified
		a.MultiSelect = boolean(p["multi_select"])
		for _, c := range list(p["choices"]) {
			if s := fact.Sanitize(str(c)); s != "" {
				a.Options = append(a.Options, fact.Option{Label: s, Value: str(c)})
				add(a, "option", s)
			}
		}
		if state == "answered" {
			a.Answer = fact.Sanitize(str(m["answer"]))
			add(a, "answer", a.Answer)
		}
		if a.Title == "" {
			a.Title = "Asks you a question."
		}
		expires(a, f, hasTimeout, timeout, DefaultClarifyTimeout,
			"Hermes goes on without an answer after %s (its default clarify.timeout).",
			"Hermes goes on without an answer after %s (clarify.timeout, as you told Semper).")
	default: // "approval", and anything that waits like one
		a.Kind = fact.AskPermission
		a.Resolvable = identified
		command := fact.Sanitize(str(p["command"]))
		a.Title = "Run: " + command
		if command == "" {
			a.Title = "Needs your approval."
		}
		add(a, "command", command)
		add(a, "why", str(p["description"]))
		switch state {
		case "approved":
			a.Answer = "Approved once"
		case "denied":
			a.Answer = "Denied"
		}
		expires(a, f, hasTimeout, timeout, DefaultApprovalTimeout,
			"Hermes denies it if nobody answers within %s (its default approvals.timeout).",
			"Hermes denies it if nobody answers within %s (approvals.timeout, as you told Semper).")
	}
	f.Ask = a
	f.Text = a.Title
}

// expires sets when Hermes gives up on a prompt: when Semper first saw it plus
// the timeout the adapter recorded (Hermes's default, or what the person told
// Semper). It is an estimate (the API does not say), so a detail says where the
// timeout comes from.
func expires(a *fact.Ask, f *fact.Fact, has bool, secs int64, def time.Duration, defWords, setWords string) {
	d, words := def, defWords
	if has && secs > 0 {
		d = time.Duration(secs) * time.Second
	}
	if d != def {
		words = setWords
	}
	at := f.At.Add(d)
	a.ExpiresAt = &at
	add(a, "expires", fmt.Sprintf(words, minutes(d)))
}

func minutes(d time.Duration) string {
	if d%time.Minute == 0 {
		return fmt.Sprintf("%d min", int(d/time.Minute))
	}
	return fmt.Sprintf("%d s", int(d/time.Second))
}

func validID(s string) bool { return s != "" && len(s) <= 256 }

// add appends a sanitized detail, cut at maxDetail. Empty values are skipped.
func add(a *fact.Ask, key, value string) {
	value = fact.Sanitize(value)
	if value == "" {
		return
	}
	if utf8.RuneCountInString(value) > maxDetail {
		value = string([]rune(value)[:maxDetail])
		a.Truncated = true
	}
	a.Details = append(a.Details, fact.Detail{Key: key, Value: value})
}

func firstLine(s string) string {
	line, _, _ := strings.Cut(strings.TrimSpace(s), "\n")
	return line
}

func firstSentence(s string) string {
	s = firstLine(s)
	if i := strings.Index(s, ". "); i >= 0 {
		return s[:i+1]
	}
	return s
}

func cut(s string, n int) string {
	if utf8.RuneCountInString(s) > n {
		return string([]rune(s)[:n])
	}
	return s
}

// JSON helpers: each returns the zero value for a missing or wrong-typed field.

func obj(v json.RawMessage) map[string]json.RawMessage {
	var m map[string]json.RawMessage
	if json.Unmarshal(v, &m) != nil {
		return nil
	}
	return m
}

func list(v json.RawMessage) []json.RawMessage {
	var l []json.RawMessage
	if json.Unmarshal(v, &l) != nil {
		return nil
	}
	return l
}

func str(v json.RawMessage) string {
	var s string
	if json.Unmarshal(v, &s) != nil {
		return ""
	}
	return s
}

func boolean(v json.RawMessage) bool {
	var b bool
	return json.Unmarshal(v, &b) == nil && b
}

func number(v json.RawMessage) (float64, bool) {
	var n float64
	if json.Unmarshal(v, &n) != nil {
		return 0, false
	}
	return n, true
}

func integer(v json.RawMessage) (int64, bool) {
	var n json.Number
	if json.Unmarshal(v, &n) != nil {
		return 0, false
	}
	if i, err := n.Int64(); err == nil {
		return i, true
	}
	if fl, err := n.Float64(); err == nil {
		return int64(fl), true
	}
	return 0, false
}
