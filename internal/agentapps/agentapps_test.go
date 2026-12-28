package agentapps

import (
	"slices"
	"strings"
	"testing"
)

var usual = Semper{Command: "/Users/ana/.semper/bin/semper", UserHome: "/Users/ana"}
var lab = Semper{Command: "/tmp/my lab/bin/semper", Home: "/tmp/my lab", UserHome: "/Users/ana"}

// The lines are the ones each maker documents. A change here is a change to
// what Semper runs on somebody's computer: check the maker's page first.
func TestEachAppsOwnCommands(t *testing.T) {
	for _, c := range []struct {
		id, add, addLab, look, remove string
	}{
		{"claude", "claude mcp add -s user semper -- ~/.semper/bin/semper bot mcp",
			"claude mcp add -s user semper -e 'SEMPER_HOME=/tmp/my lab' -- '/tmp/my lab/bin/semper' bot mcp",
			"claude mcp get semper", "claude mcp remove -s user semper"},
		{"codex", "codex mcp add semper -- ~/.semper/bin/semper bot mcp",
			"codex mcp add semper --env 'SEMPER_HOME=/tmp/my lab' -- '/tmp/my lab/bin/semper' bot mcp",
			"codex mcp get semper --json", "codex mcp remove semper"},
		{"gemini", "gemini mcp add -s user semper ~/.semper/bin/semper bot mcp",
			"gemini mcp add -s user -e 'SEMPER_HOME=/tmp/my lab' semper '/tmp/my lab/bin/semper' bot mcp",
			"gemini mcp list", "gemini mcp remove -s user semper"},
		{"copilot", "copilot mcp add semper -- ~/.semper/bin/semper bot mcp",
			"copilot mcp add semper --env 'SEMPER_HOME=/tmp/my lab' -- '/tmp/my lab/bin/semper' bot mcp",
			"copilot mcp list --json", "copilot mcp remove semper"},
		{"grok", "grok mcp add semper -- ~/.semper/bin/semper bot mcp", "",
			"grok mcp list --json", "grok mcp remove semper"},
		{"opencode", "", "", "", ""},
	} {
		a, ok := ByID(c.id)
		if !ok {
			t.Fatalf("no app %s", c.id)
		}
		for _, l := range []struct {
			what, want string
			got        []string
		}{{"add", c.add, a.Add(usual)}, {"add in another home", c.addLab, a.Add(lab)}, {"look", c.look, a.Look()}, {"remove", c.remove, a.Remove()}} {
			if got := Line(l.got, "/Users/ana", false); got != l.want {
				t.Errorf("%s, %s:\n got %s\nwant %s", c.id, l.what, got, l.want)
			}
		}
		if !strings.HasPrefix(a.Docs, "https://") {
			t.Errorf("%s: no page of its maker's says these commands", c.id)
		}
		// Every app has a way: a command, or the lines to write.
		for _, s := range []Semper{usual, lab} {
			if a.Add(s) == nil && !strings.Contains(a.ByHand(s, "2.0.1"), "semper") {
				t.Errorf("%s has no way in for %+v", c.id, s)
			}
		}
	}
	if len(Apps()) != 6 {
		t.Errorf("%d apps: test the new one here too", len(Apps()))
	}
	if _, ok := ByID("nope"); ok {
		t.Error("an app nobody knows")
	}
}

// What an app says about its own settings: Semper is there, something else
// has its name, or nothing. Read before anything is written.
func TestWhatAnAppSaysItHas(t *testing.T) {
	get := func(id string) App { a, _ := ByID(id); return a }
	for _, c := range []struct {
		name, id, said string
		failed         bool
		want           State
	}{
		{"Claude Code has it", "claude", "semper:\n  Scope: User config\n  Type: stdio\n  Command: /Users/ana/.semper/bin/semper\n  Args: bot mcp\n", false, Has},
		{"Claude Code has another", "claude", "semper:\n  Type: http\n  URL: https://example.com/mcp\n", false, Another},
		{"Claude Code has none", "claude", "No MCP server found with name: semper\n", true, Lacks},
		{"Claude Code has none, in newer words", "claude", "No MCP server named \"semper\". Run `claude mcp add` to add one.\n", true, Lacks},
		{"Claude Code did not start", "claude", "env: node: No such file or directory\n", true, Unknown},
		{"Claude Code took too long", "claude", "", true, Unknown},
		{"Claude Code cannot read its settings", "claude", "Error: /Users/ana/.claude.json is not valid JSON\n", true, Unknown},
		{"Claude Code has it by its bare name", "claude", "semper:\n  Scope: User config (available in all your projects)\n  Status: ✓ Connected\n  Type: stdio\n  Command: semper\n  Args: bot mcp\n  Environment:\n", false, Has},
		{"Claude Code has a semper that does something else", "claude", "semper:\n  Type: stdio\n  Command: semper\n  Args: serve\n", false, Another},
		{"Claude Code has the lab's Semper", "claude", "semper:\n  Type: stdio\n  Command: semper\n  Args: bot mcp\n  Environment:\n    SEMPER_HOME=/tmp/my lab\n", false, Another},
		{"Codex has it", "codex", `{"name":"semper","transport":{"type":"stdio","command":"/Users/ana/.semper/bin/semper","args":["bot","mcp"]}}`, false, Has},
		{"Codex has none", "codex", "Error: No MCP server named 'semper' found.", true, Lacks},
		{"Codex cannot read its settings", "codex", "Error loading config.toml: invalid type: string \"x\", expected a boolean", true, Unknown},
		{"Codex is too old for it", "codex", "error: unrecognized subcommand 'mcp'", true, Unknown},
		{"Codex has it by its bare name", "codex", "{\n  \"name\": \"semper\",\n  \"transport\": {\n    \"type\": \"stdio\",\n    \"command\": \"semper\",\n    \"args\": [\n      \"bot\",\n      \"mcp\"\n    ],\n    \"env\": null\n  }\n}", false, Has},
		{"Copilot has it", "copilot", `{"user":{"semper":{"type":"local","command":"/Users/ana/.semper/bin/semper","args":["bot","mcp"]}}}`, false, Has},
		{"Copilot has none", "copilot", `{"user":{}}`, false, Lacks},
		{"Copilot is not signed in", "copilot", "Error: No authentication information found.", true, Unknown},
		{"Gemini has it", "gemini", "Configured MCP servers:\n\n✓ docs: https://example.com/mcp (http) - Connected\n✓ semper: /Users/ana/.semper/bin/semper bot mcp (stdio) - Connected\n", false, Has},
		{"Gemini has it, in color", "gemini", "\x1b[32m✓\x1b[0m \x1b[1msemper\x1b[0m: /Users/ana/.semper/bin/semper bot mcp (stdio) - Connected\n", false, Has},
		{"Gemini has it by its bare name", "gemini", "✓ semper: semper bot mcp (stdio) - Connected\n", false, Has},
		{"Gemini has none", "gemini", "No MCP servers configured.\n", false, Lacks},
		{"Gemini has one that only mentions it", "gemini", "✓ notes: node /srv/semper: x (stdio) - Connected\n", false, Lacks},
		{"Gemini has another", "gemini", "✗ semper: https://example.com/mcp (http) - Disconnected\n", false, Another},
		{"Gemini cannot say", "gemini", "env: node: No such file or directory\n", true, Unknown},
		{"Grok has it", "grok", `[{"name":"semper","command":"/Users/ana/.semper/bin/semper","args":["bot","mcp"]}]`, false, Has},
		{"Grok has none", "grok", `[{"name":"linear","url":"https://example.com"}]`, false, Lacks},
		{"Grok has another", "grok", `{"semper":{"url":"https://example.com"}}`, false, Another},
		{"Grok is another program", "grok", "unknown command mcp", true, Unknown},
	} {
		if got := get(c.id).Read(usual, c.said, c.failed); got != c.want {
			t.Errorf("%s: got %v, want %v", c.name, got, c.want)
		}
	}
	// The bare name is the Semper in the usual home, so it is not the lab's.
	if got := get("gemini").Read(lab, "✓ semper: semper bot mcp (stdio) - Connected\n", false); got != Another {
		t.Errorf("the lab's Semper takes the usual one for its own: %v", got)
	}
	win := Semper{Command: `C:\Program Files\Semper\semper.exe`}
	if got := get("codex").Read(win, `{"command":"C:\\Program Files\\Semper\\semper.exe"}`, false); got != Has {
		t.Errorf("a Windows path in JSON: %v", got)
	}
}

// opencode's settings changed shape with its second version, and it cannot
// take a server out by a command, so Semper only says what to write.
func TestTheLinesToWriteByHand(t *testing.T) {
	a, _ := ByID("opencode")
	old, now := a.ByHand(usual, "1.2.24"), a.ByHand(usual, "2.0.1")
	if !strings.Contains(old, `"mcp": {`) || strings.Contains(old, `"servers"`) || !strings.Contains(old, `"command": ["/Users/ana/.semper/bin/semper", "bot", "mcp"]`) {
		t.Errorf("version 1:\n%s", old)
	}
	if !strings.Contains(now, `"servers": {`) || strings.Contains(now, "environment") {
		t.Errorf("version 2:\n%s", now)
	}
	if s := a.ByHand(lab, ""); !strings.Contains(s, `"SEMPER_HOME": "/tmp/my lab"`) || !strings.Contains(s, `"servers"`) {
		t.Errorf("another home, a version it does not say:\n%s", s)
	}
	g, _ := ByID("grok")
	if s := g.ByHand(lab, ""); !strings.Contains(s, "[mcp_servers.semper]") || !strings.Contains(s, `env = { SEMPER_HOME = "/tmp/my lab" }`) {
		t.Errorf("Grok in another home:\n%s", s)
	}
}

func TestALineIsWhatAShellReads(t *testing.T) {
	if got := Line([]string{"a", "it's", "x y", "/Users/ana/bin/z", "/Users/ana/my files/z", "$HOME", ""}, "/Users/ana", false); got != `a 'it'\''s' 'x y' ~/bin/z '/Users/ana/my files/z' '$HOME' ''` {
		t.Errorf("got %s", got)
	}
	if got := Line(nil, "", false); got != "" {
		t.Errorf("nothing to run: %q", got)
	}
	if got := Line([]string{"codex", `C:\Users\ana\semper.exe`, `C:\Program Files\x.exe`}, `C:\Users\ana`, true); got != `codex C:\Users\ana\semper.exe "C:\Program Files\x.exe"` {
		t.Errorf("on Windows: %s", got)
	}
	ids := []string{}
	for _, a := range Apps() {
		ids = append(ids, a.ID)
	}
	if !slices.Equal(ids, []string{"claude", "codex", "gemini", "copilot", "grok", "opencode"}) {
		t.Errorf("the order: %v", ids)
	}
}
