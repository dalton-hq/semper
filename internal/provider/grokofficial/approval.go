package grokofficial

import (
	"context"
	"fmt"

	"github.com/dalton-hq/semper/internal/fact"
	"github.com/dalton-hq/semper/internal/provider"
	"github.com/dalton-hq/semper/internal/provider/grokofficial/normalize"
)

// An agent that reports to Semper can ask for a yes before it does one thing
// (semper_ask_approval, DECISIONS 408). The person's answer goes back as a
// decision a program can read and as words that stand on their own: the run
// that hears them may remember nothing of the one that asked.

// The decisions on an approval.
const (
	Approved = "approved"
	Denied   = "denied"
)

// ErrAnswer refuses an answer an ask does not take.
var ErrAnswer = fmt.Errorf("%w: a question takes an answer in words, and an approval a yes or a no", provider.ErrRefused)

// Asks are the answers an agent that reports to Semper takes, by kind of ask.
// Words go with a no (a change), never with a yes: they could stand for a
// second thing nobody asked about.
func Asks() map[string][]string {
	return map[string][]string{
		fact.AskChoice:     {provider.AnswerChoose, provider.AnswerCustom},
		fact.AskPermission: {provider.AnswerApprove, provider.AnswerDeny, provider.AnswerChange},
	}
}

// Takes reports whether an ask of a kind takes an answer. An ask of no kind
// is a question, as every ask was before approvals.
func Takes(kind, action string) bool {
	if kind == fact.AskPermission {
		return Decision(action) != ""
	}
	return action == provider.AnswerChoose || action == provider.AnswerCustom
}

// Decision is what an answer says of an approval: Approved, Denied, or "" for
// one that says neither.
func Decision(action string) string {
	switch action {
	case provider.AnswerApprove:
		return Approved
	case provider.AnswerDeny, provider.AnswerChange:
		return Denied
	}
	return ""
}

// Said is a decision on c in the person's voice, with the words they wrote
// with a no. Only Approved ever reads as a yes. The same yes can reach the
// agent twice, when Semper could not tell if the first one did and the person
// answered again, so it says that it is good for one time.
func Said(decision string, c normalize.Call, words string) string {
	action, what, _ := c.Approval()
	it := "“" + action + "”"
	switch decision {
	case Approved:
		exactly := "Do exactly that"
		if what != "" {
			exactly += ", as written in details"
		}
		return "I approved this in Semper: " + it + ". " + exactly + ", once, and nothing more. If you already did it for this ask_id, do not do it again. If anything about it has to change, call semper_ask_approval again first."
	case Denied:
		s := "I denied this in Semper: " + it + ". Do not do it."
		if words != "" {
			s += " I wrote: " + words + "\nTo do it another way, call semper_ask_approval again first."
		}
		return s
	}
	return "This ended in Semper, and I did not approve it: " + it + ". Do not do it. If it still matters, call semper_ask_approval again."
}

// answer is the person's answer to an ask as the agent's routine gets it. A
// yes goes out only with what it is for: one Semper cannot read is refused.
func (a *Adapter) answer(ctx context.Context, req provider.AnswerRequest, text string) (Body, error) {
	b := Body{Kind: "answer", Text: text, AskID: req.EntryID}
	var c normalize.Call
	var ok bool
	var err error
	if a.opt.Asked != nil {
		c, ok, err = a.opt.Asked(ctx, req.BotID, req.EntryID)
	}
	if req.AskKind != fact.AskPermission {
		if ok && err == nil {
			b.Question = normalize.Text(c.Question, normalize.MaxQuestion)
		}
		return b, nil
	}
	action, what, whole := c.Approval()
	if err != nil || !ok || !whole {
		return b, provider.Refused("Semper could not read what this is for. Nothing was sent. Try again.")
	}
	b.Decision, b.Question, b.Details = Decision(req.Action), action, what
	b.Text = Said(b.Decision, c, req.Text)
	return b, nil
}
