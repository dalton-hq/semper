package reactors

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/dalton-hq/semper/internal/engine"
	"github.com/dalton-hq/semper/internal/provider"
	"github.com/dalton-hq/semper/internal/secrets"
)

// What a person types into a sign-in or a secret goes from the API to the
// one call through the hand-off, never through the outbox row
//. These tests hold the outbox to that.

const typedPassword = "correct-horse-battery"

func queuedSignIn(nonce string) engine.OutboxRow {
	body, _ := json.Marshal(engine.AnswerBody{InterruptID: "int_1", EntryID: "t9s5", AskKind: "sign_in", Action: provider.AnswerSignIn,
		Fields: []string{"email", "pass"}, SaveInProvider: true})
	return engine.OutboxRow{Nonce: nonce, Provider: "hermes", BotID: "b1", Kind: engine.OutboxAnswer, Body: body, State: engine.OutboxQueued}
}

func deliverTyped(t *testing.T, p provider.Provider, h *secrets.Handoff, rows ...engine.OutboxRow) *memOutbox {
	t.Helper()
	m := &memOutbox{rows: map[string]engine.OutboxRow{}}
	for _, r := range rows {
		m.rows[r.Nonce] = r
	}
	o := NewOutbox(OutboxOptions{Provider: p, Pending: m.pending, Save: m.save, Name: "Hermes", Typed: h,
		Sleep: func(context.Context, time.Duration) error { return nil }})
	if err := o.Pass(context.Background()); err != nil {
		t.Fatal(err)
	}
	return m
}

func TestATypedAnswerTakesItsValuesOnce(t *testing.T) {
	h := secrets.NewHandoff(time.Now)
	h.Put("n1", map[string]string{"email": "owner@example.com", "pass": typedPassword})
	p := &answeringProvider{answers: []error{nil}}
	m := deliverTyped(t, p, h, queuedSignIn("n1"))
	if r := m.row("n1"); r.Result != engine.SendAccepted || r.Settles {
		t.Errorf("row = %+v, want accepted and waiting for a read", r)
	}
	if len(p.got) != 1 || p.got[0].Form["pass"] != typedPassword || p.got[0].Form["email"] != "owner@example.com" || !p.got[0].SaveInProvider ||
		p.got[0].AskKind != "sign_in" || p.got[0].Action != provider.AnswerSignIn {
		t.Errorf("answers = %d %+v", len(p.got), p.got)
	}
	if h.Len() != 0 {
		t.Error("the values are still in the hand-off after the call")
	}
}

func TestATypedAnswerWithoutItsValuesIsNotSent(t *testing.T) {
	for name, h := range map[string]*secrets.Handoff{"no hand-off": nil, "values gone": secrets.NewHandoff(time.Now)} {
		p := &answeringProvider{answers: []error{nil}}
		m := deliverTyped(t, p, h, queuedSignIn("n1"))
		if r := m.row("n1"); r.Result != engine.SendRejected || !strings.Contains(r.LastError, "Nothing was sent") || len(p.got) != 0 {
			t.Errorf("%s: row %+v, %d calls; want rejected with nothing sent", name, r, len(p.got))
		}
	}
}

func TestATypedAnswerCutShortIsUnknownAndNeverSentAgain(t *testing.T) {
	h := secrets.NewHandoff(time.Now)
	r := queuedSignIn("n1")
	r.State, r.Attempts = engine.OutboxDelivering, 1
	h.Put("n1", map[string]string{"pass": typedPassword})
	p := &answeringProvider{answers: []error{nil}}
	m := deliverTyped(t, p, h, r)
	if got := m.row("n1"); got.Result != engine.SendUnknown || got.LastError != "Semper does not know if Hermes got it. Check in Hermes." || len(p.got) != 0 {
		t.Errorf("row %+v, %d calls", got, len(p.got))
	}
	if h.Len() != 0 {
		t.Error("the values of an answer that will never be sent are still held")
	}

	h.Put("n2", map[string]string{"pass": typedPassword})
	p = &answeringProvider{answers: []error{errors.New("connection reset"), nil}}
	m = deliverTyped(t, p, h, queuedSignIn("n2"))
	if got := m.row("n2"); got.Result != engine.SendUnknown || got.LastError != "Semper does not know if Hermes got it. Check in Hermes." || len(p.got) != 1 {
		t.Errorf("unclear: row %+v after %d calls", got, len(p.got))
	}
}

func TestSecurityATypedAnswersErrorsNeverCarryAValue(t *testing.T) {
	tests := []struct {
		name   string
		err    error
		result string
	}{
		{"a refusal that echoes the value", fmt.Errorf("%w: wrong password %s", provider.ErrRefused, typedPassword), engine.SendRejected},
		{"a short value in a refusal", fmt.Errorf("%w: pin 42 is wrong", provider.ErrRefused), engine.SendRejected},
		{"an unclear error that echoes the value", fmt.Errorf("post: %s", typedPassword), engine.SendUnknown},
	}
	for _, tt := range tests {
		h := secrets.NewHandoff(time.Now)
		h.Put("n1", map[string]string{"pass": typedPassword, "pin": "42"})
		m := deliverTyped(t, &answeringProvider{answers: []error{tt.err}}, h, queuedSignIn("n1"))
		r := m.row("n1")
		if r.Result != tt.result || strings.Contains(r.LastError, typedPassword) || strings.Contains(r.LastError, "42") || r.LastError == "" {
			t.Errorf("%s: row %+v", tt.name, r)
		}
		if strings.Contains(string(r.Body), typedPassword) {
			t.Errorf("%s: the outbox row's body carries the value", tt.name)
		}
	}
}

func TestAnUnreadableTypedAnswerLeavesNothingHeld(t *testing.T) {
	h := secrets.NewHandoff(time.Now)
	h.Put("n1", map[string]string{"pass": typedPassword})
	r := queuedSignIn("n1")
	r.Body = []byte("not json")
	m := deliverTyped(t, &answeringProvider{answers: []error{nil}}, h, r)
	if got := m.row("n1"); got.Result != engine.SendRejected || h.Len() != 0 {
		t.Errorf("row %+v, %d held", got, h.Len())
	}
	h.Put("n2", map[string]string{"pass": typedPassword})
	m = deliverTyped(t, &scriptedProvider{}, h, queuedSignIn("n2")) // a provider that cannot answer
	if got := m.row("n2"); got.Result != engine.SendRejected || h.Len() != 0 {
		t.Errorf("row %+v, %d held", got, h.Len())
	}
}
