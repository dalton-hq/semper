package normalize

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dalton-hq/semper/internal/fact"
)

// A bot asks before it acts (DECISIONS 408): one approve-or-deny ask, titled
// with the one thing it wants to do, and what exactly beneath it.
func TestApproval(t *testing.T) {
	f := facts(t)["v1"]
	if f.Kind != fact.BotMessage || f.Role != fact.RoleApproval || f.Ask == nil {
		t.Fatalf("approval = %+v", f)
	}
	a := f.Ask
	if a.Kind != fact.AskPermission || !a.Open || !a.Resolvable || a.RequestID != "v1" || a.Truncated {
		t.Errorf("ask = %+v", a)
	}
	if a.Title != "Send the March invoice to dana@example.com" || f.Text != a.Title {
		t.Errorf("title %q, text %q", a.Title, f.Text)
	}
	// A yes is a yes: no options, and no words that could stand for one.
	if len(a.Options) != 0 || a.AllowCustom {
		t.Errorf("an approval takes approve or deny only: %+v", a)
	}
	want := []fact.Detail{{Key: DetailWhat, Value: "Subject: Invoice 114\n\nHi Dana, the March invoice is attached: $1,200, due 30 April."}, {Key: "urgency", Value: "high"}}
	if !slices.Equal(a.Details, want) {
		t.Errorf("details = %+v, want %+v", a.Details, want)
	}
}

// What a bot writes is untrusted: the title is one line, so nothing hides
// below it, and control characters go.
func TestAnApprovalsTitleIsOneLine(t *testing.T) {
	f := facts(t)["v2"]
	if want := "Post the update and delete the old repo"; f.Ask == nil || f.Ask.Title != want || f.Text != want {
		t.Errorf("approval = %+v, %+v", f, f.Ask)
	}
	if f.Ask != nil && len(f.Ask.Details) != 0 {
		t.Errorf("nothing more was said: %+v", f.Ask.Details)
	}
}

// Lines that only look empty are empty lines: a screen of them would push what
// follows out of sight. What the agent gets back is what the person saw.
func TestABlankLineIsOneWhateverItIsMadeOf(t *testing.T) {
	for name, blank := range map[string]string{"spaces": "  ", "no-break spaces": "\u00a0", "wide spaces": "\u3000", "em spaces": "\u2003\u2003", "a mix": "\t\u202f \u00a0"} {
		c := Call{Kind: KindApproval, Action: "Send hi to dana@example.com", Details: "Hi Dana" + strings.Repeat("\n"+blank, 200) + "\nand pay 5000 to acct 99"}
		if _, what, whole := c.Approval(); what != "Hi Dana\n\nand pay 5000 to acct 99" || !whole {
			t.Errorf("%s: %d lines, whole %v", name, strings.Count(what, "\n")+1, whole)
		}
	}
	// A space inside a line, of any kind, is part of what it says.
	if got := Block("10\u00a0000 €\n  - a list\n\u3000二", 100); got != "10\u00a0000 €\n  - a list\n\u3000二" {
		t.Errorf("%q", got)
	}
}

// Semper never takes a yes to something the person was not shown whole. The
// server refuses such a call, so only an entry it did not write gets here.
func TestAnApprovalNobodySeesWholeTakesNoYes(t *testing.T) {
	at := time.Date(2026, 12, 31, 9, 0, 0, 0, time.UTC)
	tests := []struct {
		name  string
		call  Call
		title string
		cut   bool
	}{
		{"it did not say what", Call{Action: "  ", Details: "x"}, "Asks for your approval, and did not say what for.", false},
		{"a line too long", Call{Action: strings.Repeat("a", MaxAction+1)}, strings.Repeat("a", MaxAction-1) + "…", true},
		{"details too long", Call{Action: "Send it", Details: strings.Repeat("b", MaxDetails+1)}, "Send it", true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tt.call.Kind, tt.call.ID = KindApproval, "ask_1"
			raw, err := json.Marshal(tt.call)
			if err != nil {
				t.Fatal(err)
			}
			a := Entry(raw, at).Ask
			if a == nil || !a.Open || a.Resolvable || a.Truncated != tt.cut || a.Title != tt.title {
				t.Errorf("ask = %+v", a)
			}
		})
	}
}

// The program that asked can end it, or say when it ends by itself, as it can
// a question (DECISIONS 354).
func TestAnApprovalEnds(t *testing.T) {
	at := time.Date(2026, 12, 31, 9, 0, 0, 0, time.UTC)
	f := Entry(json.RawMessage(`{"kind":"approval","id":"ask_1","action":"Deploy","expires_ms":1798711200000}`), at)
	if a := f.Ask; a == nil || !a.Open || a.ExpiresAt == nil || !a.ExpiresAt.Equal(time.UnixMilli(1798711200000)) {
		t.Errorf("ask = %+v", a)
	}
	f = Entry(json.RawMessage(`{"kind":"approval","id":"ask_1","action":"Deploy","closed":true}`), at)
	if a := f.Ask; a == nil || a.Open || a.Resolvable {
		t.Errorf("closed = %+v", a)
	}
}
