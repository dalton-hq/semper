package localbot

import (
	_ "embed"
	"regexp"
	"strings"
	"text/template"
)

// FirstWords is what a person says to an agent that just got Semper's tools.
const FirstWords = "Check in with Semper, report what you are working on, and ask me one question there."

//go:embed prompt.md
var promptText string

var promptTemplate = template.Must(template.New("prompt").Parse(promptText))

// Prompt is what a person gives a coding agent, such as Claude Code or Codex,
// in the project of a bot of theirs, so that it connects the bot to Semper
// (DECISIONS 387). `semper connect --prompt` prints it and the app copies it.
// command is the full path of the semper command; home what SEMPER_HOME has
// to be, empty for the usual one.
func Prompt(command, home string) string {
	var b strings.Builder
	// The template and its fields are fixed, and a strings.Builder takes every write.
	_ = promptTemplate.Execute(&b, struct{ Bot, Home string }{oneWord(command) + " bot", home})
	return b.String()
}

var safePath = regexp.MustCompile(`^[\w.:\\/-]+$`)

// oneWord keeps a path with a space together, for whoever reads the line.
func oneWord(p string) string {
	if safePath.MatchString(p) {
		return p
	}
	return `"` + p + `"`
}
