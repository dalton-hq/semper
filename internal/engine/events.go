package engine

import (
	"encoding/json"
	"time"

	"github.com/dalton-hq/semper/internal/fact"
	"github.com/dalton-hq/semper/internal/provider"
)

// Input kinds (ARCHITECTURE 6.1).
type InputKind string

const (
	InputRaw      InputKind = "raw"
	InputRoster   InputKind = "roster"
	InputCommand  InputKind = "command"
	InputClock    InputKind = "clock"
	InputProvider InputKind = "provider"
	InputOutbox   InputKind = "outbox"
)

// Input is one thing Semper learned or was told. Inputs are the source of truth.
type Input struct {
	Seq      int64       `json:"seq"`
	At       time.Time   `json:"at"` // when Semper recorded it: the only clock the reducer sees
	Kind     InputKind   `json:"kind"`
	Provider provider.ID `json:"provider,omitempty"`
	BotID    string      `json:"bot_id,omitempty"`

	Entry   *RawInput      `json:"entry,omitempty"`   // raw
	Roster  []provider.Bot `json:"roster,omitempty"`  // roster
	Clock   *ClockInput    `json:"clock,omitempty"`   // clock
	Health  *HealthInput   `json:"health,omitempty"`  // provider
	Command *CommandInput  `json:"command,omitempty"` // command
	Outbox  *OutboxInput   `json:"outbox,omitempty"`  // outbox
	// provider: a tool's version, as the poller read it (DECISIONS 149).
	Version *VersionInput `json:"version,omitempty"`
	// provider: a stop that started, or a remote one lifted (DECISIONS 180, 181).
	Stop *StopInput `json:"stop,omitempty"`
	// provider: what a hook's source saw, or a hook's send that could not be
	// queued, or a mailbox's sign-in (DECISIONS 218). It names no provider:
	// the hook it matches does.
	Hook *HookInput `json:"hook,omitempty"`
	// provider: a step Keep going could not queue, and why (DECISIONS 288).
	KeepGoing *KeepGoingInput `json:"keep_going,omitempty"`
}

// Command kinds (ARCHITECTURE 10).
const (
	CommandSend       = "send"
	CommandAnswer     = "answer"      // answer an ask (DESIGN 5, DECISIONS 041)
	CommandDutyUpsert = "duty_upsert" // create or change a duty (ARCHITECTURE 8.4)
	CommandDutyDelete = "duty_delete"

	// Local commands: they change an interrupt in Semper and reach no provider
	// (DECISIONS 026). Not now never sends a deny; Dismiss never answers.
	CommandSnooze  = "snooze"
	CommandDismiss = "dismiss"

	// Verbs that act on an agent beyond sending and answering (DECISIONS 077
	// to 079). Each is also the verb its action events carry.
	CommandStop    = "stop"
	CommandRate    = "rate"    // a rating, kept in Semper
	CommandRoutine = "routine" // Run now, Pause or Resume on one routine (DECISIONS 086, 089)
)

// VerbAnswer is the verb of an answer's action events.
const VerbAnswer = "answer"

// verbs are the commands RecordAction takes.
var verbs = map[string]bool{CommandStop: true, CommandRate: true, CommandRoutine: true}

// CommandInput is something the person told Semper to do. The prompt text is
// kept here: inputs are the source of truth.
type CommandInput struct {
	Kind            string `json:"kind"`
	Nonce           string `json:"nonce"`
	ClientRequestID string `json:"client_request_id,omitempty"`
	Text            string `json:"text"`
	ReplyToID       string `json:"reply_to_id,omitempty"`
	// A send: the agent's chat it is for (DECISIONS 334). Empty: none.
	ChatID string `json:"chat_id,omitempty"`

	// A send to several agents at once: the batch it belongs to, and the
	// saved group it went to, if any.
	BatchID string `json:"batch_id,omitempty"`
	GroupID string `json:"group_id,omitempty"`

	// An answer: which ask, and what.
	InterruptID string   `json:"interrupt_id,omitempty"`
	EntryID     string   `json:"entry_id,omitempty"`
	AskKind     string   `json:"ask_kind,omitempty"`
	Action      string   `json:"action,omitempty"` // choose | skip | custom (Text) | approve | deny; routine: run_now | pause | resume
	Values      []string `json:"values,omitempty"`
	// Choose with several picks or in steps: each step as seen, and its picks (DECISIONS 097).
	Steps      []fact.StepAnswer `json:"steps,omitempty"`
	RunID      string            `json:"run_id,omitempty"`     // the provider's run, when it needs one
	RequestID  string            `json:"request_id,omitempty"` // the ask's id at the provider
	Generation *int64            `json:"generation,omitempty"` // the ask's version at the provider
	// Send a draft: the provider's draft object as the person saw it, sent
	// unchanged, or an email as they edited it on screen, and its platform
	//.
	Draft    json.RawMessage `json:"draft,omitempty"`
	Platform string          `json:"platform,omitempty"`
	// An email draft's signature as Semper showed it: the provider's HTML,
	// or empty for none; unset when the send names none.
	ShownSignature *string `json:"shown_signature_html,omitempty"`
	// A sign-in or a secret: the ids of the fields the person
	// filled in, and whether to keep them in the provider's vault. Never a
	// value: the values go from the API to the one call, in memory only.
	Fields         []string `json:"fields,omitempty"`
	SaveInProvider bool     `json:"save_in_provider,omitempty"`

	// A verb (DECISIONS 077 to 079, 089). EntryID is the message a rating is
	// on; Action is what to do with a routine.
	OnRun       string `json:"on_run,omitempty"` // stop, rate: Semper's run id
	Rating      string `json:"rating,omitempty"` // rate: good | not_good
	RoutineID   string `json:"routine_id,omitempty"`
	RoutineName string `json:"routine_name,omitempty"` // as the person saw it

	// Not now: how long, from the input's time. Dismiss: mark a missed
	// deadline as done (its window waived).
	Duration    time.Duration `json:"duration,omitempty"`
	MarkDutyMet bool          `json:"mark_duty_met,omitempty"`

	// A duty to define or delete. The input's provider and bot are its agent.
	Duty *DutyCommand `json:"duty,omitempty"`

	// A saved group to save, archive or restore.
	Group *GroupCommand `json:"group,omitempty"`

	// A pinned note to pin or remove (DECISIONS 110).
	Note *NoteCommand `json:"note,omitempty"`
	// A send: the pinned notes its text carries, for their delivery records.
	NoteIDs []string `json:"note_ids,omitempty"`
	// A send: the files it carries, by id, name and type; never the bytes,
	// which wait in the attachments folder (DECISIONS 133).
	Attachments []fact.Attachment `json:"attachments,omitempty"`
	// A send: where its quotes came from, handed over from other agents (DECISIONS 210).
	Handoffs []Handoff `json:"handoffs,omitempty"`

	// A star or an unstar of an agent or a group (DECISIONS 114).
	Favorite *FavoriteCommand `json:"favorite,omitempty"`

	// A send that asks the agent to suggest tasks, whose reply Semper reads;
	// a send that starts a suggestion, or a suggestion to dismiss (DECISIONS 260).
	Suggest      bool   `json:"suggest,omitempty"`
	SuggestionID string `json:"suggestion_id,omitempty"`

	// A refused kind of call turned back on (DECISIONS 180).
	AllowAgain *AllowAgainCommand `json:"allow_again,omitempty"`

	// updates_seen: every update of an input up to this one is seen (DECISIONS 149).
	SeenThrough int64 `json:"seen_through,omitempty"`

	// A device to pair or revoke (DECISIONS 222).
	Device *DeviceCommand `json:"device,omitempty"`

	// Where the command came from (DECISIONS 207): ClientDesktop,
	// ClientBrowser, ClientCLI, ClientPhone or ClientComputer; empty when not
	// said, as in every command recorded before Semper kept it. For a paired
	// device (DECISIONS 223) the device door sets it from the device's key,
	// never from the request, with the device's id, and on an answer its
	// signature over what it showed.
	Client          string           `json:"client,omitempty"`
	DeviceID        string           `json:"device_id,omitempty"`
	DeviceSignature *DeviceSignature `json:"device_signature,omitempty"`
	// Shown is what the person saw when they gave it, in one line: the
	// ask's question, the run's summary. The API reads it from Semper's own
	// state at the click, for the history (DECISIONS 207).
	Shown string `json:"shown,omitempty"`
	// TogetherID ties the commands given together: one Stop all (DECISIONS
	// 204), or one "Approve these 3" (DECISIONS 206).
	TogetherID string `json:"together_id,omitempty"`
	// A hook to save, turn on, pause, remove, or its waiting events to drop
	// (DECISIONS 218).
	Hook *HookCommand `json:"hook,omitempty"`
	// A send a hook made: the hook, the event it carries, and who sent it
	// (FiredByHook under the hook's standing consent, or FiredByPerson).
	HookID      string `json:"hook_id,omitempty"`
	HookEventID string `json:"hook_event_id,omitempty"`
	HookBy      string `json:"hook_by,omitempty"`
	// A send Keep going made: its step (KeepGoingStep.ID) and the step's
	// kind (DECISIONS 288). A keep_going command carries its switch.
	KeepGoingStep string            `json:"keep_going_step,omitempty"`
	KeepGoingKind string            `json:"keep_going_kind,omitempty"`
	KeepGoing     *KeepGoingCommand `json:"keep_going,omitempty"`
}

// Where a command came from (DECISIONS 207).
const (
	ClientDesktop = "desktop"
	ClientBrowser = "browser"
	ClientCLI     = "cli"
	ClientPhone   = "phone"
)

// DutyCommand is a duty as the person defined it. A delete needs only the id.
type DutyCommand struct {
	ID         string `json:"id"`
	Name       string `json:"name,omitempty"`
	Schedule   string `json:"schedule,omitempty"` // 5-field cron
	TimeZone   string `json:"time_zone,omitempty"`
	GraceMs    int64  `json:"grace_ms,omitempty"`
	LookbackMs int64  `json:"lookback_ms,omitempty"`
	Expect     string `json:"expect,omitempty"` // receipt_ok | any_activity
	Paused     bool   `json:"paused,omitempty"`
}

// OutboxInput is how a delivery ended.
type OutboxInput struct {
	Kind            string `json:"kind,omitempty"` // send (empty, for inputs from before answers) | answer | a verb
	Nonce           string `json:"nonce"`
	ClientRequestID string `json:"client_request_id,omitempty"`
	Result          string `json:"result"` // accepted | rejected | unknown
	Error           string `json:"error,omitempty"`
	InterruptID     string `json:"interrupt_id,omitempty"` // answer
	Action          string `json:"action,omitempty"`       // answer; routine: run_now, pause or resume
	// Settles: the provider took an answer no read is known to show, so it
	// closes the ask now (DECISIONS 081).
	Settles bool `json:"settles,omitempty"`
	// Gone: a refused answer to an ask the provider no longer has. Nothing
	// can answer it now, so it closes as gone, never as answered
	// (DECISIONS 286).
	Gone bool   `json:"gone,omitempty"`
	Note string `json:"note,omitempty"` // what the provider said, e.g. "Nothing was running.", or NoteHeld
	// Text is an answer's words, for a provider whose thread shows them from
	// Semper's own record (Echoes, DECISIONS 175).
	Text      string `json:"text,omitempty"`
	RunID     string `json:"run_id,omitempty"`     // stop, rate
	RoutineID string `json:"routine_id,omitempty"` // routine
	// An answer's client and device, from its outbox body (DECISIONS 223).
	Client   string `json:"client,omitempty"`
	DeviceID string `json:"device_id,omitempty"`
}

// NoteHeld is an answer's note when Semper keeps it for an agent that reports
// to it, until the agent picks it up (DECISIONS 175).
const NoteHeld = "Waits in Semper until the agent picks it up."

// Action states, as action.* events carry them.
const (
	ActionQueued    = "queued"
	ActionDelivered = "delivered" // the provider took it; a read confirms it
	ActionRejected  = "rejected"
	ActionUnknown   = "unknown"
)

// ActionRow is one action's state, carried by action.* events: an answer or a
// verb. An answer names its interrupt, a routine action its routine. Like
// SendRow it is not a projection: the outbox holds the operational state.
type ActionRow struct {
	Nonce           string      `json:"nonce"`
	ClientRequestID string      `json:"client_request_id,omitempty"`
	InterruptID     string      `json:"interrupt_id"`
	Provider        provider.ID `json:"provider"`
	BotID           string      `json:"bot_id"`
	Action          string      `json:"action"` // an answer's; a routine's run_now, pause or resume
	State           string      `json:"state"`
	Error           string      `json:"error,omitempty"`
	Verb            string      `json:"verb,omitempty"` // answer (empty, from before verbs) or a verb command
	RunID           string      `json:"run_id,omitempty"`
	RoutineID       string      `json:"routine_id,omitempty"`
	Note            string      `json:"note,omitempty"`
	// Where the person acted, on the request (DECISIONS 223).
	Client   string `json:"client,omitempty"`
	DeviceID string `json:"device_id,omitempty"`
}

// Send states, as send.* events carry them.
const (
	SendQueued   = "queued"
	SendAccepted = "accepted"
	// SendHeld: Semper keeps the message for an agent that reports to it,
	// until the agent picks it up (DECISIONS 175).
	SendHeld     = "held"
	SendRejected = "rejected"
	SendUnknown  = "unknown"
)

// SendRow is one send as Semper knows it: a row of the sends projection,
// carried by send.* events. It comes from the send command, the outcome of
// its delivery and the entry that shows it in the agent's history, so a
// replay rebuilds it; the outbox holds the operational state.
type SendRow struct {
	Nonce           string      `json:"nonce"`
	ClientRequestID string      `json:"client_request_id,omitempty"`
	Provider        provider.ID `json:"provider"`
	BotID           string      `json:"bot_id"`
	State           string      `json:"state"`
	Error           string      `json:"error,omitempty"`
	// RunID is the run the send landed in, once an entry with its nonce is
	// seen: the run it opened, or the open run it joined (DECISIONS 034).
	RunID   string    `json:"run_id,omitempty"`
	BatchID string    `json:"batch_id,omitempty"`
	GroupID string    `json:"group_id,omitempty"`
	Text    string    `json:"text,omitempty"`
	At      time.Time `json:"at"` // when it was asked for
	// Attachments are the files the send carries (DECISIONS 133).
	Attachments []fact.Attachment `json:"attachments,omitempty"`
	// Handoffs say where the send's quotes came from, when the person handed
	// another agent's words over with "Send to…" (DECISIONS 210).
	Handoffs []Handoff `json:"handoffs,omitempty"`
	// A hook's send: the hook and the event it carries (DECISIONS 218).
	HookID      string `json:"hook_id,omitempty"`
	HookEventID string `json:"hook_event_id,omitempty"`
	// Suggest: it asks the agent to suggest tasks. SuggestionID: it starts
	// that suggestion (DECISIONS 260).
	Suggest      bool   `json:"suggest,omitempty"`
	SuggestionID string `json:"suggestion_id,omitempty"`
	// KeepGoing: Keep going made this send, and why: its step's kind
	// (DECISIONS 288).
	KeepGoing string `json:"keep_going,omitempty"`
	// ChatID: the agent's chat it is for (DECISIONS 334). Empty: none.
	ChatID string `json:"chat_id,omitempty"`
}

// Kinds of place a hand-off's words came from (DECISIONS 210).
const (
	HandoffMessage = "message" // an agent's message
	HandoffRun     = "run"     // a run, by its divider or its report
	HandoffOutput  = "output"  // something a run made or linked
	HandoffAsk     = "ask"     // an Inbox item
)

// Handoff is where words in a send came from when the person handed them
// from one agent to another in Semper ("Send to…", DECISIONS 210): the
// agent, its run, and the message, output or ask they were in. Semper's own
// record, from the send command; never sent to a provider, whose message
// carries the words and a line naming where they came from.
type Handoff struct {
	Provider provider.ID `json:"provider"`
	BotID    string      `json:"bot_id"`
	RunID    string      `json:"run_id,omitempty"`
	// EntryID is the message, for a message or an ask.
	EntryID string `json:"entry_id,omitempty"`
	Kind    string `json:"kind"`
	// At is when the source was written, as the person saw it.
	At time.Time `json:"at,omitzero"`
	// URL is an output's link.
	URL string `json:"url,omitempty"`
	// InterruptID is the Inbox item an ask came from.
	InterruptID string `json:"interrupt_id,omitempty"`
}

// RawInput points at one version of one entry. JSON is loaded from
// raw_entries; it is not stored in the input itself.
type RawInput struct {
	EntryID     string          `json:"entry_id"`
	ContentHash string          `json:"content_hash"`
	JSON        json.RawMessage `json:"-"`
}

// Clock reasons (ARCHITECTURE 8.6).
const (
	ClockQuiet     = "quiet"      // a running run reached last activity + QuietClose
	ClockAskExpiry = "ask_expiry" // an ask reached its expiry (AskExpiry)
	ClockSnooze    = "snooze"     // a snoozed interrupt reached its snoozed_until
	ClockWindow    = "window"     // a duty window reached its due time + grace
	ClockHealth    = "health"     // a missed window is 24 h old: the agent's health changes
	ClockNoteUntil = "note_until" // a pinned note reached its end date (DECISIONS 110)
)

// ClockInput is a timer that came due.
type ClockInput struct {
	Reason      string     `json:"reason"`
	RunID       string     `json:"run_id,omitempty"`
	InterruptID string     `json:"interrupt_id,omitempty"`
	DutyID      string     `json:"duty_id,omitempty"`    // window
	WindowDue   *time.Time `json:"window_due,omitempty"` // window: the due time; Due is due + grace
	BotID       string     `json:"bot_id,omitempty"`     // health
	NoteID      string     `json:"note_id,omitempty"`    // note_until
	Due         time.Time  `json:"due"`
}

// HealthInput is a change in the provider's health as the poller sees it, or
// a gap in one bot's history. A provider input carries it or a VersionInput.
type HealthInput struct {
	Health string `json:"health"` // ok | degraded | auth_expired | asleep | gap
	Reason string `json:"reason,omitempty"`
}

// Event types (ARCHITECTURE 6.3).
const (
	EvBotSeen           = "bot.seen"
	EvBotChanged        = "bot.changed"
	EvBotGone           = "bot.gone"
	EvMessageRecorded   = "message.recorded"
	EvRunOpened         = "run.opened"
	EvRunUpdated        = "run.updated"
	EvRunStateChanged   = "run.state_changed"
	EvRunClosed         = "run.closed"
	EvReceiptParsed     = "receipt.parsed"
	EvArtifactFound     = "artifact.found"
	EvInterruptRaised   = "interrupt.raised"
	EvInterruptSnoozed  = "interrupt.snoozed"
	EvInterruptCleared  = "interrupt.cleared"
	EvProviderDegraded  = "provider.degraded"
	EvProviderRecover   = "provider.recovered"
	EvProviderAsleep    = "provider.asleep" // its agents sleep; Semper leaves them so
	EvAuthExpired       = "auth.expired"
	EvSendRequested     = "send.requested"
	EvSendAccepted      = "send.accepted"
	EvSendHeld          = "send.held"
	EvSendRejected      = "send.rejected"
	EvSendUnknown       = "send.unknown"
	EvSendJoined        = "send.joined" // the agent's history shows the send: its run is known
	EvActionRequested   = "action.requested"
	EvActionDelivered   = "action.delivered"
	EvActionRejected    = "action.rejected"
	EvActionUnknown     = "action.unknown"
	EvInterruptUpdated  = "interrupt.updated" // state or error changed, still active
	EvDutyDefined       = "duty.defined"
	EvDutyRemoved       = "duty.removed"
	EvDutyMet           = "duty.met"
	EvDutyMissed        = "duty.missed"
	EvDutyLate          = "duty.landed_late" // a run after a missed window: it stays missed
	EvDutyWaived        = "duty.waived"      // marked as done (DismissInterrupt with mark_duty_met)
	EvGroupSaved        = "group.saved"
	EvGroupArchived     = "group.archived" // archived or restored
	EvGroupUsed         = "group.used"     // a send went to it
	EvNotePinned        = "note.pinned"
	EvNoteRemoved       = "note.removed"       // by the person, or at its end date
	EvNoteQueued        = "note.queued"        // a send carries it to an agent
	EvNoteDelivered     = "note.delivered"     // the provider took that send
	EvNoteNotDelivered  = "note.not_delivered" // the send was refused, or Semper cannot tell: it waits again
	EvFavoriteStarred   = "favorite.starred"
	EvFavoriteUnstarred = "favorite.unstarred"
	EvUpdateRecorded    = "update.recorded" // a tool or an agent's setup changed (DECISIONS 149)
	EvUpdatesSeen       = "updates.seen"    // the person looked at the updates
	EvHookSaved         = "hook.saved"
	EvHookStateChanged  = "hook.state_changed" // by the person, or by Semper: burst, failures
	EvHookRemoved       = "hook.removed"
	EvHookUpdated       = "hook.updated" // fired, a click on a first match, a failure count
	EvHookEventRecorded = "hook_event.recorded"
	EvHookEventFired    = "hook_event.fired"
	EvHookEventDropped  = "hook_event.dropped"
	EvHookEventFailed   = "hook_event.failed"
)

// Event is something the reducer derived. It carries the one row it changes,
// as it is after the change.
type Event struct {
	Seq      int64     `json:"seq,omitempty"`
	InputSeq int64     `json:"input_seq"`
	At       time.Time `json:"at"`
	Type     string    `json:"type"`
	Reason   string    `json:"reason,omitempty"`

	Bot           *BotRow          `json:"bot,omitempty"`
	Message       *MessageRow      `json:"message,omitempty"`
	Run           *RunRow          `json:"run,omitempty"`
	Interrupt     *InterruptRow    `json:"interrupt,omitempty"`
	Artifact      *ArtifactRow     `json:"artifact,omitempty"`
	ProviderState *ProviderRow     `json:"provider_state,omitempty"`
	Send          *SendRow         `json:"send,omitempty"`
	Action        *ActionRow       `json:"action,omitempty"`
	Duty          *DutyRow         `json:"duty,omitempty"`
	Window        *DutyWindowRow   `json:"window,omitempty"`
	Group         *GroupRow        `json:"group,omitempty"`
	Note          *NoteRow         `json:"note,omitempty"`
	NoteDelivery  *NoteDeliveryRow `json:"note_delivery,omitempty"`
	Favorite      *FavoriteRow     `json:"favorite,omitempty"`
	Update        *UpdateRow       `json:"update,omitempty"`
	UpdatesSeen   *UpdatesSeenRow  `json:"updates_seen,omitempty"`
	Stop          *StopRow         `json:"stop,omitempty"`
	Device        *DeviceRow       `json:"device,omitempty"`
	Hook          *HookRow         `json:"hook,omitempty"`
	HookEvent     *HookEventRow    `json:"hook_event,omitempty"`
	Suggestion    *SuggestionRow   `json:"suggestion,omitempty"`
	SuggestAsk    *SuggestAskRow   `json:"suggest_ask,omitempty"`
	KeepGoing     *KeepGoingRow    `json:"keep_going,omitempty"`
	Chat          *ChatRow         `json:"chat,omitempty"` // DECISIONS 334
}
