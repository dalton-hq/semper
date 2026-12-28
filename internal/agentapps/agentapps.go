// Package agentapps knows the agent apps on a computer that can take Semper's
// MCP server (`semper bot mcp`), each by the commands its own maker documents
// (DECISIONS 386). `semper connect` shows those commands, asks, and runs them.
// Semper never writes another app's settings itself: an app with no command to
// both add and remove a server gets the lines to write by hand.
//
// Pure: what to run and how to read the answer. The caller runs it.
package agentapps

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

// Server is the name Semper's tools have in every app.
const Server = "semper"

// Semper is the command an app starts, as cli.ownBots says it.
type Semper struct {
	Command  string // the full path of the semper command
	Home     string // what SEMPER_HOME has to be; empty for the usual home
	UserHome string // to show a path the short way, ~/...
}

// argv is the command that serves Semper's tools over stdio.
func (s Semper) argv() []string { return []string{s.Command, "bot", "mcp"} }

// env is SEMPER_HOME=... after a flag, or nothing in the usual home.
func (s Semper) env(flag string) []string {
	if s.Home == "" {
		return nil
	}
	return []string{flag, "SEMPER_HOME=" + s.Home}
}

// State is what an app's own settings say about Semper.
type State int

const (
	Unknown State = iota // it did not say
	Lacks                // nothing is called semper there
	Has                  // it starts this Semper's command
	Another              // something else has the name
)

// App is one agent app.
type App struct {
	ID, Name string
	Bin      string // its command
	// Docs is the maker's page these commands come from, read 2026-12-28.
	Docs string
	// Shared is who else reads the same settings, for the person to know.
	Shared string

	add    func(Semper) []string
	look   []string
	remove []string
	// lists: look lists every server and ends well without Semper's, so an
	// app that fails has said nothing.
	lists  bool
	byHand func(s Semper, version string) string
}

// Apps is every app Semper knows, in the order it lists them.
func Apps() []App {
	return []App{
		{ID: "claude", Name: "Claude Code", Bin: "claude", Docs: "https://code.claude.com/docs/en/mcp",
			add: func(s Semper) []string {
				return join([]string{"mcp", "add", "-s", "user", Server}, s.env("-e"), []string{"--"}, s.argv())
			},
			look: []string{"mcp", "get", Server}, remove: []string{"mcp", "remove", "-s", "user", Server}},
		{ID: "codex", Name: "Codex", Bin: "codex", Docs: "https://learn.chatgpt.com/docs/extend/mcp",
			Shared: "The ChatGPT desktop app and Codex's IDE extension on this computer read the same settings.",
			add: func(s Semper) []string {
				return join([]string{"mcp", "add", Server}, s.env("--env"), []string{"--"}, s.argv())
			},
			look: []string{"mcp", "get", Server, "--json"}, remove: []string{"mcp", "remove", Server}},
		{ID: "gemini", Name: "Gemini CLI", Bin: "gemini", Docs: "https://github.com/google-gemini/gemini-cli/blob/main/docs/tools/mcp-server.md",
			add: func(s Semper) []string {
				return join([]string{"mcp", "add", "-s", "user"}, s.env("-e"), []string{Server}, s.argv())
			},
			look: []string{"mcp", "list"}, lists: true, remove: []string{"mcp", "remove", "-s", "user", Server}},
		{ID: "copilot", Name: "Copilot CLI", Bin: "copilot", Docs: "https://docs.github.com/en/copilot/how-tos/copilot-cli/customize-copilot/add-mcp-servers",
			add: func(s Semper) []string {
				return join([]string{"mcp", "add", Server}, s.env("--env"), []string{"--"}, s.argv())
			},
			look: []string{"mcp", "list", "--json"}, lists: true, remove: []string{"mcp", "remove", Server}},
		// Its page names no flag for the environment, so another home goes in by hand.
		{ID: "grok", Name: "Grok Build", Bin: "grok", Docs: "https://docs.grok.com/build/features/mcp-servers",
			add: func(s Semper) []string {
				if s.Home != "" {
					return nil
				}
				return join([]string{"mcp", "add", Server, "--"}, s.argv())
			},
			look: []string{"mcp", "list", "--json"}, lists: true, remove: []string{"mcp", "remove", Server}, byHand: grokLines},
		// It adds a server by command, but has none to take it out again.
		{ID: "opencode", Name: "OpenCode", Bin: "opencode", Docs: "https://opencode.ai/docs/mcp-servers", byHand: opencodeLines},
	}
}

// ByID finds an app.
func ByID(id string) (App, bool) {
	for _, a := range Apps() {
		if a.ID == id {
			return a, true
		}
	}
	return App{}, false
}

// Add is the command that gives the app Semper's tools, for all the person's
// projects. nil: only by hand (ByHand).
func (a App) Add(s Semper) []string {
	if a.add == nil {
		return nil
	}
	return a.own(a.add(s))
}

// Look is the command that reads the app's settings and changes nothing.
func (a App) Look() []string { return a.own(a.look) }

// Remove is the command that undoes Add.
func (a App) Remove() []string { return a.own(a.remove) }

func (a App) own(args []string) []string {
	if args == nil {
		return nil
	}
	return append([]string{a.Bin}, args...)
}

// ByHand is what the person writes in the app's settings, with where. version
// is what the app says its version is, when Semper asked.
func (a App) ByHand(s Semper, version string) string {
	if a.byHand == nil {
		return ""
	}
	return a.byHand(s, version)
}

// named is a server called semper at the start of a line of a list
// ("✓ semper: /path ..."), or as a name in JSON.
var (
	named     = regexp.MustCompile(`(?m)^[^\w\n]*` + Server + `(?: \([^)\n]*\))?:`)
	namedJSON = regexp.MustCompile(`"` + Server + `"\s*:|"name"\s*:\s*"` + Server + `"`)

	// noSuch is an app that answers: it has no server of that name.
	noSuch = regexp.MustCompile(`(?i)\bno (?:such )?(?:mcp )?server\b[^\n]*\b(?:found|named?)\b`)
	// bare is an entry with the command semper and no path, as Semper's own
	// help once said to add it, once signs and spaces are one space.
	bare   = regexp.MustCompile(`(?i)\b(?:command semper args|semper semper) bot mcp\b`)
	signs  = regexp.MustCompile(`[^\w./\\~-]+`)
	colors = regexp.MustCompile(`\x1b\[[0-9;]*m`)
)

// Read says what the answer to Look means. failed: the command ended with an
// error, which says nothing about Semper unless the app names it as the reason.
func (a App) Read(s Semper, said string, failed bool) State {
	said = colors.ReplaceAllString(said, "")
	switch {
	case failed && !a.lists && noSuch.MatchString(said):
		return Lacks
	case failed:
		return Unknown
	case a.lists && !named.MatchString(said) && !namedJSON.MatchString(said):
		return Lacks
	case strings.Contains(said, s.Command), strings.Contains(said, strings.Trim(strconv.Quote(s.Command), `"`)):
		return Has
	case s.Home == "" && !strings.Contains(said, "SEMPER_HOME") && bare.MatchString(signs.ReplaceAllString(said, " ")):
		return Has
	}
	return Another
}

func grokLines(s Semper, _ string) string {
	env := ""
	if s.Home != "" {
		env = "\nenv = { SEMPER_HOME = " + strconv.Quote(s.Home) + " }"
	}
	return "In ~/.grok/config.toml:\n\n[mcp_servers." + Server + "]\ncommand = " + strconv.Quote(s.Command) + "\nargs = [\"bot\", \"mcp\"]" + env
}

// opencodeLines: version 2 put the servers one level down, under "servers".
func opencodeLines(s Semper, version string) string {
	entry := `"` + Server + `": { "type": "local", "command": [` + quote(s.Command) + `, "bot", "mcp"]`
	if s.Home != "" {
		entry += `, "environment": { "SEMPER_HOME": ` + quote(s.Home) + ` }`
	}
	entry += " }"
	where := "In ~/.config/opencode/opencode.json, beside what is there:\n\n"
	major, _, _ := strings.Cut(strings.TrimPrefix(strings.TrimSpace(version), "v"), ".")
	if n, err := strconv.Atoi(major); err == nil && n < 2 {
		return where + fmt.Sprintf("{\n  \"mcp\": {\n    %s\n  }\n}", entry)
	}
	return where + fmt.Sprintf("{\n  \"mcp\": {\n    \"servers\": {\n      %s\n    }\n  }\n}", entry)
}

func quote(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}

func join(parts ...[]string) (out []string) {
	for _, p := range parts {
		out = append(out, p...)
	}
	return out
}

var (
	plainWord = regexp.MustCompile(`^[\w.:/@%+=,-]+$`)
	plainPath = regexp.MustCompile(`^[\w./-]+$`)
)

// Line is a command as a person types it in a shell: quoted where it must be,
// with a path in their home as ~/... It is for reading and copying: Semper
// itself starts a command with its arguments, never through a shell.
func Line(argv []string, userHome string, windows bool) string {
	words := make([]string, len(argv))
	for i, w := range argv {
		words[i] = word(w, strings.TrimRight(userHome, "/"), windows)
	}
	return strings.Join(words, " ")
}

func word(w, home string, windows bool) string {
	if windows {
		if plainWord.MatchString(strings.ReplaceAll(w, `\`, "/")) {
			return w
		}
		return `"` + w + `"` // a path there holds no quote
	}
	if rest, ok := strings.CutPrefix(w, home+"/"); ok && home != "" && plainPath.MatchString(rest) {
		return "~/" + rest
	}
	if plainWord.MatchString(w) {
		return w
	}
	return "'" + strings.ReplaceAll(w, "'", `'\''`) + "'"
}
