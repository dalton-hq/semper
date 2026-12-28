// Package engine records inputs and derives events and projections from them
// with a pure reducer (ARCHITECTURE 6 and 8). The reducer reads projections
// through a View, never the clock or the network, and returns events. Each
// event carries the row it changes, as it is after the change, so applying an
// event is one upsert and a replay rebuilds the same rows.
package engine

import (
	"encoding/json"
	"sort"
	"strings"
	"time"

	"github.com/dalton-hq/semper/internal/fact"
	"github.com/dalton-hq/semper/internal/provider"
)

// Run states (DESIGN 4.1).
const (
	RunSending      = "sending"
	RunRunning      = "running"
	RunWaitingHuman = "waiting_human"
	RunSucceeded    = "succeeded"
	RunFailed       = "failed"
	RunSettled      = "settled"
)

// Interrupt states (DESIGN 4.2) and kinds (DESIGN 5).
const (
	IntOpen      = "open"
	IntSnoozed   = "snoozed"
	IntResolving = "resolving"
	IntResolved  = "resolved"
	IntDismissed = "dismissed"
	IntExpired   = "expired"

	KindApproval     = "approval"
	KindMissedDuty   = "missed_duty"
	KindQuestion     = "question"
	KindFailedRun    = "failed_run"
	KindProviderDown = "provider_down"
)

// Bot health (DESIGN 4.4).
const (
	HealthIdle     = "idle"
	HealthWorking  = "working"
	HealthNeedsYou = "needs_you"
	HealthMissed   = "missed"
	HealthDegraded = "degraded"
)

// BotRow is one row of bots.
type BotRow struct {
	Provider       provider.ID `json:"provider"`
	BotID          string      `json:"bot_id"`
	Name           string      `json:"name"`
	Title          string      `json:"title"`
	Description    string      `json:"description"`
	AvatarShape    string      `json:"avatar_shape"`
	AvatarColor    string      `json:"avatar_color"`
	IsGroup        bool        `json:"is_group"`
	MemberIDs      []string    `json:"member_ids"`
	Hidden         bool        `json:"hidden"`
	Gone           bool        `json:"gone"`
	Running        bool        `json:"running"` // from the roster
	Health         string      `json:"health"`
	LastActivityAt *time.Time  `json:"last_activity_at,omitempty"`
	OpenRunID      string      `json:"open_run_id,omitempty"`
	// Routines are from the roster (DECISIONS 086): schedules and scheduled
	// tasks, with their last runs.
	Routines []provider.Routine `json:"routines,omitempty"`
	Raw      json.RawMessage    `json:"raw,omitempty"`
}

// MessageRow is one row of messages: one per entry.
type MessageRow struct {
	Provider  provider.ID     `json:"provider"`
	BotID     string          `json:"bot_id"`
	EntryID   string          `json:"entry_id"`
	RunID     string          `json:"run_id,omitempty"`
	Role      string          `json:"role"`
	Text      string          `json:"text"`
	At        time.Time       `json:"at"`
	AtSource  string          `json:"at_source"`
	ReplyToID string          `json:"reply_to_id,omitempty"`
	Approval  json.RawMessage `json:"approval,omitempty"` // the ask, when role is approval
	InputSeq  int64           `json:"input_seq"`
	// Via is the surface the message came through, as the provider names it
	// (fact.Fact.Via): "telegram", "cli", "cron". Empty when it does not say.
	Via string `json:"via,omitempty"`
	// Author and AuthorID name the member who wrote a reply in a group chat
	// (fact.Fact.Author, DECISIONS 124). Empty elsewhere.
	Author   string `json:"author,omitempty"`
	AuthorID string `json:"author_id,omitempty"`
	// Attachments are the files with the message (DECISIONS 133): from its
	// own entry, or from the send Semper made of it.
	Attachments []fact.Attachment `json:"attachments,omitempty"`
	// Held: the person's message to an agent that reports to Semper, waiting
	// in Semper until the agent picks it up (DECISIONS 175).
	Held bool `json:"held,omitempty"`
	// Steps are the tool steps the entry shows (fact.Fact.ToolSteps,
	// DECISIONS 215). Empty for any other entry.
	Steps []fact.ToolStep `json:"steps,omitempty"`
	// Handoffs: where the quotes in the person's message came from, taken
	// from the send Semper made of it (DECISIONS 210).
	Handoffs []Handoff `json:"handoffs,omitempty"`
	// HookID: the hook that sent this message (DECISIONS 218).
	HookID string `json:"hook_id,omitempty"`
	// KeepGoing: Keep going sent this message, and why: the step's kind
	// (DECISIONS 288). Empty for the person's own.
	KeepGoing string `json:"keep_going,omitempty"`
	// HandedAt: when an agent that reports to Semper picked up this held
	// message, from the pickup's own time (DECISIONS 300). Zero while it
	// waits, and for every other message.
	HandedAt time.Time `json:"handed_at,omitzero"`
	// Asked: on a check-in, what the person asked for in the agent's own
	// app, as the agent tells it (DECISIONS 335).
	Asked string `json:"asked,omitempty"`
}

// RunRow is one row of runs.
type RunRow struct {
	ID             string          `json:"id"`
	Provider       provider.ID     `json:"provider"`
	BotID          string          `json:"bot_id"`
	State          string          `json:"state"`
	Source         string          `json:"source"` // inferred | receipt
	Trigger        string          `json:"trigger"`
	Partial        bool            `json:"partial"`
	Summary        string          `json:"summary"`
	DutyID         string          `json:"duty_id,omitempty"`
	Receipt        json.RawMessage `json:"receipt,omitempty"`
	ReceiptError   string          `json:"receipt_error,omitempty"`
	OpenedAt       time.Time       `json:"opened_at"`
	LastActivityAt time.Time       `json:"last_activity_at"`
	ClosedAt       *time.Time      `json:"closed_at,omitempty"`
	FirstEntryID   string          `json:"first_entry_id"`
	LastEntryID    string          `json:"last_entry_id"`
	MessageCount   int             `json:"message_count"`
	Rating         string          `json:"rating,omitempty"` // good | not_good, from a rate command
	// Usage is what the run's model requests used, as the provider reported
	// it (DECISIONS 217). Nil when the provider reported nothing.
	Usage *fact.Tokens `json:"usage,omitempty"`
	// HookID: the hook whose send started this run (trigger event, DECISIONS 218).
	HookID string `json:"hook_id,omitempty"`
	// StartedBy names what started the run when Semper can tell (DECISIONS
	// 216): a routine whose run Semper linked to it. Nil otherwise.
	StartedBy *RunStarter `json:"started_by,omitempty"`
	// ChatID: the agent's chat the run belongs to (DECISIONS 334). Empty: none.
	ChatID string `json:"chat_id,omitempty"`
}

// Kinds of RunStarter.
const (
	StarterRoutine = "routine" // a provider routine (provider.Routine)
	// StarterHook is a hook whose send opened the run (DECISIONS 216, 218),
	// with the hook's name when it fired.
	StarterHook = "hook"
)

// RunStarter is what started a run, by name (DECISIONS 216).
type RunStarter struct {
	Kind string `json:"kind"`           // StarterRoutine or StarterHook
	ID   string `json:"id,omitempty"`   // the routine's or hook's id
	Name string `json:"name,omitempty"` // its name when the run started
}

// Open reports whether the run is not in a terminal state.
func (r RunRow) Open() bool {
	return r.State == RunSending || r.State == RunRunning || r.State == RunWaitingHuman
}

// InterruptRow is one row of interrupts.
type InterruptRow struct {
	ID                string      `json:"id"`
	Kind              string      `json:"kind"`
	State             string      `json:"state"`
	Provider          provider.ID `json:"provider,omitempty"`
	BotID             string      `json:"bot_id,omitempty"`
	RunID             string      `json:"run_id,omitempty"`
	DutyID            string      `json:"duty_id,omitempty"`
	Title             string      `json:"title"`
	Details           []Detail    `json:"details"`
	Resolvable        bool        `json:"resolvable"`
	CreatedAt         time.Time   `json:"created_at"`
	DeadlineAt        *time.Time  `json:"deadline_at,omitempty"`
	SnoozedUntil      *time.Time  `json:"snoozed_until,omitempty"`
	ResolvedAt        *time.Time  `json:"resolved_at,omitempty"`
	Resolution        string      `json:"resolution,omitempty"`
	Error             string      `json:"error,omitempty"`
	ApprovalEntryID   string      `json:"approval_entry_id,omitempty"`
	ApprovalRequestID string      `json:"approval_request_id,omitempty"`
	ApprovalKind      string      `json:"approval_kind,omitempty"`
	DutyDueAt         *time.Time  `json:"duty_due_at,omitempty"`
	// Hook: what a hook interrupt is about (DECISIONS 218).
	Hook *HookRef `json:"hook,omitempty"`
	// RemindedAt: Keep going acted on this ask once after it waited
	// (DECISIONS 291): reminded the person of an approval, or told the
	// agent to go on past a question. The ask stays open.
	RemindedAt *time.Time `json:"reminded_at,omitempty"`
}

// Active reports whether the interrupt still counts: open, snoozed or resolving.
func (i InterruptRow) Active() bool {
	return i.State == IntOpen || i.State == IntSnoozed || i.State == IntResolving
}

// Detail is one labeled line.
type Detail struct {
	Key   string `json:"key"`
	Value string `json:"value"`
}

// ArtifactRow is one row of artifacts: something a run made or linked.
type ArtifactRow struct {
	ID    string `json:"id"`
	RunID string `json:"run_id"`
	Kind  string `json:"kind"`
	URL   string `json:"url"`
	Title string `json:"title"` // a report's title, or the words a link was linked with
	// Context is the line a link sat in, as plain text (fact.Link); empty for
	// a report's artifact.
	Context string `json:"context,omitempty"`
	// Source is ArtifactFromReceipt when a report named it, else
	// ArtifactFromMessage: a link in the agent's words (DECISIONS 152).
	Source string    `json:"source"`
	At     time.Time `json:"at"`
}

// Where an artifact came from.
const (
	ArtifactFromReceipt = "receipt"
	ArtifactFromMessage = "message"
)

// ProviderRow is one row of provider_state.
type ProviderRow struct {
	Provider provider.ID `json:"provider"`
	Health   string      `json:"health"` // ok | degraded | auth_expired | asleep | disconnected
	Reason   string      `json:"reason,omitempty"`
	Since    *time.Time  `json:"since,omitempty"`
	LastOKAt *time.Time  `json:"last_ok_at,omitempty"`
}

// Duty window states (DESIGN 4.3).
const (
	WindowPending = "pending"
	WindowMet     = "met"
	WindowMissed  = "missed"
	WindowWaived  = "waived"
)

// DutyRow is one row of duties (ARCHITECTURE 8.4).
type DutyRow struct {
	ID         string        `json:"id"`
	Provider   provider.ID   `json:"provider"`
	BotID      string        `json:"bot_id"`
	Name       string        `json:"name"`
	Schedule   string        `json:"schedule"`
	TimeZone   string        `json:"time_zone"`
	Grace      time.Duration `json:"grace"`
	Lookback   time.Duration `json:"lookback"`
	Expect     string        `json:"expect"`
	Paused     bool          `json:"paused"`
	CreatedAt  time.Time     `json:"created_at"`
	UpdatedAt  time.Time     `json:"updated_at"`
	ActiveFrom time.Time     `json:"active_from"` // windows that open before this do not count
}

// DutyWindowRow is one decided window of a duty.
type DutyWindowRow struct {
	DutyID    string     `json:"duty_id"`
	DueAt     time.Time  `json:"due_at"`
	State     string     `json:"state"`
	RunID     string     `json:"run_id,omitempty"`
	DecidedAt *time.Time `json:"decided_at,omitempty"`
}

// View is what the reducer may read: the projections as of the last applied event.
type View interface {
	Bot(p provider.ID, botID string) (BotRow, bool)
	Bots(p provider.ID) []BotRow
	Message(p provider.ID, botID, entryID string) (MessageRow, bool)
	Run(id string) (RunRow, bool)
	// OpenRuns lists an agent's open runs, newest first: at most one per chat,
	// but for runs whose entries name them (DECISIONS 384).
	OpenRuns(p provider.ID, botID string) []RunRow
	// Chat is one of an agent's chats (DECISIONS 334).
	Chat(p provider.ID, botID, chat string) (ChatRow, bool)
	Interrupt(id string) (InterruptRow, bool)
	ActiveInterrupts(p provider.ID, botID string) []InterruptRow
	Artifact(id string) (ArtifactRow, bool)
	Provider(p provider.ID) (ProviderRow, bool)
	Duty(id string) (DutyRow, bool)
	BotDuties(p provider.ID, botID string) []DutyRow
	Window(dutyID string, due time.Time) (DutyWindowRow, bool)
	// WindowsDecidedSince lists a duty's windows decided after since.
	WindowsDecidedSince(dutyID string, since time.Time) []DutyWindowRow
	// HeldMessages lists the messages Semper holds for an agent that reports
	// to it, oldest first (DECISIONS 175).
	HeldMessages(p provider.ID, botID string) []MessageRow
	// SessionMessage is the earliest message with a run among a bot's entries
	// whose id starts with "<session>:" (a routine run's session).
	SessionMessage(p provider.ID, botID, session string) (MessageRow, bool)
	// SessionSaid is the newest of those messages that a person or the agent
	// said, or an ask: a note joins whatever run is open (DECISIONS 378).
	SessionSaid(p provider.ID, botID, session string) (MessageRow, bool)
	// LastRun is the newest run of one of an agent's chats, open or closed.
	LastRun(p provider.ID, botID, chat string) (RunRow, bool)
	// Send is one of Semper's sends, by its nonce.
	Send(nonce string) (SendRow, bool)
	// SendsInBatch lists the sends of one batch, by nonce.
	SendsInBatch(batchID string) []SendRow
	// UnjoinedSends lists a bot's sends that landed in no run yet, oldest
	// first (by time, then nonce).
	UnjoinedSends(p provider.ID, botID string) []SendRow
	Group(id string) (GroupRow, bool)
	// Groups lists every saved group, archived ones too, by id.
	Groups() []GroupRow
	Note(id string) (NoteRow, bool)
	// Notes lists every pinned note, removed ones too, by id.
	Notes() []NoteRow
	// NoteDeliveries lists a note's deliveries, by nonce.
	NoteDeliveries(noteID string) []NoteDeliveryRow
	// NoteDeliveriesBySend lists the notes one send carried, by note id.
	NoteDeliveriesBySend(nonce string) []NoteDeliveryRow
	Favorite(kind, ref string) (FavoriteRow, bool)
	// Favorites lists every favorite, unstarred ones too, by kind and ref.
	Favorites() []FavoriteRow
	Update(id string) (UpdateRow, bool)
	// ToolVersion is a tool's newest version row, its first sighting too.
	ToolVersion(p provider.ID) (UpdateRow, bool)
	UpdatesSeen() UpdatesSeenRow
	// NewestUpdateSeq is the input of the newest update that is a change.
	NewestUpdateSeq() int64
	// Stop is one stop in force (DECISIONS 180, 181).
	Stop(p provider.ID, cause, scope string) (StopRow, bool)
	// Stops lists a provider's stops in force, by cause and scope.
	Stops(p provider.ID) []StopRow
	// Device is one paired device, revoked ones too (DECISIONS 222).
	Device(id string) (DeviceRow, bool)
	// Devices lists every device, revoked ones too, by id.
	Devices() []DeviceRow
	// Suggestion is one suggested task, any state (DECISIONS 260).
	Suggestion(id string) (SuggestionRow, bool)
	// SuggestionsOf lists an agent's suggestions, every state, oldest first.
	SuggestionsOf(p provider.ID, botID string) []SuggestionRow
	// SuggestAsk is one Suggest tasks send, by its nonce.
	SuggestAsk(nonce string) (SuggestAskRow, bool)
	// SuggestAsksOf lists an agent's Suggest tasks sends, oldest first.
	SuggestAsksOf(p provider.ID, botID string) []SuggestAskRow
	// KeepGoing is one agent's Keep going row (DECISIONS 288).
	KeepGoing(p provider.ID, botID string) (KeepGoingRow, bool)
	// KeepGoingAll lists every agent's Keep going row, by provider and bot.
	KeepGoingAll() []KeepGoingRow
	// Hook is one hook, removed ones too (DECISIONS 218).
	Hook(id string) (HookRow, bool)
	// Hooks lists every hook, removed ones too, in order: first match wins.
	Hooks() []HookRow
	HookEvent(id string) (HookEventRow, bool)
	// HookEventsSince lists one hook's events seen after since, or every
	// hook's when hookID is empty, oldest first.
	HookEventsSince(hookID string, since time.Time) []HookEventRow
	// WaitingHookEvents lists a hook's events that wait for the person, oldest first.
	WaitingHookEvents(hookID string) []HookEventRow
	// ActiveHookInterrupts lists the hook interrupts that still count, by id.
	ActiveHookInterrupts() []InterruptRow
}

// Model is an in-memory copy of the projections. It is the reducer's overlay
// within one input, and the projections in tests.
type Model struct {
	base       View // read through when a row is not here; nil for a full model
	bots       map[string]BotRow
	messages   map[string]MessageRow
	runs       map[string]RunRow
	interrupts map[string]InterruptRow
	artifacts  map[string]ArtifactRow
	providers  map[provider.ID]ProviderRow
	duties     map[string]DutyRow
	windows    map[string]DutyWindowRow
	goneDuties map[string]bool // removed here: the base's rows for them, windows too, no longer count
	sends      map[string]SendRow
	groups     map[string]GroupRow
	notes      map[string]NoteRow
	deliveries map[string]NoteDeliveryRow // by note id and nonce
	favorites  map[string]FavoriteRow     // by kind and ref
	updates    map[string]UpdateRow       // by id
	seen       *UpdatesSeenRow            // set here, else the base's
	stops      map[string]StopRow         // by provider, cause and scope
	goneStops  map[string]bool            // lifted here: the base's row no longer counts
	devices    map[string]DeviceRow
	hooks      map[string]HookRow
	hookEvents map[string]HookEventRow
	// Suggested tasks (DECISIONS 260): by id, and the asks by nonce.
	suggestions map[string]SuggestionRow
	suggestAsks map[string]SuggestAskRow
	// Keep going (DECISIONS 288): by agent.
	keepGoing map[string]KeepGoingRow
	chats     map[string]ChatRow // by agent and chat (DECISIONS 334)
}

// NewModel returns an empty model, or an overlay over base.
func NewModel(base View) *Model {
	return &Model{
		base: base, bots: map[string]BotRow{}, messages: map[string]MessageRow{}, runs: map[string]RunRow{},
		interrupts: map[string]InterruptRow{}, artifacts: map[string]ArtifactRow{}, providers: map[provider.ID]ProviderRow{},
		duties: map[string]DutyRow{}, windows: map[string]DutyWindowRow{}, goneDuties: map[string]bool{},
		sends: map[string]SendRow{}, groups: map[string]GroupRow{}, notes: map[string]NoteRow{}, deliveries: map[string]NoteDeliveryRow{},
		favorites: map[string]FavoriteRow{}, updates: map[string]UpdateRow{},
		stops: map[string]StopRow{}, goneStops: map[string]bool{},
		devices: map[string]DeviceRow{},
		hooks:   map[string]HookRow{}, hookEvents: map[string]HookEventRow{},
		suggestions: map[string]SuggestionRow{}, suggestAsks: map[string]SuggestAskRow{},
		keepGoing: map[string]KeepGoingRow{}, chats: map[string]ChatRow{},
	}
}

func windowKey(dutyID string, due time.Time) string {
	return dutyID + "\x00" + due.UTC().Format("2006-01-02T15:04:05.000Z")
}

func botKey(p provider.ID, botID string) string        { return string(p) + "\x00" + botID }
func msgKey(p provider.ID, botID, entry string) string { return botKey(p, botID) + "\x00" + entry }

// Apply upserts the row an event carries.
func (m *Model) Apply(e Event) {
	switch {
	case e.Bot != nil:
		m.bots[botKey(e.Bot.Provider, e.Bot.BotID)] = *e.Bot
	case e.Message != nil:
		m.messages[msgKey(e.Message.Provider, e.Message.BotID, e.Message.EntryID)] = *e.Message
	case e.Run != nil:
		m.runs[e.Run.ID] = *e.Run
	case e.Interrupt != nil:
		m.interrupts[e.Interrupt.ID] = *e.Interrupt
	case e.Artifact != nil:
		m.artifacts[e.Artifact.ID] = *e.Artifact
	case e.ProviderState != nil:
		m.providers[e.ProviderState.Provider] = *e.ProviderState
	case e.Duty != nil && e.Type == EvDutyRemoved:
		m.removeDuty(e.Duty.ID)
	case e.Duty != nil:
		m.duties[e.Duty.ID] = *e.Duty
	case e.Window != nil:
		m.windows[windowKey(e.Window.DutyID, e.Window.DueAt)] = *e.Window
	case e.Send != nil:
		m.sends[e.Send.Nonce] = *e.Send
	case e.Group != nil:
		m.groups[e.Group.ID] = *e.Group
	case e.Note != nil:
		m.notes[e.Note.ID] = *e.Note
	case e.NoteDelivery != nil:
		m.deliveries[noteDeliveryKey(e.NoteDelivery.NoteID, e.NoteDelivery.Nonce)] = *e.NoteDelivery
	case e.Favorite != nil:
		m.favorites[favoriteKey(e.Favorite.Kind, e.Favorite.Ref)] = *e.Favorite
	case e.Update != nil:
		m.updates[e.Update.ID] = *e.Update
	case e.UpdatesSeen != nil:
		s := *e.UpdatesSeen
		m.seen = &s
	case e.Stop != nil:
		m.applyStop(*e.Stop)
	case e.Device != nil:
		m.devices[e.Device.ID] = *e.Device
	case e.Hook != nil:
		m.hooks[e.Hook.ID] = *e.Hook
	case e.HookEvent != nil:
		m.hookEvents[e.HookEvent.EventID] = *e.HookEvent
	case e.Suggestion != nil:
		m.suggestions[e.Suggestion.ID] = *e.Suggestion
	case e.SuggestAsk != nil:
		m.suggestAsks[e.SuggestAsk.Nonce] = *e.SuggestAsk
	case e.KeepGoing != nil:
		m.keepGoing[botKey(e.KeepGoing.Provider, e.KeepGoing.BotID)] = *e.KeepGoing
	case e.Chat != nil:
		m.chats[chatKey(e.Chat.Provider, e.Chat.BotID, e.Chat.ChatID)] = *e.Chat
	}
}

// removeDuty drops a duty and its windows, here and, for reads, in the base.
func (m *Model) removeDuty(id string) {
	delete(m.duties, id)
	for k, w := range m.windows {
		if w.DutyID == id {
			delete(m.windows, k)
		}
	}
	m.goneDuties[id] = true
}

func (m *Model) Bot(p provider.ID, botID string) (BotRow, bool) {
	if r, ok := m.bots[botKey(p, botID)]; ok {
		return r, true
	}
	if m.base != nil {
		return m.base.Bot(p, botID)
	}
	return BotRow{}, false
}

func (m *Model) Bots(p provider.ID) []BotRow {
	byID := map[string]BotRow{}
	if m.base != nil {
		for _, b := range m.base.Bots(p) {
			byID[b.BotID] = b
		}
	}
	for _, b := range m.bots {
		if b.Provider == p {
			byID[b.BotID] = b
		}
	}
	out := make([]BotRow, 0, len(byID))
	for _, b := range byID {
		out = append(out, b)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].BotID < out[j].BotID })
	return out
}

func (m *Model) Message(p provider.ID, botID, entryID string) (MessageRow, bool) {
	if r, ok := m.messages[msgKey(p, botID, entryID)]; ok {
		return r, true
	}
	if m.base != nil {
		return m.base.Message(p, botID, entryID)
	}
	return MessageRow{}, false
}

func (m *Model) HeldMessages(p provider.ID, botID string) []MessageRow {
	byID := map[string]MessageRow{}
	if m.base != nil {
		for _, msg := range m.base.HeldMessages(p, botID) {
			byID[msg.EntryID] = msg
		}
	}
	for _, msg := range m.messages {
		if msg.Provider == p && msg.BotID == botID {
			byID[msg.EntryID] = msg // a row changed here wins, held or not
		}
	}
	out := make([]MessageRow, 0, len(byID))
	for _, msg := range byID {
		if msg.Held {
			out = append(out, msg)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].At.Before(out[j].At) || (out[i].At.Equal(out[j].At) && out[i].EntryID < out[j].EntryID)
	})
	return out
}

func (m *Model) SessionMessage(p provider.ID, botID, session string) (MessageRow, bool) {
	return m.ofSession(p, botID, session, func(MessageRow) bool { return true }, func(a, b MessageRow) bool {
		return a.At.Before(b.At) || (a.At.Equal(b.At) && a.EntryID < b.EntryID)
	}, View.SessionMessage)
}

func (m *Model) SessionSaid(p provider.ID, botID, session string) (MessageRow, bool) {
	return m.ofSession(p, botID, session, func(msg MessageRow) bool {
		return msg.Role == fact.RoleUser || msg.Role == fact.RoleBot || msg.Role == fact.RoleApproval
	}, func(a, b MessageRow) bool {
		return a.At.After(b.At) || (a.At.Equal(b.At) && a.EntryID > b.EntryID)
	}, View.SessionSaid)
}

// ofSession is the first, in the order before gives, of a session's messages
// that have a run and count.
func (m *Model) ofSession(p provider.ID, botID, session string, counts func(MessageRow) bool, before func(a, b MessageRow) bool,
	inBase func(v View, p provider.ID, botID, session string) (MessageRow, bool)) (MessageRow, bool) {
	prefix := session + ":"
	var found *MessageRow
	take := func(msg MessageRow) {
		if msg.RunID != "" && counts(msg) && (found == nil || before(msg, *found)) {
			found = &msg
		}
	}
	for _, msg := range m.messages {
		if msg.Provider == p && msg.BotID == botID && strings.HasPrefix(msg.EntryID, prefix) {
			take(msg)
		}
	}
	if m.base != nil {
		if msg, ok := inBase(m.base, p, botID, session); ok {
			if mine, changed := m.messages[msgKey(p, botID, msg.EntryID)]; changed {
				msg = mine
			}
			take(msg)
		}
	}
	if found == nil {
		return MessageRow{}, false
	}
	return *found, true
}

func (m *Model) LastRun(p provider.ID, botID, chat string) (RunRow, bool) {
	var found *RunRow
	take := func(r RunRow) {
		if r.ChatID == chat && (found == nil || r.OpenedAt.After(found.OpenedAt) || (r.OpenedAt.Equal(found.OpenedAt) && r.ID > found.ID)) {
			found = &r
		}
	}
	for _, r := range m.runs {
		if r.Provider == p && r.BotID == botID {
			take(r)
		}
	}
	if m.base != nil {
		if r, ok := m.base.LastRun(p, botID, chat); ok {
			if mine, changed := m.runs[r.ID]; changed {
				r = mine
			}
			take(r)
		}
	}
	if found == nil {
		return RunRow{}, false
	}
	return *found, true
}

func (m *Model) Run(id string) (RunRow, bool) {
	if r, ok := m.runs[id]; ok {
		return r, true
	}
	if m.base != nil {
		return m.base.Run(id)
	}
	return RunRow{}, false
}

func (m *Model) Interrupt(id string) (InterruptRow, bool) {
	if r, ok := m.interrupts[id]; ok {
		return r, true
	}
	if m.base != nil {
		return m.base.Interrupt(id)
	}
	return InterruptRow{}, false
}

func (m *Model) ActiveInterrupts(p provider.ID, botID string) []InterruptRow {
	byID := map[string]InterruptRow{}
	if m.base != nil {
		for _, i := range m.base.ActiveInterrupts(p, botID) {
			byID[i.ID] = i
		}
	}
	for _, i := range m.interrupts {
		if i.Provider == p && i.BotID == botID {
			byID[i.ID] = i // changed here: keep only if still active
		}
	}
	out := []InterruptRow{}
	for _, i := range byID {
		if i.Active() {
			out = append(out, i)
		}
	}
	sort.Slice(out, func(a, b int) bool { return out[a].ID < out[b].ID })
	return out
}

func (m *Model) Artifact(id string) (ArtifactRow, bool) {
	if a, ok := m.artifacts[id]; ok {
		return a, true
	}
	if m.base == nil {
		return ArtifactRow{}, false
	}
	return m.base.Artifact(id)
}

func (m *Model) Provider(p provider.ID) (ProviderRow, bool) {
	if r, ok := m.providers[p]; ok {
		return r, true
	}
	if m.base != nil {
		return m.base.Provider(p)
	}
	return ProviderRow{}, false
}

func (m *Model) Duty(id string) (DutyRow, bool) {
	if d, ok := m.duties[id]; ok {
		return d, true
	}
	if m.goneDuties[id] || m.base == nil {
		return DutyRow{}, false
	}
	return m.base.Duty(id)
}

func (m *Model) BotDuties(p provider.ID, botID string) []DutyRow {
	byID := map[string]DutyRow{}
	if m.base != nil {
		for _, d := range m.base.BotDuties(p, botID) {
			if !m.goneDuties[d.ID] {
				byID[d.ID] = d
			}
		}
	}
	for _, d := range m.duties {
		if d.Provider == p && d.BotID == botID {
			byID[d.ID] = d
		}
	}
	out := make([]DutyRow, 0, len(byID))
	for _, d := range byID {
		out = append(out, d)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

func (m *Model) Window(dutyID string, due time.Time) (DutyWindowRow, bool) {
	if w, ok := m.windows[windowKey(dutyID, due)]; ok {
		return w, true
	}
	if m.goneDuties[dutyID] || m.base == nil {
		return DutyWindowRow{}, false
	}
	return m.base.Window(dutyID, due)
}

func (m *Model) WindowsDecidedSince(dutyID string, since time.Time) []DutyWindowRow {
	byKey := map[string]DutyWindowRow{}
	if m.base != nil && !m.goneDuties[dutyID] {
		for _, w := range m.base.WindowsDecidedSince(dutyID, since) {
			byKey[windowKey(w.DutyID, w.DueAt)] = w
		}
	}
	for k, w := range m.windows {
		if w.DutyID == dutyID {
			byKey[k] = w // changed here: keep only if still decided after since
		}
	}
	out := []DutyWindowRow{}
	for _, k := range sortedKeys(byKey) {
		if w := byKey[k]; w.DecidedAt != nil && w.DecidedAt.After(since) {
			out = append(out, w)
		}
	}
	return out
}

func (m *Model) Send(nonce string) (SendRow, bool) {
	if r, ok := m.sends[nonce]; ok {
		return r, true
	}
	if m.base != nil {
		return m.base.Send(nonce)
	}
	return SendRow{}, false
}

func (m *Model) SendsInBatch(batchID string) []SendRow {
	byNonce := map[string]SendRow{}
	if m.base != nil {
		for _, r := range m.base.SendsInBatch(batchID) {
			byNonce[r.Nonce] = r
		}
	}
	for n, r := range m.sends {
		if r.BatchID == batchID {
			byNonce[n] = r
		}
	}
	out := []SendRow{}
	for _, k := range sortedKeys(byNonce) {
		out = append(out, byNonce[k])
	}
	return out
}

func (m *Model) UnjoinedSends(p provider.ID, botID string) []SendRow {
	byNonce := map[string]SendRow{}
	if m.base != nil {
		for _, r := range m.base.UnjoinedSends(p, botID) {
			byNonce[r.Nonce] = r
		}
	}
	for n, r := range m.sends {
		if r.Provider == p && r.BotID == botID {
			byNonce[n] = r
		}
	}
	out := []SendRow{}
	for _, k := range sortedKeys(byNonce) {
		if r := byNonce[k]; r.RunID == "" {
			out = append(out, r)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].At.Before(out[j].At) })
	return out
}

func (m *Model) Group(id string) (GroupRow, bool) {
	if g, ok := m.groups[id]; ok {
		return g, true
	}
	if m.base != nil {
		return m.base.Group(id)
	}
	return GroupRow{}, false
}

func (m *Model) Groups() []GroupRow {
	byID := map[string]GroupRow{}
	if m.base != nil {
		for _, g := range m.base.Groups() {
			byID[g.ID] = g
		}
	}
	for id, g := range m.groups {
		byID[id] = g
	}
	out := make([]GroupRow, 0, len(byID))
	for _, k := range sortedKeys(byID) {
		out = append(out, byID[k])
	}
	return out
}

// Dump is the whole model as sorted JSON, for golden and replay tests.
func (m *Model) Dump() ([]byte, error) {
	type dump struct {
		Bots       []BotRow          `json:"bots"`
		Messages   []MessageRow      `json:"messages"`
		Runs       []RunRow          `json:"runs"`
		Interrupts []InterruptRow    `json:"interrupts"`
		Artifacts  []ArtifactRow     `json:"artifacts"`
		Providers  []ProviderRow     `json:"providers"`
		Duties     []DutyRow         `json:"duties,omitempty"`
		Windows    []DutyWindowRow   `json:"windows,omitempty"`
		Sends      []SendRow         `json:"sends,omitempty"`
		Groups     []GroupRow        `json:"groups,omitempty"`
		Notes      []NoteRow         `json:"notes,omitempty"`
		Deliveries []NoteDeliveryRow `json:"note_deliveries,omitempty"`
		Favorites  []FavoriteRow     `json:"favorites,omitempty"`
		Updates    []UpdateRow       `json:"updates,omitempty"`
		Seen       *UpdatesSeenRow   `json:"updates_seen,omitempty"`
		Stops      []StopRow         `json:"stops,omitempty"`
		Devices    []DeviceRow       `json:"devices,omitempty"`
		Hooks      []HookRow         `json:"hooks,omitempty"`
		HookEvents []HookEventRow    `json:"hook_events,omitempty"`
		// Suggested tasks (DECISIONS 260).
		Suggestions []SuggestionRow `json:"suggestions,omitempty"`
		SuggestAsks []SuggestAskRow `json:"suggest_asks,omitempty"`
		// Keep going (DECISIONS 288).
		KeepGoing []KeepGoingRow `json:"keep_going,omitempty"`
		Chats     []ChatRow      `json:"chats,omitempty"` // DECISIONS 334
	}
	d := dump{}
	for _, k := range sortedKeys(m.bots) {
		d.Bots = append(d.Bots, m.bots[k])
	}
	for _, k := range sortedKeys(m.messages) {
		d.Messages = append(d.Messages, m.messages[k])
	}
	for _, k := range sortedKeys(m.runs) {
		d.Runs = append(d.Runs, m.runs[k])
	}
	for _, k := range sortedKeys(m.interrupts) {
		d.Interrupts = append(d.Interrupts, m.interrupts[k])
	}
	for _, k := range sortedKeys(m.artifacts) {
		d.Artifacts = append(d.Artifacts, m.artifacts[k])
	}
	ps := make([]string, 0, len(m.providers))
	for p := range m.providers {
		ps = append(ps, string(p))
	}
	sort.Strings(ps)
	for _, p := range ps {
		d.Providers = append(d.Providers, m.providers[provider.ID(p)])
	}
	for _, k := range sortedKeys(m.duties) {
		d.Duties = append(d.Duties, m.duties[k])
	}
	for _, k := range sortedKeys(m.windows) {
		d.Windows = append(d.Windows, m.windows[k])
	}
	for _, k := range sortedKeys(m.sends) {
		d.Sends = append(d.Sends, m.sends[k])
	}
	for _, k := range sortedKeys(m.groups) {
		d.Groups = append(d.Groups, m.groups[k])
	}
	for _, k := range sortedKeys(m.notes) {
		d.Notes = append(d.Notes, m.notes[k])
	}
	for _, k := range sortedKeys(m.deliveries) {
		d.Deliveries = append(d.Deliveries, m.deliveries[k])
	}
	for _, k := range sortedKeys(m.favorites) {
		d.Favorites = append(d.Favorites, m.favorites[k])
	}
	for _, k := range sortedKeys(m.updates) {
		d.Updates = append(d.Updates, m.updates[k])
	}
	d.Seen = m.seen
	for _, k := range sortedKeys(m.stops) {
		d.Stops = append(d.Stops, m.stops[k])
	}
	for _, k := range sortedKeys(m.devices) {
		d.Devices = append(d.Devices, m.devices[k])
	}
	for _, k := range sortedKeys(m.hooks) {
		d.Hooks = append(d.Hooks, m.hooks[k])
	}
	for _, k := range sortedKeys(m.hookEvents) {
		d.HookEvents = append(d.HookEvents, m.hookEvents[k])
	}
	for _, k := range sortedKeys(m.suggestions) {
		d.Suggestions = append(d.Suggestions, m.suggestions[k])
	}
	for _, k := range sortedKeys(m.suggestAsks) {
		d.SuggestAsks = append(d.SuggestAsks, m.suggestAsks[k])
	}
	for _, k := range sortedKeys(m.keepGoing) {
		d.KeepGoing = append(d.KeepGoing, m.keepGoing[k])
	}
	for _, k := range sortedKeys(m.chats) {
		d.Chats = append(d.Chats, m.chats[k])
	}
	return json.MarshalIndent(d, "", "  ")
}

func sortedKeys[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
