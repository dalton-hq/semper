// Package botconn is the connectors of Semper bots (DECISIONS 341, 342): the
// remote MCP servers a person adds, whose tools their Semper bots may use.
// Semper is the MCP client here; the server agents elsewhere call is
// internal/official, and has nothing to do with this.
//
// A connector's token or sign-in is in the OS keychain, one item each. The
// token goes to the connector's own host and nowhere else; a sign-in's code
// and refresh go to the sign-in server the connector named when the person
// signed in. No redirect is followed with either.
package botconn

import (
	"encoding/json"
	"errors"
	"time"
)

// How Semper signs in to a connector, as semper_bot_connectors.auth stores it.
const (
	AuthNone  = "none"
	AuthToken = "token" // a token the person pasted, sent as a bearer token
	AuthOAuth = "oauth" // a sign-in in the person's browser
)

// State is whether a connector can be used now.
type State string

// States of a connector.
const (
	Ready     State = "ready"
	SignedOut State = "signed_out" // the person signs in, or gives a new token
	Failed    State = "failed"     // it did not answer the last time; Why says what happened
)

// Connector is one remote MCP server the person added.
type Connector struct {
	ID        string
	Name      string
	URL       string
	Auth      string
	State     State
	Why       string // when not ready: what happened and what to do, in plain words
	AskAll    bool   // ask before every tool, not only those that change something
	Tools     []Tool // as it last listed them
	CheckedAt time.Time
}

// Tool is one of a connector's tools. Name, Title and Description are the
// server's words: sanitized and capped, and still not to be trusted.
type Tool struct {
	Name        string          `json:"name"`
	Title       string          `json:"title,omitempty"`
	Description string          `json:"description,omitempty"`
	Schema      json.RawMessage `json:"schema"` // JSON Schema of its input: an object
	// Reads: the server marks it read-only (MCP's readOnlyHint). A tool that
	// does not say so changes something, as MCP has it.
	Reads bool `json:"reads,omitempty"`
}

// Result is what a tool answered.
type Result struct {
	// Text is every text part of the answer, joined, or its structured
	// content as JSON when it has no text. What Semper left out (an image, a
	// part over the cap) is named in it.
	Text    string
	IsError bool // the tool says it failed; Text is why
}

// Errors of a call. Any other error means the outcome is unknown: the call
// may have run, and nobody makes it again on their own.
var (
	// ErrNotSent: the call never left, or the server refused it before it ran
	// anything (signed out, unknown tool, bad input). Safe to try again.
	ErrNotSent = errors.New("the connector did not take the call")
	// ErrNotFound: no such connector.
	ErrNotFound = errors.New("no such connector")
)
