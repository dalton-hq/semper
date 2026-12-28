package push

import (
	"bytes"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	semperv1 "github.com/dalton-hq/semper/gen/semper/v1"
)

var key = bytes.Repeat([]byte{7}, 32)

func approval() *semperv1.Interrupt {
	return &semperv1.Interrupt{Id: "int_1", Title: "social asks", Ask: &semperv1.Ask{
		Kind: "permission", EntryHash: "h1", Prompt: "Post the launch thread on X now?",
		Actions: []semperv1.AskAction{semperv1.AskAction_ASK_ACTION_APPROVE, semperv1.AskAction_ASK_ACTION_DENY, semperv1.AskAction_ASK_ACTION_SKIP},
	}}
}

func TestOnlyAPlainYesOrNoGetsTheLockScreenButtons(t *testing.T) {
	for _, tt := range []struct {
		name string
		ask  func(a *semperv1.Ask)
		want bool
	}{
		{"approve or deny", func(*semperv1.Ask) {}, true},
		{"no deny", func(a *semperv1.Ask) { a.Actions = a.Actions[:1] }, false},
		{"a choice of options", func(a *semperv1.Ask) { a.Actions = []semperv1.AskAction{semperv1.AskAction_ASK_ACTION_CHOOSE} }, false},
		{"several picks", func(a *semperv1.Ask) { a.MultiSelect = true }, false},
		{"steps", func(a *semperv1.Ask) { a.Steps = []*semperv1.AskStep{{}} }, false},
		{"a sign-in", func(a *semperv1.Ask) { a.Form = &semperv1.AskForm{} }, false},
		{"an email draft", func(a *semperv1.Ask) { a.Draft = &semperv1.Draft{} }, false},
		{"a command it does not show", func(a *semperv1.Ask) { a.Details = []*semperv1.Detail{{Key: "command", Value: "rm -rf /var/cache"}} }, false},
		{"a command that is its question", func(a *semperv1.Ask) {
			a.Prompt, a.Details = "Run: make", []*semperv1.Detail{{Key: "command", Value: "make"}}
		}, true},
		{"a question that is cut", func(a *semperv1.Ask) { a.Prompt = strings.Repeat("x", MaxTitle+1) }, false},
		{"no version", func(a *semperv1.Ask) { a.EntryHash = "" }, false},
	} {
		in := approval()
		tt.ask(in.Ask)
		if got := Answerable(in.Ask); got != tt.want {
			t.Errorf("%s: Answerable = %v, want %v", tt.name, got, tt.want)
		}
		n := NoticeOf(in, "social", time.UnixMilli(1000), time.Minute)
		if want := map[bool]string{true: KindApprove, false: KindOpen}[tt.want]; n.Kind != want {
			t.Errorf("%s: kind = %s, want %s", tt.name, n.Kind, want)
		}
	}
	if Answerable(nil) {
		t.Error("no ask is not answerable")
	}
}

func TestANoticeCarriesTheVersionAndShortWords(t *testing.T) {
	in := approval()
	in.Ask.Prompt = strings.Repeat("é", 300)
	n := NoticeOf(in, "social", time.UnixMilli(1000), time.Minute)
	if n.InterruptID != "int_1" || n.EntryHash != "h1" || n.Agent != "social" || n.Expires != 61_000 || n.V != Version {
		t.Errorf("notice = %+v", n)
	}
	if r := []rune(n.Title); len(r) != MaxTitle || r[len(r)-1] != '…' {
		t.Errorf("the title is %d runes, want %d ending in an ellipsis", len(r), MaxTitle)
	}
	in.Ask = nil
	if n := NoticeOf(in, "social", time.UnixMilli(1000), time.Minute); n.Title != "social asks" || n.Kind != KindOpen {
		t.Errorf("a notice with no ask = %+v", n)
	}
}

func TestSecurityWhatLeavesForAppleAndGoogleSaysNothing(t *testing.T) {
	n := NoticeOf(approval(), "social", time.UnixMilli(1000), time.Minute)
	sealed, err := Seal(key, n)
	if err != nil {
		t.Fatal(err)
	}
	apns, err := APNs(sealed, "int_1")
	if err != nil {
		t.Fatal(err)
	}
	fcm, _ := json.Marshal(FCM(sealed, "int_1"))
	for name, out := range map[string][]byte{"APNs": apns, "FCM": fcm} {
		if !bytes.Contains(out, []byte(sealed)) {
			t.Errorf("%s payload lacks the sealed notice: %s", name, out)
		}
		// The sealed notice is random text that only the phone's key opens
		// (TestSecurityASealedNoticeOpensOnlyWithItsKey); it can hold "h1" by
		// chance. Everything around it must say nothing.
		around := bytes.ReplaceAll(out, []byte(sealed), nil)
		for _, secret := range []string{"Post the launch thread", "social", "h1", "permission"} {
			if bytes.Contains(around, []byte(secret)) {
				t.Errorf("%s payload shows %q: %s", name, secret, out)
			}
		}
	}
	var p struct {
		Aps struct {
			Alert          map[string]string `json:"alert"`
			Category       string            `json:"category"`
			MutableContent int               `json:"mutable-content"`
		} `json:"aps"`
		S string `json:"s"`
	}
	if err := json.Unmarshal(apns, &p); err != nil {
		t.Fatal(err)
	}
	if p.Aps.Alert["body"] != Line || p.Aps.Category != Category || p.Aps.MutableContent != 1 || p.S != sealed {
		t.Errorf("APNs payload = %s", apns)
	}
	got, err := Open(key, sealed)
	if err != nil || got != n {
		t.Fatalf("opened %+v, %v; want %+v", got, err, n)
	}
}

func TestSecurityASealedNoticeOpensOnlyWithItsKey(t *testing.T) {
	sealed, err := Seal(key, NoticeOf(approval(), "social", time.UnixMilli(1000), time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	other := bytes.Repeat([]byte{8}, 32)
	if _, err := Open(other, sealed); !errors.Is(err, ErrNotNotice) {
		t.Errorf("another phone's key opened it: %v", err)
	}
	raw := []byte(sealed)
	raw[len(raw)-3] ^= 1
	if _, err := Open(key, string(raw)); !errors.Is(err, ErrNotNotice) {
		t.Errorf("a changed blob opened: %v", err)
	}
	if _, err := Open(key, "not base64!"); !errors.Is(err, ErrNotNotice) {
		t.Errorf("junk opened: %v", err)
	}
	if _, err := Seal([]byte("short"), Notice{}); err == nil {
		t.Error("a short key sealed")
	}
	// Two seals of one notice differ: the nonce is fresh each time.
	again, _ := Seal(key, NoticeOf(approval(), "social", time.UnixMilli(1000), time.Minute))
	if again == sealed {
		t.Error("the same blob twice: the nonce repeated")
	}
}

func TestAPNsRefusesWhatAppleWouldNotTake(t *testing.T) {
	if _, err := APNs(strings.Repeat("x", MaxPayload), "c"); err == nil {
		t.Error("a payload over 4 KB was built")
	}
}
