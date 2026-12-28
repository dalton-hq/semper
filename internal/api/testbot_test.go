package api

import (
	"encoding/json"
	"time"

	"github.com/dalton-hq/semper/internal/engine"
	"github.com/dalton-hq/semper/internal/engine/enginetest"
	"github.com/dalton-hq/semper/internal/fact"
	"github.com/dalton-hq/semper/internal/provider"
)

// These tests run on enginetest's made-up provider: what they check is the
// same for every provider.
func init() { engine.SetNormalizer(enginetest.Provider, enginetest.Normalizer) }

// entryStart is when these tests' entries begin: 2026-11-13 09:00 UTC.
const entryStart = int64(1794560400000)

// askEntry is an ask bot-a waits on, seq ms after entryStart.
func askEntry(id string, seq int64, a fact.Ask) provider.RawEntry {
	return enginetest.Raw("bot-a", seq, time.UnixMilli(entryStart+seq), enginetest.Ask(id, a))
}

// sayEntry is a message bot-a wrote.
func sayEntry(id string, seq int64, text string) provider.RawEntry {
	return enginetest.Raw("bot-a", seq, time.UnixMilli(entryStart+seq), enginetest.Say(id, text))
}

// promptEntry is the person's message, sent from Semper.
func promptEntry(id string, text string) provider.RawEntry {
	return enginetest.Raw("bot-a", 1, time.UnixMilli(entryStart), enginetest.Prompt(id, text))
}

// permission is a command that waits for a yes.
func permission(request, command string) fact.Ask {
	return fact.Ask{Kind: fact.AskPermission, Open: true, Resolvable: true, Status: "pending", RequestID: request, Title: "Run: " + command,
		Details: []fact.Detail{{Key: "command", Value: command}}}
}

// connectSlack asks to use Slack for one request.
var connectSlack = fact.Ask{Kind: fact.AskConnect, Open: true, Resolvable: true, Status: "pending", RequestID: "grant-9", Title: "Allow Slack"}

// draftSignature is the HTML the provider adds under the draft.
const draftSignature = `<div>Best,</div><div><b>Me</b></div>`

// draftAsk is an email draft Semper shows whole.
func draftAsk() fact.Ask {
	raw, _ := json.Marshal(map[string]any{"from": "me@example.com", "to": []string{"customer@example.com"}, "cc": []string{"team@example.com"},
		"subject": "About the outage", "body": "Hi,\r\nSorry about yesterday."})
	return fact.Ask{Kind: fact.AskEmailDraft, Open: true, Resolvable: true, Title: "About the outage", Draft: &fact.Draft{
		Platform: "email", From: "me@example.com", To: []string{"customer@example.com"}, Cc: []string{"team@example.com"},
		Subject: "About the outage", Body: "Hi,\nSorry about yesterday.", Whole: true, Raw: raw,
		Signature: "Best,\nMe", SignatureHTML: draftSignature, InReplyTo: "Outage from Customer <customer@example.com>",
		FromChoices: []string{"me@example.com", "support@example.com"}}}
}

func options(labelValues ...string) []fact.Option {
	var out []fact.Option
	for i := 0; i+1 < len(labelValues); i += 2 {
		out = append(out, fact.Option{Label: labelValues[i], Value: labelValues[i+1]})
	}
	return out
}
