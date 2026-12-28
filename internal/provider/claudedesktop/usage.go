package claudedesktop

import (
	"strconv"
	"time"

	"github.com/dalton-hq/semper/internal/usage"
)

// What Semper does with Claude Desktop's local tasks, for Settings, Usage
// (DECISIONS 183): files on this computer, read only, and nothing else.

// Usage is what Semper does with Claude Desktop's local tasks, for the page.
func Usage(goos string, c usage.Cadence) usage.Tool {
	t := usage.Tool{
		ID:       string(ID),
		Name:     "Claude Desktop local tasks",
		Section:  usage.Platform,
		Provider: string(ID),
		Connects: "From Claude's folder on this computer, read only, once you turn it on. No network, no sign-in, and Semper never writes there.",
		SignIn:   "None: Semper reads files you can already read.",
		Reads: []usage.Call{
			{Key: "~/.claude/scheduled-tasks/*/SKILL.md", What: "Each local scheduled task: its name, schedule and prompt. At most " + size(maxSkill) + " of each.",
				When: usage.Every(c.Roster) + ".", Uncounted: true},
			{Key: "~/.claude/projects/*/*.jsonl", What: "The sessions those tasks' runs made: the newest " + itoa(maxFiles) + " files changed in the last " + strconv.Itoa(int(window/(24*time.Hour))) + " days, matched by their start. " +
				"Semper keeps message text, tool names and whether a step failed; it drops thinking and tool input and output.",
				When: "When a file changed: " + usage.Every(c.Hot) + " while the agent is on your screen, at least " + usage.Every(c.Cold) + ".", Uncounted: true},
		},
		Note: "CLAUDE_CONFIG_DIR, when set, is read in place of ~/.claude.",
		Never: []usage.Never{
			{Key: "Network", Why: "Nothing about these tasks leaves this computer."},
			{Key: "Sends, answers, Run now", Why: "Claude Desktop runs them; Semper only reads."},
		},
		Files: []usage.File{{Path: "~/.claude", What: "Claude's folder: scheduled tasks and the sessions their runs made."}},
	}
	for _, b := range DefaultAppBundles(goos, "~") {
		t.Files = append(t.Files, usage.File{Path: b, What: "The installed Claude app's version, from its Info.plist, " + usage.Every(c.Version) + "."})
	}
	return t
}

func size(n int) string {
	if n >= 1<<20 {
		return itoa(n>>20) + " MiB"
	}
	return itoa(n>>10) + " KiB"
}

func itoa(n int) string {
	s := strconv.Itoa(n)
	if len(s) > 3 {
		return s[:len(s)-3] + "," + s[len(s)-3:]
	}
	return s
}
