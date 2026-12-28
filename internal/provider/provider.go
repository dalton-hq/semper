// Package provider defines what Semper needs from an agent runtime: the bot
// roster, raw transcript entries, sends and approvals (ARCHITECTURE 5).
// Adapters fetch and act; they never write to the store.
package provider

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"time"

	"github.com/dalton-hq/semper/internal/fact"
)

// ID names a provider: "hermes", "claude", "claude-duet".
type ID string

// Capabilities says what a provider can do.
type Capabilities struct {
	ListBots, ReadHistory, Send, Approvals, Skills bool
	LiveStatus, Routines, Memory, Usage, Push      bool

	// DeepLinks: Semper can open the provider's own app at an agent, so an ask
	// Semper cannot answer is handed off there (DESIGN 5, DECISIONS 060).
	DeepLinks bool
	// AskReplies: a message reaches the agent while it waits on an ask of any
	// kind. Then every open ask offers Reply: say what to change, or answer in
	// words (DECISIONS 167).
	AskReplies bool
	// Replies: a send can answer one of the agent's messages
	// (SendRequest.ReplyToID) and the agent sees which. Without it Semper
	// quotes the message instead and sends no reply id (DECISIONS 193).
	Replies bool
	// Asks says, per shared ask kind (fact.AskChoice, fact.AskPermission...),
	// what AnswerAsk can do: AnswerChoose, AnswerSkip, AnswerCustom,
	// AnswerApprove, AnswerDeny, AnswerChange, AnswerSendDraft, AnswerDiscard. Empty:
	// Semper answers nothing for it.
	Asks map[string][]string
	// ChooseMany: AnswerChoose also answers a choice with several picks
	// (multi-select) and a choice in steps, from AnswerRequest.Steps
	// (DECISIONS 097). Without it such a choice is answered in words.
	ChooseMany bool
	// GroupChats: Send also takes a group chat (Bot.IsGroup), whose members
	// answer there (DECISIONS 124).
	GroupChats bool
	// The verbs beyond sending and answering, each only when the adapter
	// implements it (DECISIONS 079). Routines are not here: the roster
	// carries them, each with the actions Semper can take now
	// (Routine.Actions, DECISIONS 089).
	Stop bool // Stopper

	// Attach is what the agents take with a message beyond text (DECISIONS
	// 133). Zero: text only, and Attach.WhyNot says so.
	Attach AttachLimits
}

// Answer actions a provider may list in Capabilities.Asks.
const (
	AnswerChoose  = "choose"
	AnswerSkip    = "skip"
	AnswerCustom  = "custom"  // a typed answer
	AnswerApprove = "approve" // always once, never a standing permission
	AnswerDeny    = "deny"
	// AnswerChange says no with what to change (AnswerRequest.Text), where
	// the provider's no carries words: the agent gets them and can try again
	// another way (DECISIONS 167).
	AnswerChange    = "change"
	AnswerSendDraft = "send_draft" // send a draft exactly as shown
	AnswerDiscard   = "discard"    // throw a draft away
	// AnswerSignIn fills in a sign-in form and AnswerGiveSecret gives a
	// secret, with what the person typed (AnswerRequest.Form). Semper keeps
	// no copy of it.
	AnswerSignIn     = "sign_in"
	AnswerGiveSecret = "give_secret"
)

// Typed reports whether an answer carries values a person typed, which Semper
// never stores, logs or sends twice.
func Typed(action string) bool { return action == AnswerSignIn || action == AnswerGiveSecret }

// Bot is one agent or group in the roster.
type Bot struct {
	ID, Name, Title, Description string
	AvatarShape, AvatarColor     string
	IsGroup                      bool
	MemberIDs                    []string
	Hidden                       bool

	// Live state, when Capabilities.LiveStatus (DECISIONS 033).
	Running        bool      // a turn is running now
	AwaitingUser   bool      // the provider says it waits for the user
	Activity       string    // what it is doing, e.g. the tool it runs
	NewestEntryID  string    // changes when a new entry is added
	LastActivityAt time.Time // zero when unknown

	// Routines are what runs this agent on its own: a scheduled deployment,
	// a cron job, a scheduled task (DECISIONS 086, 089). Shown in the
	// agent's Details. Empty when none.
	Routines []Routine `json:",omitempty"`

	Raw json.RawMessage // the provider's record, untouched
}

// Routine states.
const (
	RoutineActive = "active"
	RoutinePaused = "paused"
	// RoutineUnknown: the provider does not say whether it is on (a Claude
	// Desktop local task keeps that in the app, not in its file).
	RoutineUnknown = "unknown"
)

// Routine actions: what a person can tell a routine to do from Semper, each
// with its own click (provider.RoutineActor).
const (
	RoutineRunNow = "run_now"
	RoutinePause  = "pause"
	RoutineResume = "resume"
)

// Routine run states.
const (
	RunStarted = "started" // the provider started it: the thread shows the rest
	RunFailed  = "failed"  // the provider could not start it, or its run failed
	RunSeen    = "seen"    // Semper found a session it made, by inference
)

// Routine is one thing that runs an agent on its own, as the provider says
// it. Text is sanitized by the adapter. Times are the provider's.
type Routine struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	// Prompt is what the routine asks the agent each time, when known.
	Prompt string `json:"prompt,omitempty"`
	// Schedule is a 5-field cron in TimeZone, when the provider shares it.
	Schedule string `json:"schedule,omitempty"`
	TimeZone string `json:"time_zone,omitempty"`
	// ScheduleNote says in words what Semper knows of the schedule when it
	// has no cron: "Runs only when started", "Set in Claude Desktop".
	ScheduleNote string     `json:"schedule_note,omitempty"`
	State        string     `json:"state"`                   // RoutineActive, RoutinePaused, RoutineUnknown
	PausedReason string     `json:"paused_reason,omitempty"` // in words, when paused for a reason other than a person
	NextRunAt    *time.Time `json:"next_run_at,omitempty"`
	// Actions are the routine actions Semper can take for it now.
	Actions []string `json:"actions,omitempty"`
	// CannotStart says plainly why Semper cannot start it, when it cannot.
	CannotStart string `json:"cannot_start,omitempty"`
	// OpenURL is where the person manages it in the provider's own app.
	OpenURL string       `json:"open_url,omitempty"`
	Runs    []RoutineRun `json:"runs,omitempty"` // newest first, a few
	// LastRunAt is when it last ran, for a provider that says so but lists
	// no runs.
	LastRunAt *time.Time `json:"last_run_at,omitempty"`
}

// RoutineRun is one time a routine ran, or tried to.
type RoutineRun struct {
	ID      string    `json:"id"`
	At      time.Time `json:"at"`
	Trigger string    `json:"trigger,omitempty"` // schedule | manual, when known
	State   string    `json:"state"`             // RunStarted, RunFailed, RunSeen
	// SessionID is the session the run made: its entries in the agent's
	// thread have ids that start with "<SessionID>:".
	SessionID string `json:"session_id,omitempty"`
	Error     string `json:"error,omitempty"`
	// Inferred: Semper matched the run to the routine itself; the provider
	// did not say so.
	Inferred bool `json:"inferred,omitempty"`
	// RunID is the Semper run the session's messages belong to. Adapters
	// leave it empty: the engine links it once it read the session.
	RunID string `json:"run_id,omitempty"`
}

// RawEntry is exactly what the provider returned for one transcript entry.
type RawEntry struct {
	Provider ID
	BotID    string
	EntryID  string // empty ids are allowed but never deduped
	Seq      *int64 // when the provider has one
	JSON     json.RawMessage
}

// Cursor is how far a bot's transcript has been read.
type Cursor struct {
	LastEntryID string
	LastSeq     *int64
}

// Empty reports whether nothing has been read yet.
func (c Cursor) Empty() bool { return c.LastEntryID == "" && c.LastSeq == nil }

// FetchOptions bounds one Fetch.
type FetchOptions struct {
	PageSize  int       // default 50, max 200
	MaxWalk   int       // most entries to read back looking for the cursor; default 1000
	EnsureIDs []string  // entries to return again even when old (open asks), ARCHITECTURE 9.3
	Since     time.Time // with an empty cursor: read back until entries are older than this
}

// Page is the result of one Fetch.
type Page struct {
	Entries []RawEntry // oldest first: everything newer than the cursor, plus EnsureIDs found
	Next    Cursor
	GapWalk bool // the cursor was not found within MaxWalk: history may be incomplete
	// Once: an entry whose id Semper has, in any version, is left as it is.
	// A program that says the same thing twice, on two ways, says it once
	// (DECISIONS 384).
	Once bool
}

// SendRequest is one prompt to a bot.
type SendRequest struct {
	BotID string
	Text  string
	Nonce string // idempotency key made by the engine and kept in the outbox
	// ChatID is the agent's chat the message is for (DECISIONS 334), when the
	// person wrote in one. Only an agent with writable chats gets one.
	ChatID string
	// ReplyToID: the entry this message answers, an ask or a message. Only
	// where Capabilities.Replies or AskReplies; others ignore it (DECISIONS 193).
	ReplyToID string
	// Attachments are the files to send with the text, each with its bytes,
	// read from the attachments folder for this one delivery (DECISIONS 133).
	// Text may be empty when there is at least one.
	Attachments []Attachment
}

// Attachment is one file to send: what names it, and its bytes. It never
// prints the bytes.
type Attachment struct {
	fact.Attachment
	Data []byte
}

func (a Attachment) String() string {
	return fmt.Sprintf("Attachment{%s %s %d bytes}", a.ID, a.MIME, len(a.Data))
}

// Delivery is what happened to a send.
type Delivery int

const (
	DeliveryUnknown Delivery = iota
	DeliveryAccepted
	DeliveryPending
	DeliveryRejected
	DeliveryNotFound
	// DeliveryHeld: nothing went out. Semper keeps the message for an agent
	// that reports to it, until the agent picks it up (DECISIONS 175). It is
	// never checked or sent again.
	DeliveryHeld
)

// Provider is one agent runtime.
type Provider interface {
	ID() ID
	Capabilities() Capabilities
	Connect(ctx context.Context) error
	ListBots(ctx context.Context) ([]Bot, error)
	Fetch(ctx context.Context, botID string, cur Cursor, opt FetchOptions) (Page, error)
	Send(ctx context.Context, req SendRequest) (Delivery, error)
	SendStatus(ctx context.Context, botID, nonce string) (Delivery, error)
}

// AnswerRequest is one answer to an ask (DESIGN 5, DECISIONS 041, 083).
type AnswerRequest struct {
	BotID   string
	EntryID string
	AskKind string   // a shared ask kind
	Action  string   // one of the Answer* actions
	Values  []string // choose: the option values
	Text    string   // custom: the typed answer; change: what to change
	// Nonce is the answer's own, from its outbox row: a change sends your
	// words with it as their message id, so they are never sent twice
	// (DECISIONS 167).
	Nonce string
	// Choose on a multi-select choice (one) or a choice in steps (one per
	// step): each step as the person saw it, with their picks (DECISIONS 097).
	Steps []fact.StepAnswer

	// The provider's handle on the ask, as the person saw it: Hermes Agent
	// needs the run, the prompt id and its execution_generation.
	RunID      string
	RequestID  string
	Generation *int64

	// AnswerSendDraft: the provider's own draft object from the version the
	// person saw, sent unchanged, or an email as they edited it on screen,
	// and its platform.
	Draft    json.RawMessage
	Platform string
	// AnswerSendDraft on an email: the signature Semper showed under the
	// body, as the provider's HTML ("" for none), sent back as shown; nil
	// sends none.
	ShownSignature *string

	// AnswerSignIn and AnswerGiveSecret: what the person typed, by field id
	// (fact.SecretFieldID for a secret). WRITE ONLY: an adapter puts it into
	// its one call and keeps nothing; it never logs it, wraps it in an error
	// or prints the request.
	Form map[string]string `json:"-"`
	// AnswerSignIn: also keep the values in the provider's own vault.
	SaveInProvider bool
}

// String shows the request without a typed value: only the fields' ids, so
// printing a request with %v or %+v never shows one.
func (r AnswerRequest) String() string {
	ids := make([]string, 0, len(r.Form))
	for k := range r.Form {
		ids = append(ids, k)
	}
	sort.Strings(ids)
	return fmt.Sprintf("{BotID:%s EntryID:%s AskKind:%s Action:%s Values:%q Steps:%d RequestID:%s Form:%v (values hidden) SaveInProvider:%v}",
		r.BotID, r.EntryID, r.AskKind, r.Action, r.Values, len(r.Steps), r.RequestID, ids, r.SaveInProvider)
}

// GoString is String.
func (r AnswerRequest) GoString() string { return r.String() }

// Answerer is a provider that can answer asks. It is optional: a provider
// without it shows "Open in <app>" only.
type Answerer interface {
	AnswerAsk(ctx context.Context, req AnswerRequest) error
}

// HeldWaker is a provider that wakes an agent once Semper keeps words for
// it (OpenAI dots' MCP Event, DECISIONS 201). The outbox calls Held after it
// recorded a send or an answer as held, so a woken agent finds it waiting.
// Held posts at most once and never retries an unclear result.
type HeldWaker interface {
	Held(ctx context.Context, botID string)
}

// Settler is optional for an Answerer: it says which answers close their ask
// as soon as the provider accepts them, because no read is known to show
// them (DECISIONS 081). Every other answer waits for a read.
type Settler interface {
	SettlesOnAccept(askKind, action string) bool
}

// Stopper stops the turn an agent is running now (the Stop verb). ran
// reports whether one was running.
type Stopper interface {
	StopRun(ctx context.Context, botID string) (ran bool, err error)
}

// Ratings a person gives a run. They stay in Semper (DECISIONS 077).
const (
	RatingGood    = "good"
	RatingNotGood = "not_good"
)

// Follower is a provider that follows what its agents do as it happens, such
// as a Hermes run's live events (DECISIONS 099). It is optional. Follow runs
// until ctx ends and calls changed with an agent's id whenever a read of that
// agent would show something new; the poller then reads it at once. Follow
// records nothing itself: what the reads return stays the input.
type Follower interface {
	Follow(ctx context.Context, changed func(botID string))
}

// Versioner is a provider that can say which version of its tool Semper
// reads: Hermes Agent, Claude Desktop (DECISIONS 149). It
// is optional. ToolVersion reads what the tool says about itself, from its
// app's own files or the health answer of the address the person gave, and
// never anything else; "" means it cannot tell now. The poller asks about
// once a minute, and Semper records a version only when it changed.
type Versioner interface {
	ToolVersion(ctx context.Context) (string, error)
}

// Sleeper is a provider whose agents sleep when idle and wake when one runs
// or a person acts. It is optional. A
// read made with a ctx from Background never wakes them: it fails with
// ErrAsleep instead. While they sleep the poller asks Awake at a slow pace,
// and Awake must never wake them either. A provider that sleeps but is not a
// Sleeper is asked with a background roster read instead.
type Sleeper interface {
	Awake(ctx context.Context) (bool, error)
}

type backgroundKey struct{}

// Background marks ctx as a read nobody asked for: the poller's own cadence.
// A provider must not wake sleeping agents for it, and says ErrAsleep
// instead. A read without it is one a person asked for, by
// opening an agent, sending, answering, or clicking Retry, or a command.
func Background(ctx context.Context) context.Context {
	return context.WithValue(ctx, backgroundKey{}, true)
}

// IsBackground reports whether ctx came from Background.
func IsBackground(ctx context.Context) bool {
	b, _ := ctx.Value(backgroundKey{}).(bool)
	return b
}

// RoutineRequest is one routine action a person asked for.
type RoutineRequest struct {
	BotID     string
	RoutineID string
	Action    string // RoutineRunNow, RoutinePause, RoutineResume
}

// RoutineActor is a provider that can run, pause or resume a routine. It is
// optional. ActOnRoutine is called once per click: an error that is not
// ErrRefused, ErrNotImplemented or ErrAuthExpired means the outcome is
// unknown, and Semper never calls it again on its own.
type RoutineActor interface {
	ActOnRoutine(ctx context.Context, req RoutineRequest) error
}

// Errors adapters map their failures to, so the poller can react the same way
// for every provider.
var (
	ErrAuthExpired    = errors.New("the provider sign-in expired")
	ErrRateLimited    = errors.New("the provider asked Semper to slow down")
	ErrUnavailable    = errors.New("the provider is not answering")
	ErrNotImplemented = errors.New("not available in this version of Semper")
	// ErrRefused means the provider answered and did not accept; the error
	// carries its reason. Nothing changed, so it is safe to show and retry.
	ErrRefused = errors.New("the provider refused")
	// ErrAsleep means the provider's agents sleep, and a background read did
	// not wake them. Nothing failed: the poller stops reading
	// and asks a Sleeper at a slow pace until they are up or a person acts.
	ErrAsleep = errors.New("the provider's agents are asleep")
	// ErrStopped means Semper stopped calling the provider, or one kind of
	// its calls: the provider refused Semper itself, or Semper was told to
	// stop (DECISIONS 180, 181). Nothing was sent. The poller stops reading
	// until Retry, and nothing is tried another way.
	ErrStopped = errors.New("stopped: Semper no longer makes this call to the provider")
	// ErrHeld means an answer did not go out: Semper keeps it for an agent
	// that reports to it, until the agent picks it up (DECISIONS 175). The
	// answer is taken, as DeliveryHeld is for a send.
	ErrHeld = errors.New("kept in Semper until the agent picks it up")
	// ErrAskGone means the provider answered that it no longer has the ask:
	// it was answered or it ended there (DECISIONS 286). The answer changed
	// nothing, and nothing can answer the ask now, so it leaves Needs you:
	// never as answered. It is also ErrRefused.
	ErrAskGone = errors.New("the provider no longer has this ask")
)

// Refused is a refusal in words for the person, as written, with nothing
// before them. It is ErrRefused: nothing changed.
type Refused string

func (r Refused) Error() string { return string(r) }

// Is makes a Refused match ErrRefused.
func (r Refused) Is(target error) bool { return target == ErrRefused }

// AskGone is ErrAskGone in words for the person, as written: what happened
// and what to do next. It is ErrRefused too: nothing changed (DECISIONS 286).
type AskGone string

func (g AskGone) Error() string { return string(g) }

// Is makes an AskGone match ErrAskGone and ErrRefused.
func (g AskGone) Is(target error) bool { return target == ErrAskGone || target == ErrRefused }

// Stopped is a call Semper did not make, or stopped making, because of a
// stop (DECISIONS 180, 181). Its text is one sentence for the person, such
// as "Muse refused Semper's sends. Semper will not try another way." It
// is both ErrStopped and ErrRefused: nothing was sent, so a send ends
// refused, and nothing is retried.
type Stopped string

func (s Stopped) Error() string { return string(s) }

// Is makes a Stopped match ErrStopped and ErrRefused.
func (s Stopped) Is(target error) bool { return target == ErrStopped || target == ErrRefused }

// Stop causes.
const (
	// StopRefused: the provider refused Semper itself (DECISIONS 180).
	StopRefused = "refused"
	// StopRemote: the latest Semper release turned the provider off for
	// every Semper (DECISIONS 181).
	StopRemote = "remote"
)

// Stop is something Semper stopped calling. A refused read, or the remote
// switch, stops every call (All); a refused write stops its kind of call.
type Stop struct {
	Cause   string `json:"cause"`             // StopRefused or StopRemote
	All     bool   `json:"all,omitempty"`     // every call is off
	Method  string `json:"method,omitempty"`  // refused: the call the provider refused
	What    string `json:"what,omitempty"`    // refused: its kind, in words: reads, sends, answers...
	Status  int    `json:"status,omitempty"`  // refused: the HTTP status
	Message string `json:"message,omitempty"` // refused: what the provider said, scrubbed; remote: the reason given
}

// Halter is a provider that stops itself when it is refused, and that the
// daemon tells what is off: the stops on record (DECISIONS 180, 181). It is
// optional; Grok Bot's official mode and the connector have it.
type Halter interface {
	// OnRefused sets what hears of each refusal, once, after the adapter
	// switched the refused calls off. The daemon records it as an input.
	OnRefused(func(Stop))
	// SetStops replaces what is off with these stops. Nothing is reported.
	SetStops([]Stop)
}

// WordsNotSent is a change (AnswerChange) whose no landed but whose words
// may not have gone after it (DECISIONS 167). The ask is answered, so the
// outbox records the answer as taken, with Note saying what became of the
// words, instead of putting back an ask the provider already closed.
type WordsNotSent struct {
	Note string
}

func (e *WordsNotSent) Error() string { return e.Note }

// CertificateError means a provider on another machine showed a certificate
// that did not pass the check, so the connection stopped at the handshake and
// nothing was sent (DECISIONS 109). Problem names what was wrong in words for
// the person, such as "its certificate has expired or is not valid yet".
// Adapters wrap it in ErrUnavailable: the poller backs off as for any
// failure, and says the problem as the reason once degraded.
type CertificateError struct {
	Problem string
	Err     error
}

func (e *CertificateError) Error() string { return e.Problem + ": " + e.Err.Error() }
func (e *CertificateError) Unwrap() error { return e.Err }
