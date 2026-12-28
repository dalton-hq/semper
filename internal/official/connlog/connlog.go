// Package connlog is the Semper connector's connection log (DECISIONS 299):
// what happened to each platform's connections, kept so the person can review
// it in the platform's setup sheet, after a restart too.
//
// It keeps requests to connect and how each ended, connections made and
// revoked, address changes, connections left on an old address, and calls the
// door or a tool refused. A call that went through is an input instead, in the
// agent's thread (DECISIONS 298). The log is operational state, like the
// grants (migration 0026): never replayed, never an input. Requests stay in
// memory (DECISIONS 283); only their outcome is written here.
//
// It never keeps a token, an authorization code, a request's page id or a
// match word. It keeps Semper's own words, a client's name, hosts, an agent's
// name and a tool's name, each cleaned and capped.
package connlog

import (
	"context"
	"io"
	"log/slog"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/dalton-hq/semper/internal/fact"
	"github.com/dalton-hq/semper/internal/provider"
)

// Kinds of entry.
const (
	KindRequest   = "request"   // a platform asked to connect; Outcome says how it ended
	KindConnected = "connected" // the person's Allow made a connection
	KindRevoked   = "revoked"   // a connection was revoked; Words say by whom
	KindAddress   = "address"   // the public address changed: From, then Host
	KindRefused   = "refused"   // a call the door or a tool refused; Outcome says why
	KindUnused    = "unused"    // a connection not used since the address changed, while a newer one is used
)

// How a request to connect ended.
const (
	OutcomeWaiting  = "waiting"
	OutcomeAllowed  = "allowed"
	OutcomeDenied   = "denied"
	OutcomeExpired  = "expired"
	OutcomeReplaced = "replaced"
	OutcomeEnded    = "ended" // the platform was turned off
)

// Why a call was refused.
const (
	WhyNoToken       = "no_token"       // no connection: how a platform starts to connect
	WhyUnknownToken  = "unknown_token"  // a token Semper does not know: revoked, or long expired
	WhyExpiredToken  = "expired_token"  // an access token past its hour
	WhyRevoked       = "revoked"        // a token of a revoked connection
	WhyOtherPlatform = "other_platform" // a token Semper issued for another platform
	WhyPlatformOff   = "platform_off"   // the platform is off in Semper
	WhyUnknownPath   = "unknown_path"   // a path no platform has
	WhyArguments     = "arguments"      // a tool's arguments Semper cannot take
	WhyAgent         = "agent"          // a name Semper cannot keep, one another connection uses, or no room for another agent
	WhyNotSaved      = "not_saved"      // Semper could not save or read: its own fault
)

// Caps, in characters, on what an entry keeps.
const (
	MaxWords = 400
	maxShort = 100
)

// MaxEntries is how many entries a platform keeps: the oldest go first. Each
// share has its own part of it (DECISIONS 312): anyone who knows Semper's
// address can cause refusals and requests, and must not push out what the
// person did.
const (
	MaxEntries  = maxRefused + maxRequests + maxOthers
	maxRefused  = 200
	maxRequests = 100
	maxOthers   = 200 // connections made and revoked, and addresses
)

// share is the entries that share a kind's cap, how many a platform keeps of
// them, and how many of n a list shows at most.
type share struct {
	kind string // KindRefused, KindRequest, or "" for every other kind
	keep int
	show func(n int) int
}

var shares = []share{
	{KindRefused, maxRefused, func(n int) int { return (n + 1) / 2 }},
	{KindRequest, maxRequests, func(n int) int { return (n + 3) / 4 }},
	{"", maxOthers, func(n int) int { return n }},
}

func (h share) has(kind string) bool {
	return kind == h.kind || h.kind == "" && kind != KindRefused && kind != KindRequest
}

// where is has in SQL, with its arguments.
func (h share) where() (string, []any) {
	if h.kind == "" {
		return "kind NOT IN (?, ?)", []any{KindRefused, KindRequest}
	}
	return "kind = ?", []any{h.kind}
}

func shareOf(kind string) share {
	for _, h := range shares {
		if h.has(kind) {
			return h
		}
	}
	return shares[len(shares)-1]
}

// RepeatWindow is how long the same refusal counts as seen again, on the same
// entry, instead of making a new one: a platform that retries every few
// seconds makes one line with a count.
const RepeatWindow = 10 * time.Minute

// Entry is one line of the log.
type Entry struct {
	ID       int64
	Provider provider.ID // "" for the door itself: a path no platform has
	Kind     string
	Outcome  string // a request's outcome, or why a call was refused
	Client   string // the client's name, as it registered
	Host     string // where a connection sends the person back; an address change: the new address
	From     string // an address change: the old address
	Agent    string // a refused call: the agent's name, when Semper keeps it
	Tool     string // a refused call: the tool, like semper_report
	Words    string // what happened, in Semper's words: never a secret, never the agent's own text
	// Ref is what the entry is about: a request's app id, a connection's
	// id, an address change's time. An entry with a ref is kept once per
	// provider and kind.
	Ref    string
	At     time.Time
	LastAt time.Time // a refusal seen again: the last time
	Count  int
}

// Store keeps the log.
type Store interface {
	// Add keeps e. One with a Ref is kept once per provider and kind: a
	// second Add changes nothing and reports false.
	Add(ctx context.Context, e Entry) (bool, error)
	// Again counts e once more on the newest entry of its provider and kind
	// with the same outcome, agent, tool and words, last seen at or after
	// since. It reports false when there is none.
	Again(ctx context.Context, e Entry, since time.Time) (bool, error)
	// Settle ends a request that still waits: its outcome and words.
	Settle(ctx context.Context, p provider.ID, ref, outcome, words string) error
	// EndWaiting ends every request that still waits, with these words: a
	// restart forgot them.
	EndWaiting(ctx context.Context, words string) error
	// List is a platform's entries, newest first, at most n: up to half of
	// them refusals and a quarter requests, so the rest always shows.
	List(ctx context.Context, p provider.ID, n int) ([]Entry, error)
}

// Log is the front the connector writes through. A nil Log writes nothing,
// so every caller may hold one without checking.
type Log struct {
	store  Store
	now    func() time.Time
	logger *slog.Logger
}

// New returns a log over a store.
func New(s Store, now func() time.Time, logger *slog.Logger) *Log {
	if now == nil {
		now = time.Now
	}
	if logger == nil {
		logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	return &Log{store: s, now: now, logger: logger}
}

// clean is one line of words as the log keeps it.
func clean(s string, max int) string {
	s = strings.Join(strings.Fields(fact.Sanitize(s)), " ")
	if utf8.RuneCountInString(s) > max {
		r := []rune(s)
		s = strings.TrimSpace(string(r[:max-1])) + "…"
	}
	return s
}

func (e Entry) cleaned() Entry {
	e.Outcome, e.Client, e.Host, e.From = clean(e.Outcome, maxShort), clean(e.Client, maxShort), clean(e.Host, 2*maxShort), clean(e.From, 2*maxShort)
	e.Agent, e.Tool, e.Words, e.Ref = clean(e.Agent, maxShort), clean(e.Tool, maxShort), clean(e.Words, MaxWords), clean(e.Ref, 2*maxShort)
	return e
}

// write runs one write with its own short context: a write never waits on
// the call that caused it, and never fails it.
func (l *Log) write(what string, f func(ctx context.Context) error) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := f(ctx); err != nil {
		l.logger.Warn("could not write the connection log", "what", what, "err", err)
	}
}

// Note keeps one entry. A refusal seen again within RepeatWindow counts on
// the entry it repeats. An entry with no time takes the log's clock.
func (l *Log) Note(e Entry) {
	if l == nil {
		return
	}
	e = e.cleaned()
	if e.At.IsZero() {
		e.At = l.now()
	}
	e.At = e.At.UTC().Truncate(time.Millisecond)
	e.LastAt, e.Count = e.At, 1
	l.write(e.Kind, func(ctx context.Context) error {
		if e.Kind == KindRefused {
			again, err := l.store.Again(ctx, e, e.At.Add(-RepeatWindow))
			if err != nil || again {
				return err
			}
		}
		_, err := l.store.Add(ctx, e)
		return err
	})
}

// Settle ends a request that still waits.
func (l *Log) Settle(p provider.ID, ref, outcome, words string) {
	if l == nil {
		return
	}
	l.write("settle", func(ctx context.Context) error {
		return l.store.Settle(ctx, p, clean(ref, 2*maxShort), clean(outcome, maxShort), clean(words, MaxWords))
	})
}

// RestartWords end a request a restart forgot.
const RestartWords = "Ended when Semper restarted. Add the connector again to connect."

// EndWaiting ends the requests a restart forgot: they live in memory only.
func (l *Log) EndWaiting() {
	if l == nil {
		return
	}
	l.write("end waiting", func(ctx context.Context) error { return l.store.EndWaiting(ctx, RestartWords) })
}

// List is a platform's entries, newest first, at most n.
func (l *Log) List(ctx context.Context, p provider.ID, n int) ([]Entry, error) {
	if l == nil {
		return nil, nil
	}
	return l.store.List(ctx, p, n)
}
