package connector

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/dalton-hq/semper/internal/fact"
	"github.com/dalton-hq/semper/internal/provider"
)

// An agent on every platform can ask before it acts (DECISIONS 408): the yes
// or the no waits for it like any answer, and never stands for another kind.
func TestEveryPlatformTakesAYesOrANo(t *testing.T) {
	ctx := context.Background()
	for _, p := range append(OAuthPlatforms(), Local) {
		t.Run(string(p.ID), func(t *testing.T) {
			a, err := New(p, []string{"blog"}, Options{})
			if err != nil {
				t.Fatal(err)
			}
			yesOrNo := []string{provider.AnswerApprove, provider.AnswerDeny, provider.AnswerChange}
			if got := a.Capabilities().Asks[fact.AskPermission]; !slices.Equal(got, yesOrNo) {
				t.Errorf("approval actions = %v", got)
			}
			for _, action := range yesOrNo {
				if err := a.AnswerAsk(ctx, provider.AnswerRequest{BotID: "blog", EntryID: "apr_1", AskKind: fact.AskPermission, Action: action}); !errors.Is(err, provider.ErrHeld) {
					t.Errorf("%s = %v, want held", action, err)
				}
				if !a.SettlesOnAccept(fact.AskPermission, action) {
					t.Errorf("%s does not close the approval", action)
				}
				if err := a.AnswerAsk(ctx, provider.AnswerRequest{BotID: "blog", EntryID: "ask_1", AskKind: fact.AskChoice, Action: action}); !errors.Is(err, provider.ErrRefused) || a.SettlesOnAccept(fact.AskChoice, action) {
					t.Errorf("%s on a question = %v, want refused", action, err)
				}
			}
			for _, action := range []string{provider.AnswerChoose, provider.AnswerCustom} {
				if err := a.AnswerAsk(ctx, provider.AnswerRequest{BotID: "blog", EntryID: "apr_1", AskKind: fact.AskPermission, Action: action, Text: "yes"}); !errors.Is(err, provider.ErrRefused) || a.SettlesOnAccept(fact.AskPermission, action) {
					t.Errorf("%s on an approval = %v, want refused", action, err)
				}
			}
		})
	}
}
