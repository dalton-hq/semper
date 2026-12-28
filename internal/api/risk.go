package api

import (
	"strings"

	semperv1 "github.com/dalton-hq/semper/gen/semper/v1"
	"github.com/dalton-hq/semper/internal/fact"
	"github.com/dalton-hq/semper/internal/provider"
)

// The risk line on an ask card (DECISIONS 209): what saying yes does and to
// whom, whether it can be undone, and the money, each only from facts the
// ask carries or Semper knows of the provider. No model guesses it, and
// where Semper does not know, the part stays empty.

// moneyKeys are the details that name a price, as a provider words them.
var moneyKeys = []string{"amount", "price", "cost", "total", "charge"}

func riskOf(p provider.ID, a fact.Ask) *semperv1.AskRisk {
	if !a.Open {
		return nil
	}
	r := &semperv1.AskRisk{}
	switch a.Kind {
	case fact.AskEmailDraft:
		r.Does, r.Undo = draftRisk(a.Draft)
	case fact.AskConnect:
		if name, ok := strings.CutPrefix(a.Title, "Allow "); ok && name != "" {
			r.Does = "Lets the agent use " + name + " for this one request."
		}
	case fact.AskPermission:
		switch p {
		case "hermes":
			r.Does = "Runs a command on the computer Hermes runs on."
		case "claude":
			tool := detail(a, "tool")
			if server, name, ok := strings.Cut(tool, ": "); ok {
				r.Does = "Uses " + name + " through the agent's " + server + " connection."
			} else if tool != "" {
				r.Does = "Runs " + tool + " in the agent's Claude environment, not on this computer."
			}
		}
	}
	for _, k := range moneyKeys {
		if v := detail(a, k); v != "" {
			r.Money = "Amount: " + v
			break
		}
	}
	if r.Does == "" && r.Undo == "" && r.Money == "" {
		return nil
	}
	return r
}

// draftRisk says who a draft goes to, and for an email that it cannot be
// taken back.
func draftRisk(d *fact.Draft) (does, undo string) {
	if d == nil || len(d.To) == 0 {
		return "", ""
	}
	switch d.Platform {
	case "email":
		does = "Sends an email to " + andList(d.To)
		if len(d.Cc) > 0 {
			does += ", with " + plural(len(d.Cc), "a copy", "copies") + " to " + andList(d.Cc)
		}
		if len(d.Bcc) > 0 {
			does += ", with " + plural(len(d.Bcc), "a hidden copy", "hidden copies") + " to " + andList(d.Bcc)
		}
		return does + ".", "An email cannot be taken back once it is sent."
	case "slack":
		return "Posts a Slack message to " + andList(d.To) + ".", ""
	case "imessage":
		return "Sends an iMessage to " + andList(d.To) + ".", ""
	}
	return "Sends a message to " + andList(d.To) + ".", ""
}

func detail(a fact.Ask, key string) string {
	for _, d := range a.Details {
		if d.Key == key {
			return d.Value
		}
	}
	return ""
}

// andList is "a", "a and b", "a, b and c".
func andList(xs []string) string {
	switch len(xs) {
	case 0:
		return ""
	case 1:
		return xs[0]
	}
	return strings.Join(xs[:len(xs)-1], ", ") + " and " + xs[len(xs)-1]
}

func plural(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}
