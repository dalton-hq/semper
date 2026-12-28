package askmodel

import (
	"context"
	"errors"

	"github.com/dalton-hq/semper/internal/codexapp"
)

// A program installed on this computer that does the thinking, on the person's
// own sign-in there (DECISIONS 395). It is what a bot thinks with, never an
// agent of its own in Semper's lists. Codex is the only one: another would take
// a kind of its own (Where), a Resumer, and an entry in api.AskModels.Installed.

// Installed is one such program, and whether Semper can think with it.
type Installed struct {
	Where string // for Setup.Where
	Name  string
	State codexapp.State
	// Line is how it is signed in and what that uses, or why it cannot be
	// used and what to do.
	Line string
	// Models is what it offers, once the person chose it.
	Models []codexapp.Model
}

// CodexName is what people call it.
const CodexName = "Codex"

// FindCodex looks for Codex on this computer and asks if it is signed in,
// nothing more. models asks for its list too, which Codex may get from OpenAI:
// only for a person who chose it.
func FindCodex(ctx context.Context, o CodexOptions, models bool) (Installed, error) {
	out := Installed{Where: Codex, Name: CodexName}
	client, account, err := signedIn(ctx, o)
	if err == nil {
		defer client.Close()
		out.State, out.Line = codexapp.Ready, "It is signed in with an OpenAI API key, and OpenAI bills the tokens to that key."
		if account.Plan {
			out.Line = "It uses the limits of your ChatGPT plan, together with your own work in Codex. No key needed."
		}
		if models {
			out.Models, _ = client.Models(ctx) // without a list the one that is set stays
		}
		return out, nil
	}
	if ctx.Err() != nil && !errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return out, ctx.Err()
	}
	out.State = codexapp.StateOf(err)
	what, todo := CodexTrouble(codexFail(err, nil), "")
	out.Line = what + ". " + todo + ", then look again."
	return out, nil
}

func signedIn(ctx context.Context, o CodexOptions) (*codexapp.Client, codexapp.Account, error) {
	client, err := codexapp.Open(ctx, o.Launch, o.Version)
	if err != nil {
		return nil, codexapp.Account{}, started(err)
	}
	a, err := client.Account(ctx)
	if err != nil {
		client.Close()
		return nil, a, started(err)
	}
	return client, a, nil
}

// CheckCodex sees that Codex can think for Semper before the setup is kept:
// signed in, with this model, and able to leave its own tools out. An empty
// model becomes the one Codex offers first. Nothing is said to the model.
func CheckCodex(ctx context.Context, o CodexOptions) (Setup, error) {
	s := o.Setup
	client, _, err := signedIn(ctx, o)
	if err != nil {
		return s, codexFail(err, nil)
	}
	defer client.Close()
	list, err := client.Models(ctx)
	if err != nil {
		return s, codexFail(err, nil)
	}
	var pick *codexapp.Model
	for i, m := range list {
		if m.ID == s.Model || s.Model == "" && (m.First || pick == nil) {
			pick = &list[i]
		}
	}
	if pick == nil {
		return s, fail(FailModel, "not in the list", nil)
	}
	s.Model, s.Effort, s.Blind = pick.ID, pick.Effort, !pick.Sees
	_, err = client.Begin(ctx, codexapp.Start{Model: s.Model, System: codexOnly, Developer: codexOnly, Dir: o.Dir})
	if err != nil {
		return s, codexFail(err, nil)
	}
	return s, nil
}

// CodexTrouble says why Codex did not answer, and what to do: the first
// without its period, the second as "Do this". todo is "" when only time, or
// asking again, helps. what is "" for a kind that is not Codex's own.
func CodexTrouble(err error, model string) (what, todo string) {
	const settings = "Pick another model in Settings, Ask Semper"
	switch KindOf(err) {
	case FailMissing:
		return "Semper does not find Codex on this computer", "Install it and sign in"
	case FailSignedOut, FailAuth:
		return "Codex is signed out on this computer", "Run codex login in a terminal"
	case FailOld:
		return "The Codex on this computer is too old for Semper", "Run codex update in a terminal"
	case FailOther:
		return "The Codex on this computer is set up to use another company's models, which Semper does not use", "Set it to OpenAI in Codex, or pick another model in Settings, Ask Semper"
	case FailStart:
		return "Codex did not start, or did not answer", "Run codex once in a terminal to see why"
	case FailBeyond:
		return "Codex went for something of its own that Semper does not allow, so Semper stopped it", settings
	case FailCredit:
		return "The account Codex is signed in with reached its limit", "Wait until it resets (Codex shows when)"
	case FailRate:
		return "OpenAI is limiting what Codex asks right now", "Wait a few minutes"
	case FailBusy:
		return "OpenAI is overloaded right now", "Wait a few minutes"
	case FailModel:
		return "Codex does not offer " + modelWords(model) + " to your account", settings
	case FailTimedOut:
		return "Codex did not finish an answer in time", ""
	case FailRequest:
		if TooLong(err) {
			return "This is too long for the model in Codex", ""
		}
		return "Codex refused the request, and Semper does not know why", ""
	case FailDown:
		return "Codex stopped before it had an answer from OpenAI", "Check the network"
	}
	return "", ""
}

func modelWords(model string) string {
	if model == "" {
		return "this model"
	}
	return model
}
