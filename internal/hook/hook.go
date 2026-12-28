// Package hook is the pure part of hooks (DECISIONS
// 218): a hook's rule, whether an event matches it, what Semper decides for
// a match, and the exact message the agent gets. It reads no clock, no
// network and no store, so the reducer, the mailbox watcher and the webhook
// door all call the same code, and a replay decides the same.
package hook

import "time"

// Kinds of source a hook listens to.
const (
	KindEmail   = "email"
	KindWebhook = "webhook"
)

// What a hook sends of an event.
const (
	IncludeFirstLines = "first_lines"  // the default: plain text, up to FirstLinesChars
	IncludeWhole      = "whole"        // the newest message, quoted history cut, up to WholeChars
	IncludeWhoAndWhat = "who_and_what" // sender, subject, time and ids only
)

// Hook states.
const (
	StateOff    = "off" // a new hook starts off: turning it on is the person's consent
	StateOn     = "on"
	StatePaused = "paused"
)

// Decisions for one matched event.
const (
	Fire    = "fire"    // sent without a click, under the hook's standing consent
	Confirm = "confirm" // one of the first matches: waits for the person's click
	Held    = "held"    // waits for a click: never dropped, never sent on its own
	Skipped = "skipped" // recorded with its reason, never sent
)

// Reasons, in the hook's log.
const (
	ReasonPaused      = "paused"
	ReasonOff         = "off"
	ReasonDuplicate   = "duplicate"
	ReasonOwnAddress  = "own_address"
	ReasonNewsletter  = "newsletter"
	ReasonAutoReply   = "automatic_reply"
	ReasonBounce      = "bounce"
	ReasonBulk        = "bulk"
	ReasonNoReply     = "no_reply"
	ReasonReply       = "reply"
	ReasonRuleChanged = "rule_changed"
	ReasonNotVerified = "not_verified"
	ReasonLate        = "late"
	ReasonBurst       = "burst"
	ReasonOverLimit   = "over_limit"
	ReasonDailyCap    = "daily_cap"
)

// Limits and numbers.
const (
	Confirmations   = 3                // the first matches wait for a click
	MaxAllPerHour   = 30               // fires an hour across every hook
	BurstMatches    = 10               // more matches than this in BurstWindow pause the hook
	BurstWindow     = 10 * time.Minute //
	LateAfter       = time.Hour        // mail seen later than this after it arrived is held
	MaxFailures     = 5                // failed sends in a row pause the hook
	FirstLinesChars = 500
	WholeChars      = 4000
	MaxSubjectChars = 200
)

// Limits caps one hook's fires. Over a limit, matches are held for a
// click, never dropped.
type Limits struct {
	PerHour       int `json:"per_hour"`
	PerDay        int `json:"per_day"` // the daily cap
	PerSenderHour int `json:"per_sender_hour"`
}

// DefaultLimits are 10 an hour, 50 a day and 3 an hour per sender.
func DefaultLimits() Limits { return Limits{PerHour: 10, PerDay: 50, PerSenderHour: 3} }

// Clamp keeps limits in a sane range: at least 1, and no more than the
// defaults allow across all hooks.
func (l Limits) Clamp() Limits {
	d := DefaultLimits()
	fix := func(v, def, max int) int {
		switch {
		case v <= 0:
			return def
		case v > max:
			return max
		}
		return v
	}
	return Limits{PerHour: fix(l.PerHour, d.PerHour, MaxAllPerHour), PerDay: fix(l.PerDay, d.PerDay, 500),
		PerSenderHour: fix(l.PerSenderHour, d.PerSenderHour, MaxAllPerHour)}
}

// Event is one thing a source saw that a hook's rule matched: an email or a
// webhook delivery, as the watcher or the door recorded it. It is the
// payload of the hook input, so it holds only what the gates and the
// message need: headers the rules read and sanitized text, never the raw
// message, never a credential.
type Event struct {
	Kind     string `json:"kind"`
	SourceID string `json:"source_id"` // the mailbox, or the hook for a webhook
	// Key is unique within the source: the Message-ID, or
	// folder:uidvalidity:uid without one; a webhook's webhook-id.
	Key string `json:"key"`
	// HookIDs are the hooks the source matched, in order; the reducer
	// matches again with the hooks as they are at that input.
	HookIDs []string `json:"hook_ids"`

	MessageID   string    `json:"message_id,omitempty"`
	InReplyTo   string    `json:"in_reply_to,omitempty"`
	References  string    `json:"references,omitempty"`
	From        string    `json:"from,omitempty"` // lower case
	FromName    string    `json:"from_name,omitempty"`
	Subject     string    `json:"subject,omitempty"`
	ReceivedAt  time.Time `json:"received_at"` // the server's arrival time; a webhook's timestamp
	Folder      string    `json:"folder,omitempty"`
	Labels      []string  `json:"labels,omitempty"`
	Text        string    `json:"text,omitempty"` // sanitized, at most WholeChars
	Trimmed     bool      `json:"trimmed,omitempty"`
	Attachments []string  `json:"attachments,omitempty"` // names only: files are never sent

	// The headers the always-on skips read.
	AutoSubmitted string `json:"auto_submitted,omitempty"`
	ListHeader    string `json:"list_header,omitempty"` // the first List-* header's name
	Precedence    string `json:"precedence,omitempty"`
	ReturnPath    string `json:"return_path,omitempty"`

	// Verified: the person's own mail server said the sender passed DMARC or
	// aligned DKIM (VerifiedBy is its id), or a webhook's signature checked.
	Verified   bool   `json:"verified,omitempty"`
	VerifiedBy string `json:"verified_by,omitempty"`
	// OwnAddress: from the mailbox itself, an alias, or an agent's address.
	OwnAddress bool `json:"own_address,omitempty"`
	// CaughtUp: seen while catching up after the watcher was away.
	CaughtUp bool `json:"caught_up,omitempty"`
}

// FromDomain is the part of the sender's address after the @.
func (e Event) FromDomain() string { return domainOf(e.From) }
