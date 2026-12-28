package askmodel

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/dalton-hq/semper/internal/fact"
)

// A Semper bot's conversation with a model (DECISIONS 340): unlike a question
// to Ask Semper, it is kept, and goes on days later. It is only ever added
// to. Claude ties each thinking block to the instructions, the tools and
// every message before it, and refuses a conversation that was edited, so
// what is kept goes back as it was, byte for byte.

const (
	// botTurnTokens caps one turn of a bot, thinking included.
	botTurnTokens = 32000
	// webUses is how many searches, and how many pages, one turn may take.
	webUses = 10
)

// Resume is a conversation to start, or to go on with.
type Resume struct {
	// System, Tools and Web are the ones it began with, unchanged.
	System string
	Tools  []Tool
	// Web lets Claude search and read the web. The search runs at Anthropic.
	Web bool
	// Messages is what Keeper.Messages gave; empty starts a new one.
	Messages []json.RawMessage
	// Container is what Keeper.Container gave.
	Container string
	// Read gives a file's bytes, for the messages that carry one.
	Read func(id string) ([]byte, error)
}

// Keeper is a conversation whose messages can be kept.
type Keeper interface {
	Chat
	// Messages is every message so far, in the shape the model's API takes.
	Messages() []json.RawMessage
	// Container is Anthropic's container for the web tools, or "".
	Container() string
}

// Resumer is a model that takes a kept conversation. Every kind does.
type Resumer interface {
	Model
	Resume(r Resume) (Keeper, error)
	// Sight is whether it can look at a picture.
	Sight(ctx context.Context) Sight
}

var (
	_ Resumer = (*anthropicModel)(nil)
	_ Resumer = (*localModel)(nil)
	_ Resumer = (*codexModel)(nil)
	_ Holder  = (*codexChat)(nil)
)

// container is where Claude's web tools keep what they work on between turns.
type container struct {
	ID        string    `json:"id"`
	ExpiresAt time.Time `json:"expires_at,omitzero"`
}

func (m *anthropicModel) Resume(r Resume) (Keeper, error) {
	c := &anthropicChat{m: m, system: r.System, tools: toolParams(r.Tools), choice: "auto", kept: true, read: r.Read}
	if r.Web {
		c.tools = append(c.tools,
			map[string]any{"type": "web_search_20260318", "name": "web_search", "max_uses": webUses},
			map[string]any{"type": "web_fetch_20260318", "name": "web_fetch", "max_uses": webUses})
	}
	for i, raw := range r.Messages {
		var msg message
		if err := json.Unmarshal(raw, &msg); err != nil {
			return nil, fmt.Errorf("message %d of the kept conversation is not readable: %w", i, err)
		}
		c.messages = append(c.messages, msg)
	}
	if r.Container != "" && json.Unmarshal([]byte(r.Container), &c.container) == nil &&
		!c.container.ExpiresAt.IsZero() && !c.container.ExpiresAt.After(time.Now()) {
		c.container = container{}
	}
	return c, nil
}

// Say puts the files before the words, as Anthropic's docs advise.
func (c *anthropicChat) Say(text string, files ...File) {
	content, _ := json.Marshal(append(keptFiles(files), map[string]any{"type": "text", "text": text}))
	c.messages = append(c.messages, message{Role: "user", Content: content})
}

func (c *anthropicChat) Messages() []json.RawMessage { return rawMessages(c.messages) }

func (c *anthropicChat) Container() string {
	if c.container.ID == "" {
		return ""
	}
	b, _ := json.Marshal(c.container)
	return string(b)
}

func (m *localModel) Resume(r Resume) (Keeper, error) {
	if r.Web {
		return nil, errors.New("a model on this computer cannot search the web from here: that runs at Anthropic")
	}
	c := m.chat(r.System, r.Tools)
	c.kept, c.read = true, r.Read
	for i, raw := range r.Messages {
		var msg chatMessage
		if err := json.Unmarshal(raw, &msg); err != nil {
			return nil, fmt.Errorf("message %d of the kept conversation is not readable: %w", i, err)
		}
		c.messages = append(c.messages, msg)
		for _, tc := range msg.ToolCalls {
			c.n++
			c.named[tc.ID] = true
		}
	}
	return c, nil
}

func (c *localChat) Say(text string, files ...File) {
	c.messages = append(c.messages, chatMessage{Role: "user", Content: str(text), Files: files})
}

// Messages leaves out the instructions, which Resume takes on their own.
func (c *localChat) Messages() []json.RawMessage { return rawMessages(c.messages[1:]) }

func (c *localChat) Container() string { return "" }

func rawMessages[T any](list []T) []json.RawMessage {
	out := make([]json.RawMessage, len(list))
	for i, m := range list {
		out[i], _ = json.Marshal(m)
	}
	return out
}

// used is what a turn's usage counted, the largest of each count the stream gave.
func (a *accumulator) used() fact.Tokens {
	return fact.Tokens{Input: a.in.InputTokens, Output: a.out, CacheRead: a.in.CacheReadTokens, CacheWrite: a.in.CacheCreationTokens}
}

// BotModel is a Claude model a bot can think with.
type BotModel struct{ ID, Name, Line string }

// BotModels are the Claude models a Semper bot can pick, the default first.
func BotModels() []BotModel {
	return []BotModel{
		{ModelOpus, Name(ModelOpus, Anthropic), "The best judgment. Costs the most."},
		{ModelSonnetNow, Name(ModelSonnetNow, Anthropic), "Half the price of Opus. Good for most daily jobs."},
		{ModelHaiku, Name(ModelHaiku, Anthropic), "The cheapest by far. Good for short, simple jobs."},
	}
}
