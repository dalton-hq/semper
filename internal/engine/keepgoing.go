package engine

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/dalton-hq/semper/internal/fact"
	"github.com/dalton-hq/semper/internal/provider"
	"github.com/dalton-hq/semper/internal/suggest"
)

// Keep going (DECISIONS 288 to 293): for an agent the
// person switched on, Semper starts the next task by itself when a run ends,
// nudges a run that stopped moving, and tells the agent to go on past a
// question nobody answered. The reducer decides every step from the
// projections and the input's time (a clock input's due time for a timer), so
// a replay decides the same. It never sends: a step that is due waits as
// "ready" until the daemon records its send, which is an input like any
// other. It never answers, skips or approves an ask.

// CommandKeepGoing is the person's switch, the cap, or Stop all's "every
// agent off".
const CommandKeepGoing = "keep_going"

// ClockKeepGoing is the timer that wakes one agent's Keep going: a step that
// is due, a run with no progress, an ask that waited, the person's next day.
const ClockKeepGoing = "keep_going"

// Keep going's defaults (DECISIONS 289).
const (
	KeepGoingCap        = 10               // starts a day until the person sets another
	KeepGoingMaxCap     = 50               // the most the person can set
	KeepGoingSpacing    = 2 * time.Minute  // at least this between two starts
	KeepGoingStuck      = 30 * time.Minute // no progress this long: one nudge; as long again: stuck
	KeepGoingUnanswered = 2 * time.Hour    // an ask waits this long: Semper acts on it once
	KeepGoingNoAnswer   = 30 * time.Minute // a start that reached no run this long: rest
	KeepGoingMaxErrors  = 3                // starts in a row that end in an error turn it off
)

// What a step sends, and why (KeepGoingStep.Kind; sends.keep_going).
const (
	StepStart      = "start"      // the first open suggestion, as Start sends it
	StepSuggest    = "suggest"    // Suggest tasks, Semper's fixed words
	StepRetry      = "retry"      // one try after a run that ended in an error
	StepNudge      = "nudge"      // a run with no progress, once
	StepUnanswered = "unanswered" // a question that waited, once
	// StepNote marks a line Semper wrote in the thread about Keep going
	// itself: it rests, or it turned off. Never sent.
	StepNote = "note"
)

// Step states.
const (
	StepPlanned = "planned" // waits until its due time
	StepReady   = "ready"   // due: the daemon sends it
	StepSent    = "sent"    // queued as a send
	StepDone    = "done"    // the run it started ended
	StepFailed  = "failed"  // not queued, or refused
	StepDropped = "dropped" // the agent got busy, or it was turned off, before it went
)

// Why Keep going is off, when the person's own switch did not turn it off.
const (
	KeepGoingOffStop    = "stop"     // the person's Stop on this agent
	KeepGoingOffStopAll = "stop_all" // Stop all
	KeepGoingOffErrors  = "errors"   // KeepGoingMaxErrors starts in a row ended in an error
	KeepGoingOffCannot  = "cannot"   // Semper could not send to it
)

// Why an agent that keeps going rests.
const (
	RestCap      = "cap"       // the day's cap is reached
	RestNoTasks  = "no_tasks"  // Suggest tasks brought none
	RestOwnWords = "own_words" // it answered Suggest tasks in its own words
	RestNoAnswer = "no_answer" // its next task reached no run
)

// The words Keep going sends (DECISIONS 290). A start and Suggest tasks are
// the person's own words (internal/suggest).
const (
	NudgeText      = "No progress in 30 minutes. If something blocks you, ask the person; otherwise carry on."
	UnansweredText = "No answer yet. Leave this question open and go on with your next task; you get the answer when the person replies."
	retryLead      = "Your last run ended with an error: "
	retryTail      = " Try again, or pick your next task."
)

// RetryText is what Keep going sends once after a run that ended in an error.
func RetryText(why string) string {
	why = strings.TrimRight(suggest.Text(why, suggest.MaxWhy), ". ")
	if why == "" {
		why = "it did not say why"
	}
	return retryLead + why + "." + retryTail
}

// ErrKeepGoingStale refuses a Keep going send whose step is no longer ready:
// the person turned it off, or the agent got busy, since it was read.
var ErrKeepGoingStale = errors.New("keep going: the step is no longer ready")

// KeepGoingCommand is the person's switch for one agent, or Stop all.
type KeepGoingCommand struct {
	On       bool   `json:"on"`
	Cap      int    `json:"cap,omitempty"`       // 1 to 50; 0 keeps the cap it has
	TimeZone string `json:"time_zone,omitempty"` // IANA; empty keeps the one it has
	AllOff   bool   `json:"all_off,omitempty"`   // Stop all: every agent off
}

// KeepGoingInput is a step the daemon could not queue, and why.
type KeepGoingInput struct {
	StepID string `json:"step_id"`
	Why    string `json:"why"`
}

// KeepGoingStep is one step Keep going decided.
type KeepGoingStep struct {
	ID           string     `json:"id"`
	Kind         string     `json:"kind"`
	State        string     `json:"state"`
	At           time.Time  `json:"at"` // when it was decided
	DueAt        time.Time  `json:"due_at"`
	Text         string     `json:"text"`
	SuggestionID string     `json:"suggestion_id,omitempty"`
	Title        string     `json:"title,omitempty"`        // start: the suggestion's title
	ForRun       string     `json:"for_run,omitempty"`      // retry: the failed run; nudge: the run
	InterruptID  string     `json:"interrupt_id,omitempty"` // unanswered: the question
	Error        string     `json:"error,omitempty"`        // retry: the error it names
	Nonce        string     `json:"nonce,omitempty"`
	SentAt       *time.Time `json:"sent_at,omitempty"`
	RunID        string     `json:"run_id,omitempty"`  // where its message landed
	Outcome      string     `json:"outcome,omitempty"` // done: ok, error or no_run
	Why          string     `json:"why,omitempty"`     // failed: why
	EndedAt      *time.Time `json:"ended_at,omitempty"`
}

// open reports whether the step has not gone yet.
func (s *KeepGoingStep) open() bool {
	return s != nil && (s.State == StepPlanned || s.State == StepReady)
}

// over reports whether a new step may follow it.
func (s *KeepGoingStep) over() bool {
	return s == nil || s.State == StepDone || s.State == StepFailed || s.State == StepDropped
}

// KeepGoingEnd is how the agent's newest run ended, as Keep going saw it.
type KeepGoingEnd struct {
	RunID string    `json:"run_id"`
	State string    `json:"state"`
	At    time.Time `json:"at"`
	Error string    `json:"error,omitempty"`
}

// KeepGoingRow is one agent's Keep going.
type KeepGoingRow struct {
	Provider  provider.ID `json:"provider"`
	BotID     string      `json:"bot_id"`
	On        bool        `json:"on"`
	Cap       int         `json:"cap"`
	TimeZone  string      `json:"time_zone"`
	ChangedAt time.Time   `json:"changed_at"`
	Off       string      `json:"off,omitempty"`
	OffDetail string      `json:"off_detail,omitempty"`
	// Day is the person's day (YYYY-MM-DD in TimeZone) Starts counts.
	Day         string     `json:"day,omitempty"`
	Starts      int        `json:"starts"`
	LastStartAt *time.Time `json:"last_start_at,omitempty"`
	Errors      int        `json:"errors"`
	Rest        string     `json:"rest,omitempty"`
	RestAt      *time.Time `json:"rest_at,omitempty"`
	RestUntil   *time.Time `json:"rest_until,omitempty"`
	// Step is the newest step that starts work (start, suggest, retry);
	// Poke the newest nudge or unanswered.
	Step *KeepGoingStep `json:"step,omitempty"`
	Poke *KeepGoingStep `json:"poke,omitempty"`
	// Ended is how the agent's newest run ended; Retried names the failed
	// run a retry was decided for, so each error gets one try.
	Ended   *KeepGoingEnd `json:"ended,omitempty"`
	Retried string        `json:"retried,omitempty"`
	// ProgressAt is the agent's newest own entry; WorkingSince when Keep
	// going first saw it at work, with no progress since.
	ProgressAt   *time.Time `json:"progress_at,omitempty"`
	WorkingSince *time.Time `json:"working_since,omitempty"`
	NudgedRun    string     `json:"nudged_run,omitempty"`
	StuckRun     string     `json:"stuck_run,omitempty"`
	StuckSince   *time.Time `json:"stuck_since,omitempty"`
	// WakeAt is when the timers reactor wakes it next; nil: nothing is due.
	WakeAt    *time.Time `json:"wake_at,omitempty"`
	UpdatedAt time.Time  `json:"updated_at"`
}

// Ready lists what the daemon should send now: a ready step, then a ready poke.
func (k KeepGoingRow) Ready() []KeepGoingStep {
	if !k.On {
		return nil
	}
	var out []KeepGoingStep
	for _, s := range []*KeepGoingStep{k.Step, k.Poke} {
		if s != nil && s.State == StepReady {
			out = append(out, *s)
		}
	}
	return out
}

// StartsOn is how many starts count on the person's day at now: none once
// a new day began, before anything rolled the count.
func (k KeepGoingRow) StartsOn(now time.Time) int {
	if k.Day != localDay(now, k.TimeZone) {
		return 0
	}
	return k.Starts
}

func (k KeepGoingRow) clone() KeepGoingRow {
	out := k
	for _, p := range []**KeepGoingStep{&out.Step, &out.Poke} {
		if *p != nil {
			s := **p
			*p = &s
		}
	}
	if k.Ended != nil {
		e := *k.Ended
		out.Ended = &e
	}
	return out
}

// EvKeepGoingUpdated carries one agent's Keep going after a change.
const EvKeepGoingUpdated = "keep_going.updated"

// KeepGoingStepID is a step's id: its agent, its kind and the input that
// decided it, so a replay makes the same one.
func KeepGoingStepID(p provider.ID, botID, kind string, seq int64) string {
	return ID("kg", string(p), botID, kind, strconv.FormatInt(seq, 10))
}

// ---- the reducer ----

// keepGoingCommand handles the switch, the cap, and Stop all.
func (r *reducer) keepGoingCommand(c *CommandInput) {
	kc := c.KeepGoing
	if kc == nil {
		return
	}
	at := r.in.At
	if kc.AllOff {
		for _, row := range r.m.KeepGoingAll() {
			if row.On {
				r.keepGoingOff(row, KeepGoingOffStopAll, "", at)
			}
		}
		return
	}
	p, bot := r.in.Provider, r.in.BotID
	if bot == "" {
		return
	}
	cur, ok := r.m.KeepGoing(p, bot)
	next := cur.clone()
	if !ok {
		next = KeepGoingRow{Provider: p, BotID: bot, Cap: KeepGoingCap, TimeZone: "UTC", ChangedAt: at}
	}
	if kc.Cap >= 1 && kc.Cap <= KeepGoingMaxCap {
		next.Cap = kc.Cap
	}
	if kc.TimeZone != "" {
		if _, err := time.LoadLocation(kc.TimeZone); err == nil && kc.TimeZone != "Local" {
			next.TimeZone = kc.TimeZone
		}
	}
	switch {
	case kc.On && !cur.On:
		// A fresh start: an old failure is not retried, and nothing rests.
		next.On, next.Off, next.OffDetail, next.ChangedAt = true, "", "", at
		next.Errors, next.Rest, next.RestAt, next.RestUntil = 0, "", nil, nil
		next.Ended, next.Retried, next.NudgedRun, next.StuckRun, next.StuckSince, next.WorkingSince = nil, "", "", "", nil, nil
	case !kc.On && cur.On:
		next.On, next.Off, next.OffDetail, next.ChangedAt = false, "", "", at
		dropOpen(&next, at)
		next.StuckRun, next.StuckSince, next.WakeAt, next.WorkingSince = "", nil, nil, nil
	}
	if next.Rest == RestCap && next.Starts < next.Cap {
		next.Rest, next.RestAt, next.RestUntil = "", nil, nil
	}
	r.emitKeepGoing(cur, next, ok, "switch")
	r.touch(bot)
}

// keepGoingStopped turns Keep going off when the person stops the agent.
func (r *reducer) keepGoingStopped(c *CommandInput) {
	row, ok := r.m.KeepGoing(r.in.Provider, r.in.BotID)
	if !ok || !row.On {
		return
	}
	why := KeepGoingOffStop
	if c.TogetherID != "" {
		why = KeepGoingOffStopAll
	}
	r.keepGoingOff(row, why, "", r.in.At)
}

// keepGoingOff turns one agent's Keep going off, by a Stop or by Semper.
func (r *reducer) keepGoingOff(row KeepGoingRow, why, detail string, at time.Time) {
	next := row.clone()
	next.On, next.Off, next.OffDetail, next.ChangedAt = false, why, detail, at
	dropOpen(&next, at)
	next.StuckRun, next.StuckSince, next.WakeAt, next.WorkingSince = "", nil, nil, nil
	r.emitKeepGoing(row, next, true, "off")
	r.touchBot(row.Provider, row.BotID)
}

// dropOpen drops the steps that have not gone yet.
func dropOpen(k *KeepGoingRow, at time.Time) {
	for _, s := range []*KeepGoingStep{k.Step, k.Poke} {
		if s.open() {
			s.State, s.EndedAt = StepDropped, &at
		}
	}
}

// keepGoingSent marks the step a send carries as sent. A start counts
// toward the day's cap whatever becomes of it.
func (r *reducer) keepGoingSent(c *CommandInput) {
	if c.KeepGoingStep == "" {
		return
	}
	cur, ok := r.m.KeepGoing(r.in.Provider, r.in.BotID)
	if !ok {
		return
	}
	next := cur.clone()
	at := r.in.At
	switch {
	case next.Step != nil && next.Step.ID == c.KeepGoingStep && next.Step.State == StepReady:
		r.rollDay(&next, at)
		next.Step.State, next.Step.Nonce, next.Step.SentAt = StepSent, c.Nonce, &at
		next.Starts++
		next.LastStartAt = &at
	case next.Poke != nil && next.Poke.ID == c.KeepGoingStep && next.Poke.State == StepReady:
		next.Poke.State, next.Poke.Nonce, next.Poke.SentAt = StepSent, c.Nonce, &at
	default:
		return
	}
	r.emitKeepGoing(cur, next, true, "sent")
}

// keepGoingInput records a step the daemon could not queue. A start that
// cannot go turns Keep going off with why: it would fail the same way again.
func (r *reducer) keepGoingInput() {
	in := r.in.KeepGoing
	cur, ok := r.m.KeepGoing(r.in.Provider, r.in.BotID)
	if !ok || in == nil {
		return
	}
	next := cur.clone()
	at := r.in.At
	why := strings.TrimSpace(in.Why)
	if why == "" {
		why = "Semper could not send it."
	}
	switch {
	case next.Step != nil && next.Step.ID == in.StepID && next.Step.open():
		next.Step.State, next.Step.Why, next.Step.EndedAt = StepFailed, why, &at
		if next.On {
			r.emitKeepGoing(cur, next, true, "failed")
			r.keepGoingOff(next, KeepGoingOffCannot, why, at)
			r.keepGoingNote(next, "Keep going is off: "+why, at)
			return
		}
	case next.Poke != nil && next.Poke.ID == in.StepID && next.Poke.open():
		next.Poke.State, next.Poke.Why, next.Poke.EndedAt = StepFailed, why, &at
	default:
		return
	}
	r.emitKeepGoing(cur, next, true, "failed")
}

// keepGoingProgress notes an entry of the agent's own: progress, for the
// stuck check. A person's message is not the agent's progress.
func (r *reducer) keepGoingProgress(f fact.Fact) {
	if f.Kind == fact.UserMessage || f.At.IsZero() {
		return
	}
	k := botKey(r.in.Provider, r.in.BotID)
	if r.progress == nil {
		r.progress = map[string]time.Time{}
	}
	if f.At.After(r.progress[k]) {
		r.progress[k] = f.At
	}
}

// keepGoingPass decides, for each agent this input touched that keeps
// going, what Keep going does next. It runs once per input, after
// everything else the input did.
func (r *reducer) keepGoingPass() {
	now := r.in.At
	if r.in.Kind == InputClock && r.in.Clock != nil {
		now = r.in.Clock.Due // a timer acts at its due time, however late it ran
	}
	type agent struct {
		p   provider.ID
		bot string
	}
	seen := map[agent]bool{}
	var list []agent
	add := func(p provider.ID, bot string) {
		a := agent{p, bot}
		if bot == "" || seen[a] {
			return
		}
		seen[a] = true
		list = append(list, a)
	}
	for id := range r.touched {
		add(r.in.Provider, id)
	}
	for p, ids := range r.elsewhere {
		for id := range ids {
			add(p, id)
		}
	}
	add(r.in.Provider, r.in.BotID)
	if r.in.Clock != nil {
		add(r.in.Provider, r.in.Clock.BotID)
	}
	sort.Slice(list, func(i, j int) bool {
		if list[i].p != list[j].p {
			return list[i].p < list[j].p
		}
		return list[i].bot < list[j].bot
	})
	for _, a := range list {
		row, ok := r.m.KeepGoing(a.p, a.bot)
		if !ok {
			continue
		}
		r.keepGoingEval(row, now)
	}
}

// keepGoingEval is one agent's decision at now.
func (r *reducer) keepGoingEval(row KeepGoingRow, now time.Time) {
	p, botID := row.Provider, row.BotID
	next := row.clone()
	if t, ok := r.progress[botKey(p, botID)]; ok && (next.ProgressAt == nil || t.After(*next.ProgressAt)) {
		next.ProgressAt = &t
	}
	r.noteEnded(&next)
	if !next.On {
		if next.WakeAt != nil {
			next.WakeAt = nil
		}
		r.emitKeepGoing(row, next, true, "")
		return
	}
	r.rollDay(&next, now)

	bot, _ := r.m.Bot(p, botID)
	open, hasOpen := r.m.OpenRun(p, botID)
	held := len(r.m.HeldMessages(p, botID)) > 0
	working := bot.Running || slices.ContainsFunc(r.m.OpenRuns(p, botID), func(run RunRow) bool { return run.State == RunRunning })
	quiet := !hasOpen && !bot.Running && !held && !r.approvalWaits(p, botID) && !r.sendOnItsWay(p, botID, next, now)

	// The step that starts work.
	if s := next.Step; s.open() && !quiet {
		s.State, s.EndedAt = StepDropped, &now // busy again: decide afresh once it is quiet
	} else if s.open() && s.SuggestionID != "" && !r.suggestionOpen(s.SuggestionID) {
		s.State, s.EndedAt = StepDropped, &now // started or dismissed by the person meanwhile
	} else if s != nil && s.State == StepPlanned && !now.Before(s.DueAt) {
		s.State = StepReady
	} else if s != nil && s.State == StepSent {
		r.followStep(&next, quiet, now)
	}
	if !next.On {
		r.emitKeepGoing(row, next, true, "")
		r.keepGoingNote(next, fmt.Sprintf("Keep going paused: %d starts in a row ended in an error. Turn it on again once it is fixed.", KeepGoingMaxErrors), now)
		r.touchBot(p, botID)
		return
	}
	if quiet && next.Step.over() {
		r.planStep(&next, bot, now)
	}
	r.pokes(&next, bot, open, hasOpen, working, held, now)
	next.WakeAt = r.wakeAt(next, open, hasOpen, working, now)
	r.emitKeepGoing(row, next, true, "")
}

// noteEnded keeps how the agent's newest run ended, from this input's run.closed events.
func (r *reducer) noteEnded(k *KeepGoingRow) {
	for i := len(r.out) - 1; i >= 0; i-- {
		e := r.out[i]
		if e.Type != EvRunClosed || e.Run == nil || e.Run.Provider != k.Provider || e.Run.BotID != k.BotID {
			continue
		}
		at := e.At
		if e.Run.ClosedAt != nil {
			at = *e.Run.ClosedAt
		}
		if k.Ended != nil && k.Ended.RunID == e.Run.ID && k.Ended.State == e.Run.State {
			return
		}
		k.Ended = &KeepGoingEnd{RunID: e.Run.ID, State: e.Run.State, At: at}
		if e.Run.State == RunFailed {
			k.Ended.Error = r.whyFailed(*e.Run)
		}
		return
	}
}

// whyFailed is why a run failed: its report's words, or the reason the
// provider gave, which the agent's failing item keeps. Without a report the
// run's summary is only the first thing the agent said, which is no reason.
func (r *reducer) whyFailed(run RunRow) string {
	if run.Source == "receipt" {
		return run.Summary
	}
	if in, ok := r.failingItem(run.BotID); ok && in.RunID == run.ID {
		return in.Details[0].Value
	}
	return ""
}

// followStep follows a sent step to its end: refused, waiting for pickup,
// working, or its run over.
func (r *reducer) followStep(k *KeepGoingRow, quiet bool, now time.Time) {
	s := k.Step
	send, ok := r.m.Send(s.Nonce)
	if !ok {
		return
	}
	switch {
	case send.State == SendRejected:
		why := strings.TrimSpace(send.Error)
		if why == "" {
			why = "The message was not sent."
		}
		s.State, s.Why, s.EndedAt = StepFailed, why, &now
		r.countError(k, now)
		return
	case send.State == SendHeld:
		return // waits in Semper until the agent picks it up
	case send.RunID == "":
		if quiet && s.SentAt != nil && !now.Before(s.SentAt.Add(KeepGoingNoAnswer)) {
			s.State, s.Outcome, s.EndedAt = StepDone, "no_run", &now
			r.rest(k, RestNoAnswer, now)
		}
		return
	}
	s.RunID = send.RunID
	run, ok := r.m.Run(send.RunID)
	if !ok || run.Open() {
		return // at work on it
	}
	s.State, s.EndedAt = StepDone, &now
	if run.State == RunFailed {
		s.Outcome = "error"
		r.countError(k, now)
		return
	}
	s.Outcome, k.Errors = "ok", 0
	if s.Kind == StepSuggest && !r.hasOpenSuggestion(k.Provider, k.BotID) {
		why := RestNoTasks
		if a, ok := r.m.SuggestAsk(s.Nonce); ok && a.State == AskOwnWords {
			why = RestOwnWords
		}
		r.rest(k, why, now)
	}
}

// countError counts a start that ended in an error; KeepGoingMaxErrors in a
// row turn Keep going off.
func (r *reducer) countError(k *KeepGoingRow, now time.Time) {
	k.Errors++
	if k.Errors >= KeepGoingMaxErrors {
		k.On, k.Off, k.OffDetail, k.ChangedAt = false, KeepGoingOffErrors, "", now
		dropOpen(k, now)
		k.StuckRun, k.StuckSince, k.WakeAt, k.WorkingSince = "", nil, nil, nil
	}
}

// rest makes the agent rest, and says so in its thread once.
func (r *reducer) rest(k *KeepGoingRow, why string, now time.Time) {
	if k.Rest == why {
		return
	}
	k.Rest, k.RestAt, k.RestUntil = why, &now, nil
	name := r.agentWord(k.Provider, k.BotID)
	switch why {
	case RestCap:
		until := nextDay(now, k.TimeZone)
		k.RestUntil = &until
		r.keepGoingNote(*k, fmt.Sprintf("Kept going %d times today. Starts again tomorrow, or raise the cap.", k.Cap), now)
	case RestNoTasks:
		r.keepGoingNote(*k, fmt.Sprintf("Keep going rests: %s suggested no tasks. Ask it for some, or send it work.", name), now)
	case RestOwnWords:
		r.keepGoingNote(*k, fmt.Sprintf("Keep going rests: %s answered in its own words, with no task Semper can start.", name), now)
	case RestNoAnswer:
		r.keepGoingNote(*k, fmt.Sprintf("Keep going rests: %s did not start its next task in 30 minutes.", name), now)
	}
}

// planStep decides the next step for a quiet agent: one try after an error,
// the first open suggestion, or Suggest tasks; or a rest at the cap.
func (r *reducer) planStep(k *KeepGoingRow, bot BotRow, now time.Time) {
	p, botID := k.Provider, k.BotID
	hasSuggestion := r.hasOpenSuggestion(p, botID)
	switch k.Rest {
	case RestCap:
		if k.Starts >= k.Cap {
			return
		}
		k.Rest, k.RestAt, k.RestUntil = "", nil, nil
	case RestNoTasks, RestOwnWords, RestNoAnswer:
		// Rests until it has a task, or did more work since.
		if !hasSuggestion && (k.Ended == nil || k.RestAt == nil || !k.Ended.At.After(*k.RestAt)) {
			return
		}
		k.Rest, k.RestAt, k.RestUntil = "", nil, nil
	}
	if k.Starts >= k.Cap {
		r.rest(k, RestCap, now)
		return
	}
	step := KeepGoingStep{At: now}
	switch {
	case k.Ended != nil && k.Ended.State == RunFailed && k.Retried != k.Ended.RunID && !r.retryRan(k):
		step.Kind, step.ForRun, step.Error = StepRetry, k.Ended.RunID, k.Ended.Error
		step.Text = RetryText(k.Ended.Error)
		k.Retried = k.Ended.RunID
	case hasSuggestion:
		s := r.firstOpenSuggestion(p, botID)
		step.Kind, step.SuggestionID, step.Title = StepStart, s.ID, s.Title
		step.Text = suggest.StartText(s.Title, s.Why)
	default:
		step.Kind = StepSuggest
		step.Text = suggest.Prompt(Echoes(p))
	}
	due := now
	if k.LastStartAt != nil && k.LastStartAt.Add(KeepGoingSpacing).After(due) {
		due = k.LastStartAt.Add(KeepGoingSpacing)
	}
	if last := k.Step; last != nil && last.State == StepFailed && last.EndedAt != nil && last.EndedAt.Add(KeepGoingSpacing).After(due) {
		due = last.EndedAt.Add(KeepGoingSpacing)
	}
	step.DueAt, step.State = due, StepReady
	if due.After(now) {
		step.State = StepPlanned
	}
	step.ID = KeepGoingStepID(p, botID, step.Kind, r.in.Seq)
	k.Step = &step
}

// retryRan reports whether the failed run was itself a retry's: an error
// gets one try, and a try that fails moves on to the next task.
func (r *reducer) retryRan(k *KeepGoingRow) bool {
	s := k.Step
	return s != nil && s.Kind == StepRetry && s.RunID != "" && s.RunID == k.Ended.RunID
}

// pokes decides a nudge for a run with no progress, the stuck light, and
// what to do about asks that waited.
func (r *reducer) pokes(k *KeepGoingRow, bot BotRow, open RunRow, hasOpen, working, held bool, now time.Time) {
	p, botID := k.Provider, k.BotID
	pk := k.Poke
	// A poke that has not gone and no longer fits is dropped.
	if pk.open() {
		switch pk.Kind {
		case StepNudge:
			if !working || runKey(open, hasOpen, botID) != pk.ForRun {
				pk.State, pk.EndedAt = StepDropped, &now
			}
		case StepUnanswered:
			if in, ok := r.m.Interrupt(pk.InterruptID); !ok || !in.Active() || in.State == IntResolving {
				pk.State, pk.EndedAt = StepDropped, &now
			}
		}
	}
	if pk != nil && pk.State == StepSent {
		send, ok := r.m.Send(pk.Nonce)
		switch {
		case ok && send.State == SendRejected:
			pk.State, pk.Why, pk.EndedAt = StepFailed, send.Error, &now
		case ok && send.RunID != "" && send.RunID != pk.RunID:
			// Where the nudge landed: a run that went quiet closes, and the
			// nudge opens the next one. That run is the nudged one now.
			pk.RunID = send.RunID
			if pk.Kind == StepNudge && k.NudgedRun == pk.ForRun {
				k.NudgedRun = send.RunID
			}
		}
	}

	// Stuck: at work with no progress.
	if working && !held {
		if k.WorkingSince == nil {
			k.WorkingSince = &now
		}
		key := runKey(open, hasOpen, botID)
		base := progressBase(*k, open, hasOpen)
		if k.StuckRun != "" && (k.StuckRun != key || (k.ProgressAt != nil && k.StuckSince != nil && k.ProgressAt.After(*k.StuckSince))) {
			k.StuckRun, k.StuckSince = "", nil // it moved again
		}
		switch {
		case k.StuckRun == key:
			// Stuck: nothing more is sent.
		case k.NudgedRun != key && !now.Before(base.Add(KeepGoingStuck)) && k.Poke.over():
			k.NudgedRun = key
			k.Poke = &KeepGoingStep{ID: KeepGoingStepID(p, botID, StepNudge, r.in.Seq), Kind: StepNudge, State: StepReady,
				At: now, DueAt: now, ForRun: key, Text: NudgeText}
		case k.NudgedRun == key && k.StuckRun != key:
			if sent := nudgeSentAt(k, key); sent != nil && (k.ProgressAt == nil || !k.ProgressAt.After(*sent)) && !now.Before(sent.Add(KeepGoingStuck)) {
				since := sent.Add(KeepGoingStuck)
				k.StuckRun, k.StuckSince = key, &since
			}
		}
	} else {
		k.WorkingSince, k.StuckRun, k.StuckSince = nil, "", nil
	}

	// Asks that waited.
	for _, in := range r.m.ActiveInterrupts(p, botID) {
		if in.RemindedAt != nil || in.State == IntResolving || !keepGoingAsk(in) {
			continue
		}
		due := in.CreatedAt.Add(KeepGoingUnanswered)
		if now.Before(due) {
			continue
		}
		if isQuestion(in) {
			if !k.Poke.over() {
				continue // after the poke on its way: the send wakes this again
			}
			k.Poke = &KeepGoingStep{ID: KeepGoingStepID(p, botID, StepUnanswered+":"+in.ID, r.in.Seq), Kind: StepUnanswered,
				State: StepReady, At: now, DueAt: now, ForRun: in.RunID, InterruptID: in.ID, Text: UnansweredText}
		} else if in.State == IntSnoozed {
			continue // Not now: its end reminds the person already
		}
		reminded := in
		reminded.RemindedAt = &due
		r.emit(Event{Type: EvInterruptUpdated, At: due, Interrupt: &reminded, Reason: "keep going"})
		r.touchBot(p, botID)
	}
}

// runKey names what a nudge is for: the open run, or the agent itself while
// its provider says it is at work with no run Semper knows.
func runKey(open RunRow, hasOpen bool, botID string) string {
	if hasOpen {
		return open.ID
	}
	return "running:" + botID
}

// progressBase is the newest sign of work: the agent's own entry, when Keep
// going first saw it at work, or when its run opened.
func progressBase(k KeepGoingRow, open RunRow, hasOpen bool) time.Time {
	var t time.Time
	if k.ProgressAt != nil {
		t = *k.ProgressAt
	}
	if k.WorkingSince != nil && k.WorkingSince.After(t) {
		t = *k.WorkingSince
	}
	if hasOpen && open.OpenedAt.After(t) {
		t = open.OpenedAt
	}
	return t
}

// nudgeSentAt is when the nudge for this run was sent, if it was.
func nudgeSentAt(k *KeepGoingRow, key string) *time.Time {
	if k.Poke == nil || k.Poke.Kind != StepNudge || (k.Poke.ForRun != key && k.Poke.RunID != key) || k.Poke.State != StepSent {
		return nil
	}
	return k.Poke.SentAt
}

// keepGoingAsk reports whether an item is the agent's own ask: a question,
// or an approval. Missed deadlines, failed runs and the rest are not asks.
func keepGoingAsk(in InterruptRow) bool { return in.Kind == KindQuestion || in.Kind == KindApproval }

// isQuestion reports whether an ask is a question the agent can be told to
// leave open: a blocked report's question, or a choice it asked in words.
// An approval, a permission, a sign-in, a secret, a draft, a connect request
// and anything that waits in the agent's own app are not (DECISIONS 291).
func isQuestion(in InterruptRow) bool {
	if in.Kind == KindQuestion {
		return true
	}
	if in.Kind != KindApproval || in.ApprovalKind != fact.AskChoice {
		return false
	}
	for _, d := range in.Details {
		if d.Key == "in_app" {
			return false
		}
	}
	return true
}

// approvalWaits reports whether one of the agent's approvals waits: Keep
// going starts nothing past it.
func (r *reducer) approvalWaits(p provider.ID, botID string) bool {
	for _, in := range r.m.ActiveInterrupts(p, botID) {
		if in.Kind == KindApproval && !isQuestion(in) {
			return true
		}
	}
	return false
}

// sendOnItsWay reports whether a message to the agent, not Keep going's own
// step, is queued and not in a run yet: the agent is about to work.
func (r *reducer) sendOnItsWay(p provider.ID, botID string, k KeepGoingRow, now time.Time) bool {
	for _, s := range r.m.UnjoinedSends(p, botID) {
		if s.State == SendRejected || (k.Step != nil && s.Nonce == k.Step.Nonce) || (k.Poke != nil && s.Nonce == k.Poke.Nonce) {
			continue
		}
		if now.Sub(s.At) < KeepGoingNoAnswer {
			return true
		}
	}
	return false
}

// wakeAt is the next time Keep going must look again, after now.
func (r *reducer) wakeAt(k KeepGoingRow, open RunRow, hasOpen, working bool, now time.Time) *time.Time {
	if !k.On {
		return nil
	}
	var best time.Time
	consider := func(t time.Time) {
		if t.After(now) && (best.IsZero() || t.Before(best)) {
			best = t
		}
	}
	if s := k.Step; s != nil {
		switch {
		case s.State == StepPlanned:
			consider(s.DueAt)
		case s.State == StepSent && s.SentAt != nil:
			consider(s.SentAt.Add(KeepGoingNoAnswer))
		}
	}
	if k.Rest == RestCap && k.RestUntil != nil {
		consider(*k.RestUntil)
	}
	if working {
		key := runKey(open, hasOpen, k.BotID)
		if k.NudgedRun != key {
			consider(progressBase(k, open, hasOpen).Add(KeepGoingStuck))
		} else if sent := nudgeSentAt(&k, key); sent != nil && k.StuckRun != key {
			consider(sent.Add(KeepGoingStuck))
		}
	}
	for _, in := range r.m.ActiveInterrupts(k.Provider, k.BotID) {
		if in.RemindedAt == nil && in.State != IntResolving && keepGoingAsk(in) {
			consider(in.CreatedAt.Add(KeepGoingUnanswered))
		}
	}
	if best.IsZero() {
		return nil
	}
	return &best
}

// rollDay starts the count again on the person's next day.
func (r *reducer) rollDay(k *KeepGoingRow, now time.Time) {
	day := localDay(now, k.TimeZone)
	if k.Day == day {
		return
	}
	k.Day, k.Starts = day, 0
	if k.Rest == RestCap {
		k.Rest, k.RestAt, k.RestUntil = "", nil, nil
	}
}

func zone(name string) *time.Location {
	if name == "" || name == "Local" {
		return time.UTC
	}
	loc, err := time.LoadLocation(name)
	if err != nil {
		return time.UTC
	}
	return loc
}

// localDay is the date of t in the zone, as YYYY-MM-DD.
func localDay(t time.Time, tz string) string { return t.In(zone(tz)).Format(time.DateOnly) }

// nextDay is when the person's next day starts.
func nextDay(t time.Time, tz string) time.Time {
	loc := zone(tz)
	y, m, d := t.In(loc).Date()
	return time.Date(y, m, d+1, 0, 0, 0, 0, loc).UTC()
}

func (r *reducer) hasOpenSuggestion(p provider.ID, botID string) bool {
	_, ok := r.firstOpen(p, botID)
	return ok
}

func (r *reducer) firstOpenSuggestion(p provider.ID, botID string) SuggestionRow {
	s, _ := r.firstOpen(p, botID)
	return s
}

// firstOpen is the first open suggestion the agent can take on itself: one
// for another agent waits for the person (DECISIONS 307).
func (r *reducer) firstOpen(p provider.ID, botID string) (SuggestionRow, bool) {
	for _, s := range r.m.SuggestionsOf(p, botID) {
		if s.State == SuggestionOpen && s.For == "" {
			return s, true
		}
	}
	return SuggestionRow{}, false
}

func (r *reducer) suggestionOpen(id string) bool {
	s, ok := r.m.Suggestion(id)
	return ok && s.State == SuggestionOpen
}

// agentWord is the agent's name for Semper's lines, or "the agent".
func (r *reducer) agentWord(p provider.ID, botID string) string {
	if b, ok := r.m.Bot(p, botID); ok && strings.TrimSpace(b.Name) != "" {
		return b.Name
	}
	return "the agent"
}

// keepGoingNote writes one line of Semper's own in the agent's thread: Keep
// going rests, or turned itself off. It goes at the end of the agent's
// newest run Keep going saw, where the thread shows it. Never sent.
func (r *reducer) keepGoingNote(k KeepGoingRow, text string, at time.Time) {
	p, bot := k.Provider, k.BotID
	if bot == "" {
		return
	}
	runID := ""
	switch {
	case k.Ended != nil:
		runID = k.Ended.RunID
	case k.Step != nil:
		runID = k.Step.RunID
	}
	if _, ok := r.m.Run(runID); !ok {
		runID = ""
	}
	id := ID("kgnote", string(p), bot, strconv.FormatInt(r.in.Seq, 10), strconv.Itoa(len(r.out)))
	msg := MessageRow{Provider: p, BotID: bot, EntryID: id, RunID: runID, Role: fact.RoleSystem, Text: text, At: at, AtSource: fact.AtSeen,
		InputSeq: r.in.Seq, KeepGoing: StepNote}
	r.emit(Event{Type: EvMessageRecorded, At: at, Message: &msg, Reason: "keep going"})
}

// emitKeepGoing emits the row when it changed.
func (r *reducer) emitKeepGoing(cur, next KeepGoingRow, existed bool, reason string) {
	if existed && reflect.DeepEqual(cur, next) {
		return
	}
	next.UpdatedAt = r.in.At
	r.emit(Event{Type: EvKeepGoingUpdated, KeepGoing: &next, Reason: reason})
}

// keepGoingStepOf finds the step a send names, for the writer's check.
func keepGoingStepOf(k KeepGoingRow, id string) (*KeepGoingStep, bool) {
	for _, s := range []*KeepGoingStep{k.Step, k.Poke} {
		if s != nil && s.ID == id {
			return s, true
		}
	}
	return nil, false
}

// checkKeepGoingSend refuses a Keep going send whose step is not ready on an
// agent that keeps going: it was turned off or the agent got busy meanwhile.
func checkKeepGoingSend(tx Tx, p provider.ID, botID string, c CommandInput) error {
	k, ok := tx.KeepGoing(p, botID)
	if err := tx.Err(); err != nil {
		return err
	}
	s, found := keepGoingStepOf(k, c.KeepGoingStep)
	if !ok || !k.On || !found || s.State != StepReady {
		return ErrKeepGoingStale
	}
	if s.SuggestionID != "" {
		// The person started or dismissed it meanwhile.
		if sug, ok := tx.Suggestion(s.SuggestionID); !ok || sug.State != SuggestionOpen {
			return ErrKeepGoingStale
		}
	}
	return tx.Err()
}

// ---- the writer ----

// RecordKeepGoing records the person's switch or cap for one agent, or Stop
// all's "every agent off", and returns the agent's row after the commit.
func (w *Writer) RecordKeepGoing(ctx context.Context, p provider.ID, botID string, c CommandInput) (KeepGoingRow, error) {
	if c.Kind != CommandKeepGoing || c.KeepGoing == nil {
		return KeepGoingRow{}, fmt.Errorf("record keep going: %q is not a keep going command", c.Kind)
	}
	var out KeepGoingRow
	err := w.submit(ctx, job{fn: func(tx Tx, at time.Time, evs *[]Event) error {
		in := Input{At: at, Kind: InputCommand, Provider: p, BotID: botID, Command: &c}
		if err := record(tx, in, evs); err != nil {
			return fmt.Errorf("record %s: %w", c.Kind, err)
		}
		if botID != "" {
			out, _ = tx.KeepGoing(p, botID)
		}
		return tx.Err()
	}})
	return out, err
}

// RecordKeepGoingInput records a step the daemon could not queue.
func (w *Writer) RecordKeepGoingInput(ctx context.Context, p provider.ID, botID string, in KeepGoingInput) error {
	return w.submit(ctx, job{fn: func(tx Tx, at time.Time, evs *[]Event) error {
		return record(tx, Input{At: at, Kind: InputProvider, Provider: p, BotID: botID, KeepGoing: &in}, evs)
	}})
}

// ---- the model ----

func (m *Model) KeepGoing(p provider.ID, botID string) (KeepGoingRow, bool) {
	if k, ok := m.keepGoing[botKey(p, botID)]; ok {
		return k, true
	}
	if m.base != nil {
		return m.base.KeepGoing(p, botID)
	}
	return KeepGoingRow{}, false
}

func (m *Model) KeepGoingAll() []KeepGoingRow {
	byKey := map[string]KeepGoingRow{}
	if m.base != nil {
		for _, k := range m.base.KeepGoingAll() {
			byKey[botKey(k.Provider, k.BotID)] = k
		}
	}
	for key, k := range m.keepGoing {
		byKey[key] = k
	}
	out := make([]KeepGoingRow, 0, len(byKey))
	for _, key := range sortedKeys(byKey) {
		out = append(out, byKey[key])
	}
	return out
}

// ---- SQLite (migration 0030) ----

const keepGoingCols = `provider, bot_id, on_, cap, time_zone, changed_at, off, off_detail, day, starts, last_start_at, errors,
	rest, rest_at, rest_until, step, poke, progress_at, nudged_run, stuck_run, stuck_since, wake_at, updated_at`

// keepGoingExtra is what the row keeps as JSON beside its steps.
type keepGoingExtra struct {
	Ended        *KeepGoingEnd `json:"ended,omitempty"`
	Retried      string        `json:"retried,omitempty"`
	WorkingSince *time.Time    `json:"working_since,omitempty"`
}

// keepGoingStepCol is the step column: the step, and with the row's step
// the extra state Keep going follows the agent by.
type keepGoingStepCol struct {
	*KeepGoingStep
	Extra *keepGoingExtra `json:"keep,omitempty"`
}

func scanKeepGoing(sc interface{ Scan(...any) error }) (KeepGoingRow, error) {
	var k KeepGoingRow
	var p string
	var on int
	var changed, updated int64
	var lastStart, restAt, restUntil, progress, stuckSince, wake sql.NullInt64
	var step, poke sql.NullString
	if err := sc.Scan(&p, &k.BotID, &on, &k.Cap, &k.TimeZone, &changed, &k.Off, &k.OffDetail, &k.Day, &k.Starts, &lastStart, &k.Errors,
		&k.Rest, &restAt, &restUntil, &step, &poke, &progress, &k.NudgedRun, &k.StuckRun, &stuckSince, &wake, &updated); err != nil {
		return KeepGoingRow{}, err
	}
	k.Provider, k.On, k.ChangedAt, k.UpdatedAt = provider.ID(p), on == 1, fromMs(changed), fromMs(updated)
	k.LastStartAt, k.RestAt, k.RestUntil, k.ProgressAt = timePtr(lastStart), timePtr(restAt), timePtr(restUntil), timePtr(progress)
	k.StuckSince, k.WakeAt = timePtr(stuckSince), timePtr(wake)
	var sc1 keepGoingStepCol
	if err := jsonCol(step, &sc1); err != nil {
		return KeepGoingRow{}, fmt.Errorf("keep going step: %w", err)
	}
	k.Step = sc1.KeepGoingStep
	if sc1.Extra != nil {
		k.Ended, k.Retried, k.WorkingSince = sc1.Extra.Ended, sc1.Extra.Retried, sc1.Extra.WorkingSince
	}
	if err := jsonCol(poke, &k.Poke); err != nil {
		return KeepGoingRow{}, fmt.Errorf("keep going poke: %w", err)
	}
	return k, nil
}

func (t *sqlTx) KeepGoing(p provider.ID, botID string) (KeepGoingRow, bool) {
	k, err := scanKeepGoing(t.tx.QueryRowContext(t.ctx, `SELECT `+keepGoingCols+` FROM keep_going WHERE provider = ? AND bot_id = ?`, p, botID))
	return k, t.found(err)
}

func (t *sqlTx) KeepGoingAll() []KeepGoingRow {
	out, err := queryAll(t.ctx, t.tx, `SELECT `+keepGoingCols+` FROM keep_going ORDER BY provider, bot_id`, scanKeepGoing)
	t.fail(err)
	return out
}

func (t *sqlTx) applyKeepGoing(k *KeepGoingRow) error {
	col := keepGoingStepCol{KeepGoingStep: k.Step}
	if k.Ended != nil || k.Retried != "" || k.WorkingSince != nil {
		col.Extra = &keepGoingExtra{Ended: k.Ended, Retried: k.Retried, WorkingSince: k.WorkingSince}
	}
	var step, poke any
	if col.KeepGoingStep != nil || col.Extra != nil {
		step = jsonText(col)
	}
	if k.Poke != nil {
		poke = jsonText(k.Poke)
	}
	_, err := t.tx.ExecContext(t.ctx, `INSERT INTO keep_going (`+keepGoingCols+`)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT (provider, bot_id) DO UPDATE SET on_ = excluded.on_, cap = excluded.cap, time_zone = excluded.time_zone,
		changed_at = excluded.changed_at, off = excluded.off, off_detail = excluded.off_detail, day = excluded.day,
		starts = excluded.starts, last_start_at = excluded.last_start_at, errors = excluded.errors, rest = excluded.rest,
		rest_at = excluded.rest_at, rest_until = excluded.rest_until, step = excluded.step, poke = excluded.poke,
		progress_at = excluded.progress_at, nudged_run = excluded.nudged_run, stuck_run = excluded.stuck_run,
		stuck_since = excluded.stuck_since, wake_at = excluded.wake_at, updated_at = excluded.updated_at`,
		k.Provider, k.BotID, boolInt(k.On), k.Cap, k.TimeZone, ms(k.ChangedAt), k.Off, k.OffDetail, k.Day, k.Starts, msPtr(k.LastStartAt),
		k.Errors, k.Rest, msPtr(k.RestAt), msPtr(k.RestUntil), step, poke, msPtr(k.ProgressAt), k.NudgedRun, k.StuckRun,
		msPtr(k.StuckSince), msPtr(k.WakeAt), ms(k.UpdatedAt))
	return err
}

func loadKeepGoing(ctx context.Context, q Queryer, m *Model) error {
	rows, err := queryAll(ctx, q, `SELECT `+keepGoingCols+` FROM keep_going`, scanKeepGoing)
	if err != nil {
		return fmt.Errorf("keep_going: %w", err)
	}
	for i := range rows {
		m.Apply(Event{KeepGoing: &rows[i]})
	}
	return nil
}

// KeepGoingRows lists every agent's Keep going row, by provider and bot.
func KeepGoingRows(ctx context.Context, q Queryer) ([]KeepGoingRow, error) {
	out, err := queryAll(ctx, q, `SELECT `+keepGoingCols+` FROM keep_going ORDER BY provider, bot_id`, scanKeepGoing)
	if err != nil {
		return nil, fmt.Errorf("keep_going: %w", err)
	}
	return out, nil
}

// KeepGoingOf returns one agent's Keep going row.
func KeepGoingOf(ctx context.Context, q Queryer, p provider.ID, botID string) (KeepGoingRow, bool, error) {
	k, err := scanKeepGoing(q.QueryRowContext(ctx, `SELECT `+keepGoingCols+` FROM keep_going WHERE provider = ? AND bot_id = ?`, p, botID))
	if errors.Is(err, sql.ErrNoRows) {
		return KeepGoingRow{}, false, nil
	}
	return k, err == nil, err
}
