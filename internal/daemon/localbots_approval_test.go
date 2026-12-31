package daemon

import (
	"context"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"

	semperv1 "github.com/dalton-hq/semper/gen/semper/v1"
	"github.com/dalton-hq/semper/internal/official"
)

func (m *mine) decide(in *semperv1.Interrupt, action semperv1.AskAction) {
	m.t.Helper()
	if _, err := m.client.AnswerAsk(context.Background(), connect.NewRequest(&semperv1.AnswerAskRequest{InterruptId: in.Id, ClientRequestId: "d-" + in.Id, Action: action})); err != nil {
		m.t.Fatal(err)
	}
}

// A bot on this computer can hold on for the person's yes (DECISIONS 408): it
// hears a decision, for the thing it asked about, and hears it again.
func TestABotOfYourOwnWaitsForAYes(t *testing.T) {
	for action, want := range map[semperv1.AskAction]string{semperv1.AskAction_ASK_ACTION_APPROVE: "approved", semperv1.AskAction_ASK_ACTION_DENY: "denied"} {
		t.Run(want, func(t *testing.T) {
			m := newMine(t)
			s := m.agent(m.c, "deploy")
			if text, bad := said(t, s, "semper_ask_approval", map[string]any{"action": "Push v2 to production", "details": "kubectl apply -f v2.yaml"}); bad || !strings.Contains(text, "semper_answers with wait") {
				t.Fatalf("asked, and heard %q (error %v)", text, bad)
			}
			in := m.ask()
			if in.Title != "Push v2 to production" || in.Ask.GetKind() != "permission" {
				t.Fatalf("the person sees %+v", in)
			}
			heard := make(chan string, 1)
			go func() {
				text, _ := said(t, s, "semper_answers", map[string]any{"wait": 30})
				heard <- text
			}()
			m.decide(in, action)
			select {
			case text := <-heard:
				for _, x := range []string{in.Ask.EntryId, "decision " + want, "“Push v2 to production”", "kubectl apply -f v2.yaml"} {
					if !strings.Contains(text, x) {
						t.Errorf("heard %q, want %q in it", text, x)
					}
				}
			case <-time.After(15 * time.Second):
				t.Fatal("the decision never came")
			}
			for range 2 {
				a, err := m.c.Script().Answer(context.Background(), "deploy", in.Ask.EntryId)
				if err != nil || a.State != official.AskAnswered || a.Decision != want || !strings.Contains(a.Text, "“Push v2 to production”") {
					t.Fatalf("asked again, and heard %+v, %v", a, err)
				}
			}
		})
	}
}

// However else an approval ends, nobody hears a yes, and none can come later.
func TestAnApprovalThatEndsWithoutTheYesIsNoYes(t *testing.T) {
	for name, tt := range map[string]struct {
		args map[string]any
		end  func(m *mine, in *semperv1.Interrupt)
		why  string
	}{
		"taken back": {nil, func(m *mine, in *semperv1.Interrupt) {
			if text, bad := said(m.t, m.agent(m.c, "deploy"), "semper_take_back", map[string]any{"ask_id": in.Ask.EntryId}); bad {
				m.t.Fatal(text)
			}
		}, ""},
		"dismissed": {nil, func(m *mine, in *semperv1.Interrupt) {
			if _, err := m.client.DismissInterrupt(context.Background(), connect.NewRequest(&semperv1.DismissInterruptRequest{InterruptId: in.Id})); err != nil {
				m.t.Fatal(err)
			}
		}, "dismissed"},
		"too late": {map[string]any{"expires_in": 2}, func(*mine, *semperv1.Interrupt) {}, "expired"},
	} {
		t.Run(name, func(t *testing.T) {
			m := newMine(t)
			args := map[string]any{"action": "Push v2"}
			for k, v := range tt.args {
				args[k] = v
			}
			if text, bad := said(t, m.agent(m.c, "deploy"), "semper_ask_approval", args); bad {
				t.Fatal(text)
			}
			in := m.ask()
			tt.end(m, in)
			m.noAsk()
			a, err := m.c.Script().Answer(context.Background(), "deploy", in.Ask.EntryId)
			if err != nil || a.State != official.AskOver || a.Decision != "" || a.Text != "" || a.Why != tt.why {
				t.Errorf("heard %+v, %v", a, err)
			}
			if _, err := m.client.AnswerAsk(context.Background(), connect.NewRequest(&semperv1.AnswerAskRequest{InterruptId: in.Id, ClientRequestId: "late", Action: semperv1.AskAction_ASK_ACTION_APPROVE})); err == nil {
				t.Error("a yes was taken after the end")
			}
		})
	}
}
