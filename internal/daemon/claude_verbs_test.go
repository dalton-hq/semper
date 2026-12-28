package daemon

import (
	"context"
	"slices"
	"testing"
	"time"

	"connectrpc.com/connect"

	semperv1 "github.com/dalton-hq/semper/gen/semper/v1"
)

func botOf(s *semperv1.GetSnapshotResponse, key string) *semperv1.Bot {
	for _, b := range s.Bots {
		if b.BotKey == key {
			return b
		}
	}
	return nil
}

func offers(s *semperv1.GetSnapshotResponse, provider string, v semperv1.Verb) bool {
	for _, p := range s.Providers {
		if p.Provider == provider {
			return slices.Contains(p.Verbs, v)
		}
	}
	return false
}

// TestClaudeStopEndToEndOnTheMock: a Claude agent that works can be stopped
// like a Grok Bot agent (DECISIONS 102). Stop goes from the API through the
// outbox to one user.interrupt; the next read shows the agent stopped. A
// second Stop finds nothing working and sends nothing.
func TestClaudeStopEndToEndOnTheMock(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	c, cm, err := NewClaudeMock(ctx, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(cm.Close)
	r := start(t, shortDir(t), func(o *Options) {
		o.Providers = []ProviderSpec{{Provider: c, CredentialSource: "mock"}}
	})
	client := apiClient(r, signIn(t, r))
	const bot = "claude:agent_01demorelease"
	waitFor(t, client, "the Claude agent, with Stop offered", func(s *semperv1.GetSnapshotResponse) bool {
		return hasBot(s, bot) && providerOK(s, "claude") && offers(s, "claude", semperv1.Verb_VERB_STOP)
	})
	if _, err := client.SendPrompt(ctx, connect.NewRequest(&semperv1.SendPromptRequest{BotKey: bot,
		Text: "Research what changed in our build tools this year.", ClientRequestId: "c1"})); err != nil {
		t.Fatal(err)
	}
	working := func(s *semperv1.GetSnapshotResponse) bool {
		b := botOf(s, bot)
		return b != nil && (b.Running || b.Health == semperv1.BotHealth_BOT_HEALTH_WORKING)
	}
	waitFor(t, client, "the agent working", working)

	if _, err := client.StopRun(ctx, connect.NewRequest(&semperv1.StopRunRequest{BotKey: bot, ClientRequestId: "s1"})); err != nil {
		t.Fatal(err)
	}
	// The interrupt ends the turn, so the run closes; the roster is read again
	// at once, so the agent no longer runs.
	waitFor(t, client, "the agent stopped", func(s *semperv1.GetSnapshotResponse) bool { return !working(s) })
	status := func(id string) *semperv1.ActionStatus {
		res, err := client.StopRun(ctx, connect.NewRequest(&semperv1.StopRunRequest{BotKey: bot, ClientRequestId: id}))
		if err != nil {
			t.Fatal(err)
		}
		return res.Msg.Status
	}
	if st := status("s1"); st.State != semperv1.ActionState_ACTION_STATE_DELIVERED {
		t.Errorf("the stop = %v", st)
	}
	if len(cm.Interrupts) != 1 {
		t.Errorf("interrupts Claude got = %v, want one", cm.Interrupts)
	}

	// Nothing works now: the second Stop is taken and sends nothing ("Nothing
	// was running." rides on its action.delivered event).
	status("s2")
	eventually(t, "the second stop delivered", func() bool { return status("s2").State == semperv1.ActionState_ACTION_STATE_DELIVERED })
	if len(cm.Interrupts) != 1 {
		t.Errorf("a stop with nothing working sent an interrupt: %v", cm.Interrupts)
	}
}
