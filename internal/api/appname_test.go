package api

import (
	"testing"

	"github.com/dalton-hq/semper/internal/provider"
)

// appName names the app where an agent's own asks and stops live: never a
// raw id, connector platforms included.
func TestAppNameNamesEveryPlatformsApp(t *testing.T) {
	cases := map[provider.ID]string{
		"grokbot":          "Grok Bot",
		"hermes":           "Hermes",
		"claude":           "Claude",
		"claude-routines":  "Claude Code",
		"claude-desktop":   "Claude Desktop",
		"claude-duet":      "Claude Duet",
		"openai-dots":      "ChatGPT",
		"meta-muse":        "Muse",
		"rakazo":           "Rakazo",
		"mcp-agent":        "the agent's own app",
		"grokbot-official": "Grok Bot",
		"semper":           "Semper",
	}
	for id, want := range cases {
		if got := appName(id); got != want {
			t.Errorf("appName(%q) = %q, want %q", id, got, want)
		}
	}
}
