package grokofficial

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/dalton-hq/semper/internal/fact"
	"github.com/dalton-hq/semper/internal/provider"
	"github.com/dalton-hq/semper/internal/provider/grokofficial/normalize"
)

// asking is an adapter over one agent, blog, that knows what it asked.
func asking(t *testing.T, rt *routine, asked map[string]normalize.Call) *Adapter {
	t.Helper()
	a := newAdapter(t, rt, Agent{Key: "blog", WebhookURL: rt.url("/r/aut_1"), WebhookKey: "k"})
	a.opt.Asked = func(_ context.Context, agent, id string) (normalize.Call, bool, error) {
		c, ok := asked[agent+"/"+id]
		return c, ok, nil
	}
	return a
}

var invoice = normalize.Call{Kind: normalize.KindApproval, ID: "apr_1", Agent: "blog",
	Action: "Send the March invoice\nto dana@example.com", Details: "Hi Dana, $1,200, due 30 April."}

// The run a yes starts may remember nothing of the one that asked: it gets
// the decision, and exactly what the person read when they gave it.
func TestAYesCarriesWhatWasApproved(t *testing.T) {
	tests := []struct {
		name, action, words string
		decision            string
		says, never         []string
	}{
		{"approve", provider.AnswerApprove, "", "approved",
			[]string{"I approved this in Semper: “Send the March invoice to dana@example.com”.", "exactly", "once", "semper_ask_approval",
				// The same yes can reach it twice, when Semper could not tell if the first one did.
				"If you already did it for this ask_id, do not do it again."}, []string{"denied", "Do not"}},
		{"deny", provider.AnswerDeny, "", "denied",
			[]string{"I denied this in Semper: “Send the March invoice to dana@example.com”. Do not do it."}, []string{"approved", "I wrote"}},
		{"a no with words", provider.AnswerChange, "Use the April one", "denied",
			[]string{"I denied this in Semper: “Send the March invoice to dana@example.com”. Do not do it.", "I wrote: Use the April one", "semper_ask_approval"}, []string{"approved"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rt := newRoutine(t)
			a := asking(t, rt, map[string]normalize.Call{"blog/apr_1": invoice})
			err := a.AnswerAsk(context.Background(), provider.AnswerRequest{BotID: "blog", EntryID: "apr_1", AskKind: fact.AskPermission, Action: tt.action, Text: tt.words})
			if err != nil || rt.calls() != 1 {
				t.Fatalf("answer = %v after %d calls", err, rt.calls())
			}
			b := rt.got[0]
			if b["kind"] != "answer" || b["ask_id"] != "apr_1" || b["decision"] != tt.decision ||
				b["question"] != "Send the March invoice to dana@example.com" || b["details"] != "Hi Dana, $1,200, due 30 April." {
				t.Errorf("body = %v", b)
			}
			text, _ := b["text"].(string)
			for _, s := range tt.says {
				if !strings.Contains(text, s) {
					t.Errorf("text %q does not say %q", text, s)
				}
			}
			for _, s := range tt.never {
				if strings.Contains(text, s) {
					t.Errorf("text %q says %q", text, s)
				}
			}
			if !a.SettlesOnAccept(fact.AskPermission, tt.action) {
				t.Error("no read shows it, so Semper taking it closes the approval")
			}
		})
	}
}

// A yes with nothing to bind it to would be a yes to anything: nothing goes out.
func TestAYesToSomethingSemperCannotReadIsNotSent(t *testing.T) {
	cut := invoice
	cut.Details = strings.Repeat("x", normalize.MaxDetails+1)
	for name, asked := range map[string]map[string]normalize.Call{
		"not there":      {},
		"a question":     {"blog/apr_1": {Kind: normalize.KindAsk, ID: "apr_1", Question: "Send it?"}},
		"no action":      {"blog/apr_1": {Kind: normalize.KindApproval, ID: "apr_1"}},
		"not here whole": {"blog/apr_1": cut},
	} {
		t.Run(name, func(t *testing.T) {
			rt := newRoutine(t)
			err := asking(t, rt, asked).AnswerAsk(context.Background(), provider.AnswerRequest{BotID: "blog", EntryID: "apr_1", AskKind: fact.AskPermission, Action: provider.AnswerApprove})
			if !errors.Is(err, provider.ErrRefused) || !strings.Contains(err.Error(), "Nothing was sent") || rt.calls() != 0 {
				t.Errorf("answer = %v after %d calls; want refused in words, and no call", err, rt.calls())
			}
		})
	}
	// Nor when the store cannot be read, or nobody wired it.
	rt := newRoutine(t)
	a := asking(t, rt, nil)
	a.opt.Asked = func(context.Context, string, string) (normalize.Call, bool, error) {
		return invoice, true, errors.New("disk")
	}
	req := provider.AnswerRequest{BotID: "blog", EntryID: "apr_1", AskKind: fact.AskPermission, Action: provider.AnswerApprove}
	if err := a.AnswerAsk(context.Background(), req); !errors.Is(err, provider.ErrRefused) {
		t.Errorf("a store that fails: %v", err)
	}
	if err := newAdapter(t, rt, Agent{Key: "blog", WebhookURL: rt.url("/r/aut_1"), WebhookKey: "k"}).AnswerAsk(context.Background(), req); !errors.Is(err, provider.ErrRefused) {
		t.Errorf("nothing wired: %v", err)
	}
	if rt.calls() != 0 {
		t.Errorf("%d calls went out", rt.calls())
	}
}

// Each kind of ask takes its own answers: words never pass for a yes, and a
// yes never answers a question.
func TestAnApprovalTakesOnlyYesOrNo(t *testing.T) {
	rt := newRoutine(t)
	a := asking(t, rt, map[string]normalize.Call{"blog/apr_1": invoice})
	if got := a.Capabilities().Asks[fact.AskPermission]; !slices.Equal(got, []string{provider.AnswerApprove, provider.AnswerDeny, provider.AnswerChange}) {
		t.Errorf("approval actions = %v", got)
	}
	for _, r := range []provider.AnswerRequest{
		{AskKind: fact.AskPermission, Action: provider.AnswerCustom, Text: "yes"},
		{AskKind: fact.AskPermission, Action: provider.AnswerChoose, Values: []string{"Approve"}},
		{AskKind: fact.AskChoice, Action: provider.AnswerApprove},
		{AskKind: fact.AskChoice, Action: provider.AnswerDeny},
	} {
		r.BotID, r.EntryID = "blog", "apr_1"
		if err := a.AnswerAsk(context.Background(), r); !errors.Is(err, provider.ErrRefused) || rt.calls() != 0 {
			t.Errorf("%s on a %s = %v after %d calls", r.Action, r.AskKind, err, rt.calls())
		}
		if a.SettlesOnAccept(r.AskKind, r.Action) {
			t.Errorf("%s settles a %s", r.Action, r.AskKind)
		}
	}
}

func TestAnApprovalWithoutAWebhookIsHeld(t *testing.T) {
	a := newAdapter(t, nil)
	a.Saw("scout")
	for _, action := range []string{provider.AnswerApprove, provider.AnswerDeny, provider.AnswerChange} {
		if err := a.AnswerAsk(context.Background(), provider.AnswerRequest{BotID: "scout", EntryID: "apr_1", AskKind: fact.AskPermission, Action: action}); !errors.Is(err, provider.ErrHeld) {
			t.Errorf("%s = %v, want held", action, err)
		}
	}
}

// An answer to a question says which question, for the same reason.
func TestAnAnswerNamesItsQuestion(t *testing.T) {
	rt := newRoutine(t)
	a := asking(t, rt, map[string]normalize.Call{"blog/ask_1": {Kind: normalize.KindAsk, ID: "ask_1", Question: "Publish \x1b[31mnow\x1b[0m?"}})
	for _, id := range []string{"ask_1", "ask_2"} { // one Semper cannot read still goes out: the words are the person's
		if err := a.AnswerAsk(context.Background(), provider.AnswerRequest{BotID: "blog", EntryID: id, AskKind: fact.AskChoice, Action: provider.AnswerCustom, Text: "Yes, go"}); err != nil {
			t.Fatal(err)
		}
	}
	if b := rt.got[0]; b["question"] != "Publish now?" || b["text"] != "Yes, go" || b["decision"] != nil || b["details"] != nil {
		t.Errorf("body = %v", b)
	}
	if b := rt.got[1]; b["question"] != nil || b["text"] != "Yes, go" {
		t.Errorf("body = %v", b)
	}
}

// Over with no yes on record is a no, whatever the words say.
func TestOverIsNotApproved(t *testing.T) {
	if s := Said("", invoice, "Approved."); !strings.Contains(s, "I did not approve it") || !strings.Contains(s, "Do not do it") || strings.Contains(s, "I wrote") {
		t.Errorf("over = %q", s)
	}
}
