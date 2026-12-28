package cli

import (
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/dalton-hq/semper/internal/localbot"
)

// promptLines are the commands in the message for a coding agent, each as
// its arguments after "semper bot".
func promptLines(t *testing.T) (out [][]string) {
	t.Helper()
	for _, l := range strings.Split(localbot.Prompt("semper", ""), "\n") {
		rest, ok := strings.CutPrefix(strings.TrimSpace(l), "semper bot ")
		if !ok {
			continue
		}
		var args []string
		for i, part := range strings.Split(rest, `"`) {
			if i%2 == 1 {
				args = append(args, part) // what stood in quotes
			} else {
				args = append(args, strings.Fields(part)...)
			}
		}
		out = append(out, args)
	}
	return out
}

// Every command the message names runs as it is written, and does what the
// message says of it: a coding agent has nothing else to go by.
func TestThePromptsCommandsRunAsWritten(t *testing.T) {
	if _, err := os.Stat("/bin/sh"); err != nil {
		t.Skip("needs a shell")
	}
	home := shortHome(t)
	serveMock(t, home)
	ran := map[string]int{}
	askID := ""
	for _, line := range promptLines(t) {
		var args []string
		for i, a := range line {
			switch {
			case a == "NAME":
				a = "shop"
			case a == "ASK_ID":
				a = askID
			case a == "COMMAND" && line[0] == "run":
				args = append(args, "/bin/sh", "-c", "echo fine; exit 5")
				continue
			case i > 0 && line[i-1] == "--wait", i > 0 && line[i-1] == "--within" && askID == "" && line[len(line)-1] != "--no-wait":
				a = "300ms" // the same command, with less patience
			}
			args = append(args, a)
		}
		ran[line[0]]++
		if line[0] == "listen" || line[0] == "mcp" { // both go on until they are stopped: their flags are checked here, the rest in bot_test.go
			cmd, rest, err := newBotCmd().Find(args)
			if err != nil || cmd.ParseFlags(rest) != nil {
				t.Errorf("semper bot %s: %v", strings.Join(line, " "), err)
			}
			continue
		}
		if line[0] == "--help" {
			continue
		}
		out, errs, err := runBot(t, home, "", nil, args...)
		var exit Exit
		switch {
		case line[0] == "run":
			if !errors.As(err, &exit) || exit != 5 || out != "fine\n" {
				t.Errorf("run changes the output or the exit code: %q %v", out, err)
			}
		case line[0] == "ask" && line[len(line)-1] == "--no-wait":
			askID = strings.TrimSpace(out)
			if err != nil || !strings.HasPrefix(askID, "ask_") {
				t.Errorf("--no-wait does not print the id: %q %v", out, err)
			}
		case line[0] == "ask":
			if !errors.As(err, &exit) || exit != ExitNoAnswer || out != "" {
				t.Errorf("no answer is not exit code 3 and no words: %q %v", out, err)
			}
		case line[0] == "answers":
			if err != nil || strings.TrimSpace(out) != "[]" {
				t.Errorf("no answers is not []: %q %v", out, err)
			}
		case err != nil:
			t.Errorf("semper bot %s: %v %s", strings.Join(line, " "), err, errs)
		}
	}
	for _, c := range []string{"run", "ask", "answers", "take-back", "report", "listen", "mcp"} {
		if ran[c] == 0 {
			t.Errorf("the message does not say how to use semper bot %s", c)
		}
	}
	if ran["ask"] != 2 {
		t.Errorf("it shows %d ways to ask, want the one that waits and the one that goes on", ran["ask"])
	}
}

// While Semper is closed, what the message says of each command holds.
func TestThePromptIsRightAboutAClosedSemper(t *testing.T) {
	home := shortHome(t)
	if _, errs, err := runBot(t, home, "", nil, "report", "shop", "Did it"); err != nil {
		t.Errorf("a report does not wait for Semper: %v %s", err, errs)
	}
	for _, args := range [][]string{{"ask", "shop", "Go on?"}, {"answers", "shop", "--json"}, {"take-back", "shop", "ask_1"}} {
		_, _, err := runBot(t, home, "", nil, args...)
		var exit Exit
		if err == nil || errors.As(err, &exit) || !strings.Contains(err.Error(), "Semper is not running") {
			t.Errorf("%s with Semper closed: %v", args[0], err)
		}
	}
}

func TestThePromptFitsItsReader(t *testing.T) {
	p := localbot.Prompt("/Users/ana/.semper/bin/semper", "")
	has(t, "the message", p, "/Users/ana/.semper/bin/semper bot run NAME -- COMMAND", "While Semper is closed, run, listen and report still work", "No answer is never a yes", "how to undo it")
	if strings.Contains(p, "SEMPER_HOME") || strings.Contains(p, "{{") || strings.Contains(p, "\u2014") || strings.Contains(p, "\n\n\n") {
		t.Errorf("the message in the usual home:\n%s", p)
	}
	if n := len(strings.Fields(p)); n > 620 {
		t.Errorf("%d words: somebody has to pay for each one", n)
	}
	lab := localbot.Prompt("/tmp/my lab/bin/semper", "/tmp/my lab")
	has(t, "the message in another home", lab, `"/tmp/my lab/bin/semper" bot report NAME`, "SEMPER_HOME=/tmp/my lab in its environment")

	home := usedHome(t)
	out, err := runConnect(t, home, "", "--prompt")
	if err != nil || !strings.HasPrefix(out, "Connect the bot in this project to Semper") {
		t.Errorf("semper connect --prompt = %v\n%s", err, out)
	}
}
