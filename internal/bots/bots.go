// Package bots runs Semper's own bots (DECISIONS 339 to 344): the ones a
// person makes in Semper, with no other agent platform. A bot is a name, a
// job in the person's words, the connectors it may use and, when it should
// run by itself, a schedule. It thinks with the person's own model, through
// internal/askmodel, and runs here, in the daemon.
//
// This package is to the rest of Semper what a provider's own service is: it
// keeps the bots, their conversations and what they said in tables of its
// own (migration 0035), and internal/provider/semperbot reads them the way
// every adapter reads its provider. It never writes the engine's data.
//
// What keeps a bot in bounds is here, not in its instructions: a tool that
// may change something runs only after the person approved exactly that call
// (Answer), once; a call cut off half way is never made again; and a run
// ends at its caps.
package bots

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/dalton-hq/semper/internal/askmodel"
	"github.com/dalton-hq/semper/internal/botconn"
	"github.com/dalton-hq/semper/internal/duty"
	"github.com/dalton-hq/semper/internal/provider"
)

// The caps (DECISIONS 340, 344).
const (
	// MaxTurns is how many times one run asks the model.
	MaxTurns = 50
	// MaxThinking is how many bots think at once.
	MaxThinking = 3
	// DefaultDailyTokens is what a new bot may use in a day.
	DefaultDailyTokens = 500_000
	minDailyTokens     = 10_000
	maxDailyTokens     = 50_000_000
	// CatchUp is how late a scheduled run may still start.
	CatchUp = 12 * time.Hour

	maxName       = 60
	maxJob        = 8000
	maxConnectors = 20
	maxBots       = 100
	// ScheduleID is the one routine a bot with a schedule has.
	ScheduleID = "schedule"
	// ScheduleName is what that routine, and the chat its runs are in, is
	// called: under the bot's own name, its name again says nothing.
	ScheduleName = "Regular work"
	// DoJob is what the app's Do its job now sends. These words, sent to the
	// bot and not to one of its chats, start a run of its job there
	// (DECISIONS 370). web/src/lib/bots.ts has the same.
	DoJob = "Do your job now."
)

// Bot is one bot as the person set it.
type Bot struct {
	ID          string
	Name        string
	Job         string // what it is for, in the person's words
	Model       string // a Claude model; "" when all bots think with one (Local, Codex)
	Schedule    string // 5-field cron; "": it runs only when written to
	TimeZone    string
	Paused      bool // its schedule is paused
	LastDueAt   time.Time
	Web         bool     // it may search and read the web, through Anthropic
	SeesBots    bool     // it may read what the other agents did, in Semper
	Connectors  []string // the ones it may use, by id
	DailyTokens int64
	Archived    bool
	Version     int64 // grows with every save
	CreatedAt   time.Time
	UpdatedAt   time.Time
}

// Models is where the bots think: the person's own model, as set up for Ask
// Semper (DECISIONS 340).
type Models interface {
	// Setup is what is set up now; Off when nothing is.
	Setup() askmodel.Setup
	// OpenBot opens the model for a bot. claude is the Claude model it
	// thinks with; a model on this computer, or Codex's, is the one that is
	// set up.
	OpenBot(ctx context.Context, claude string) (askmodel.Resumer, error)
}

// Connectors are the remote MCP servers the person added (internal/botconn).
type Connectors interface {
	// Get returns the connectors with these ids that exist, with the tools
	// each listed last.
	Get(ctx context.Context, ids []string) ([]botconn.Connector, error)
	// Call runs one tool, once. An error that is not botconn.ErrNotSent
	// means nobody knows if it ran.
	Call(ctx context.Context, id, tool string, input json.RawMessage) (botconn.Result, error)
}

// noConnectors is a Semper with none.
type noConnectors struct{}

func (noConnectors) Get(context.Context, []string) ([]botconn.Connector, error) { return nil, nil }
func (noConnectors) Call(context.Context, string, string, json.RawMessage) (botconn.Result, error) {
	return botconn.Result{}, botconn.ErrNotSent
}

// check cleans what the person set and says what is wrong with it, in words.
func (b *Bot) check(where string, now time.Time) error {
	b.Name = strings.Join(strings.Fields(b.Name), " ")
	b.Job = strings.TrimSpace(strings.NewReplacer("\r\n", "\n", "\r", "\n").Replace(b.Job)) // as other computers end a line
	b.Schedule = strings.Join(strings.Fields(b.Schedule), " ")
	switch {
	case b.Name == "":
		return provider.Refused("Give the bot a name.")
	case utf8.RuneCountInString(b.Name) > maxName:
		return provider.Refused(fmt.Sprintf("Keep the name to %d characters.", maxName))
	case b.Job == "":
		return provider.Refused("Say what the bot is for: its job, in your own words.")
	case utf8.RuneCountInString(b.Job) > maxJob:
		return provider.Refused(fmt.Sprintf("Keep the job to %d characters.", maxJob))
	case hidden(b.Name) || hidden(b.Job):
		return provider.Refused("The name or the job holds characters nobody can see. Type it instead of pasting it.")
	case len(b.Connectors) > maxConnectors:
		return provider.Refused(fmt.Sprintf("A bot can use at most %d connectors.", maxConnectors))
	}
	if b.DailyTokens == 0 {
		b.DailyTokens = DefaultDailyTokens
	}
	if b.DailyTokens < minDailyTokens || b.DailyTokens > maxDailyTokens {
		return provider.Refused("Set the daily limit between 10,000 and 50,000,000 tokens.")
	}
	if where == askmodel.Local || where == askmodel.Codex {
		b.Model = ""
		if b.Web {
			with := "a model on this computer"
			if where == askmodel.Codex {
				with = askmodel.CodexName
			}
			return provider.Refused("Web search runs at Anthropic, so it needs a Claude model. Your bots think with " + with + ".")
		}
	} else {
		if b.Model == "" {
			b.Model = askmodel.BotModels()[0].ID
		}
		if !knownModel(b.Model) {
			return provider.Refused("Semper does not know that model. Pick one from the list.")
		}
	}
	if b.Schedule == "" {
		b.TimeZone, b.Paused = "", false
		return nil
	}
	if _, _, err := duty.Preview(b.Schedule, b.TimeZone, now, 1); err != nil {
		return provider.Refused(err.Error())
	}
	return nil
}

func knownModel(id string) bool {
	for _, m := range askmodel.BotModels() {
		if m.ID == id {
			return true
		}
	}
	return false
}

// NextRun is when the schedule starts the bot next; zero when nothing does.
func (b Bot) NextRun(now time.Time) time.Time {
	if b.Schedule == "" || b.Paused || b.Archived {
		return time.Time{}
	}
	s, loc := b.cron()
	if s == nil {
		return time.Time{}
	}
	return s.Next(now, loc)
}

func (b Bot) cron() (*duty.Schedule, *time.Location) {
	s, err := duty.Parse(b.Schedule)
	if err != nil {
		return nil, nil
	}
	loc, err := duty.LoadZone(b.TimeZone)
	if err != nil {
		return nil, nil
	}
	return s, loc
}

// uses reports whether the bot may use a connector now.
func (b Bot) uses(connector string) bool {
	for _, id := range b.Connectors {
		if id == connector {
			return true
		}
	}
	return false
}

// hidden reports characters nobody sees on screen, so that what the person
// approves is what is sent: control characters, a carriage return, zero-width
// and format characters, blanks that are no space, tags and rare variation
// selectors. What real text needs stays: the joiners and the selector inside
// emoji and some scripts, and direction marks, but one at a time. In a row
// they could spell something out.
func hidden(s string) bool {
	if !utf8.ValidString(s) {
		return true
	}
	var last rune // the character before, when it is one of those that may stay
	for _, r := range s {
		switch {
		case r == '\n' || r == '\t':
			last = 0
		case r >= 0x200C && r <= 0x200F, r == 0x061C, r >= 0xFE00 && r <= 0xFE0F:
			if last != 0 && (last != 0xFE0F || r != 0x200D) { // a heart, its color, a joiner: one emoji
				return true
			}
			last = r
		case unicode.IsControl(r), unicode.Is(unicode.Cf, r) && !unicode.Is(unicode.Prepended_Concatenation_Mark, r),
			unicode.Is(unicode.Zl, r), unicode.Is(unicode.Zp, r), unicode.Is(unicode.Other_Default_Ignorable_Code_Point, r),
			unicode.Is(unicode.Variation_Selector, r), r == 0x2800:
			return true
		default:
			last = 0
		}
	}
	return false
}
