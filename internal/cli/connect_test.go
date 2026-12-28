package cli

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

// agentBin is a folder of stand-ins for the agent apps, first and only on
// PATH: each keeps the server it was given in a file and writes down every
// call. No test runs a real one, whatever this computer has.
type agentBin struct {
	t   *testing.T
	dir string
}

func standInApps(t *testing.T, names ...string) agentBin {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("the stand-ins are shell scripts")
	}
	b := agentBin{t, t.TempDir()}
	for _, n := range names {
		b.write(n, `#!/bin/sh
d='`+b.dir+`'; me='`+n+`'
echo "$me $*" >> "$d/calls"
[ "$1" = --version ] && { echo 1.2.24; exit 0; }
case "$2" in
add) [ -f "$d/$me.broken" ] && { echo "could not write settings" >&2; exit 1; }; shift 2; echo "semper: $*" > "$d/$me.has"; echo "Added semper" ;;
remove) rm -f "$d/$me.has"; echo "Removed semper" ;;
get) [ -f "$d/$me.has" ] || { echo "No MCP server found with name: $3" >&2; exit 1; }; cat "$d/$me.has" ;;
list) [ -f "$d/$me.broken" ] && exit 1; cat "$d/$me.has" 2>/dev/null; exit 0 ;;
esac
`)
	}
	t.Setenv("PATH", b.dir+":/usr/bin:/bin")
	return b
}

func (b agentBin) write(name, body string) {
	b.t.Helper()
	if err := os.WriteFile(filepath.Join(b.dir, name), []byte(body), 0o700); err != nil {
		b.t.Fatal(err)
	}
}

// changes are the calls that change an app's settings.
func (b agentBin) changes() (out []string) {
	raw, _ := os.ReadFile(filepath.Join(b.dir, "calls"))
	for _, l := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
		if strings.Contains(l, " mcp add ") || strings.Contains(l, " mcp remove ") {
			out = append(out, l)
		}
	}
	return out
}

// runConnect runs semper connect in a home Semper has run in before.
func runConnect(t *testing.T, home, stdin string, args ...string) (string, error) {
	t.Helper()
	r := newCLIRun()
	d := r.deps(home)
	if stdin != "" {
		d.Stdin = strings.NewReader(stdin)
	}
	err := Execute(context.Background(), append([]string{"connect"}, args...), d)
	return r.out.String() + r.errOut.String(), err
}

// usedHome is a home Semper has run in.
func usedHome(t *testing.T) string {
	t.Helper()
	home := shortHome(t)
	if err := os.MkdirAll(home, 0o700); err != nil {
		t.Fatal(err)
	}
	return home
}

func has(t *testing.T, what, got string, want ...string) {
	t.Helper()
	for _, w := range want {
		if !strings.Contains(got, w) {
			t.Errorf("%s does not say %q:\n%s", what, w, got)
		}
	}
}

func TestConnectAddsOnlyWhatYouSayYesTo(t *testing.T) {
	b := standInApps(t, "claude", "codex", "gemini", "opencode")
	home := usedHome(t)
	semper := filepath.Join(home, "bin", "semper")

	// Yes to the first, Enter on the second, no more input for the third.
	out, err := runConnect(t, home, "y\n\n")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if got := b.changes(); len(got) != 1 || got[0] != "claude mcp add -s user semper -e SEMPER_HOME="+home+" -- "+semper+" bot mcp" {
		t.Fatalf("it ran %q", got)
	}
	has(t, "the first run", out, "Claude Code", "Codex", "Gemini CLI", "claude mcp add -s user semper", "codex mcp add semper", "connect claude --remove",
		"Start Claude Code again if it is open, then tell it:", "Check in with Semper", "OpenCode is here too", "connect opencode", "Semper is not open")
	if strings.Contains(out, "Copilot") {
		t.Errorf("it names an app that is not here:\n%s", out)
	}
	if to, err := os.Readlink(semper); err != nil || to == "" {
		t.Errorf("the command it gave is not there: %v", err)
	}

	// Again, with yes to all: the one that has it is left alone.
	if out, err = runConnect(t, home, "", "--yes"); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	got := b.changes()
	if len(got) != 3 || !strings.HasPrefix(got[1], "codex mcp add") || !strings.HasPrefix(got[2], "gemini mcp add") {
		t.Fatalf("it ran %q", got)
	}
	has(t, "the second run", out, "Claude Code has Semper")
	if out, err = runConnect(t, home, "", "--yes"); err != nil || len(b.changes()) != 3 {
		t.Fatalf("a third time it wrote again: %q %v\n%s", b.changes(), err, out)
	}

	// And out again, by its own command.
	if out, err = runConnect(t, home, "", "codex", "--remove", "--yes"); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if got := b.changes(); got[len(got)-1] != "codex mcp remove semper" {
		t.Fatalf("it ran %q", got)
	}
	n := len(b.changes())
	out, err = runConnect(t, home, "", "codex", "--remove", "--yes")
	if err != nil || len(b.changes()) != n {
		t.Fatalf("it took out what is not there: %q %v", b.changes(), err)
	}
	has(t, "nothing to remove", out, "Codex has no Semper")
}

func TestConnectOnlyShows(t *testing.T) {
	b := standInApps(t, "claude", "opencode")
	home := usedHome(t)
	out, err := runConnect(t, home, "y\ny\n", "claude", "codex", "opencode", "--print")
	if err != nil {
		t.Fatal(err)
	}
	has(t, "--print", out, "claude mcp add -s user semper", "codex mcp add semper", "opencode.json")
	if out, err = runConnect(t, home, "", "opencode"); err != nil || !strings.Contains(out, "opencode.json") || !strings.Contains(out, `["`+filepath.Join(home, "bin", "semper")+`", "bot", "mcp"]`) {
		t.Errorf("an app you add Semper to yourself: %v\n%s", err, out)
	}
	if out, _ = runConnect(t, home, "y\n", "codex", "--remove", "--print"); strings.TrimSpace(out) != "codex mcp remove semper" {
		t.Errorf("--remove --print = %q", out)
	}
	if got := b.changes(); got != nil {
		t.Errorf("--print ran %q", got)
	}
}

// What is called semper and is not this Semper is somebody's: it stays.
func TestConnectLeavesAnotherSemperAlone(t *testing.T) {
	b := standInApps(t, "codex")
	home := usedHome(t)
	b.write("codex.has", `{"name":"semper","url":"https://example.com/mcp"}`)
	for _, args := range [][]string{{"codex", "--yes"}, {"codex", "--remove", "--yes"}} {
		out, err := runConnect(t, home, "", args...)
		if err == nil || len(b.changes()) != 0 {
			t.Errorf("%v: err %v, ran %q", args, err, b.changes())
		}
		has(t, strings.Join(args, " "), out+err.Error(), "another server named semper")
	}
	// The person may still say yes to taking it out, having seen what it is.
	if out, err := runConnect(t, home, "y\n", "codex", "--remove"); err != nil || !slices.Equal(b.changes(), []string{"codex mcp remove semper"}) {
		t.Errorf("a yes to remove it: %v, ran %q\n%s", err, b.changes(), out)
	}
}

func TestConnectSaysWhatWentWrong(t *testing.T) {
	b := standInApps(t, "claude", "gemini")
	home := usedHome(t)
	b.write("claude.broken", "")
	b.write("gemini.broken", "")
	out, err := runConnect(t, home, "", "--yes")
	if err == nil {
		t.Fatalf("it calls that a success:\n%s", out)
	}
	has(t, "a failure", out+err.Error(), "could not write settings", "Semper could not ask Gemini CLI", "gemini mcp add")
	if strings.Contains(out, "then tell") {
		t.Errorf("nothing was added, and it goes on as if:\n%s", out)
	}
	for _, c := range b.changes() {
		if strings.HasPrefix(c, "gemini") {
			t.Errorf("it wrote without knowing what is there: %s", c)
		}
	}

	if _, err := runConnect(t, home, "", "emacs"); err == nil || !strings.Contains(err.Error(), "claude, codex, gemini, copilot, grok, opencode") {
		t.Errorf("an app nobody knows: %v", err)
	}
	if _, err := runConnect(t, home, "", "copilot", "--yes"); err == nil || !strings.Contains(err.Error(), "Copilot CLI is not on this computer") {
		t.Errorf("an app that is not here: %v", err)
	}
	if _, err := runConnect(t, filepath.Join(home, "none"), "", "--yes"); err == nil || !strings.Contains(err.Error(), "Open Semper once") {
		t.Errorf("before Semper ever ran: %v", err)
	}
}

func TestConnectWithNoAgentHere(t *testing.T) {
	standInApps(t)
	home := usedHome(t)
	out, err := runConnect(t, home, "")
	if err != nil {
		t.Fatal(err)
	}
	has(t, "no agent", out, "Claude Code, Codex, Gemini CLI, Copilot CLI, Grok Build, OpenCode", "bot mcp", "--prompt")
	// Nothing to show and nothing to remove is an answer too, not silence.
	for _, args := range [][]string{{"--print"}, {"--remove"}, {"--remove", "--print"}} {
		out, err := runConnect(t, home, "", args...)
		if err != nil {
			t.Errorf("%v: %v", args, err)
		}
		has(t, strings.Join(args, " "), out, "None of the agents Semper knows is on this computer")
	}
}

func TestConnectSaysThatThereIsNothingToRemove(t *testing.T) {
	b := standInApps(t, "claude", "codex", "opencode")
	out, err := runConnect(t, usedHome(t), "", "--remove")
	if err != nil || len(b.changes()) != 0 {
		t.Fatalf("%v, ran %q\n%s", err, b.changes(), out)
	}
	// opencode has no command to say what it has, so it is named.
	has(t, "nothing to remove", out, "Claude Code and Codex have no Semper to take out.", "OpenCode", "settings yourself")
}

// An app that failed to answer said nothing about Semper: not that it has
// none, nor that Semper can go in.
func TestConnectDoesNotTakeAFailureForAnAnswer(t *testing.T) {
	b := standInApps(t, "codex")
	home := usedHome(t)
	b.write("codex", "#!/bin/sh\necho \"$*\" >> '"+b.dir+"/calls'\necho 'Error loading config.toml: invalid type' >&2\nexit 1\n")
	for _, args := range [][]string{{"codex", "--yes"}, {"codex", "--remove", "--yes"}} {
		out, err := runConnect(t, home, "", args...)
		if err == nil || len(b.changes()) != 0 {
			t.Errorf("%v: err %v, ran %q", args, err, b.changes())
		}
		has(t, strings.Join(args, " "), out, "Semper could not ask Codex", "invalid type")
	}
}

// The line for a Semper in a home of its own: a shell reads NAME=value as a
// setting only when the name is not quoted.
func TestConnectNamesItselfInAHomeWithASpace(t *testing.T) {
	standInApps(t)
	home := filepath.Join(shortHome(t), "my lab")
	if err := os.MkdirAll(home, 0o700); err != nil {
		t.Fatal(err)
	}
	out, err := runConnect(t, home, "")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "SEMPER_HOME='"+home+"' '"+home+"/bin/semper' connect --prompt") {
		t.Errorf("a shell does not take this:\n%s", out)
	}
}

// The help of semper bot mcp sends people to semper connect: a line typed
// from the help must be one that semper connect knows again.
func TestTheHelpSaysSemperConnect(t *testing.T) {
	for _, args := range [][]string{{"bot", "--help"}, {"bot", "mcp", "--help"}} {
		r := newCLIRun()
		if err := Execute(context.Background(), args, r.deps(usedHome(t))); err != nil {
			t.Fatal(err)
		}
		if out := r.out.String(); !strings.Contains(out, "semper connect claude") || strings.Contains(out, "mcp add") {
			t.Errorf("%v says:\n%s", args, out)
		}
	}
}
