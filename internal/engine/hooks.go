package engine

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/dalton-hq/semper/internal/hook"
	"github.com/dalton-hq/semper/internal/provider"
)

// Hooks, phase 1 (DECISIONS 218): a hook is a
// source (a mailbox, or a webhook), a rule, one agent and a note. Saving,
// turning on, pausing and removing are command inputs; each event a rule
// matched is a provider input carrying the event. The reducer matches again
// with the hooks as they are at that input and decides (internal/hook), so
// a replay rebuilds every hook, event and decision and sends nothing: the
// sends themselves are commands the hooks reactor records after commit.

// Hook commands.
const (
	CommandHookSave   = "hook_save"
	CommandHookState  = "hook_state"
	CommandHookRemove = "hook_remove"
	CommandHookDrop   = "hook_event_drop" // the person drops waiting events: nothing is sent
)

// Hook input types: a provider input with Hook set.
const (
	HookInputEvent   = "event"   // a source saw an event a rule matched
	HookInputFailed  = "failed"  // a fire Semper could not queue, and why
	HookInputMailbox = "mailbox" // a mailbox signed out, or is back
)

// Who sent a hook's message.
const (
	FiredByHook   = "hook"   // under the hook's standing consent
	FiredByPerson = "person" // the person's click on a waiting event
)

// Why a hook paused.
const (
	PausedByPerson = "person"
	PausedAll      = "all"
	PausedBurst    = "burst"
	PausedFailures = "failures"
)

// KindHook is the interrupt kind for hooks, with one face each.
const KindHook = "hook"

// Hook interrupt faces.
const (
	HookFaceConfirm = "confirm" // one of the first matches waits for a click
	HookFaceHeld    = "held"    // held events wait: not verified, late, over a limit
	HookFacePaused  = "paused"  // the hook paused itself
	HookFaceFailed  = "failed"  // a send failed
	HookFaceMailbox = "mailbox" // a mailbox is signed out
)

// Mailbox health, as the watcher reports it.
const (
	MailboxOK        = "ok"
	MailboxSignedOut = "signed_out"
)

var (
	// ErrStaleHook refuses an edit made on an older version of a hook.
	ErrStaleHook = errors.New("the hook changed since it was read")
	// ErrHookRemoved refuses a change to a removed hook.
	ErrHookRemoved = errors.New("the hook was removed")
)

// HookCommand is a hook as the person saved it, a state change, a removal
// or a drop. A saved hook's agent is the input's provider and bot.
type HookCommand struct {
	ID       string      `json:"id"`
	Name     string      `json:"name,omitempty"`
	Kind     string      `json:"kind,omitempty"`
	SourceID string      `json:"source_id,omitempty"`
	Rule     hook.Rule   `json:"rule"`
	Note     string      `json:"note,omitempty"`
	Include  string      `json:"include,omitempty"`
	Limits   hook.Limits `json:"limits"`
	// hook_state: on, paused or off; All pauses every hook at once.
	State string `json:"state,omitempty"`
	All   bool   `json:"all,omitempty"`
	// hook_event_drop: the waiting events to drop.
	EventIDs []string `json:"event_ids,omitempty"`
}

// HookInput is what a source, the door or the hooks reactor saw.
type HookInput struct {
	Type  string      `json:"type"`
	Event *hook.Event `json:"event,omitempty"`
	// failed: the event whose fire could not be queued, and why.
	EventID string `json:"event_id,omitempty"`
	HookID  string `json:"hook_id,omitempty"`
	Reason  string `json:"reason,omitempty"`
	// mailbox: which, its address, and its health.
	MailboxID string `json:"mailbox_id,omitempty"`
	Address   string `json:"address,omitempty"`
	Health    string `json:"health,omitempty"`
}

// HookRow is one row of hooks.
type HookRow struct {
	ID                string      `json:"id"`
	Name              string      `json:"name"`
	Kind              string      `json:"kind"`
	SourceID          string      `json:"source_id,omitempty"`
	Rule              hook.Rule   `json:"rule"`
	Provider          provider.ID `json:"provider"`
	BotID             string      `json:"bot_id"`
	Note              string      `json:"note"`
	Include           string      `json:"include"`
	Limits            hook.Limits `json:"limits"`
	Position          int         `json:"position"`
	State             string      `json:"state"`
	PausedReason      string      `json:"paused_reason,omitempty"`
	ConfirmationsLeft int         `json:"confirmations_left"`
	Failures          int         `json:"failures"`
	ConsentSeq        int64       `json:"consent_seq,omitempty"`
	Version           string      `json:"version"`
	CreatedAt         time.Time   `json:"created_at"`
	UpdatedAt         time.Time   `json:"updated_at"`
	LastFiredAt       *time.Time  `json:"last_fired_at,omitempty"`
	Removed           bool        `json:"removed,omitempty"`
}

// Gate is what hook.Decide needs of this hook.
func (h HookRow) Gate() hook.Gate {
	return hook.Gate{State: h.State, ConfirmationsLeft: h.ConfirmationsLeft, Limits: h.Limits, AnyThread: h.Rule.AnyThread}
}

// HookEventRow is one row of hook_events: one matched event, and what
// Semper decided.
type HookEventRow struct {
	EventID     string     `json:"event_id"`
	HookID      string     `json:"hook_id"`
	HookVersion string     `json:"hook_version"`
	Kind        string     `json:"kind"`
	SourceID    string     `json:"source_id"`
	From        string     `json:"from,omitempty"`
	Subject     string     `json:"subject,omitempty"`
	ReceivedAt  *time.Time `json:"received_at,omitempty"`
	SeenAt      time.Time  `json:"seen_at"`
	Decision    string     `json:"decision"`
	Reason      string     `json:"reason,omitempty"`
	AlsoMatched []string   `json:"also_matched"`
	Event       hook.Event `json:"event"`
	FireNonce   string     `json:"fire_nonce,omitempty"`
	FiredBy     string     `json:"fired_by,omitempty"`
	FiredAt     *time.Time `json:"fired_at,omitempty"`
	Failed      string     `json:"failed,omitempty"`
	DroppedAt   *time.Time `json:"dropped_at,omitempty"`
	InputSeq    int64      `json:"input_seq"`
}

// Waiting reports whether the event waits for the person: a first match or
// a held one, not sent and not dropped.
func (e HookEventRow) Waiting() bool {
	return (e.Decision == hook.Confirm || e.Decision == hook.Held) && e.FireNonce == "" && e.DroppedAt == nil
}

// fired reports whether the event went, or is to go, to the agent: it counts
// toward the limits.
func (e HookEventRow) fired() bool { return e.Decision == hook.Fire || e.FireNonce != "" }

// HookRef names what a hook interrupt is about.
type HookRef struct {
	Face      string   `json:"face"`
	HookID    string   `json:"hook_id,omitempty"`
	EventIDs  []string `json:"event_ids,omitempty"`
	MailboxID string   `json:"mailbox_id,omitempty"`
}

// HookEventID is an event's id: the same source and key are the same event.
func HookEventID(sourceID, key string) string { return ID("hev", sourceID, key) }

// HookID is a new hook's id, from the command that first saved it.
func HookID(commandID string) string { return ID("hook", commandID) }

// FireID is a send's client request id for one event: a second submit for
// the same event records nothing (ARCHITECTURE 10).
func FireID(hookID, eventID string) string { return ID("fire", hookID, eventID) }

// FireNonce is the send's nonce for a fire: a UUID made from the fire id,
// so it has the shape providers take as an idempotency key and a replay
// derives the same run id.
func FireNonce(fireID string) string {
	b := sha256.Sum256([]byte(fireID))
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}

// hookVersion hashes what a person edits, so an edit made on an older
// version is refused.
func hookVersion(h HookRow) string {
	b, _ := json.Marshal(struct {
		Name, Kind, SourceID, Note, Include, Provider, BotID, State string
		Rule                                                        hook.Rule
		Limits                                                      hook.Limits
		Removed                                                     bool
	}{h.Name, h.Kind, h.SourceID, h.Note, h.Include, string(h.Provider), h.BotID, h.State, h.Rule, h.Limits, h.Removed})
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:8])
}

// ---- reducer ----

func (r *reducer) emitHook(typ, reason string, h HookRow) {
	h.Version = hookVersion(h)
	r.emit(Event{Type: typ, Reason: reason, Hook: &h})
	r.touchBot(h.Provider, h.BotID)
}

func (r *reducer) emitHookEvent(typ string, e HookEventRow) {
	r.emit(Event{Type: typ, HookEvent: &e})
}

// hookCommand handles a save, a state change, a removal or a drop. It checks
// only what it needs, so a stricter API later never drops a hook on replay.
func (r *reducer) hookCommand(c *CommandInput) {
	hc := c.Hook
	if hc == nil {
		return
	}
	if c.Kind == CommandHookState && hc.All {
		for _, h := range r.m.Hooks() {
			if !h.Removed && h.State == hook.StateOn {
				h.State, h.PausedReason, h.UpdatedAt = hook.StatePaused, PausedAll, r.in.At
				r.emitHook(EvHookStateChanged, PausedAll, h)
			}
		}
		return
	}
	if c.Kind == CommandHookDrop {
		r.hookDrop(hc.EventIDs)
		return
	}
	if hc.ID == "" {
		return
	}
	h, exists := r.m.Hook(hc.ID)
	if exists && h.Removed {
		return
	}
	switch c.Kind {
	case CommandHookSave:
		r.hookSave(hc, h, exists)
	case CommandHookState:
		if !exists || h.State == hc.State {
			return
		}
		switch hc.State {
		case hook.StateOn:
			h.ConsentSeq, h.PausedReason, h.Failures = r.in.Seq, "", 0
			r.clearHookFaces(h.ID, "turned_on", HookFacePaused, HookFaceFailed)
		case hook.StatePaused:
			h.PausedReason = PausedByPerson
		case hook.StateOff:
			h.PausedReason = ""
		default:
			return
		}
		h.State, h.UpdatedAt = hc.State, r.in.At
		r.emitHook(EvHookStateChanged, PausedByPerson, h)
	case CommandHookRemove:
		if !exists {
			return
		}
		for _, e := range r.m.WaitingHookEvents(h.ID) {
			at := r.in.At
			e.DroppedAt = &at
			r.emitHookEvent(EvHookEventDropped, e)
		}
		r.clearHookFaces(h.ID, "hook_removed")
		h.Removed, h.State, h.UpdatedAt = true, hook.StateOff, r.in.At
		r.emitHook(EvHookRemoved, "", h)
	}
}

func (r *reducer) hookSave(hc *HookCommand, h HookRow, exists bool) {
	before := h
	if !exists {
		pos := 0
		for _, o := range r.m.Hooks() {
			if o.Position >= pos {
				pos = o.Position + 1
			}
		}
		h = HookRow{ID: hc.ID, Kind: hc.Kind, State: hook.StateOff, ConfirmationsLeft: hook.Confirmations, Position: pos, CreatedAt: r.in.At}
	}
	h.Name, h.SourceID, h.Rule, h.Note = strings.TrimSpace(hc.Name), hc.SourceID, hc.Rule.Clean(), strings.TrimSpace(hc.Note)
	if r.in.Provider != "" {
		h.Provider, h.BotID = r.in.Provider, r.in.BotID
	}
	h.Include = hc.Include
	if h.Include != hook.IncludeWhole && h.Include != hook.IncludeWhoAndWhat {
		h.Include = hook.IncludeFirstLines
	}
	h.Limits = hc.Limits.Clamp()
	if h.Kind == hook.KindWebhook {
		h.SourceID = ""
	}
	// A change to what is matched, where it goes or what is sent asks for
	// the first clicks again.
	if exists && (!sameRule(before.Rule, h.Rule) || before.Provider != h.Provider || before.BotID != h.BotID ||
		before.Note != h.Note || before.Include != h.Include || before.SourceID != h.SourceID) {
		h.ConfirmationsLeft = hook.Confirmations
	}
	if exists && (before.Provider != h.Provider || before.BotID != h.BotID) {
		r.touchBot(before.Provider, before.BotID)
	}
	h.UpdatedAt = r.in.At
	r.emitHook(EvHookSaved, "", h)
}

func sameRule(a, b hook.Rule) bool {
	x, _ := json.Marshal(a.Clean())
	y, _ := json.Marshal(b.Clean())
	return string(x) == string(y)
}

// hookDrop drops waiting events. Skipping one of the first matches is a
// click, so it counts toward them.
func (r *reducer) hookDrop(ids []string) {
	for _, id := range ids {
		e, ok := r.m.HookEvent(id)
		if !ok || !e.Waiting() {
			continue
		}
		at := r.in.At
		e.DroppedAt = &at
		r.emitHookEvent(EvHookEventDropped, e)
		if h, ok := r.m.Hook(e.HookID); ok && e.Decision == hook.Confirm && h.ConfirmationsLeft > 0 {
			h.ConfirmationsLeft--
			h.UpdatedAt = r.in.At
			r.emitHook(EvHookUpdated, "skipped", h)
		}
		r.eventSettled(e, "dropped")
	}
}

// hookInput handles what a source, the door or the hooks reactor saw.
func (r *reducer) hookInput() {
	in := r.in.Hook
	switch in.Type {
	case HookInputEvent:
		if in.Event != nil {
			r.hookEvent(*in.Event)
		}
	case HookInputFailed:
		e, ok := r.m.HookEvent(in.EventID)
		if !ok {
			return
		}
		r.hookFailed(e, in.Reason)
	case HookInputMailbox:
		r.mailboxHealth(in)
	}
}

// hookEvent matches one event against the hooks as they are now: the first
// in order wins, and Decide says what happens to it.
func (r *reducer) hookEvent(e hook.Event) {
	id := HookEventID(e.SourceID, e.Key)
	if _, dup := r.m.HookEvent(id); dup || e.Key == "" {
		return
	}
	// The first hook that is on and matches wins.
	var winner HookRow
	var also []string
	for _, h := range r.m.Hooks() {
		if h.Removed || h.State != hook.StateOn || h.Kind != e.Kind || !hookSource(h, e) || !hook.Match(h.Kind, h.Rule, e) {
			continue
		}
		if winner.ID == "" {
			winner = h
		} else {
			also = append(also, h.ID)
		}
	}
	decision, reason := hook.Skipped, hook.ReasonRuleChanged
	if winner.ID == "" {
		// The source matched a hook that changed before this input: it was
		// paused, turned off, or its rule changed. The log says which.
		for _, hid := range e.HookIDs {
			if h, ok := r.m.Hook(hid); ok && !h.Removed {
				winner = h
				break
			}
		}
		if winner.ID == "" {
			return
		}
		if hookSource(winner, e) && hook.Match(winner.Kind, winner.Rule, e) {
			decision, reason = hook.Decide(winner.Gate(), e, r.hookCounts(winner.ID, e.From), r.in.At)
		}
	} else {
		decision, reason = hook.Decide(winner.Gate(), e, r.hookCounts(winner.ID, e.From), r.in.At)
	}
	row := HookEventRow{EventID: id, HookID: winner.ID, HookVersion: winner.Version, Kind: e.Kind, SourceID: e.SourceID,
		From: e.From, Subject: e.Subject, SeenAt: r.in.At, Decision: decision, Reason: reason, AlsoMatched: nonNil(also),
		Event: e, InputSeq: r.in.Seq}
	if !e.ReceivedAt.IsZero() {
		t := e.ReceivedAt
		row.ReceivedAt = &t
	}
	r.emitHookEvent(EvHookEventRecorded, row)
	switch decision {
	case hook.Confirm:
		r.raiseConfirm(winner, row)
	case hook.Held:
		if reason == hook.ReasonBurst && winner.State == hook.StateOn {
			winner.State, winner.PausedReason, winner.UpdatedAt = hook.StatePaused, PausedBurst, r.in.At
			r.emitHook(EvHookStateChanged, PausedBurst, winner)
			r.raisePaused(winner, fmt.Sprintf("more than %d matches in %d minutes", hook.BurstMatches, int(hook.BurstWindow.Minutes())))
		}
		r.syncHeld(winner)
	}
}

// hookSource: an email hook listens to its mailbox; a webhook hook is its
// own source.
func hookSource(h HookRow, e hook.Event) bool {
	if h.Kind == hook.KindWebhook {
		return e.SourceID == h.ID
	}
	return e.SourceID == h.SourceID
}

// hookCounts are a hook's fires and matches as of this input (Decide).
func (r *reducer) hookCounts(hookID, from string) hook.Counts {
	at := r.in.At
	var c hook.Counts
	for _, e := range r.m.HookEventsSince("", at.Add(-24*time.Hour)) {
		inHour := e.SeenAt.After(at.Add(-time.Hour))
		if e.fired() && inHour {
			c.AllHour++
		}
		if e.HookID != hookID {
			continue
		}
		if e.fired() {
			c.Day++
			if inHour {
				c.Hour++
				if from != "" && e.From == from {
					c.SenderHour++
				}
			}
		}
		if e.Decision != hook.Skipped && e.SeenAt.After(at.Add(-hook.BurstWindow)) {
			c.Recent++
		}
	}
	return c
}

// hookSent marks a hook's event sent by the send command that carries it.
func (r *reducer) hookSent(c *CommandInput) {
	h, ok := r.m.Hook(c.HookID)
	if !ok {
		return
	}
	if e, ok := r.m.HookEvent(c.HookEventID); ok && e.FireNonce == "" {
		at := r.in.At
		e.FireNonce, e.FiredBy, e.FiredAt, e.Failed = c.Nonce, c.HookBy, &at, ""
		r.emitHookEvent(EvHookEventFired, e)
		if e.Decision == hook.Confirm && h.ConfirmationsLeft > 0 {
			h.ConfirmationsLeft--
		}
		r.eventSettled(e, "sent")
	}
	at := r.in.At
	h.LastFiredAt, h.UpdatedAt = &at, r.in.At
	r.emitHook(EvHookUpdated, "fired", h)
}

// hookSendResult follows a hook's send to its end: a refused or unclear
// delivery is a failure, and MaxFailures in a row pause the hook.
func (r *reducer) hookSendResult(s SendRow, o *OutboxInput) {
	h, ok := r.m.Hook(s.HookID)
	if !ok {
		return
	}
	switch o.Result {
	case SendAccepted, SendHeld:
		if h.Failures > 0 {
			h.Failures = 0
			r.emitHook(EvHookUpdated, "delivered", h)
			r.clearHookFaces(h.ID, "delivered", HookFaceFailed)
		}
	case SendRejected, SendUnknown:
		e, ok := r.m.HookEvent(s.HookEventID)
		if !ok {
			return
		}
		why := o.Error
		if why == "" {
			why = "Semper does not know if the agent got it."
		}
		r.hookFailed(e, why)
	}
}

func (r *reducer) hookFailed(e HookEventRow, why string) {
	h, ok := r.m.Hook(e.HookID)
	if !ok {
		return
	}
	e.Failed = why
	r.emitHookEvent(EvHookEventFailed, e)
	h.Failures++
	h.UpdatedAt = r.in.At
	reason := "failed"
	if h.Failures >= hook.MaxFailures && h.State == hook.StateOn {
		h.State, h.PausedReason = hook.StatePaused, PausedFailures
		reason = PausedFailures
	}
	r.emitHook(EvHookUpdated, reason, h)
	r.syncFailed(h, e, why)
	if reason == PausedFailures {
		r.raisePaused(h, fmt.Sprintf("%d sends failed in a row", h.Failures))
	}
}

// mailboxHealth raises one Inbox item per outage when a mailbox signs out,
// and clears it when it reads again.
func (r *reducer) mailboxHealth(in *HookInput) {
	var active []InterruptRow
	for _, i := range r.m.ActiveHookInterrupts() {
		if i.Hook != nil && i.Hook.Face == HookFaceMailbox && i.Hook.MailboxID == in.MailboxID {
			active = append(active, i)
		}
	}
	switch in.Health {
	case MailboxOK:
		for _, i := range active {
			r.clear(i, "recovered", r.in.At)
		}
	case MailboxSignedOut:
		if len(active) > 0 {
			return
		}
		what := "Make a new app password and sign in again in Settings, Mailboxes. Hooks on it wait until then."
		r.raise(InterruptRow{ID: ID("int", "hook", "mailbox", in.MailboxID, fmt.Sprint(r.in.Seq)), Kind: KindHook,
			Title: fmt.Sprintf("Your mailbox %s is signed out", in.Address), CreatedAt: r.in.At,
			Details: []Detail{{Key: "What to do", Value: what}}, Hook: &HookRef{Face: HookFaceMailbox, MailboxID: in.MailboxID}})
	}
}

// ---- the hook's Inbox items ----

func (r *reducer) agentName(h HookRow) string {
	if b, ok := r.m.Bot(h.Provider, h.BotID); ok && b.Name != "" {
		return b.Name
	}
	return h.BotID
}

func (r *reducer) raiseConfirm(h HookRow, e HookEventRow) {
	title := fmt.Sprintf("%s matched an email from %s. Send it to %s?", h.Name, e.From, r.agentName(h))
	if e.Kind == hook.KindWebhook {
		title = fmt.Sprintf("%s got a delivery. Send it to %s?", h.Name, r.agentName(h))
	}
	d := []Detail{}
	if e.Subject != "" {
		d = append(d, Detail{Key: "Subject", Value: e.Subject})
	}
	d = append(d, Detail{Key: "Why it waits", Value: fmt.Sprintf("The first %d matches of a hook wait for your click.", hook.Confirmations)})
	r.raise(InterruptRow{ID: ID("int", "hook", e.EventID), Kind: KindHook, Provider: h.Provider, BotID: h.BotID, Title: title,
		CreatedAt: r.in.At, Details: d, Hook: &HookRef{Face: HookFaceConfirm, HookID: h.ID, EventIDs: []string{e.EventID}}})
}

func (r *reducer) raisePaused(h HookRow, why string) {
	r.raise(InterruptRow{ID: ID("int", "hook", "paused", h.ID, fmt.Sprint(r.in.Seq)), Kind: KindHook, Provider: h.Provider, BotID: h.BotID,
		Title: fmt.Sprintf("%s paused: %s", h.Name, why), CreatedAt: r.in.At,
		Details: []Detail{{Key: "What to do", Value: "Look at its log, then turn it on again."}}, Hook: &HookRef{Face: HookFacePaused, HookID: h.ID}})
}

var heldWords = map[string]string{
	hook.ReasonNotVerified: "sender not verified", hook.ReasonLate: "arrived while your Mac slept or Semper was off",
	hook.ReasonOverLimit: "over the limit", hook.ReasonDailyCap: "over the daily cap", hook.ReasonBurst: "too many at once",
}

// syncHeld keeps one Inbox item per hook for its held events, with how
// many wait and why; it clears when none waits.
func (r *reducer) syncHeld(h HookRow) {
	var ids []string
	why := map[string]int{}
	for _, e := range r.m.WaitingHookEvents(h.ID) {
		if e.Decision == hook.Held {
			ids = append(ids, e.EventID)
			why[e.Reason]++
		}
	}
	cur, has := r.hookFace(h.ID, HookFaceHeld)
	if len(ids) == 0 {
		if has {
			r.clear(cur, "settled", r.in.At)
		}
		return
	}
	reasons := make([]string, 0, len(why))
	for k := range why {
		reasons = append(reasons, heldWords[k])
	}
	sort.Strings(reasons)
	noun := "emails wait"
	if len(ids) == 1 {
		noun = "email waits"
	}
	if h.Kind == hook.KindWebhook {
		noun = "deliveries wait"
		if len(ids) == 1 {
			noun = "delivery waits"
		}
	}
	title := fmt.Sprintf("%s: %d %s (%s)", h.Name, len(ids), noun, strings.Join(reasons, ", "))
	details := []Detail{{Key: "Sends to", Value: r.agentName(h)}, {Key: "What to do", Value: "Send them, or drop them. Nothing is sent until you choose."}}
	if has {
		if cur.Title == title && strings.Join(cur.Hook.EventIDs, " ") == strings.Join(ids, " ") {
			return
		}
		cur.Title, cur.Details, cur.Hook = title, details, &HookRef{Face: HookFaceHeld, HookID: h.ID, EventIDs: ids}
		r.emit(Event{Type: EvInterruptUpdated, Interrupt: &cur})
		r.touchBot(cur.Provider, cur.BotID)
		return
	}
	r.raise(InterruptRow{ID: ID("int", "hook", "held", h.ID, ids[0]), Kind: KindHook, Provider: h.Provider, BotID: h.BotID, Title: title,
		CreatedAt: r.in.At, Details: details, Hook: &HookRef{Face: HookFaceHeld, HookID: h.ID, EventIDs: ids}})
}

// syncFailed keeps one Inbox item per hook for its failed sends.
func (r *reducer) syncFailed(h HookRow, e HookEventRow, why string) {
	title := fmt.Sprintf("%s could not send to %s", h.Name, r.agentName(h))
	details := []Detail{{Key: "Why", Value: why}, {Key: "What to do", Value: "Open the agent, or send it again from the hook's log."}}
	if cur, has := r.hookFace(h.ID, HookFaceFailed); has {
		ids := cur.Hook.EventIDs
		if !contains(ids, e.EventID) {
			ids = append(append([]string{}, ids...), e.EventID)
		}
		cur.Details, cur.Hook = details, &HookRef{Face: HookFaceFailed, HookID: h.ID, EventIDs: ids}
		if len(ids) > 1 {
			cur.Title = fmt.Sprintf("%s could not send %d times to %s", h.Name, len(ids), r.agentName(h))
		}
		r.emit(Event{Type: EvInterruptUpdated, Interrupt: &cur})
		r.touchBot(cur.Provider, cur.BotID)
		return
	}
	r.raise(InterruptRow{ID: ID("int", "hook", "failed", h.ID, e.EventID), Kind: KindHook, Provider: h.Provider, BotID: h.BotID,
		Title: title, CreatedAt: r.in.At, Details: details, Hook: &HookRef{Face: HookFaceFailed, HookID: h.ID, EventIDs: []string{e.EventID}}})
}

// eventSettled updates the Inbox after a waiting event was sent or dropped.
func (r *reducer) eventSettled(e HookEventRow, resolution string) {
	if in, ok := r.m.Interrupt(ID("int", "hook", e.EventID)); ok && in.Active() {
		r.clear(in, resolution, r.in.At)
	}
	if h, ok := r.m.Hook(e.HookID); ok && e.Decision == hook.Held {
		r.syncHeld(h)
	}
}

// hookFace is the hook's active Inbox item of one face.
func (r *reducer) hookFace(hookID, face string) (InterruptRow, bool) {
	for _, i := range r.m.ActiveHookInterrupts() {
		if i.Hook != nil && i.Hook.HookID == hookID && i.Hook.Face == face {
			return i, true
		}
	}
	return InterruptRow{}, false
}

// clearHookFaces clears a hook's active Inbox items: the faces named, or all.
func (r *reducer) clearHookFaces(hookID, resolution string, faces ...string) {
	for _, i := range r.m.ActiveHookInterrupts() {
		if i.Hook == nil || i.Hook.HookID != hookID || (len(faces) > 0 && !contains(faces, i.Hook.Face)) {
			continue
		}
		r.clear(i, resolution, r.in.At)
	}
}

// ---- writer ----

// RecordHook records a hook command and returns the hook as it is after the
// commit. Checks that need the current hooks run in the writer: an edit
// with a base version must match (ErrStaleHook), a hook to change must
// exist (ErrNotFound) and not be removed (ErrHookRemoved). p and botID are
// the agent of a save.
func (w *Writer) RecordHook(ctx context.Context, p provider.ID, botID string, c CommandInput, baseVersion string) (HookRow, error) {
	switch c.Kind {
	case CommandHookSave, CommandHookState, CommandHookRemove, CommandHookDrop:
	default:
		return HookRow{}, fmt.Errorf("record hook: %q is not a hook command", c.Kind)
	}
	if c.Hook == nil {
		return HookRow{}, errors.New("record hook: no hook")
	}
	hc := c.Hook
	var out HookRow
	err := w.submit(ctx, job{fn: func(tx Tx, at time.Time, evs *[]Event) error {
		cur, exists := tx.Hook(hc.ID)
		switch {
		case c.Kind == CommandHookState && hc.All:
		case c.Kind == CommandHookDrop:
		case hc.ID == "":
			return fmt.Errorf("a hook needs an id: %w", ErrNotFound)
		case !exists && c.Kind != CommandHookSave, !exists && baseVersion != "":
			return fmt.Errorf("hook %s: %w", hc.ID, ErrNotFound)
		case exists && cur.Removed:
			return ErrHookRemoved
		case exists && baseVersion != "" && baseVersion != cur.Version:
			return ErrStaleHook
		}
		in := Input{At: at, Kind: InputCommand, Provider: p, BotID: botID, Command: &c}
		if err := record(tx, in, evs); err != nil {
			return fmt.Errorf("record %s: %w", c.Kind, err)
		}
		out, _ = tx.Hook(hc.ID)
		return tx.Err()
	}})
	return out, err
}

// RecordHookInput records what a source, the door or the hooks reactor saw.
// An event whose id was recorded before records nothing.
func (w *Writer) RecordHookInput(ctx context.Context, h HookInput) error {
	return w.submit(ctx, job{fn: func(tx Tx, at time.Time, out *[]Event) error {
		if h.Type == HookInputEvent {
			if h.Event == nil || h.Event.Key == "" {
				return errors.New("record hook event: no event")
			}
			if _, dup := tx.HookEvent(HookEventID(h.Event.SourceID, h.Event.Key)); dup {
				return tx.Err()
			}
		}
		return record(tx, Input{At: at, Kind: InputProvider, Hook: &h}, out)
	}})
}

// ---- the in-memory view ----

func (m *Model) Hook(id string) (HookRow, bool) {
	if h, ok := m.hooks[id]; ok {
		return h, true
	}
	if m.base != nil {
		return m.base.Hook(id)
	}
	return HookRow{}, false
}

func (m *Model) Hooks() []HookRow {
	byID := map[string]HookRow{}
	if m.base != nil {
		for _, h := range m.base.Hooks() {
			byID[h.ID] = h
		}
	}
	for id, h := range m.hooks {
		byID[id] = h
	}
	out := make([]HookRow, 0, len(byID))
	for _, h := range byID {
		out = append(out, h)
	}
	SortHooks(out)
	return out
}

// SortHooks orders hooks as the first-match rule reads them: by position, then id.
func SortHooks(hs []HookRow) {
	sort.SliceStable(hs, func(i, j int) bool {
		if hs[i].Position != hs[j].Position {
			return hs[i].Position < hs[j].Position
		}
		return hs[i].ID < hs[j].ID
	})
}

func (m *Model) HookEvent(id string) (HookEventRow, bool) {
	if e, ok := m.hookEvents[id]; ok {
		return e, true
	}
	if m.base != nil {
		return m.base.HookEvent(id)
	}
	return HookEventRow{}, false
}

func (m *Model) hookEventsWhere(base []HookEventRow, keep func(HookEventRow) bool) []HookEventRow {
	byID := map[string]HookEventRow{}
	for _, e := range base {
		byID[e.EventID] = e
	}
	for id, e := range m.hookEvents {
		byID[id] = e // changed here: keep only if it still matches
	}
	out := []HookEventRow{}
	for _, e := range byID {
		if keep(e) {
			out = append(out, e)
		}
	}
	sortHookEvents(out)
	return out
}

func sortHookEvents(es []HookEventRow) {
	sort.SliceStable(es, func(i, j int) bool {
		if !es[i].SeenAt.Equal(es[j].SeenAt) {
			return es[i].SeenAt.Before(es[j].SeenAt)
		}
		return es[i].InputSeq < es[j].InputSeq || (es[i].InputSeq == es[j].InputSeq && es[i].EventID < es[j].EventID)
	})
}

func (m *Model) HookEventsSince(hookID string, since time.Time) []HookEventRow {
	var base []HookEventRow
	if m.base != nil {
		base = m.base.HookEventsSince(hookID, since)
	}
	return m.hookEventsWhere(base, func(e HookEventRow) bool {
		return (hookID == "" || e.HookID == hookID) && e.SeenAt.After(since)
	})
}

func (m *Model) WaitingHookEvents(hookID string) []HookEventRow {
	var base []HookEventRow
	if m.base != nil {
		base = m.base.WaitingHookEvents(hookID)
	}
	return m.hookEventsWhere(base, func(e HookEventRow) bool { return e.HookID == hookID && e.Waiting() })
}

func (m *Model) ActiveHookInterrupts() []InterruptRow {
	byID := map[string]InterruptRow{}
	if m.base != nil {
		for _, i := range m.base.ActiveHookInterrupts() {
			byID[i.ID] = i
		}
	}
	for id, i := range m.interrupts {
		if i.Kind == KindHook {
			byID[id] = i
		}
	}
	out := []InterruptRow{}
	for _, k := range sortedKeys(byID) {
		if i := byID[k]; i.Active() {
			out = append(out, i)
		}
	}
	return out
}

// ---- SQLite (migration 0027) ----

const hookCols = `id, name, kind, source_id, rule, provider, bot_id, note, include, limits, position, state, paused_reason,
	confirmations_left, failures, consent_seq, version, created_at, updated_at, last_fired_at, removed`

func scanHook(sc interface{ Scan(...any) error }) (HookRow, error) {
	var h HookRow
	var p, rule, limits string
	var paused sql.NullString
	var consent, fired sql.NullInt64
	var created, updated int64
	var removed int
	if err := sc.Scan(&h.ID, &h.Name, &h.Kind, &h.SourceID, &rule, &p, &h.BotID, &h.Note, &h.Include, &limits, &h.Position, &h.State,
		&paused, &h.ConfirmationsLeft, &h.Failures, &consent, &h.Version, &created, &updated, &fired, &removed); err != nil {
		return HookRow{}, err
	}
	if err := json.Unmarshal([]byte(rule), &h.Rule); err != nil {
		return HookRow{}, fmt.Errorf("hook rule: %w", err)
	}
	if err := json.Unmarshal([]byte(limits), &h.Limits); err != nil {
		return HookRow{}, fmt.Errorf("hook limits: %w", err)
	}
	h.Provider, h.PausedReason, h.ConsentSeq = provider.ID(p), paused.String, consent.Int64
	h.CreatedAt, h.UpdatedAt, h.LastFiredAt, h.Removed = fromMs(created), fromMs(updated), timePtr(fired), removed == 1
	return h, nil
}

func (t *sqlTx) Hook(id string) (HookRow, bool) {
	h, err := scanHook(t.tx.QueryRowContext(t.ctx, `SELECT `+hookCols+` FROM hooks WHERE id = ?`, id))
	return h, t.found(err)
}

func (t *sqlTx) Hooks() []HookRow {
	out, err := queryAll(t.ctx, t.tx, `SELECT `+hookCols+` FROM hooks ORDER BY position, id`, scanHook)
	t.fail(err)
	if out == nil {
		out = []HookRow{}
	}
	return out
}

func (t *sqlTx) applyHook(h *HookRow) error {
	rule, _ := json.Marshal(h.Rule)
	limits, _ := json.Marshal(h.Limits)
	_, err := t.tx.ExecContext(t.ctx, `INSERT INTO hooks (`+hookCols+`) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT (id) DO UPDATE SET name = excluded.name, kind = excluded.kind, source_id = excluded.source_id, rule = excluded.rule,
		provider = excluded.provider, bot_id = excluded.bot_id, note = excluded.note, include = excluded.include, limits = excluded.limits,
		position = excluded.position, state = excluded.state, paused_reason = excluded.paused_reason,
		confirmations_left = excluded.confirmations_left, failures = excluded.failures, consent_seq = excluded.consent_seq,
		version = excluded.version, created_at = excluded.created_at, updated_at = excluded.updated_at,
		last_fired_at = excluded.last_fired_at, removed = excluded.removed`,
		h.ID, h.Name, h.Kind, h.SourceID, string(rule), h.Provider, h.BotID, h.Note, h.Include, string(limits), h.Position, h.State,
		nullStr(h.PausedReason), h.ConfirmationsLeft, h.Failures, sql.NullInt64{Int64: h.ConsentSeq, Valid: h.ConsentSeq != 0},
		h.Version, ms(h.CreatedAt), ms(h.UpdatedAt), msPtr(h.LastFiredAt), boolInt(h.Removed))
	return err
}

const hookEventCols = `event_id, hook_id, hook_version, kind, source_id, from_address, subject, received_at, seen_at, decision, reason,
	also_matched, event, fire_nonce, fired_by, fired_at, failed, dropped_at, input_seq`

func scanHookEvent(sc interface{ Scan(...any) error }) (HookEventRow, error) {
	var e HookEventRow
	var reason, nonce, by, failed sql.NullString
	var received, fired, dropped sql.NullInt64
	var seen int64
	var also string
	var ev []byte
	if err := sc.Scan(&e.EventID, &e.HookID, &e.HookVersion, &e.Kind, &e.SourceID, &e.From, &e.Subject, &received, &seen, &e.Decision,
		&reason, &also, &ev, &nonce, &by, &fired, &failed, &dropped, &e.InputSeq); err != nil {
		return HookEventRow{}, err
	}
	if err := json.Unmarshal([]byte(also), &e.AlsoMatched); err != nil {
		return HookEventRow{}, fmt.Errorf("also matched: %w", err)
	}
	if err := json.Unmarshal(ev, &e.Event); err != nil {
		return HookEventRow{}, fmt.Errorf("hook event: %w", err)
	}
	e.Reason, e.FireNonce, e.FiredBy, e.Failed = reason.String, nonce.String, by.String, failed.String
	e.ReceivedAt, e.SeenAt, e.FiredAt, e.DroppedAt = timePtr(received), fromMs(seen), timePtr(fired), timePtr(dropped)
	return e, nil
}

func (t *sqlTx) HookEvent(id string) (HookEventRow, bool) {
	e, err := scanHookEvent(t.tx.QueryRowContext(t.ctx, `SELECT `+hookEventCols+` FROM hook_events WHERE event_id = ?`, id))
	return e, t.found(err)
}

func (t *sqlTx) HookEventsSince(hookID string, since time.Time) []HookEventRow {
	q, args := `SELECT `+hookEventCols+` FROM hook_events WHERE seen_at > ?`, []any{ms(since)}
	if hookID != "" {
		q, args = q+` AND hook_id = ?`, append(args, hookID)
	}
	out, err := queryAll(t.ctx, t.tx, q+` ORDER BY seen_at, input_seq, event_id`, scanHookEvent, args...)
	t.fail(err)
	return out
}

func (t *sqlTx) WaitingHookEvents(hookID string) []HookEventRow {
	out, err := queryAll(t.ctx, t.tx, `SELECT `+hookEventCols+` FROM hook_events WHERE hook_id = ? AND decision IN ('confirm', 'held')
		AND fire_nonce IS NULL AND dropped_at IS NULL ORDER BY seen_at, input_seq, event_id`, scanHookEvent, hookID)
	t.fail(err)
	return out
}

func (t *sqlTx) ActiveHookInterrupts() []InterruptRow {
	out, err := queryAll(t.ctx, t.tx, `SELECT `+intCols+` FROM interrupts WHERE kind = 'hook' AND state IN ('open', 'snoozed', 'resolving') ORDER BY id`, scanInterrupt)
	t.fail(err)
	return out
}

func (t *sqlTx) applyHookEvent(e *HookEventRow) error {
	also, _ := json.Marshal(nonNil(e.AlsoMatched))
	ev, _ := json.Marshal(e.Event)
	_, err := t.tx.ExecContext(t.ctx, `INSERT INTO hook_events (`+hookEventCols+`) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT (event_id) DO UPDATE SET hook_id = excluded.hook_id, hook_version = excluded.hook_version, kind = excluded.kind,
		source_id = excluded.source_id, from_address = excluded.from_address, subject = excluded.subject, received_at = excluded.received_at,
		seen_at = excluded.seen_at, decision = excluded.decision, reason = excluded.reason, also_matched = excluded.also_matched,
		event = excluded.event, fire_nonce = excluded.fire_nonce, fired_by = excluded.fired_by, fired_at = excluded.fired_at,
		failed = excluded.failed, dropped_at = excluded.dropped_at, input_seq = excluded.input_seq`,
		e.EventID, e.HookID, e.HookVersion, e.Kind, e.SourceID, e.From, e.Subject, msPtr(e.ReceivedAt), ms(e.SeenAt), e.Decision,
		nullStr(e.Reason), string(also), ev, nullStr(e.FireNonce), nullStr(e.FiredBy), msPtr(e.FiredAt), nullStr(e.Failed),
		msPtr(e.DroppedAt), e.InputSeq)
	return err
}

func loadHooks(ctx context.Context, q Queryer, m *Model) error {
	hooks, err := queryAll(ctx, q, `SELECT `+hookCols+` FROM hooks`, scanHook)
	if err != nil {
		return fmt.Errorf("hooks: %w", err)
	}
	for i := range hooks {
		m.Apply(Event{Hook: &hooks[i]})
	}
	evs, err := queryAll(ctx, q, `SELECT `+hookEventCols+` FROM hook_events`, scanHookEvent)
	if err != nil {
		return fmt.Errorf("hook events: %w", err)
	}
	for i := range evs {
		m.Apply(Event{HookEvent: &evs[i]})
	}
	return nil
}

// AllHooks returns every hook that is not removed, in order.
func AllHooks(ctx context.Context, q Queryer) ([]HookRow, error) {
	out, err := queryAll(ctx, q, `SELECT `+hookCols+` FROM hooks WHERE removed = 0 ORDER BY position, id`, scanHook)
	if err != nil {
		return nil, fmt.Errorf("hooks: %w", err)
	}
	return out, nil
}

// HookByID returns one hook, removed ones too.
func HookByID(ctx context.Context, q Queryer, id string) (HookRow, bool, error) {
	h, err := scanHook(q.QueryRowContext(ctx, `SELECT `+hookCols+` FROM hooks WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return HookRow{}, false, nil
	}
	return h, err == nil, err
}

// HookNames maps every hook's id to its name, removed ones too: a run a
// removed hook started still says which.
func HookNames(ctx context.Context, q Queryer) (map[string]string, error) {
	out := map[string]string{}
	rows, err := queryAll(ctx, q, `SELECT id, name FROM hooks`, func(sc interface{ Scan(...any) error }) ([2]string, error) {
		var r [2]string
		return r, sc.Scan(&r[0], &r[1])
	})
	if err != nil {
		return nil, fmt.Errorf("hook names: %w", err)
	}
	for _, r := range rows {
		out[r[0]] = r[1]
	}
	return out, nil
}

// HookEventByID returns one hook event.
func HookEventByID(ctx context.Context, q Queryer, id string) (HookEventRow, bool, error) {
	e, err := scanHookEvent(q.QueryRowContext(ctx, `SELECT `+hookEventCols+` FROM hook_events WHERE event_id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return HookEventRow{}, false, nil
	}
	return e, err == nil, err
}

// RecentHookEvents returns a hook's newest events, newest first.
func RecentHookEvents(ctx context.Context, q Queryer, hookID string, limit int) ([]HookEventRow, error) {
	out, err := queryAll(ctx, q, `SELECT `+hookEventCols+` FROM hook_events WHERE hook_id = ? ORDER BY seen_at DESC, input_seq DESC, event_id LIMIT ?`,
		scanHookEvent, hookID, limit)
	if err != nil {
		return nil, fmt.Errorf("hook events: %w", err)
	}
	return out, nil
}

// UnsentHookFires returns the events decided "fire" seen after since that
// no send carries yet: a crash between the decision and the send.
func UnsentHookFires(ctx context.Context, q Queryer, since time.Time) ([]HookEventRow, error) {
	out, err := queryAll(ctx, q, `SELECT `+hookEventCols+` FROM hook_events WHERE decision = 'fire' AND fire_nonce IS NULL
		AND failed IS NULL AND dropped_at IS NULL AND seen_at > ? ORDER BY seen_at, input_seq`, scanHookEvent, ms(since))
	if err != nil {
		return nil, fmt.Errorf("unsent hook fires: %w", err)
	}
	return out, nil
}

// HookCursor is where a watched folder was read up to (operational: replay
// never touches it).
type HookCursor struct {
	SourceID    string
	Folder      string
	UIDValidity uint32
	LastUID     uint32
}

// ReadHookCursor returns a folder's cursor, or false when it has none yet.
func ReadHookCursor(ctx context.Context, q Queryer, sourceID, folder string) (HookCursor, bool, error) {
	c := HookCursor{SourceID: sourceID, Folder: folder}
	var v, uid int64
	err := q.QueryRowContext(ctx, `SELECT uidvalidity, last_uid FROM hook_cursors WHERE source_id = ? AND folder = ?`, sourceID, folder).Scan(&v, &uid)
	if errors.Is(err, sql.ErrNoRows) {
		return c, false, nil
	}
	c.UIDValidity, c.LastUID = uint32(v), uint32(uid)
	return c, err == nil, err
}

// RecordMail records the events one fetch matched and moves the folder's
// cursor, in one transaction: a crash never skips mail or records it twice.
// An event recorded before records nothing.
func (w *Writer) RecordMail(ctx context.Context, events []hook.Event, cur *HookCursor) error {
	return w.submit(ctx, job{fn: func(tx Tx, at time.Time, out *[]Event) error {
		for i := range events {
			e := events[i]
			if e.Key == "" {
				continue
			}
			if _, dup := tx.HookEvent(HookEventID(e.SourceID, e.Key)); dup {
				continue
			}
			if err := record(tx, Input{At: at, Kind: InputProvider, Hook: &HookInput{Type: HookInputEvent, Event: &e}}, out); err != nil {
				return err
			}
		}
		if cur != nil {
			if err := tx.SetHookCursor(*cur, at); err != nil {
				return fmt.Errorf("set hook cursor: %w", err)
			}
		}
		return tx.Err()
	}})
}

func (t *sqlTx) SetHookCursor(c HookCursor, at time.Time) error {
	_, err := t.tx.ExecContext(t.ctx, `INSERT INTO hook_cursors (source_id, folder, uidvalidity, last_uid, updated_at) VALUES (?, ?, ?, ?, ?)
		ON CONFLICT (source_id, folder) DO UPDATE SET uidvalidity = excluded.uidvalidity, last_uid = excluded.last_uid, updated_at = excluded.updated_at`,
		c.SourceID, c.Folder, int64(c.UIDValidity), int64(c.LastUID), ms(at))
	return err
}

// ForgetHookCursors drops a mailbox's cursors when it is disconnected.
func (w *Writer) ForgetHookCursors(ctx context.Context, sourceID string) error {
	return w.submit(ctx, job{fn: func(tx Tx, _ time.Time, _ *[]Event) error {
		return tx.DeleteHookCursors(sourceID)
	}})
}

func (t *sqlTx) DeleteHookCursors(sourceID string) error {
	_, err := t.tx.ExecContext(t.ctx, `DELETE FROM hook_cursors WHERE source_id = ?`, sourceID)
	return err
}

// HookTally is what a hook's row in the app counts.
type HookTally struct {
	Fired   int // sent, or to be sent, since the time asked
	Waiting int // held or waiting a click
}

// HookTallies counts each hook's fires since since, and what waits.
func HookTallies(ctx context.Context, q Queryer, since time.Time) (map[string]HookTally, error) {
	type row struct {
		id             string
		fired, waiting int
	}
	rows, err := queryAll(ctx, q, `SELECT hook_id,
			SUM(CASE WHEN (decision = 'fire' OR fire_nonce IS NOT NULL) AND seen_at > ? THEN 1 ELSE 0 END),
			SUM(CASE WHEN decision IN ('confirm', 'held') AND fire_nonce IS NULL AND dropped_at IS NULL THEN 1 ELSE 0 END)
		FROM hook_events GROUP BY hook_id`, func(sc interface{ Scan(...any) error }) (row, error) {
		var r row
		err := sc.Scan(&r.id, &r.fired, &r.waiting)
		return r, err
	}, ms(since))
	if err != nil {
		return nil, fmt.Errorf("hook tallies: %w", err)
	}
	out := map[string]HookTally{}
	for _, r := range rows {
		out[r.id] = HookTally{Fired: r.fired, Waiting: r.waiting}
	}
	return out, nil
}

// SendRunID is the run a send landed in, by its nonce: its own run, or the
// open run it joined. "" until it landed.
func SendRunID(ctx context.Context, q Queryer, nonce string) (string, error) {
	var run sql.NullString
	err := q.QueryRowContext(ctx, `SELECT run_id FROM sends WHERE nonce = ?`, nonce).Scan(&run)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return run.String, err
}
