package official

import (
	"context"
	"encoding/json"
	"slices"
	"testing"

	"github.com/google/jsonschema-go/jsonschema"

	"github.com/dalton-hq/semper/internal/provider/connector"
)

// Ending a question is for a program the person wrote (DECISIONS 359). A
// platform's agents have the same six tools and nothing more: one of them
// must not make a question, or an approval, vanish before it is read.
func TestOnlyYourOwnProgramsEndAQuestion(t *testing.T) {
	h := newHarness(t, Limits{})
	for path, token := range map[string]string{Path: testKey, "/mcp/duet": "duet-token", "/mcp/dots": "dots-token", "/mcp/muse": "muse-token",
		"/mcp/rakazo": "rakazo-token", "/mcp/other": "other-token"} {
		res, err := h.clientAt(path, token).ListTools(context.Background(), nil)
		if err != nil {
			t.Fatal(err)
		}
		var names []string
		args := map[string]bool{}
		for _, tool := range res.Tools {
			names = append(names, tool.Name)
			if tool.Name != "semper_ask" && tool.Name != "semper_ask_approval" && tool.Name != "semper_answers" {
				continue
			}
			var s jsonschema.Schema
			b, _ := json.Marshal(tool.InputSchema)
			if err := json.Unmarshal(b, &s); err != nil {
				t.Fatal(err)
			}
			for name := range s.Properties {
				args[name] = true
			}
		}
		own := path == "/mcp/other"
		if got := slices.Contains(names, "semper_take_back"); got != own || args["expires_in"] != own || args["wait"] {
			t.Errorf("%s: tools %v, expires_in %v, wait %v", path, names, args["expires_in"], args["wait"])
		}
	}
	names := []string{}
	for _, tool := range LocalTools(false) {
		names = append(names, tool.Name)
	}
	if !slices.Contains(names, "semper_take_back") {
		t.Errorf("this computer's own bots have %v", names)
	}
}

// Another connection cannot take a question back, or learn that it exists.
func TestAStrangerTakesNoQuestionBack(t *testing.T) {
	h := newHarness(t, Limits{})
	h.connections(connector.Other, map[string]string{"tok-scout": "scout-app", "tok-stranger": "other-app"})
	call(t, h.clientAt("/mcp/other", "tok-scout"), "semper_checkin", map[string]any{"agent": "scout"})
	if res, text := call(t, h.clientAt("/mcp/other", "tok-stranger"), "semper_take_back", map[string]any{"agent": "scout", "ask_id": "ask_001"}); !res.IsError {
		t.Errorf("a stranger: %q", text)
	}
}
