package askmodel

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/dalton-hq/semper/internal/fact"
)

// Tool is one read-only tool the model may call.
type Tool struct {
	Name        string
	Description string
	Schema      json.RawMessage // JSON Schema of the input
}

// Call is one tool call the model asked for.
type Call struct {
	ID    string
	Name  string
	Input json.RawMessage
	// Bad is set when the input was not valid JSON: the call is not run.
	Bad bool
}

// Result is a tool's answer to one call.
type Result struct {
	CallID  string
	Content string // JSON
	IsError bool
	Files   []File // what it opened, after the words (a Semper bot's)
}

// Turn is one answer from the model.
type Turn struct {
	Text  string // what it wrote, every text block joined
	Calls []Call
	Stop  string // StopEnd, StopTools, StopLength or StopRefusal
	// Tokens is this turn's prompt and output, cached or not, as reported.
	Tokens int64
	Used   fact.Tokens // the same, by kind
	Model  string      // the model that answered, as its provider names it
	// Searches is what Claude looked up on the web in this turn, itself: the
	// words it searched for and the addresses it read.
	Searches []string
}

// How a turn ended.
const (
	StopEnd     = "end"
	StopTools   = "tools"
	StopLength  = "length"
	StopRefusal = "refusal"
	// StopPause: Anthropic's own tools need another turn. Next goes on.
	StopPause = "pause"
	// StopOther is a stop Semper does not know: nothing in the turn is run.
	StopOther = "other"
)

// Model is a model Ask Semper can talk to.
type Model interface {
	// Start begins one question's conversation.
	Start(system string, tools []Tool, question string) Chat
	// Name is the model's id, as Semper asks for it.
	Name() string
	// Where is Anthropic, Local or Codex.
	Where() string
}

// Chat is one question's conversation with a model.
type Chat interface {
	// Next asks for the model's next turn. draft, when not nil, gets the text
	// as it is written, when the model streams.
	Next(ctx context.Context, draft func(string)) (Turn, error)
	// Answer adds the results of the last turn's calls. With noMoreTools the
	// next turn may not call a tool: it answers from what it has.
	Answer(results []Result, noMoreTools bool)
	// Say adds the person's words, or Semper's own to the model.
	Say(text string, files ...File)
}

// Kinds of failure, each with its sentence (Fallback).
const (
	FailAuth     = "auth"     // the key was refused
	FailRate     = "rate"     // too many requests
	FailDown     = "down"     // cannot reach the host, or it failed
	FailBusy     = "busy"     // the host is overloaded
	FailRequest  = "request"  // the host refused the request as made
	FailCredit   = "credit"   // the account has no credit left, or is at its spend limit
	FailModel    = "model"    // the account cannot use this model
	FailAnswer   = "answer"   // the answer could not be read
	FailRefused  = "refused"  // the model declined
	FailCutOff   = "cutoff"   // the answer hit its token cap
	FailTooMuch  = "toomuch"  // more turns or tokens than one question may use
	FailNoKey    = "nokey"    // no key in the keychain
	FailTimedOut = "timedout" // the question took longer than its time
	FailFile     = "file"     // a file of the conversation is no longer on this computer
	// The kinds only a model server on this computer has.
	FailRoom      = "room"      // the conversation does not fit in what the server lets the model read at once
	FailNoTools   = "notools"   // the model cannot call tools
	FailElsewhere = "elsewhere" // the server passes the model on to another computer
	// The kinds only an agent installed on this computer has (DECISIONS 395).
	FailMissing   = "missing"   // it is not installed, or not found
	FailSignedOut = "signedout" // it is signed in to nothing, or its sign-in ended
	FailOld       = "old"       // it cannot keep its own tools out
	FailOther     = "other"     // it is set up for another company's models
	FailStart     = "start"     // it did not start, or did not answer
	FailBeyond    = "beyond"    // it went for a tool that is not Semper's
)

// Error is why a model did not answer. Detail is for the log, scrubbed of
// every secret; it never reaches a person.
type Error struct {
	Kind   string
	Detail string
	Err    error
	// Room is how many tokens the server lets the model read at once, and
	// Server its name when Semper knows it ("Ollama"): FailRoom's.
	Room   int64
	Server string
	// tool is the tool the host refused the request for, as the model calls it.
	tool string
}

func (e *Error) Error() string {
	if e.Detail == "" {
		return "model: " + e.Kind
	}
	return fmt.Sprintf("model: %s: %s", e.Kind, e.Detail)
}

func (e *Error) Unwrap() error { return e.Err }

func fail(kind, detail string, err error) *Error { return &Error{Kind: kind, Detail: detail, Err: err} }

// Holder is a chat that keeps a program running between its turns: Codex,
// which waits for what Semper's tools return.
type Holder interface {
	// Close ends the program and gives the tokens no turn told of yet. The chat
	// can go on, with a new one. Once ctx ended it only ends the program.
	Close(ctx context.Context) fact.Tokens
}

// Close ends what a chat keeps running, if anything.
func Close(ctx context.Context, c Chat) fact.Tokens {
	if h, ok := c.(Holder); ok {
		return h.Close(ctx)
	}
	return fact.Tokens{}
}

// RefusedTool is the tool whose definition the host refused the request for,
// or "". The request is fine without it.
func RefusedTool(err error) string {
	var e *Error
	if errors.As(err, &e) && e.Kind == FailRequest {
		return e.tool
	}
	return ""
}

// KindOf is the kind of failure err is: FailTimedOut for a deadline, the
// Error's own kind, else FailDown.
func KindOf(err error) string {
	var e *Error
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		return FailTimedOut
	case errors.As(err, &e):
		return e.Kind
	}
	return FailDown
}
