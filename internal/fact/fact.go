// Package fact is what one raw provider entry means to the engine, the same
// for every provider (DECISIONS 060). Each provider has its
// own normalizer, pure and versioned, that turns one raw entry into one Fact:
// Hermes Agent's in internal/provider/hermes/normalize, for one. The engine
// picks one by provider.
package fact

import (
	"encoding/json"
	"regexp"
	"strings"
	"time"

	"github.com/dalton-hq/semper/internal/receipt"
)

// Kind says what an entry was.
type Kind string

const (
	UserMessage Kind = "user_message" // someone or something prompted the agent
	BotMessage  Kind = "bot_message"  // the agent's output, including asks
	SystemNote  Kind = "system_note"  // routine edits, notices, calls
	KindUnknown Kind = "unknown"      // kept raw, shown as other
	// UsageReport is what one model request used (Tokens), with no words:
	// it adds to its run and is no message (DECISIONS 217).
	UsageReport Kind = "usage"
)

// Roles match messages.role in the schema.
const (
	RoleUser     = "user"
	RoleBot      = "bot"
	RoleSystem   = "system"
	RoleApproval = "approval"
	RoleOther    = "other"
)

// Time sources match messages.at_source.
const (
	AtEntry = "entry"
	AtSeen  = "seen"
)

// Trigger says who started a run, for the first fact of a run (DECISIONS 031).
type Trigger string

const (
	TriggerUser    Trigger = "user"
	TriggerBot     Trigger = "bot"
	TriggerEvent   Trigger = "event"
	TriggerUnknown Trigger = "unknown"
	// TriggerSchedule is a run the provider started on a schedule it keeps,
	// such as a Claude Managed Agents scheduled deployment.
	TriggerSchedule Trigger = "schedule"
)

// Shared ask kinds (DECISIONS 032, 060).
const (
	AskChoice     = "choice"
	AskSignIn     = "sign_in"
	AskSecret     = "secret"
	AskEmailDraft = "email_draft"
	AskComputer   = "computer"
	AskConnect    = "connect"
	AskPermission = "permission" // run a risky tool once, or not (Hermes Agent approvals)
)

// Fact is what one entry means to the engine.
type Fact struct {
	Kind        Kind             `json:"kind"`
	EntryID     string           `json:"entry_id,omitempty"`
	Seq         *int64           `json:"seq,omitempty"`
	RequestID   string           `json:"request_id,omitempty"`
	At          time.Time        `json:"at"`
	AtSource    string           `json:"at_source"`
	Role        string           `json:"role"`
	Text        string           `json:"text,omitempty"` // sanitized, receipt blocks removed
	ReplyToID   string           `json:"reply_to_id,omitempty"`
	Trigger     Trigger          `json:"trigger,omitempty"` // user messages only
	ClientNonce string           `json:"client_nonce,omitempty"`
	FromAgentID string           `json:"from_agent_id,omitempty"`
	ToAgentID   string           `json:"to_agent_id,omitempty"`
	Ask         *Ask             `json:"ask,omitempty"`
	Receipt     *receipt.Receipt `json:"receipt,omitempty"`
	// NeedsDetails go on the question a blocked receipt raises, beside its
	// summary: the agent also waits in its own app (DECISIONS 202).
	NeedsDetails []Detail `json:"needs_details,omitempty"`
	ReceiptError string   `json:"receipt_error,omitempty"`
	Links        []Link   `json:"links,omitempty"` // http(s) links in bot text, with their words (links.go)
	// TurnEnded: the provider says the agent finished this turn (Hermes's
	// finish_reason "stop", or a failed turn). The run closes then, unless it
	// waits on a person, instead of after a quiet spell.
	TurnEnded bool `json:"turn_ended,omitempty"`
	// TurnFailed: the turn ended without doing the work, in the provider's
	// own mark (Hermes's failed_turn, Claude's retries_exhausted). FailedWhy
	// is the reason when the entry gives one, sanitized (DECISIONS 322, 378).
	TurnFailed bool   `json:"turn_failed,omitempty"`
	FailedWhy  string `json:"failed_why,omitempty"`
	// IsReport: the bot message is what the run ends with, so its first line
	// is the run's summary, not the first line the bot wrote on the way. Only
	// Semper's own bots say so (DECISIONS 343).
	IsReport bool `json:"is_report,omitempty"`
	// Routine is the name of the scheduled job whose session the entry is
	// from, when the provider's session names it, sanitized (DECISIONS 322).
	Routine string `json:"routine,omitempty"`
	// RoutineID is the same by the provider's id for it, when the session
	// carries only that: a Claude scheduled deployment (DECISIONS 378).
	RoutineID string `json:"routine_id,omitempty"`
	// Via is the surface a message came through, as the provider names it
	// ("telegram", "cli", "cron"), sanitized. Empty for the person's own
	// messages from Semper and for providers that do not say.
	Via string `json:"via,omitempty"`
	// FromSemper marks the person's message in the conversation Semper
	// writes in, for a provider whose entries carry no nonce of Semper's
	// (Hermes's own session, Claude's conversation session): Semper sent it,
	// and the engine finds which send by its words and files (DECISIONS 184).
	FromSemper bool `json:"from_semper,omitempty"`
	// Author is who wrote a bot message in a group chat: the member agent's
	// name as the provider gives it, sanitized, and AuthorID its id there.
	// Empty outside group chats (DECISIONS 124).
	Author   string `json:"author,omitempty"`
	AuthorID string `json:"author_id,omitempty"`
	// Attachments are the files the entry itself shows (DECISIONS 133): a
	// Claude user message's image and document blocks. Empty for a provider
	// whose entries do not say; then a message from Semper takes the files
	// its send carried.
	Attachments []Attachment `json:"attachments,omitempty"`
	// Delivered names messages Semper held for an agent that reports to
	// Semper, by entry id, which the agent has now picked up (DECISIONS 175).
	Delivered []string `json:"delivered,omitempty"`
	// ToolSteps are the tool steps a note shows (DECISIONS 215): Hermes's
	// assistant row names every call it makes. Empty for any other entry.
	ToolSteps []ToolStep `json:"tool_steps,omitempty"`
	// Tokens is what a UsageReport counted (DECISIONS 217).
	Tokens *Tokens `json:"tokens,omitempty"`
	// Suggestions are the tasks an agent suggested through Semper's
	// semper_suggest tool, on the note that records the call (DECISIONS 260).
	Suggestions []Suggestion `json:"suggestions,omitempty"`
	// Chat is the agent's conversation, or the job it repeats, the entry is
	// from (DECISIONS 334). Nil for a provider with one transcript per
	// agent, and for an entry that does not say.
	Chat *Chat `json:"chat,omitempty"`
	// Asked is what the person asked the agent for in its own app, as the
	// agent told Semper at its check-in, sanitized (DECISIONS 335).
	Asked string `json:"asked,omitempty"`
	// RunKey names the run the entry is from, by the id the program that runs
	// it gave: its start and its end are then one run, whenever each reached
	// Semper and whatever else ran in the chat (DECISIONS 384). Empty for an
	// entry that does not say: then the chat's open run takes it.
	RunKey string `json:"run_key,omitempty"`
}

// Chat names the chat an entry is from (DECISIONS 334).
type Chat struct {
	ID string `json:"id"` // unique within the agent
	// Title is the chat's name when the entry gives it, sanitized: it is the
	// chat's from then on. Empty leaves the one it has.
	Title string `json:"title,omitempty"`
	// Job: a scheduled or repeated job, whose every run is in this chat.
	Job bool `json:"job,omitempty"`
	// Writable: the person can write in it from Semper.
	Writable bool `json:"writable,omitempty"`
}

// Suggestion is one task an agent suggests it could take on next: its
// words, sanitized and capped (DECISIONS 260).
type Suggestion struct {
	Title string `json:"title"`
	Why   string `json:"why,omitempty"`
	// For is the other agent the task is for, by the name the agent gave
	// (DECISIONS 307); empty when the task is its own.
	For string `json:"for,omitempty"`
}

// Attachment names one file sent with a message (DECISIONS 133). The bytes
// are never here: ID is their SHA-256, the name of the file Semper keeps
// in its attachments folder (internal/attach), empty when Semper never had them.
type Attachment struct {
	ID     string `json:"id,omitempty"`
	Name   string `json:"name,omitempty"`
	MIME   string `json:"mime"`
	Size   int64  `json:"size,omitempty"`
	Width  int    `json:"width,omitempty"`
	Height int    `json:"height,omitempty"`
}

// Ask is something the agent waits on a person for.
type Ask struct {
	Kind       string   `json:"kind"`
	Open       bool     `json:"open"`
	Resolvable bool     `json:"resolvable"` // Semper can approve or deny it
	Title      string   `json:"title,omitempty"`
	Status     string   `json:"status,omitempty"`
	RequestID  string   `json:"request_id,omitempty"`
	Details    []Detail `json:"details,omitempty"`
	Truncated  bool     `json:"truncated,omitempty"`

	// A choice's options, with the value the provider records as the answer.
	Options     []Option `json:"options,omitempty"`
	AllowCustom bool     `json:"allow_custom,omitempty"`
	MultiSelect bool     `json:"multi_select,omitempty"`
	Answer      string   `json:"answer,omitempty"` // the chosen options' labels, or the raw value
	// Steps: a choice asked in two or more steps, each with its own options
	// (DECISIONS 097). Then Options, AllowCustom and MultiSelect are unused.
	Steps []Step `json:"steps,omitempty"`

	// ExpiresAt is when the provider gives up on the ask and fails closed
	// (Hermes Agent approvals: 300 s, then denied). nil: no hard deadline.
	ExpiresAt *time.Time `json:"expires_at,omitempty"`
	// RunID and Generation name the provider's run and the version of the
	// ask an answer must quote (Hermes Agent's run id and
	// execution_generation). Empty for providers that do not need them.
	RunID      string `json:"run_id,omitempty"`
	Generation *int64 `json:"generation,omitempty"`

	// Draft is an unsent draft, whole (AskEmailDraft, every platform).
	Draft *Draft `json:"draft,omitempty"`

	// Form is what a sign-in or a secret request asks a person to type
	// (AskSignIn, AskSecret). Resolvable says Semper can send it.
	Form *Form `json:"form,omitempty"`

	// Why says, as one of the Why codes, why Semper cannot answer an ask
	// that is not Resolvable, when the provider's entry shows it. The API
	// turns it into one plain sentence. Empty when nothing more is known.
	Why string `json:"why,omitempty"`
}

// Why codes: why Semper hands an ask off instead of answering it.
const (
	// WhyPaymentCard: a payment card form. Never answered (DECISIONS 045).
	WhyPaymentCard = "payment_card"
)

// SecretFieldID is the one field of a secret request's form: Semper names
// it, the provider takes one value.
const SecretFieldID = "secret"

// Form is a form the agent asks a person to fill in: a sign-in, or one secret.
// It describes the fields and never holds a value a person typed: only the
// provider's own default, and only for a field that is not secret. Semper
// sends what the person types straight to the provider, once, and keeps no
// copy. Text is sanitized.
type Form struct {
	Title       string      `json:"title,omitempty"`
	Instruction string      `json:"instruction,omitempty"`
	Fields      []FormField `json:"fields"`
	// SaveAvailable: the provider can keep the values in its own vault, so
	// the agent can sign in by itself next time.
	SaveAvailable bool `json:"save_available,omitempty"`
	// Site is the site a sign-in is for, as the provider names it.
	Site string `json:"site,omitempty"`
	// Target says where a secret goes, in words.
	Target string `json:"target,omitempty"`
}

// FormField is one field of a form. ID is the provider's own key for the
// value, unsanitized like Option.Value and never shown.
type FormField struct {
	ID       string `json:"id"`
	Label    string `json:"label,omitempty"`
	Type     string `json:"type"` // text, email, password, otp, tel, number, date, checkbox, select
	Required bool   `json:"required,omitempty"`
	// Secret: masked while typed, never shown again, never prefilled.
	Secret bool `json:"secret,omitempty"`
	// Default prefills a field that is not secret.
	Default string `json:"default,omitempty"`
	// Options are what a select field offers: its value is one of them.
	Options []Option `json:"options,omitempty"`
}

// Draft is an unsent draft as the provider shows it. The
// display fields are sanitized; Raw is the provider's own object, unchanged,
// which is what a send carries.
type Draft struct {
	Platform string `json:"platform"` // email, slack, meeting_chat, imessage, or what the provider says
	// From is an email's sending address as the provider verified it, when
	// it names one, else the draft's own.
	From    string   `json:"from,omitempty"`
	To      []string `json:"to,omitempty"`
	Cc      []string `json:"cc,omitempty"`
	Bcc     []string `json:"bcc,omitempty"`
	Subject string   `json:"subject,omitempty"`
	Body    string   `json:"body,omitempty"`
	// Whole: every field of the provider's draft is one of the above, on a
	// platform Semper can send to, so what Semper shows is all that is sent.
	Whole bool            `json:"whole"`
	Raw   json.RawMessage `json:"raw,omitempty"`

	// An email's signature: Signature is the text Semper
	// shows, SignatureHTML the provider's HTML it came from, which a send
	// carries back as the signature shown. Both empty when the provider adds
	// none, or nothing in it shows.
	Signature     string `json:"signature,omitempty"`
	SignatureHTML string `json:"signature_html,omitempty"`
	// InReplyTo and Forwarding name the message an email answers or
	// forwards, as the provider words them.
	InReplyTo  string `json:"in_reply_to,omitempty"`
	Forwarding string `json:"forwarding,omitempty"`
	// FromChoices are the sending addresses the provider verified, when
	// there are two or more: From can be changed to any one of them.
	FromChoices []string `json:"from_choices,omitempty"`
}

// HardDeadline reports whether the provider ends the ask on its own at
// ExpiresAt. Such an ask is shown with its deadline and as expired after it.
func (a *Ask) HardDeadline() bool { return a != nil && a.ExpiresAt != nil }

// Step is one step of a choice asked in several steps.
type Step struct {
	Prompt string `json:"prompt"` // sanitized, shown
	// Key is the step's prompt as the provider's answer names it: as the
	// provider sent it, unsanitized, like Option.Value. Never shown.
	Key         string   `json:"key,omitempty"`
	Options     []Option `json:"options"`
	MultiSelect bool     `json:"multi_select,omitempty"`
	AllowCustom bool     `json:"allow_custom,omitempty"`
	Answer      []string `json:"answer,omitempty"` // once answered: the picks' labels, then any typed answer
}

// StepAnswer is one step of a choice as the person saw it and what they
// picked in it. An answer with several picks carries one (a multi-select
// choice, Key empty) or one per step (a choice in steps), so the provider
// can build its answer from exactly what was shown (DECISIONS 097).
type StepAnswer struct {
	Key         string   `json:"key,omitempty"`
	Options     []string `json:"options"` // the values offered, in order
	MultiSelect bool     `json:"multi_select,omitempty"`
	AllowCustom bool     `json:"allow_custom,omitempty"`
	Values      []string `json:"values,omitempty"` // the values picked
	Text        string   `json:"text,omitempty"`   // a typed answer
}

// Option is one choice. Value is what answering sends; Label is what a person sees.
type Option struct {
	Label   string `json:"label"`
	Value   string `json:"value"`
	Primary bool   `json:"primary,omitempty"`
}

// Detail is one labeled line of an ask.
type Detail struct {
	Key   string `json:"key"`
	Value string `json:"value"`
}

// Normalizer turns one raw entry of one provider into one fact. Entry must be
// pure (no clock, no network) and never fail: anything it does not understand
// is a KindUnknown fact. Version grows whenever Entry's output changes.
type Normalizer struct {
	Version int
	Entry   func(raw json.RawMessage, seenAt time.Time) Fact
}

// Unknown is the normalizer for a provider Semper has none for: every entry is
// kept, as "other", with the time Semper saw it.
var Unknown = Normalizer{Version: 0, Entry: func(raw json.RawMessage, seenAt time.Time) Fact {
	f := Fact{Kind: KindUnknown, Role: RoleOther, At: seenAt.UTC(), AtSource: AtSeen}
	var head struct {
		ID string `json:"id"`
	}
	if json.Unmarshal(raw, &head) == nil {
		f.EntryID = head.ID
	}
	return f
}}

var (
	// CSI (ESC [ ... final byte) and OSC (ESC ] ... BEL or ESC \) sequences.
	ansi = regexp.MustCompile(`\x1b\[[0-?]*[ -/]*[@-~]|\x1b\][^\x07\x1b]*(\x07|\x1b\\)`)
)

// Sanitize strips terminal escapes and control characters, keeping \n and \t.
// Every normalizer runs provider text through it.
func Sanitize(s string) string {
	s = ansi.ReplaceAllString(s, "")
	return strings.Map(func(r rune) rune {
		if r == '\n' || r == '\t' {
			return r
		}
		if r < 0x20 || r == 0x7f || (r >= 0x80 && r < 0xa0) {
			return -1
		}
		return r
	}, s)
}
