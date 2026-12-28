package api

import (
	"testing"

	"github.com/dalton-hq/semper/internal/fact"
	"github.com/dalton-hq/semper/internal/provider"
)

// TestTheRiskLineSaysOnlyWhatSemperKnows: what saying yes does and to whom,
// whether it can be undone and the money, from the ask's own facts; nothing
// where Semper does not know (DECISIONS 209).
func TestTheRiskLineSaysOnlyWhatSemperKnows(t *testing.T) {
	email := &fact.Draft{Platform: "email", To: []string{"dana@example.com"}, Cc: []string{"sam@example.com", "lee@example.com"}, Subject: "Hi", Whole: true}
	tests := []struct {
		name             string
		p                provider.ID
		a                fact.Ask
		does, undo, cash string
	}{
		{"an email", "testbot", fact.Ask{Kind: fact.AskEmailDraft, Open: true, Draft: email},
			"Sends an email to dana@example.com, with copies to sam@example.com and lee@example.com.", "An email cannot be taken back once it is sent.", ""},
		{"an email with a hidden copy", "testbot", fact.Ask{Kind: fact.AskEmailDraft, Open: true, Draft: &fact.Draft{Platform: "email",
			To: []string{"a@example.com", "b@example.com", "c@example.com"}, Bcc: []string{"d@example.com"}}},
			"Sends an email to a@example.com, b@example.com and c@example.com, with a hidden copy to d@example.com.", "An email cannot be taken back once it is sent.", ""},
		{"a Slack message", "testbot", fact.Ask{Kind: fact.AskEmailDraft, Open: true, Draft: &fact.Draft{Platform: "slack", To: []string{"#launch"}}},
			"Posts a Slack message to #launch.", "", ""},
		{"a draft with no recipient", "testbot", fact.Ask{Kind: fact.AskEmailDraft, Open: true, Draft: &fact.Draft{Platform: "email"}}, "", "", ""},
		{"a connect request", "testbot", fact.Ask{Kind: fact.AskConnect, Open: true, Title: "Allow Slack"},
			"Lets the agent use Slack for this one request.", "", ""},
		{"a Hermes command", "hermes", fact.Ask{Kind: fact.AskPermission, Open: true, Details: []fact.Detail{{Key: "command", Value: "rm -rf build"}}},
			"Runs a command on the computer Hermes runs on.", "", ""},
		{"a Claude tool", "claude", fact.Ask{Kind: fact.AskPermission, Open: true, Details: []fact.Detail{{Key: "tool", Value: "bash"}}},
			"Runs bash in the agent's Claude environment, not on this computer.", "", ""},
		{"a Claude connector's tool", "claude", fact.Ask{Kind: fact.AskPermission, Open: true, Details: []fact.Detail{{Key: "tool", Value: "github: create_issue"}}},
			"Uses create_issue through the agent's github connection.", "", ""},
		{"an ask that names its price", "testbot", fact.Ask{Kind: fact.AskPermission, Open: true, Details: []fact.Detail{{Key: "amount", Value: "$12.00"}}},
			"", "", "Amount: $12.00"},
		{"a choice", "testbot", fact.Ask{Kind: fact.AskChoice, Open: true, Options: []fact.Option{{Label: "A", Value: "a"}}}, "", "", ""},
		{"an answered ask", "testbot", fact.Ask{Kind: fact.AskEmailDraft, Draft: email}, "", "", ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := riskOf(tt.p, tt.a)
			if tt.does == "" && tt.undo == "" && tt.cash == "" {
				if r != nil {
					t.Fatalf("risk = %v, want none: Semper does not know", r)
				}
				return
			}
			if r == nil || r.Does != tt.does || r.Undo != tt.undo || r.Money != tt.cash {
				t.Errorf("risk = %v, want %q %q %q", r, tt.does, tt.undo, tt.cash)
			}
		})
	}
}
