package engine

import (
	"encoding/json"
	"reflect"
	"slices"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/dalton-hq/semper/internal/fact"
	"github.com/dalton-hq/semper/internal/provider"
	"github.com/dalton-hq/semper/internal/receipt"
)

// Rule constants (ARCHITECTURE 8.1 and 8.2, DECISIONS 032).
const (
	QuietClose         = 10 * time.Minute
	OfficialQuietClose = time.Hour      // QuietCloseFor: agents that report to Semper
	AskLifetime        = 24 * time.Hour // unsent email drafts and connect requests
	maxSummary         = 280
)

// RulesVersion is the reducer's own version. It grows whenever the reducer
// derives different rows from the same inputs, such as new run ids, and
// counts toward NormalizerVersion, so serve rebuilds the history once.
// 1: a run Semper starts by sending takes its id from the nonce (DECISIONS 034).
// 4: provider-down alerts only for a lost sign-in, one per outage, cleared
// whenever the provider answers (DECISIONS 132).
// 5: the same on SQLite, where a provider's own alerts have a NULL bot_id.
// 6: updates, from the roster and version inputs (DECISIONS 149).
// 7: a look where there was none is not an update (DECISIONS 149).
// 8: artifacts say whether a report named them, and a report takes over a
// link its run already showed (DECISIONS 152).
// 9: a look given where there was none is an update, and one that goes is
// not: Semper no longer picks a look for an agent with none (DECISIONS 171).
// 10: a send to Hermes or Claude joins its run by the person's message in
// Semper's own conversation (DECISIONS 184).
// 11: messages keep their tool steps, runs add up the tokens their provider
// reported and name the routine that started them (DECISIONS 215 to 217).
// 12: a held message lands in the run where the agent picks it up (DECISIONS 306).
// 13: a turn the provider marks as failed fails its run, and an agent's
// failing runs are one item that says why (DECISIONS 322).
// 14: words that wait in Semper for the agent start nothing: their run says
// they wait, and the agent is idle (DECISIONS 328).
// 15: a run belongs to a chat of its agent, and each chat has its own open
// run, answers and questions (DECISIONS 334).
// 16: an entry can name its run, a report says nothing of what came after it,
// and a script's job that fails again has one card (DECISIONS 384).
// 17: a failed turn fails its run after it went quiet too, and a Claude run
// that ended on the agent's words clears what failed before (DECISIONS 378).
const RulesVersion = 17

// RunTriggerSent is the trigger runs.trigger stores for a run Semper started
// by sending: the word 0001_init.sql allows. Shipped migrations are never
// edited, so it keeps the name of its time (DECISIONS 070).
const RunTriggerSent = "orus" // rename:keep

// Reduce derives the events for one input. It reads projections through v and
// never touches the clock, the network or the store: the same view and input
// always give the same events.
func Reduce(v View, in Input) []Event {
	r := &reducer{m: NewModel(v), in: in, touched: map[string]bool{}}
	switch in.Kind {
	case InputRaw:
		r.raw()
		r.linkSessions(in.BotID)
	case InputRoster:
		r.roster()
	case InputClock:
		r.clock()
	case InputProvider:
		switch {
		case in.Version != nil:
			r.version()
		case in.Stop != nil:
			r.stop()
		case in.Hook != nil:
			r.hookInput()
		case in.Health != nil:
			r.health()
		case in.KeepGoing != nil:
			r.keepGoingInput()
		}
	case InputCommand:
		r.command()
	case InputOutbox:
		r.outboxResult()
	}
	r.keepGoingPass()
	r.refreshBots()
	return r.out
}

type reducer struct {
	m       *Model
	in      Input
	out     []Event
	touched map[string]bool // bots whose row may need a refresh
	// elsewhere: bots of other providers than the input's that may need a
	// refresh, such as a hook's agent (DECISIONS 218)
	elsewhere map[provider.ID]map[string]bool
	allBots   bool
	updates   int // updates emitted for this input: the next one's place (DECISIONS 149)
	// progress: each agent's newest own entry in this input, for Keep going's
	// stuck check (DECISIONS 288), by botKey
	progress map[string]time.Time
}

func (r *reducer) emit(e Event) {
	e.InputSeq = r.in.Seq
	if e.At.IsZero() {
		e.At = r.in.At
	}
	r.m.Apply(e)
	r.out = append(r.out, e)
}

func (r *reducer) touch(botID string) { r.touched[botID] = true }

// touchBot marks a bot of any provider for a refresh.
func (r *reducer) touchBot(p provider.ID, botID string) {
	if botID == "" {
		return
	}
	if p == r.in.Provider {
		r.touch(botID)
		return
	}
	if r.elsewhere == nil {
		r.elsewhere = map[provider.ID]map[string]bool{}
	}
	if r.elsewhere[p] == nil {
		r.elsewhere[p] = map[string]bool{}
	}
	r.elsewhere[p][botID] = true
}

// raw handles one version of one transcript entry.
func (r *reducer) raw() {
	f := normalizerFor(r.in.Provider).Entry(r.in.Entry.JSON, r.in.At)
	entryID := f.EntryID
	if entryID == "" {
		entryID = "noid:" + r.in.Entry.ContentHash
	}
	r.fact(f, entryID, false)
}

// fact records what one entry means: its message, its run, its asks. held
// marks the person's message Semper keeps for an agent that reports to it
// (DECISIONS 175); every entry a provider gave is not held.
func (r *reducer) fact(f fact.Fact, entryID string, held bool) {
	p, bot := r.in.Provider, r.in.BotID
	r.touch(bot)
	r.ensureBot(bot, f.At)
	chat := r.seeChat(f)
	r.pickedUp(f, chat)
	if f.Kind == fact.UsageReport {
		r.usage(f, chat)
		return
	}
	r.keepGoingProgress(f)

	if prev, ok := r.m.Message(p, bot, entryID); ok {
		// A new version of an entry we have, such as an answered ask.
		msg := prev
		msg.Role, msg.Text, msg.Approval, msg.InputSeq, msg.Via = f.Role, f.Text, askJSON(f.Ask), r.in.Seq, f.Via
		msg.Author, msg.AuthorID, msg.Held, msg.Steps, msg.Asked = f.Author, f.AuthorID, held, f.ToolSteps, f.Asked
		if len(f.Attachments) > 0 {
			msg.Attachments = withNames(f.Attachments, prev.Attachments)
		}
		r.emit(Event{Type: EvMessageRecorded, Message: &msg, Reason: "changed"})
		r.moveRun(msg.RunID, chat)
		r.askSeen(f, entryID, msg.RunID)
		r.toolSuggestions(f, entryID, msg.RunID)
		r.replySuggestions(f, entryID, msg.RunID)
		return
	}

	msg := MessageRow{Provider: p, BotID: bot, EntryID: entryID, Role: f.Role, Text: f.Text, At: f.At,
		AtSource: f.AtSource, ReplyToID: f.ReplyToID, Approval: askJSON(f.Ask), InputSeq: r.in.Seq, Via: f.Via,
		Author: f.Author, AuthorID: f.AuthorID, Attachments: f.Attachments, Held: held, Steps: f.ToolSteps, Asked: f.Asked}

	if f.Kind != fact.UserMessage && f.Kind != fact.BotMessage {
		// System notes and unknown entries join an open run but never open or extend one.
		run, ok := r.openRunIn(p, bot, chat)
		switch {
		case f.RunKey != "":
			run, ok = r.m.Run(keyedRunID(p, bot, f.RunKey))
		case f.TurnFailed:
			run, ok = r.runOfFailure(f, entryID, chat)
		}
		if ok {
			msg.RunID = run.ID
		}
		r.emit(Event{Type: EvMessageRecorded, Message: &msg})
		r.toolSuggestions(f, entryID, msg.RunID)
		if f.TurnEnded && msg.RunID != "" {
			r.turnEnded(msg.RunID, f)
		}
		return
	}

	r.expireAsks(f.At)
	sent := r.sentBySemper(f)
	if sent != nil {
		msg.HookID, msg.KeepGoing = sent.HookID, sent.KeepGoing
	}
	if sent != nil && len(sent.Attachments) > 0 {
		// The files the person sent: the entry's own list when it has one,
		// with the names they were attached under, else the send's.
		if len(msg.Attachments) == 0 {
			msg.Attachments = sent.Attachments
		} else {
			msg.Attachments = withNames(msg.Attachments, sent.Attachments)
		}
	}
	if sent != nil && len(sent.Handoffs) > 0 {
		// Where the person's quotes came from: Semper's own record (DECISIONS 210).
		msg.Handoffs = sent.Handoffs
	}
	if f.Kind == fact.BotMessage {
		r.takeWaiting(f, chat)
	}
	run := r.runFor(f, entryID, sent, held, chat)
	msg.RunID = run.ID
	if run.State == RunSending && f.Kind == fact.BotMessage {
		run.State = RunRunning // it is at work, whether or not it took what waits
	}
	r.emit(Event{Type: EvMessageRecorded, Message: &msg})
	if sent != nil && sent.RunID == "" {
		joined := *sent
		joined.RunID = run.ID
		r.emit(Event{Type: EvSendJoined, Send: &joined})
	}
	if f.Kind == fact.UserMessage {
		r.suggestJoined(f, entryID, sent, run.ID)
	}

	if run.StartedBy == nil {
		run.StartedBy = r.starterOf(f)
	}
	run.LastActivityAt = later(run.LastActivityAt, f.At)
	run.LastEntryID = entryID
	run.MessageCount++
	if (run.Summary == "" || f.IsReport) && f.Kind == fact.BotMessage && f.Ask == nil && f.Receipt == nil {
		run.Summary = firstLine(f.Text)
	}
	r.emit(Event{Type: EvRunUpdated, Run: &run})
	r.bumpActivity(bot, f.At)
	if f.Kind == fact.BotMessage {
		r.agentSpoke(run.ID, f.At)
	}

	if f.Kind == fact.UserMessage && (sent == nil || sent.KeepGoing == "") {
		// Keep going's own words are not the person's answer: the questions stay open.
		r.userReplied(run, f.At)
	}
	if f.ReceiptError != "" && f.Receipt == nil {
		run, _ = r.m.Run(run.ID)
		run.ReceiptError = f.ReceiptError
		r.emit(Event{Type: EvRunUpdated, Run: &run, Reason: "receipt unreadable"})
	}
	if f.Receipt != nil && !toldSince(run, f) {
		r.receipt(run.ID, f, entryID)
	} else if len(f.Links) > 0 {
		r.links(run.ID, f)
	}
	r.askSeen(f, entryID, run.ID)
	r.replySuggestions(f, entryID, run.ID)
	if f.TurnEnded {
		r.turnEnded(run.ID, f)
	}
}

// usage adds what one model request used to the bot's open run (DECISIONS
// 217). It is no message and no activity: the run's last words still say when
// it was last active. With no open run there is nothing to add to. Each
// report is one input: the store keeps an entry's content once, and a span
// never changes, so a count is never added twice.
func (r *reducer) usage(f fact.Fact, chat string) {
	if f.Tokens == nil || f.Tokens.Zero() {
		return
	}
	run, ok := r.openRunIn(r.in.Provider, r.in.BotID, chat)
	if !ok {
		return
	}
	sum := *f.Tokens
	if run.Usage != nil {
		sum = run.Usage.Add(sum)
	}
	run.Usage = &sum
	r.emit(Event{Type: EvRunUpdated, Run: &run, Reason: "usage"})
}

// withNames fills each attachment's empty name from the same file (by id)
// in named, such as the send it came from.
func withNames(list, named []fact.Attachment) []fact.Attachment {
	out := append([]fact.Attachment(nil), list...)
	for i := range out {
		if out[i].Name != "" || out[i].ID == "" {
			continue
		}
		for _, n := range named {
			if n.ID == out[i].ID && n.Name != "" {
				out[i].Name = n.Name
				break
			}
		}
	}
	return out
}

// turnEnded closes a running run when the provider says the agent finished
// its turn. A run that waits on a person stays open: the agent goes on once
// the person answers.
func (r *reducer) turnEnded(runID string, f fact.Fact) {
	run, ok := r.m.Run(runID)
	if !ok || run.State != RunRunning && !(f.TurnFailed && wentQuiet(run)) {
		return
	}
	if f.TurnFailed {
		r.close(run, RunFailed, f.At, "turn failed")
		r.runFails(run, f)
		return
	}
	if f.IsReport {
		// Semper runs this bot itself, so nothing is inferred: the words its
		// run ends with are its report (DECISIONS 345).
		run.Source = "receipt"
		r.close(run, RunSucceeded, f.At, "report")
	} else {
		r.close(run, RunSettled, f.At, "turn ended")
	}
	if f.Kind == fact.BotMessage {
		r.runWorks(run, f.At)
	}
}

// sentBySemper is the send a user message shows, when Semper sent it: its
// client nonce is the nonce of a send to this agent (DECISIONS 034). A
// message typed in the provider's own app has a nonce Semper never made.
// A provider whose entries carry no nonce (Hermes, Claude) marks the
// person's message in Semper's own conversation instead: it is the oldest
// send to this agent in no run yet, not refused, with the same words and
// files (DECISIONS 184).
func (r *reducer) sentBySemper(f fact.Fact) *SendRow {
	if f.Kind != fact.UserMessage {
		return nil
	}
	if f.ClientNonce == "" {
		if f.FromSemper {
			return r.sendByWords(f)
		}
		return nil
	}
	s, ok := r.m.Send(f.ClientNonce)
	if !ok || s.Provider != r.in.Provider || s.BotID != r.in.BotID {
		return nil
	}
	return &s
}

// sendByWords is the oldest send to this agent in no run yet that the
// message shows: the same words, and the same files by id.
func (r *reducer) sendByWords(f fact.Fact) *SendRow {
	words := strings.TrimSpace(f.Text)
	files := fileIDs(f.Attachments)
	for _, s := range r.m.UnjoinedSends(r.in.Provider, r.in.BotID) {
		// Both providers' entries name every file the message carried
		// (Hermes takes none), so the files must match too.
		if s.State == SendRejected || strings.TrimSpace(fact.Sanitize(s.Text)) != words || fileIDs(s.Attachments) != files {
			continue
		}
		return &s
	}
	return nil
}

// fileIDs is a list of files as one comparable value: their ids, sorted.
func fileIDs(list []fact.Attachment) string {
	ids := make([]string, len(list))
	for i, a := range list {
		ids[i] = a.ID
	}
	sort.Strings(ids)
	return strings.Join(ids, " ")
}

// runFor returns the chat's open run, after closing it if it went quiet, or
// opens one. A run Semper starts by sending takes its id from the send's
// nonce (ARCHITECTURE 6.4); a send that lands in an open run joins it. held:
// the entry only waits in Semper, so a run it opens has not started (DECISIONS 328).
func (r *reducer) runFor(f fact.Fact, entryID string, sent *SendRow, held bool, chat string) RunRow {
	p, bot := r.in.Provider, r.in.BotID
	if f.RunKey != "" {
		if run, ok := r.m.Run(keyedRunID(p, bot, f.RunKey)); ok {
			return r.goesOn(run, f)
		}
	} else if open, ok := r.openRunIn(p, bot, chat); ok {
		quiet := QuietCloseFor(p)
		if open.State == RunWaitingHuman || r.notStarted(open) || f.At.Sub(open.LastActivityAt) <= quiet {
			// A waiting run takes the reply however late (DECISIONS 025), and
			// words that wait for the agent take it however late too.
			return open
		}
		r.quiet(open, open.LastActivityAt.Add(quiet))
	}
	trigger := string(fact.TriggerUnknown)
	if f.Kind == fact.UserMessage {
		trigger = string(f.Trigger)
	}
	id := ID("run", string(p), bot, entryID)
	if f.RunKey != "" {
		id = keyedRunID(p, bot, f.RunKey)
	}
	hookID := ""
	if sent != nil {
		if byNonce := ID("run", string(p), bot, "nonce", sent.Nonce); !r.hasRun(byNonce) {
			id, trigger = byNonce, RunTriggerSent
			if sent.HookID != "" {
				// A hook's send starts the run on an event.
				trigger, hookID = string(fact.TriggerEvent), sent.HookID
			}
		}
	}
	state := RunRunning
	if held {
		state = RunSending
	}
	run := RunRow{
		ID: id, Provider: p, BotID: bot, State: state, Source: "inferred",
		Trigger: trigger, OpenedAt: f.At, LastActivityAt: f.At, FirstEntryID: entryID, LastEntryID: entryID, HookID: hookID, ChatID: chat,
	}
	if hookID != "" {
		// Named once, as it was when it fired (DECISIONS 216, 218).
		starter := RunStarter{Kind: StarterHook, ID: hookID}
		if h, ok := r.m.Hook(hookID); ok {
			starter.Name = h.Name
		}
		run.StartedBy = &starter
	}
	r.emit(Event{Type: EvRunOpened, At: f.At, Run: &run})
	return run
}

// keyedRunID is the id of a run whose entries name it (fact.Fact.RunKey).
func keyedRunID(p provider.ID, bot, key string) string {
	return ID("run", string(p), bot, "key", key)
}

// goesOn is a run whose own program speaks of it again. One that was only
// taken as over, because it was quiet while Semper was closed, is not over;
// and one that reported can report again, such as a script that said how it
// went and then failed (DECISIONS 384).
func (r *reducer) goesOn(run RunRow, f fact.Fact) RunRow {
	if run.Open() || run.State != RunSettled && f.Receipt == nil || toldSince(run, f) {
		return run
	}
	run.State, run.ClosedAt = RunRunning, nil
	r.emit(Event{Type: EvRunUpdated, Run: &run, Reason: "its program goes on"})
	for _, in := range r.m.ActiveInterrupts(run.Provider, run.BotID) {
		if in.Kind == KindFailedRun && in.RunID == run.ID && !isFailing(in) {
			r.clear(in, "goes_on", f.At) // that it failed is not the end of it
		}
	}
	r.touch(run.BotID)
	return run
}

// toldSince reports whether a run's program said later how it ended, so this
// word of it, which came late, stays a line in the thread.
func toldSince(run RunRow, f fact.Fact) bool {
	return f.RunKey != "" && !run.Open() && run.State != RunSettled && run.ClosedAt != nil && f.At.Before(*run.ClosedAt)
}

// notStarted reports whether a run is only the person's words, waiting in
// Semper: the agent has not taken the first of them.
func (r *reducer) notStarted(run RunRow) bool {
	if run.State != RunSending {
		return false
	}
	first, ok := r.m.Message(run.Provider, run.BotID, run.FirstEntryID)
	return ok && first.Held
}

// entryRunID is the id a run has from its first entry: its own id, except
// for a run Semper started, whose id comes from the send's nonce. Interrupt
// ids are made from it, so a question or a failed run keeps the id it had
// before runs took their nonce's id, and a Not now or Dismiss recorded then
// still finds it after the rebuild (DECISIONS 094).
func entryRunID(run RunRow) string {
	return ID("run", string(run.Provider), run.BotID, run.FirstEntryID)
}

// ratedRun is the run a rating is about. A rating recorded before runs took
// their nonce's id names the run's old id; then the agent message it was
// voted on says which run it is now (DECISIONS 094).
func (r *reducer) ratedRun(c *CommandInput) (RunRow, bool) {
	if run, ok := r.m.Run(c.OnRun); ok {
		return run, true
	}
	if c.EntryID == "" {
		return RunRow{}, false
	}
	msg, ok := r.m.Message(r.in.Provider, r.in.BotID, c.EntryID)
	if !ok || msg.RunID == "" {
		return RunRow{}, false
	}
	return r.m.Run(msg.RunID)
}

func (r *reducer) hasRun(id string) bool {
	_, ok := r.m.Run(id)
	return ok
}

func (r *reducer) close(run RunRow, state string, at time.Time, reason string) {
	run.State, run.ClosedAt = state, &at
	r.emit(Event{Type: EvRunClosed, At: at, Run: &run, Reason: reason})
	r.touch(run.BotID)
}

// quiet closes a run nobody said anything in for a while. Semper does not
// record that a Claude turn ended well, only that it failed (docs/CLAUDE_API.md
// 1.2), so a run there that ends on the agent's words, with the agent no
// longer at work, is how it knows that what failed works again (DECISIONS 378).
func (r *reducer) quiet(run RunRow, at time.Time) {
	r.close(run, RunSettled, at, "quiet")
	if run.Provider != "claude" {
		return
	}
	if b, ok := r.m.Bot(run.Provider, run.BotID); !ok || b.Running {
		return
	}
	if last, ok := r.m.Message(run.Provider, run.BotID, run.LastEntryID); ok && last.Role == fact.RoleBot {
		r.runWorks(run, at)
	}
}

// wentQuiet reports whether a run closed only because nobody said anything
// in it for a while: the agent may have been at work all along.
func wentQuiet(run RunRow) bool {
	return run.State == RunSettled && run.ClosedAt != nil && run.ClosedAt.Equal(run.LastActivityAt.Add(QuietCloseFor(run.Provider)))
}

// runOfFailure is the run a turn that failed was in: the newest run of its
// chat, or, where all sessions share one thread (Claude), the run its own
// session last spoke in. A tool call says nothing, so an agent at work for
// longer than the quiet spell fails after its run closed (DECISIONS 378).
func (r *reducer) runOfFailure(f fact.Fact, entryID, chat string) (RunRow, bool) {
	if session, _, named := strings.Cut(entryID, ":"); f.Chat == nil && named {
		if said, ok := r.m.SessionSaid(r.in.Provider, r.in.BotID, session); ok {
			return r.m.Run(said.RunID)
		}
		return RunRow{}, false
	}
	return r.m.LastRun(r.in.Provider, r.in.BotID, chat)
}

func (r *reducer) setState(runID, state, reason string) {
	run, ok := r.m.Run(runID)
	if !ok || run.State == state || !run.Open() {
		return
	}
	run.State = state
	r.emit(Event{Type: EvRunStateChanged, Run: &run, Reason: reason})
}

// userReplied clears the open questions of the chat the person wrote in, and
// wakes a run that waited on one. Another chat's question stays (DECISIONS 334).
func (r *reducer) userReplied(run RunRow, at time.Time) {
	for _, in := range r.m.ActiveInterrupts(r.in.Provider, r.in.BotID) {
		if in.Kind == KindQuestion && r.chatOfRun(in.RunID) == run.ChatID {
			r.clear(in, "replied", at)
		}
	}
	r.maybeResume(run.ID)
}

// maybeResume moves a waiting run back to running when nothing holds it, or
// to waiting for the agent when the answer waits in Semper (DECISIONS 328).
func (r *reducer) maybeResume(runID string) {
	run, ok := r.m.Run(runID)
	if !ok || run.State != RunWaitingHuman {
		return
	}
	for _, in := range r.m.ActiveInterrupts(run.Provider, run.BotID) {
		if in.RunID == runID && (in.Kind == KindApproval || in.Kind == KindQuestion) {
			return
		}
	}
	for _, msg := range r.m.HeldMessages(run.Provider, run.BotID) {
		if msg.RunID == runID {
			r.setState(runID, RunSending, "waits for the agent")
			return
		}
	}
	r.setState(runID, RunRunning, "nothing waits on a person")
}

func (r *reducer) receipt(runID string, f fact.Fact, entryID string) {
	run, _ := r.m.Run(runID)
	rc := f.Receipt
	b, _ := json.Marshal(rc)
	run.Receipt, run.Source, run.Summary, run.ReceiptError = b, "receipt", rc.Summary, ""
	if rc.Duty != nil {
		run.DutyID = *rc.Duty
	}
	run.Partial = rc.Status == receipt.StatusPartial
	r.emit(Event{Type: EvReceiptParsed, Run: &run})
	for _, a := range rc.Artifacts {
		r.artifact(ArtifactRow{RunID: runID, Kind: a.Kind, URL: a.URL, Title: a.Title, Source: ArtifactFromReceipt, At: f.At})
	}

	needs := ""
	if rc.Needs != nil {
		needs = strings.TrimSpace(*rc.Needs)
	}
	if rc.Status == receipt.StatusBlocked || needs != "" {
		title := needs
		if title == "" {
			title = "Is blocked and did not say why."
		}
		r.raise(InterruptRow{ID: ID("int", KindQuestion, entryRunID(run), entryID), Kind: KindQuestion, RunID: runID,
			Title: title, CreatedAt: f.At, Details: needsDetails(rc.Summary, f.NeedsDetails)})
	}
	switch rc.Status {
	case receipt.StatusOK, receipt.StatusPartial:
		r.close(run, RunSucceeded, f.At, "receipt")
		for _, in := range r.m.ActiveInterrupts(run.Provider, run.BotID) {
			// A run that reached Semper late says nothing of a newer failure.
			if in.Kind == KindFailedRun && !r.otherJob(run, in) && !in.CreatedAt.After(f.At) {
				r.clear(in, "next_run_succeeded", f.At)
			}
		}
		if rc.Duty != nil {
			r.runDone(runID, *rc.Duty, f.At)
		}
	case receipt.StatusFailed:
		r.close(run, RunFailed, f.At, "receipt")
		if f.RunKey != "" && r.failedLater(run, f.At) {
			return
		}
		r.raise(InterruptRow{ID: ID("int", KindFailedRun, entryRunID(run), entryID), Kind: KindFailedRun, RunID: runID,
			Title: rc.Summary, CreatedAt: f.At})
	case receipt.StatusBlocked:
		r.setState(runID, RunWaitingHuman, "receipt blocked")
	}
}

// failedLater reports whether the Inbox has a newer failure of this run's job.
// Older ones go: a script that fails every night is one card, its newest
// failure, and the nights are in its thread (DECISIONS 384).
func (r *reducer) failedLater(run RunRow, at time.Time) (newer bool) {
	if c, ok := r.m.Chat(run.Provider, run.BotID, run.ChatID); !ok || c.Kind != ChatKindJob {
		return false
	}
	for _, in := range r.m.ActiveInterrupts(run.Provider, run.BotID) {
		if in.Kind != KindFailedRun || isFailing(in) || r.chatOfRun(in.RunID) != run.ChatID {
			continue
		}
		if in.CreatedAt.After(at) {
			newer = true
			continue
		}
		r.clear(in, "failed_again", at)
	}
	return newer
}

// otherJob is true for the failure of another job than this run's: that the
// clean-up went well says nothing about the backup (DECISIONS 353).
func (r *reducer) otherJob(run RunRow, failed InterruptRow) bool {
	was, ok := r.m.Run(failed.RunID)
	if !ok || was.ChatID == "" || was.ChatID == run.ChatID {
		return false
	}
	c, ok := r.m.Chat(was.Provider, was.BotID, was.ChatID)
	return ok && c.Kind == ChatKindJob
}

// links records http(s) links of runs that have no receipt as artifacts (ARCHITECTURE 8.3).
func (r *reducer) links(runID string, f fact.Fact) {
	if run, _ := r.m.Run(runID); run.Source == "receipt" {
		return
	}
	for _, l := range f.Links {
		r.artifact(ArtifactRow{RunID: runID, Kind: "link", URL: l.URL, Title: l.Title, Context: l.Context, Source: ArtifactFromMessage, At: f.At})
	}
}

// artifact records what a run made or linked, once per run and address. A
// report that names a link the run's words already showed makes it the
// report's: its kind and title, the link's line kept (DECISIONS 152).
func (r *reducer) artifact(a ArtifactRow) {
	a.ID = ID("art", a.RunID, a.URL)
	cur, ok := r.m.Artifact(a.ID)
	switch {
	case !ok:
	case a.Source == ArtifactFromReceipt && cur.Source != ArtifactFromReceipt:
		if a.Title == "" {
			a.Title = cur.Title
		}
		a.Context, a.At = cur.Context, cur.At
	default:
		return
	}
	r.emit(Event{Type: EvArtifactFound, Artifact: &a})
}

// askSeen raises or clears the interrupt for an entry that is an ask (DECISIONS 032).
func (r *reducer) askSeen(f fact.Fact, entryID, runID string) {
	if f.Ask == nil {
		return
	}
	p, bot := r.in.Provider, r.in.BotID
	id := AskInterruptID(p, bot, entryID)
	cur, exists := r.m.Interrupt(id)
	switch {
	case !f.Ask.Open && exists && cur.State == IntDismissed:
		// Dismissed in Semper, now answered or closed in the provider: the run may carry on.
		r.maybeResume(cur.RunID)
	case !f.Ask.Open && exists && cur.Active():
		resolution := "by_provider"
		if cur.State == IntResolving { // Semper's own answer was in flight
			resolution = "answered"
			if f.Ask.Answer == "" {
				resolution = "skipped"
			}
		}
		switch f.Ask.Kind {
		case fact.AskPermission:
			switch f.Ask.Status { // the provider, or the adapter, knows how it ended
			case "approved", "denied", "expired":
				resolution = f.Ask.Status
			}
		case fact.AskEmailDraft:
			if cur.State == IntResolving && f.Ask.Status == "sent" {
				resolution = "sent"
			}
		case fact.AskSignIn, fact.AskSecret: // Semper's own answer shows as submitted, or as the secret given
			if cur.State == IntResolving && (f.Ask.Kind == fact.AskSecret || f.Ask.Status == "submitted") {
				resolution = "answered"
			} else {
				resolution = "by_provider"
			}
		}
		at := r.in.At
		if resolution == "expired" && f.Ask.ExpiresAt != nil && f.Ask.ExpiresAt.Before(at) {
			at = *f.Ask.ExpiresAt // it ended at its deadline, not when Semper read it
		}
		r.clear(cur, resolution, at)
		r.maybeResume(cur.RunID)
	case f.Ask.Open && !exists:
		in := InterruptRow{
			ID: id, Kind: KindApproval, RunID: runID, Title: askTitle(f.Ask), Details: details(f.Ask),
			Resolvable: f.Ask.Resolvable, CreatedAt: f.At, ApprovalEntryID: entryID,
			ApprovalRequestID: f.Ask.RequestID, ApprovalKind: f.Ask.Kind,
		}
		// The provider gives up at its own deadline (Hermes: 300 s, fails
		// closed). An ask without one waits as long as the provider does
		// (Claude Managed Agents, DECISIONS 066), so it never expires; drafts
		// and connect requests keep their 24 h (DECISIONS 035).
		if f.Ask.HardDeadline() {
			d := *f.Ask.ExpiresAt
			in.DeadlineAt = &d
		}
		r.raise(in)
		if runID != "" {
			r.setState(runID, RunWaitingHuman, "an ask is open")
		}
	}
}

// ExpiringAsk reports whether an ask stops counting 24 h after it was made
// (DECISIONS 032, 035): unsent email drafts and connect requests.
func ExpiringAsk(in InterruptRow) bool {
	return in.Kind == KindApproval && (in.ApprovalKind == fact.AskEmailDraft || in.ApprovalKind == fact.AskConnect)
}

// AskExpiry is when an open ask stops counting, if it does: 24 h after an
// unsent email draft or connect request was made (DECISIONS 035), or the
// deadline of a shared permission or choice ask whose provider gives up then
// (Hermes Agent, DECISIONS 058).
func AskExpiry(in InterruptRow) (time.Time, bool) {
	switch {
	case ExpiringAsk(in):
		return in.CreatedAt.Add(AskLifetime), true
	case in.Kind == KindApproval && in.DeadlineAt != nil && (in.ApprovalKind == fact.AskPermission || in.ApprovalKind == fact.AskChoice):
		return *in.DeadlineAt, true
	}
	return time.Time{}, false
}

// DeadlineHard reports whether an item's deadline is the provider's own: it
// gives up then, and Semper ends the item at it (AskExpiry). The app must
// not call any other one past it expired (DECISIONS 273).
func DeadlineHard(in InterruptRow) bool {
	if in.DeadlineAt == nil {
		return false
	}
	due, ok := AskExpiry(in)
	return ok && due.Equal(*in.DeadlineAt)
}

// expireAsks ends the bot's asks that a newer entry shows are past their
// expiry. It uses entry times only, so how Semper's reads were batched does not matter.
func (r *reducer) expireAsks(at time.Time) {
	for _, in := range r.m.ActiveInterrupts(r.in.Provider, r.in.BotID) {
		if due, ok := AskExpiry(in); ok && !at.Before(due) {
			r.clear(in, "expired", due)
			r.maybeResume(in.RunID)
		}
	}
}

func (r *reducer) raise(in InterruptRow) {
	if _, exists := r.m.Interrupt(in.ID); exists {
		return
	}
	if in.Provider == "" {
		in.Provider = r.in.Provider
	}
	if in.BotID == "" {
		in.BotID = r.in.BotID
	}
	if in.Details == nil {
		in.Details = []Detail{}
	}
	in.State = IntOpen
	r.emit(Event{Type: EvInterruptRaised, Interrupt: &in})
	r.touch(in.BotID)
}

// clear resolves an interrupt at a time: the entry's time when an entry
// caused it, the timer's due time, or the input's time when nothing better is known.
func (r *reducer) clear(in InterruptRow, resolution string, at time.Time) {
	in.State, in.Resolution, in.ResolvedAt = IntResolved, resolution, &at
	if resolution == "expired" {
		in.State = IntExpired
	}
	r.emit(Event{Type: EvInterruptCleared, Interrupt: &in, Reason: resolution})
	r.touch(in.BotID)
}

func (r *reducer) clock() {
	c := r.in.Clock
	switch c.Reason {
	case ClockQuiet:
		run, ok := r.m.Run(c.RunID)
		if !ok || run.State != RunRunning {
			return
		}
		closeAt := run.LastActivityAt.Add(QuietCloseFor(run.Provider))
		if closeAt.After(r.in.At) {
			return // new activity moved the deadline: a later timer handles it
		}
		r.quiet(run, closeAt)
	case ClockAskExpiry:
		if in, ok := r.m.Interrupt(c.InterruptID); ok && in.Active() {
			r.clear(in, "expired", c.Due)
			r.maybeResume(in.RunID)
		}
	case ClockSnooze:
		in, ok := r.m.Interrupt(c.InterruptID)
		// Not snoozed any more, or snoozed again until another time: that timer handles it.
		if !ok || in.State != IntSnoozed || in.SnoozedUntil == nil || !in.SnoozedUntil.Equal(c.Due) {
			return
		}
		in.State, in.SnoozedUntil = IntOpen, nil
		r.emit(Event{Type: EvInterruptUpdated, At: c.Due, Interrupt: &in, Reason: "snooze ended"})
		r.touch(in.BotID)
	case ClockWindow:
		r.windowDue(c)
	case ClockHealth:
		r.touch(c.BotID) // a missed window turned 24 h old: refreshBots decides
	case ClockNoteUntil:
		r.noteUntil(c)
	}
}

// roster records the provider's bot list (ARCHITECTURE 6.3: bot.seen, changed, gone).
func (r *reducer) roster() {
	p := r.in.Provider
	seen := newRosterSeen(r.m.Bots(p), r.in.Roster)
	present := map[string]bool{}
	for _, b := range r.in.Roster {
		present[b.ID] = true
		cur, exists := r.m.Bot(p, b.ID)
		next := cur
		next.Provider, next.BotID, next.Gone = p, b.ID, false
		next.Name, next.Title, next.Description = b.Name, b.Title, b.Description
		next.AvatarShape, next.AvatarColor = b.AvatarShape, b.AvatarColor
		next.IsGroup, next.MemberIDs, next.Hidden, next.Running = b.IsGroup, b.MemberIDs, b.Hidden, b.Running
		next.Routines = r.linkRuns(b.ID, cur.Routines, b.Routines)
		if next.MemberIDs == nil {
			next.MemberIDs = []string{}
		}
		if !b.LastActivityAt.IsZero() {
			t := later(timeOr(cur.LastActivityAt), b.LastActivityAt)
			next.LastActivityAt = &t
		}
		if !exists {
			next.Health = HealthIdle
			next.Raw = b.Raw
			r.emit(Event{Type: EvBotSeen, Bot: &next})
		} else if !sameBot(cur, next) {
			next.Raw = b.Raw
			r.emit(Event{Type: EvBotChanged, Bot: &next, Reason: "roster"})
		}
		r.agentUpdates(cur, next, exists, seen)
		r.whyItFails(b.ID)
		r.touch(b.ID)
	}
	for _, b := range r.m.Bots(p) {
		if !present[b.BotID] && !b.Gone {
			b.Gone = true
			r.emit(Event{Type: EvBotGone, Bot: &b})
			r.emitUpdate(UpdateRow{BotID: b.BotID, Kind: UpdateGone, From: b.Name})
		}
	}
}

// linkRuns copies a roster's routines and links each run to the Semper run
// its session started: kept from the bot's routines when known, else looked
// up among the messages Semper read. A provider that says only that a run
// started does not know how it went: one Semper saw fail says so
// (DECISIONS 378).
func (r *reducer) linkRuns(botID string, cur, routines []provider.Routine) []provider.Routine {
	if len(routines) == 0 {
		return nil
	}
	known := map[string]string{}
	for _, rt := range cur {
		for _, run := range rt.Runs {
			if run.RunID != "" {
				known[run.ID] = run.RunID
			}
		}
	}
	out := make([]provider.Routine, len(routines))
	for i, rt := range routines {
		rt.Runs = append([]provider.RoutineRun(nil), rt.Runs...)
		rt.Actions = append([]string(nil), rt.Actions...)
		for j, run := range rt.Runs {
			if run.SessionID == "" {
				continue
			}
			if id := known[run.ID]; id != "" {
				rt.Runs[j].RunID = id
			} else if msg, ok := r.m.SessionMessage(r.in.Provider, botID, run.SessionID); ok {
				rt.Runs[j].RunID = msg.RunID
			}
			if run.State == provider.RunStarted && r.runFailed(rt.Runs[j].RunID) {
				rt.Runs[j].State = provider.RunFailed
			}
			r.startedBy(rt.Runs[j].RunID, rt)
		}
		out[i] = rt
	}
	return out
}

// startedBy names the routine on the run its run started (DECISIONS 216),
// once: the run keeps the routine's name of that time after the routine's
// run leaves the provider's short list or the routine is renamed.
func (r *reducer) startedBy(runID string, rt provider.Routine) {
	if runID == "" {
		return
	}
	run, ok := r.m.Run(runID)
	if !ok || run.StartedBy != nil {
		return
	}
	run.StartedBy = &RunStarter{Kind: StarterRoutine, ID: rt.ID, Name: rt.Name}
	r.emit(Event{Type: EvRunUpdated, Run: &run, Reason: "started by"})
}

func (r *reducer) runFailed(runID string) bool {
	run, ok := r.m.Run(runID)
	return ok && run.State == RunFailed
}

// linkSessions links the bot's routine runs whose session Semper just read,
// and marks those whose turn just failed.
func (r *reducer) linkSessions(botID string) {
	b, ok := r.m.Bot(r.in.Provider, botID)
	if !ok || len(b.Routines) == 0 {
		return
	}
	waiting := false
	for _, rt := range b.Routines {
		for _, run := range rt.Runs {
			waiting = waiting || run.SessionID != "" && (run.RunID == "" || run.State == provider.RunStarted && r.runFailed(run.RunID))
		}
	}
	if !waiting {
		return
	}
	next := r.linkRuns(botID, b.Routines, b.Routines)
	if reflect.DeepEqual(next, b.Routines) {
		return
	}
	b.Routines = next
	r.m.Apply(Event{Bot: &b}) // folded into the bot.changed event refreshBots emits
	r.touch(botID)
}

// sameBot compares what a person can see. The raw record changes on every
// read (counters, previews), so it is not compared.
func sameBot(a, b BotRow) bool {
	a.Raw, b.Raw = nil, nil
	a.LastActivityAt, b.LastActivityAt = nil, nil
	return reflect.DeepEqual(a, b)
}

func (r *reducer) health() {
	p, h := r.in.Provider, r.in.Health
	if h.Health == "gap" {
		at := r.in.At
		msg := MessageRow{Provider: p, BotID: r.in.BotID, EntryID: ID("gap", r.in.BotID, at.Format(time.RFC3339Nano)),
			Role: fact.RoleSystem, Text: "Semper could not read part of this history. It may be incomplete before this point.",
			At: at, AtSource: fact.AtSeen, InputSeq: r.in.Seq}
		r.ensureBot(r.in.BotID, at)
		r.emit(Event{Type: EvMessageRecorded, Message: &msg, Reason: "gap"})
		return
	}
	cur, _ := r.m.Provider(p)
	next := cur
	next.Provider = p
	at := r.in.At
	downID := ID("int", KindProviderDown, string(p))
	// Every open alert that the provider lost its sign-in, oldest first. There
	// is one at most; an older history can hold more (RulesVersion 4 clears them).
	var downs []InterruptRow
	for _, in := range r.m.ActiveInterrupts(p, "") {
		if in.Kind == KindProviderDown {
			downs = append(downs, in)
		}
	}
	sort.SliceStable(downs, func(a, b int) bool { return downs[a].CreatedAt.Before(downs[b].CreatedAt) })
	switch h.Health {
	case "ok":
		if cur.Health == "ok" && len(downs) == 0 {
			return
		}
		if cur.Health != "ok" {
			next.Health, next.Reason, next.Since, next.LastOKAt = "ok", "", &at, &at
			r.emit(Event{Type: EvProviderRecover, ProviderState: &next})
		}
		for _, in := range downs {
			r.clear(in, "recovered", at)
		}
	case "degraded":
		// Nothing for the person to do: the footer and Settings show it, the
		// Inbox does not (DECISIONS 132). An alert already open (a lost
		// sign-in) stays until the provider answers.
		if cur.Health != h.Health || cur.Reason != h.Reason {
			next.Health, next.Reason, next.Since = h.Health, h.Reason, &at
			r.emit(Event{Type: EvProviderDegraded, ProviderState: &next, Reason: h.Reason})
		}
		for _, extra := range downs[min(1, len(downs)):] {
			r.clear(extra, "recovered", at)
		}
	case "asleep":
		// Quiet: the agents sleep and wake when one runs or
		// the person acts. Not degraded, so agents keep their own health,
		// and nothing reaches the Inbox. It is an answer: the sign-in works,
		// so a lost sign-in's alert clears.
		if cur.Health != h.Health || cur.Reason != h.Reason {
			next.Health, next.Reason, next.Since = h.Health, h.Reason, &at
			r.emit(Event{Type: EvProviderAsleep, ProviderState: &next, Reason: h.Reason})
		}
		for _, in := range downs {
			r.clear(in, "recovered", at)
		}
	case "auth_expired":
		title := providerWords(p).authLost
		if cur.Health != h.Health || cur.Reason != h.Reason {
			next.Health, next.Reason, next.Since = h.Health, h.Reason, &at
			r.emit(Event{Type: EvAuthExpired, ProviderState: &next, Reason: h.Reason})
		}
		details := []Detail{{"reason", h.Reason}}
		if len(downs) == 0 {
			in := InterruptRow{ID: downID, Kind: KindProviderDown, Provider: p, Title: title, CreatedAt: at, Details: details}
			if _, raised := r.m.Interrupt(downID); raised { // raised before and cleared: a new id for this outage
				in.ID = ID("int", KindProviderDown, string(p), at.Format(time.RFC3339Nano))
			}
			r.raise(in)
			break
		}
		// The same outage: one alert, in today's words.
		first := downs[0]
		if first.Title != title || !reflect.DeepEqual(first.Details, details) {
			first.Title, first.Details = title, details
			r.emit(Event{Type: EvInterruptUpdated, Interrupt: &first, Reason: h.Health})
		}
		for _, extra := range downs[1:] {
			r.clear(extra, "recovered", at)
		}
	}
	r.allBots = true
}

// ensureBot creates a row for a bot seen in a transcript before the roster.
func (r *reducer) ensureBot(botID string, at time.Time) {
	if _, ok := r.m.Bot(r.in.Provider, botID); ok {
		return
	}
	b := BotRow{Provider: r.in.Provider, BotID: botID, Health: HealthIdle, MemberIDs: []string{}}
	r.emit(Event{Type: EvBotSeen, Bot: &b, Reason: "transcript"})
}

func (r *reducer) bumpActivity(botID string, at time.Time) {
	b, ok := r.m.Bot(r.in.Provider, botID)
	if !ok {
		return
	}
	if b.LastActivityAt != nil && !at.After(*b.LastActivityAt) {
		return
	}
	b.LastActivityAt = &at
	r.m.Apply(Event{Bot: &b}) // folded into the bot.changed event refreshBots emits
}

// refreshBots recomputes health and the open run for every bot this input touched.
func (r *reducer) refreshBots() {
	p := r.in.Provider
	ids := []string{}
	if r.allBots {
		for _, b := range r.m.Bots(p) {
			ids = append(ids, b.BotID)
		}
	} else {
		for id := range r.touched {
			ids = append(ids, id)
		}
	}
	r.refreshBotsOf(p, ids)
	others := make([]string, 0, len(r.elsewhere))
	for op := range r.elsewhere {
		others = append(others, string(op))
	}
	sort.Strings(others)
	for _, op := range others {
		ids := make([]string, 0, len(r.elsewhere[provider.ID(op)]))
		for id := range r.elsewhere[provider.ID(op)] {
			ids = append(ids, id)
		}
		r.refreshBotsOf(provider.ID(op), ids)
	}
}

func (r *reducer) refreshBotsOf(p provider.ID, ids []string) {
	sort.Strings(ids)
	prov, _ := r.m.Provider(p)
	for _, id := range ids {
		cur, ok := r.m.Bot(p, id)
		if !ok {
			continue
		}
		next := cur
		next.OpenRunID = ""
		open, hasOpen := r.m.OpenRun(p, id)
		if hasOpen && open.State != RunSending { // words that wait are no work (DECISIONS 328)
			next.OpenRunID = open.ID
		}
		working := slices.ContainsFunc(r.m.OpenRuns(p, id), func(run RunRow) bool { return run.State == RunRunning })
		next.Health = HealthIdle
		needsYou, missed := false, false
		for _, in := range r.m.ActiveInterrupts(p, id) {
			switch {
			case in.State == IntSnoozed:
			case in.Kind == KindMissedDuty:
				missed = true
			default:
				needsYou = true
			}
		}
		switch {
		case needsYou:
			next.Health = HealthNeedsYou
		case missed || r.missedLately(p, id):
			next.Health = HealthMissed
		case prov.Health == "degraded" || prov.Health == "auth_expired":
			next.Health = HealthDegraded
		case working || next.Running:
			next.Health = HealthWorking
		}
		before, _ := r.baseBot(p, id)
		if !reflect.DeepEqual(before, next) {
			r.emit(Event{Type: EvBotChanged, Bot: &next})
		}
	}
}

// baseBot is the bot row as the last emitted event left it.
func (r *reducer) baseBot(p provider.ID, botID string) (BotRow, bool) {
	for i := len(r.out) - 1; i >= 0; i-- {
		if b := r.out[i].Bot; b != nil && b.Provider == p && b.BotID == botID {
			return *b, true
		}
	}
	if r.m.base != nil {
		return r.m.base.Bot(p, botID)
	}
	return BotRow{}, false
}

func askJSON(a *fact.Ask) json.RawMessage {
	if a == nil {
		return nil
	}
	b, _ := json.Marshal(a)
	return b
}

func askTitle(a *fact.Ask) string {
	if a.Title != "" {
		return a.Title
	}
	switch a.Kind {
	case fact.AskChoice:
		return "Asks you to choose."
	case fact.AskSignIn:
		return "Asks you to sign in."
	case fact.AskSecret:
		return "Asks you for a secret."
	case fact.AskEmailDraft:
		return "Drafted an email for you to send."
	case fact.AskComputer:
		return "Asks you to take over its computer."
	case fact.AskConnect:
		return "Asks you to connect an app."
	}
	return "Needs your approval."
}

func details(a *fact.Ask) []Detail {
	out := make([]Detail, len(a.Details))
	for i, d := range a.Details {
		out[i] = Detail{d.Key, d.Value}
	}
	return out
}

// firstLine is a bot message's first line as plain text, cut at 280
// characters: Semper's guess at a run's summary when it has no receipt. The
// line is markdown, and a summary is read as plain text everywhere, so it
// keeps the words and drops the marks: a heading's or a list item's marker,
// a quote's >, emphasis, inline code's backticks, and a link's or an image's
// target (its words stay).
func firstLine(text string) string {
	line, _, _ := strings.Cut(strings.TrimSpace(text), "\n")
	line = fact.PlainLine(strings.TrimSpace(line))
	if utf8.RuneCountInString(line) > maxSummary {
		line = string([]rune(line)[:maxSummary])
	}
	return line
}

func later(a, b time.Time) time.Time {
	if b.After(a) {
		return b
	}
	return a
}

func timeOr(t *time.Time) time.Time {
	if t == nil {
		return time.Time{}
	}
	return *t
}

// command handles something the person told Semper to do. An unknown command
// kind (from a newer Semper) changes nothing.
func (r *reducer) command() {
	c := r.in.Command
	if c == nil {
		return
	}
	switch c.Kind {
	case CommandDutyUpsert, CommandDutyDelete:
		r.dutyCommand(c)
	case CommandGroupSave, CommandGroupArchive:
		r.groupCommand(c)
	case CommandNotePin, CommandNoteRemove:
		r.noteCommand(c)
	case CommandFavorite:
		r.favoriteCommand(c)
	case CommandAllowAgain:
		r.allowAgain(c)
	case CommandUpdatesSeen:
		r.updatesSeen(c)
	case CommandHookSave, CommandHookState, CommandHookRemove, CommandHookDrop:
		r.hookCommand(c)
	case CommandDevicePair, CommandDeviceRevoke:
		r.deviceCommand(c)
	case CommandSend:
		r.emit(Event{Type: EvSendRequested, Send: &SendRow{Nonce: c.Nonce, ClientRequestID: c.ClientRequestID,
			Provider: r.in.Provider, BotID: r.in.BotID, State: SendQueued, BatchID: c.BatchID, GroupID: c.GroupID,
			ChatID: c.ChatID, Text: c.Text, At: r.in.At, Attachments: c.Attachments, Handoffs: c.Handoffs,
			HookID: c.HookID, HookEventID: c.HookEventID, Suggest: c.Suggest, SuggestionID: c.SuggestionID,
			KeepGoing: c.KeepGoingKind}})
		r.groupUsed(c.GroupID)
		r.notesQueued(c)
		if c.HookID != "" {
			r.hookSent(c)
		}
		r.suggestSent(c)
		r.keepGoingSent(c)
	case CommandKeepGoing:
		r.keepGoingCommand(c)
	case CommandSuggestionDismiss:
		r.dismissSuggestion(c)
	case CommandAnswer:
		if in, ok := r.m.Interrupt(c.InterruptID); ok && (in.State == IntOpen || in.State == IntSnoozed) {
			in.State, in.Error = IntResolving, ""
			r.emit(Event{Type: EvInterruptUpdated, Interrupt: &in})
			r.touch(in.BotID)
		}
		r.emit(Event{Type: EvActionRequested, Action: &ActionRow{Nonce: c.Nonce, ClientRequestID: c.ClientRequestID,
			InterruptID: c.InterruptID, Provider: r.in.Provider, BotID: r.in.BotID, Action: c.Action, State: ActionQueued, Verb: VerbAnswer,
			Client: c.Client, DeviceID: c.DeviceID}})
	case CommandRate:
		if run, ok := r.ratedRun(c); ok && run.Rating != c.Rating {
			run.Rating = c.Rating
			r.emit(Event{Type: EvRunUpdated, Reason: "rated", Run: &run})
		}
	case CommandStop:
		r.verbRequested(c)
		r.keepGoingStopped(c)
	case CommandRoutine:
		r.verbRequested(c)
	case CommandSnooze:
		r.snooze(c)
	case CommandDismiss:
		r.dismiss(c)
	}
}

// verbRequested reports a verb queued for its provider.
func (r *reducer) verbRequested(c *CommandInput) {
	r.emit(Event{Type: EvActionRequested, Action: &ActionRow{Nonce: c.Nonce, ClientRequestID: c.ClientRequestID,
		Provider: r.in.Provider, BotID: r.in.BotID, Action: verbAction(c), State: ActionQueued, Verb: c.Kind, RunID: c.OnRun, RoutineID: c.RoutineID}})
}

// verbAction is what a verb's action events carry as the action: a routine's
// run_now, pause or resume; nothing for the other verbs.
func verbAction(c *CommandInput) string {
	if c.Kind == CommandRoutine {
		return c.Action
	}
	return ""
}

// setAside reports whether Not now or Dismiss may change an interrupt: open
// or snoozed. One with an answer on its way, or already closed, stays as it is.
func setAside(in InterruptRow) bool { return in.State == IntOpen || in.State == IntSnoozed }

// snooze hides an interrupt until the input's time plus the duration (Not
// now, DECISIONS 026). It stays active and comes back on the snooze timer.
func (r *reducer) snooze(c *CommandInput) {
	in, ok := r.m.Interrupt(c.InterruptID)
	if !ok || !setAside(in) || c.Duration <= 0 {
		return
	}
	until := r.in.At.Add(c.Duration)
	in.State, in.SnoozedUntil = IntSnoozed, &until
	r.emit(Event{Type: EvInterruptSnoozed, Interrupt: &in, Reason: "not now"})
	r.touch(in.BotID)
}

// dismiss clears an interrupt in Semper. It answers nothing in the provider,
// so a run that waits on the ask keeps waiting until a read shows it over.
// On a missed deadline it can mark the window done (DECISIONS 026).
func (r *reducer) dismiss(c *CommandInput) {
	in, ok := r.m.Interrupt(c.InterruptID)
	if !ok || !setAside(in) {
		return
	}
	at := r.in.At
	in.State, in.Resolution, in.ResolvedAt = IntDismissed, "dismissed", &at
	if c.MarkDutyMet && in.Kind == KindMissedDuty {
		in.Resolution = "marked_met"
		r.waive(in, at)
	}
	r.emit(Event{Type: EvInterruptCleared, Interrupt: &in, Reason: in.Resolution})
	r.touch(in.BotID)
}

// waive marks the missed window an interrupt names as done: it then counts as
// on time and no longer makes the agent show missed.
func (r *reducer) waive(in InterruptRow, at time.Time) {
	if in.DutyID == "" || in.DutyDueAt == nil {
		return
	}
	w, ok := r.m.Window(in.DutyID, *in.DutyDueAt)
	if !ok || w.State != WindowMissed {
		return
	}
	w.State, w.DecidedAt = WindowWaived, &at
	r.emit(Event{Type: EvDutyWaived, At: at, Window: &w})
}

var sendEvent = map[string]string{SendAccepted: EvSendAccepted, SendHeld: EvSendHeld, SendRejected: EvSendRejected, SendUnknown: EvSendUnknown}

// outboxResult handles how a delivery ended.
func (r *reducer) outboxResult() {
	o := r.in.Outbox
	if o == nil {
		return
	}
	if o.Kind == CommandAnswer {
		r.answerResult(o)
		return
	}
	if verbs[o.Kind] {
		if state := answerState[o.Result]; state != "" {
			r.emit(Event{Type: answerEvent[state], Action: &ActionRow{Nonce: o.Nonce, ClientRequestID: o.ClientRequestID,
				Provider: r.in.Provider, BotID: r.in.BotID, Action: o.Action, State: state, Error: o.Error, Verb: o.Kind, RunID: o.RunID,
				RoutineID: o.RoutineID, Note: o.Note}})
		}
		return
	}
	if o.Kind != "" || sendEvent[o.Result] == "" {
		return // a verb this Semper no longer has: nothing to show
	}
	s, ok := r.m.Send(o.Nonce)
	if !ok {
		s = SendRow{Nonce: o.Nonce, ClientRequestID: o.ClientRequestID, Provider: r.in.Provider, BotID: r.in.BotID, At: r.in.At}
	}
	s.State, s.Error = o.Result, o.Error
	r.emit(Event{Type: sendEvent[o.Result], Send: &s})
	r.notesDelivered(o)
	if s.HookID != "" {
		r.hookSendResult(s, o)
	}
	r.suggestSendResult(s, o)
	if Echoes(r.in.Provider) && (o.Result == SendAccepted || o.Result == SendHeld) {
		r.echo(o.Nonce+":sent", s.Text, "", o.Nonce, s.ChatID, o.Result == SendHeld)
	}
}

var answerState = map[string]string{SendAccepted: ActionDelivered, SendRejected: ActionRejected, SendUnknown: ActionUnknown}

// settledAs is the resolution of an ask an accepted answer closed.
var settledAs = map[string]string{
	provider.AnswerApprove: "approved", provider.AnswerDeny: "denied", provider.AnswerChange: "denied", provider.AnswerSkip: "skipped",
	provider.AnswerDiscard: "discarded", provider.AnswerSendDraft: "answered", provider.AnswerChoose: "answered", provider.AnswerCustom: "answered",
	provider.AnswerSignIn: "answered", provider.AnswerGiveSecret: "answered",
}
var answerEvent = map[string]string{ActionDelivered: EvActionDelivered, ActionRejected: EvActionRejected, ActionUnknown: EvActionUnknown}

// answerResult reports an answer's delivery. A delivered answer waits for a
// read to show it; a refused or unconfirmed one puts the ask back, with why.
func (r *reducer) answerResult(o *OutboxInput) {
	state := answerState[o.Result]
	if state == "" {
		return
	}
	r.emit(Event{Type: answerEvent[state], Action: &ActionRow{Nonce: o.Nonce, ClientRequestID: o.ClientRequestID,
		InterruptID: o.InterruptID, Provider: r.in.Provider, BotID: r.in.BotID, Action: o.Action, State: state, Error: o.Error,
		Verb: VerbAnswer, Note: o.Note, Client: o.Client, DeviceID: o.DeviceID}})
	if state == ActionDelivered {
		if Echoes(r.in.Provider) {
			// The answer as the person gave it, in the asking run's thread,
			// before the ask closes (DECISIONS 175).
			// The answer stays in the chat that asked (DECISIONS 334).
			replyTo, chat := "", ""
			if in, ok := r.m.Interrupt(o.InterruptID); ok {
				replyTo, chat = in.ApprovalEntryID, r.chatOfRun(in.RunID)
			}
			text := o.Text
			if strings.TrimSpace(text) == "" {
				text = "Answered."
			}
			r.echo(o.Nonce+":answer", text, replyTo, "", chat, o.Note == NoteHeld)
		}
		// No read is known to show this answer: the provider taking it closes
		// the ask (DECISIONS 081). Every other answer waits for a read.
		if in, ok := r.m.Interrupt(o.InterruptID); ok && o.Settles && in.Active() {
			r.clear(in, settledAs[o.Action], r.in.At)
			r.maybeResume(in.RunID)
		}
		return
	}
	if in, ok := r.m.Interrupt(o.InterruptID); ok && o.Gone && state == ActionRejected && in.Active() {
		// The provider no longer has the ask: nothing can answer it now, so
		// it leaves Needs you with the provider's words, never as answered
		// (DECISIONS 286). A later read that still shows it waiting does not
		// raise it again: the interrupt is on record.
		in.Error = o.Error
		r.clear(in, ResolutionGone, r.in.At)
		r.maybeResume(in.RunID)
		return
	}
	if in, ok := r.m.Interrupt(o.InterruptID); ok && in.State == IntResolving {
		in.State, in.Error = IntOpen, o.Error
		r.emit(Event{Type: EvInterruptUpdated, Interrupt: &in})
		r.touch(in.BotID)
	}
}

// ResolutionGone is how an ask ends when the provider answered that it no
// longer has it (DECISIONS 286): not answered, not expired by a deadline.
const ResolutionGone = "gone"

// echoes are the providers whose agents keep no transcript Semper reads:
// what Semper delivered to one is the person's message in its thread, from
// Semper's own record (DECISIONS 175).
var echoes = map[provider.ID]bool{"grokbot-official": true, "claude-duet": true, "openai-dots": true, "meta-muse": true, "rakazo": true, "mcp-agent": true, "local": true}

// Echoes reports whether Semper's own record of a delivery is the person's
// message in the agent's thread.
func Echoes(p provider.ID) bool { return echoes[p] }

// QuietCloseFor is how long a provider's run may go without activity before
// it is settled. An agent that reports to Semper says nothing between its
// check-in and its report, and a Grok Bot run can take a while (DECISIONS 175).
func QuietCloseFor(p provider.ID) time.Duration {
	switch p {
	case "grokbot-official", "claude-duet", "openai-dots", "meta-muse", "rakazo", "mcp-agent", "local": // agents that report to Semper (DECISIONS 175, 198, 353)
		return OfficialQuietClose
	case "semper": // Semper's own bots say when a run ends, and one model turn can take minutes (DECISIONS 340)
		return OfficialQuietClose
	}
	return QuietClose
}

// echo records the person's message to an agent as Semper delivered it or
// holds it: a user message with its own entry id, made from the outbox input,
// so a replay rebuilds it.
func (r *reducer) echo(entryID, text, replyTo, nonce, chat string, held bool) {
	f := fact.Fact{Kind: fact.UserMessage, EntryID: entryID, Role: fact.RoleUser, Text: text, At: r.in.At, AtSource: fact.AtSeen,
		Trigger: fact.TriggerUser, ClientNonce: nonce, ReplyToID: replyTo}
	if chat != "" {
		f.Chat = &fact.Chat{ID: chat}
	}
	r.fact(f, entryID, held)
}

// pickedUp marks the held messages an agent picked up as delivered, with
// the pickup's time (DECISIONS 300), and a held send among them as accepted
// (DECISIONS 175). A message is handed over once: one no longer held is
// left as it is.
func (r *reducer) pickedUp(f fact.Fact, chat string) {
	if len(f.Delivered) > 0 {
		r.takeWaiting(f, chat)
	}
	p, bot := r.in.Provider, r.in.BotID
	took := false
	for _, id := range f.Delivered {
		msg, ok := r.m.Message(p, bot, id)
		if !ok || !msg.Held {
			continue
		}
		msg.Held, msg.HandedAt, took = false, f.At, true
		nonce, isSend := strings.CutSuffix(id, ":sent")
		s, known := r.m.Send(nonce)
		known = known && isSend && s.Provider == p && s.BotID == bot
		if known {
			r.moveToPickup(&msg, &s, f, chat)
		}
		r.emit(Event{Type: EvMessageRecorded, Message: &msg, Reason: "picked up"})
		if known && s.State == SendHeld {
			s.State = SendAccepted
			r.emit(Event{Type: EvSendAccepted, Send: &s, Reason: "picked up"})
		}
	}
	if run, ok := r.openRunIn(p, bot, chat); ok && took && run.State == RunSending {
		run.State, run.LastActivityAt = RunRunning, later(run.LastActivityAt, f.At)
		r.emit(Event{Type: EvRunStateChanged, Run: &run, Reason: "picked up"})
	}
}

// moveToPickup puts a message that waited past the end of its run in the run
// where the agent picks it up: the open one, or one it opens (DECISIONS 306).
// What the agent reported before that is not an answer to it. A run the agent
// never spoke in was only the message waiting: it goes on from here. A
// message picked up while its run is open stays, and so does an answer to a
// question. Words for no chat in particular go to the chat that takes them
// (DECISIONS 334): the run they waited in is over when nothing is left in it.
func (r *reducer) moveToPickup(msg *MessageRow, s *SendRow, f fact.Fact, chat string) {
	old, ok := r.m.Run(msg.RunID)
	if !ok || old.Open() && old.ChatID == chat {
		return
	}
	if old.ChatID == chat && old.Summary == "" && len(old.Receipt) == 0 {
		if _, busy := r.openRunIn(r.in.Provider, r.in.BotID, chat); !busy {
			old.State, old.ClosedAt, old.LastActivityAt = RunRunning, nil, later(old.LastActivityAt, f.At)
			r.emit(Event{Type: EvRunUpdated, Run: &old, Reason: "picked up"})
		}
		return
	}
	run := r.runFor(fact.Fact{Kind: fact.UserMessage, Trigger: fact.TriggerUser, At: f.At}, msg.EntryID, s, false, chat)
	old.MessageCount--
	r.emit(Event{Type: EvRunUpdated, Run: &old, Reason: "picked up later"})
	if old.MessageCount == 0 && old.Open() {
		r.close(old, RunSettled, f.At, "its words went to a chat")
	}
	run.LastActivityAt, run.LastEntryID = later(run.LastActivityAt, f.At), msg.EntryID
	run.MessageCount++
	r.emit(Event{Type: EvRunUpdated, Run: &run})
	msg.RunID, s.RunID = run.ID, run.ID
	joined := *s
	r.emit(Event{Type: EvSendJoined, Send: &joined, Reason: "picked up"})
	r.suggestMoved(s.Nonce, run.ID)
}

// needsDetails are the details of the question a blocked receipt raises:
// its summary, then what the normalizer adds (DECISIONS 202).
func needsDetails(summary string, more []fact.Detail) []Detail {
	d := []Detail{{"summary", summary}}
	for _, m := range more {
		d = append(d, Detail{m.Key, m.Value})
	}
	return d
}
