package provider

import (
	"fmt"
	"strings"
	"testing"
)

func TestSecurityAnAnswerRequestNeverPrintsATypedValue(t *testing.T) {
	r := AnswerRequest{BotID: "b1", EntryID: "t9s5", AskKind: "sign_in", Action: AnswerSignIn,
		Form: map[string]string{"pass": "hunter2-typed", "email": "owner@example.com"}, SaveInProvider: true}
	for _, verb := range []string{"%v", "%+v", "%#v", "%s"} {
		out := fmt.Sprintf(verb, r)
		if strings.Contains(out, "hunter2") || strings.Contains(out, "owner@example.com") {
			t.Errorf("%s shows a typed value: %s", verb, out)
		}
		if !strings.Contains(out, "email pass") {
			t.Errorf("%s does not name the fields: %s", verb, out)
		}
	}
	if fmt.Sprintf("%v", &r) == "" || strings.Contains(fmt.Sprintf("%+v", &r), "hunter2") {
		t.Error("a pointer to the request shows a typed value")
	}
}

func TestTypedActions(t *testing.T) {
	for _, a := range []string{AnswerSignIn, AnswerGiveSecret} {
		if !Typed(a) {
			t.Errorf("%s is typed", a)
		}
	}
	for _, a := range []string{AnswerChoose, AnswerCustom, AnswerSendDraft, AnswerApprove, ""} {
		if Typed(a) {
			t.Errorf("%s is not typed", a)
		}
	}
}
