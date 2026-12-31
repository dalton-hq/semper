package cli

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/dalton-hq/semper/internal/agentapps"
	"github.com/dalton-hq/semper/internal/config"
	"github.com/dalton-hq/semper/internal/localbot"
)

// semper connect gives Semper's tools to the agent apps on this computer
// (DECISIONS 386): it finds them, shows the command each one's maker documents,
// asks, and runs it. Nothing changes without a yes, and nothing that is there
// is written again or replaced.

// appTime is the longest an agent app may take to answer.
const appTime = 60 * time.Second

func newConnectCmd() *cobra.Command {
	var yes, remove, show, prompt bool
	var ids []string
	for _, a := range agentapps.Apps() {
		ids = append(ids, a.ID)
	}
	cmd := &cobra.Command{
		Use:   "connect [" + strings.Join(ids, "|") + "]...",
		Short: "Give Semper's tools to the agents on this computer: Claude Code, Codex and others",
		Long: `Finds the agent apps on this computer, shows the command that gives each of them Semper's tools, asks, and runs it. The agent can then check in, report, ask you, and ask for your approval in Semper. No key, no sign-in.

  semper connect                    looks what is here, and asks for each one
  semper connect claude --yes       without the question
  semper connect claude --remove    takes Semper out again
  semper connect --print            only shows the commands
  semper connect --prompt           a message for a coding agent, to connect a bot of your own

It uses each app's own command, for all your projects. It never writes an app's settings itself: where an app has no command for it, it says what to write.`,
		ValidArgs: ids,
		RunE: func(cmd *cobra.Command, args []string) error {
			d := depsFrom(cmd.Context())
			c := &appConnect{out: cmd.OutOrStdout(), in: bufio.NewReader(cmd.InOrStdin()), yes: yes, windows: d.GOOS == "windows", d: d}
			if err := c.start(); err != nil {
				return err
			}
			if prompt {
				fmt.Fprint(c.out, localbot.Prompt(c.semper.Command, c.semper.Home))
				return nil
			}
			apps, named, err := c.pick(args)
			switch {
			case err != nil:
				return err
			case show:
				return c.show(apps, named, remove)
			case remove:
				return c.remove(cmd.Context(), apps, named)
			}
			return c.add(cmd.Context(), apps, named)
		},
	}
	f := cmd.Flags()
	f.BoolVarP(&yes, "yes", "y", false, "go ahead without asking")
	f.BoolVar(&remove, "remove", false, "take Semper's tools out again")
	f.BoolVar(&show, "print", false, "only show the commands, and run nothing")
	f.BoolVar(&prompt, "prompt", false, "print a message for a coding agent, to connect a bot of your own")
	cmd.MarkFlagsMutuallyExclusive("prompt", "remove")
	cmd.MarkFlagsMutuallyExclusive("prompt", "print")
	return cmd
}

type appConnect struct {
	out     io.Writer
	in      *bufio.Reader
	yes     bool
	windows bool
	d       Deps
	home    string
	semper  agentapps.Semper
}

// start finds the semper command that goes into the apps: the link that stays
// the same after an update, as the app shows it (DECISIONS 353).
func (c *appConnect) start() error {
	c.home = config.ResolveHome(c.d.Getenv, c.d.UserHome)
	if _, err := os.Stat(c.home); err != nil {
		return plain("Semper has not run on this computer yet. Open Semper once, then run this again.")
	}
	link := filepath.Join(c.home, "bin", "semper")
	executable := os.Executable
	if _, err := os.Stat(link); err == nil {
		executable = func() (string, error) { return link, nil } // as it is: this may not be the Semper that runs
	}
	o := ownBots(c.home, c.d.UserHome, executable, c.d.logger())
	if o.Command == "" {
		return plain("Semper could not tell where its own command is.")
	}
	c.semper = agentapps.Semper{Command: o.Command, Home: o.Home, UserHome: c.d.UserHome}
	return nil
}

func (c *appConnect) line(argv []string) string {
	return agentapps.Line(argv, c.d.UserHome, c.windows)
}

// self is semper connect as the person types it for this Semper.
func (c *appConnect) self(args ...string) string {
	l := c.line(append([]string{c.semper.Command, "connect"}, args...))
	if c.semper.Home != "" && !c.windows {
		l = "SEMPER_HOME=" + c.line([]string{c.semper.Home}) + " " + l // with the name in quotes a shell looks for a command
	}
	return l
}

// pick is the apps to go through: the ones named, or all of them.
func (c *appConnect) pick(args []string) (apps []agentapps.App, named bool, err error) {
	if len(args) == 0 {
		return agentapps.Apps(), false, nil
	}
	for _, id := range args {
		a, ok := agentapps.ByID(strings.ToLower(id))
		if !ok {
			var ids []string
			for _, a := range agentapps.Apps() {
				ids = append(ids, a.ID)
			}
			return nil, true, plain(fmt.Sprintf("Semper does not know %q. It knows %s. Any other agent takes an MCP server over stdio with this command: %s",
				id, strings.Join(ids, ", "), c.line([]string{c.semper.Command, "bot", "mcp"})))
		}
		if !slices.ContainsFunc(apps, func(b agentapps.App) bool { return b.ID == a.ID }) {
			apps = append(apps, a)
		}
	}
	return apps, true, nil
}

// find is where an app's command is, "" when it is not here: on PATH, or
// where Claude Code's own installer puts it for a shell that has only an alias.
func (c *appConnect) find(a agentapps.App) string {
	if p, err := exec.LookPath(a.Bin); err == nil {
		return p
	}
	if c.windows {
		return ""
	}
	for _, dir := range []string{".local/bin", ".claude/local"} {
		p := filepath.Join(c.d.UserHome, dir, a.Bin)
		if i, err := os.Stat(p); err == nil && !i.IsDir() && i.Mode()&0o111 != 0 {
			return p
		}
	}
	return ""
}

// run starts an app's own command with its arguments, never through a shell,
// and hands back all that it said.
func (c *appConnect) run(ctx context.Context, path string, argv []string) (said string, err error) {
	ctx, cancel := context.WithTimeout(ctx, appTime)
	defer cancel()
	cmd := exec.CommandContext(ctx, path, argv[1:]...)
	cmd.WaitDelay = time.Second
	b, err := cmd.CombinedOutput()
	if ctx.Err() == context.DeadlineExceeded {
		err = errors.New("it did not answer in a minute")
	}
	return string(b), err
}

// state is what an app has under Semper's name, and the app's own words.
func (c *appConnect) state(ctx context.Context, path string, a agentapps.App) (agentapps.State, string) {
	said, err := c.run(ctx, path, a.Look())
	if err != nil && strings.TrimSpace(said) == "" {
		said = err.Error()
	}
	return a.Read(c.semper, said, err != nil), said
}

// noAgent says that there is none here.
func (c *appConnect) noAgent() {
	var names []string
	for _, a := range agentapps.Apps() {
		names = append(names, a.Name)
	}
	fmt.Fprintf(c.out, "None of the agents Semper knows is on this computer: %s.\n", strings.Join(names, ", "))
}

// ask reads one yes or no. Enter, or no more input, is a no.
func (c *appConnect) ask() bool {
	if c.yes {
		return true
	}
	fmt.Fprint(c.out, "y or n: ")
	l, err := c.in.ReadString('\n')
	if err != nil && l == "" {
		fmt.Fprintln(c.out)
	}
	l = strings.ToLower(strings.TrimSpace(l))
	return l == "y" || l == "yes"
}

func (c *appConnect) show(apps []agentapps.App, named, remove bool) error {
	here := 0
	for _, a := range apps {
		if !named && c.find(a) == "" {
			continue
		}
		here++
		argv := a.Add(c.semper)
		if remove {
			argv = a.Remove()
		}
		switch {
		case argv != nil:
			fmt.Fprintln(c.out, c.line(argv))
		case remove:
			fmt.Fprintf(c.out, "%s: take \"%s\" out of its settings yourself. %s\n", a.Name, agentapps.Server, a.Docs)
		default:
			fmt.Fprintf(c.out, "%s: %s\n", a.Name, a.ByHand(c.semper, c.version(context.Background(), a)))
		}
	}
	if here == 0 {
		c.noAgent()
	}
	return nil
}

// version is what an app says its version is, "" when it is not here.
func (c *appConnect) version(ctx context.Context, a agentapps.App) string {
	path := c.find(a)
	if path == "" {
		return ""
	}
	said, err := c.run(ctx, path, []string{a.Bin, "--version"})
	if err != nil {
		return ""
	}
	return strings.TrimSpace(said)
}

// what runs, said before the question.
func (c *appConnect) what(argv []string) { fmt.Fprintf(c.out, "  %s\n", c.line(argv)) }

func indent(s string) string {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	for i, l := range lines {
		if l != "" {
			lines[i] = "  " + l
		}
	}
	return strings.Join(lines, "\n")
}

func (c *appConnect) add(ctx context.Context, apps []agentapps.App, named bool) error {
	var here, added, failed []string
	var last error
	for _, a := range apps {
		path := c.find(a)
		if path == "" {
			if named {
				last = plain(a.Name + " is not on this computer: Semper looked for a command named " + a.Bin + ".")
				failed = append(failed, a.Name)
			}
			continue
		}
		here = append(here, a.Name)
		argv := a.Add(c.semper)
		if argv == nil {
			if !named {
				fmt.Fprintf(c.out, "%s is here too. You add Semper to it yourself: %s says what to write.\n\n", a.Name, c.self(a.ID))
				continue
			}
			fmt.Fprintf(c.out, "%s has no command to take a server out again, so Semper does not put itself in. To add it yourself:\n\n%s\n\nMore: %s\n\n",
				a.Name, indent(a.ByHand(c.semper, c.version(ctx, a))), a.Docs)
			continue
		}
		state, said := c.state(ctx, path, a)
		switch state {
		case agentapps.Has:
			fmt.Fprintf(c.out, "%s has Semper's tools.\n\n", a.Name)
			continue
		case agentapps.Another:
			last = plain(a.Name + " has another server named semper, so Semper left it as it is. To replace it, look at it first (" + c.line(a.Look()) + "), then: " + c.self(a.ID, "--remove"))
			fmt.Fprintf(c.out, "%s\n\n", last)
			failed = append(failed, a.Name)
			continue
		case agentapps.Unknown:
			last = plain("Semper could not ask " + a.Name + " what it has, so it changed nothing. To add Semper yourself: " + c.line(argv))
			fmt.Fprintf(c.out, "%s\n%s said:\n%s\n\n", last, a.Name, indent(said))
			failed = append(failed, a.Name)
			continue
		}
		fmt.Fprintf(c.out, "Give %s Semper's tools, in all your projects? This runs:\n", a.Name)
		c.what(argv)
		if a.Shared != "" {
			fmt.Fprintf(c.out, "  %s\n", a.Shared)
		}
		if !c.ask() {
			fmt.Fprintf(c.out, "Left as it is.\n\n")
			continue
		}
		said, err := c.run(ctx, path, argv)
		if err == nil {
			if now, _ := c.state(ctx, path, a); now != agentapps.Has {
				err = errors.New("it said that went well, and does not list Semper")
			}
		}
		if err != nil {
			fmt.Fprintf(c.out, "%s did not take it (%v). It said:\n%s\n\n", a.Name, err, indent(said))
			last, failed = err, append(failed, a.Name)
			continue
		}
		added = append(added, a.Name)
		fmt.Fprintf(c.out, "Done. To undo it: %s\n\n", c.self(a.ID, "--remove"))
	}
	if len(here) == 0 && len(failed) == 0 {
		c.noAgent()
		fmt.Fprintf(c.out, "\nAny other agent takes an MCP server over stdio with this command:\n  %s\n\nFor a script or a bot of your own, give your coding agent the message from:\n  %s\n",
			c.line([]string{c.semper.Command, "bot", "mcp"}), c.self("--prompt"))
		return nil
	}
	if len(added) > 0 {
		it := "it"
		if len(added) > 1 {
			it = "one of them"
		}
		fmt.Fprintf(c.out, "Start %s again if it is open, then tell %s:\n  %s\n", inWords(added), it, localbot.FirstWords)
	}
	if !c.d.SocketAnswers(filepath.Join(c.home, "semper.sock")) && len(here) > 0 {
		fmt.Fprintln(c.out, "Semper is not open now. Open it, so that your agents reach it.")
	}
	switch {
	case len(failed) == 0:
		return nil
	case len(failed) == 1:
		if p, ok := last.(plain); ok {
			return p
		}
		return plain(failed[0] + " does not have Semper's tools: see above.")
	}
	return plain(inWords(failed) + " do not have Semper's tools: see above.")
}

func (c *appConnect) remove(ctx context.Context, apps []agentapps.App, named bool) error {
	var failed error
	var without []string // the ones here that have no Semper
	here := 0
	for _, a := range apps {
		path := c.find(a)
		if path == "" {
			if named {
				failed = plain(a.Name + " is not on this computer: Semper looked for a command named " + a.Bin + ".")
			}
			continue
		}
		here++
		argv := a.Remove()
		if argv == nil {
			fmt.Fprintf(c.out, "%s has no command for this. If you added Semper, take \"%s\" out of its settings yourself: %s\n", a.Name, agentapps.Server, a.Docs)
			continue
		}
		yes := c.yes
		state, said := c.state(ctx, path, a)
		switch state {
		case agentapps.Lacks:
			without = append(without, a.Name)
			continue
		case agentapps.Unknown:
			failed = plain("Semper could not ask " + a.Name + " what it has, so it changed nothing. To take Semper out yourself: " + c.line(argv))
			fmt.Fprintf(c.out, "%s\n%s said:\n%s\n", failed, a.Name, indent(said))
			continue
		case agentapps.Another:
			fmt.Fprintf(c.out, "%s has another server named semper: it does not start this Semper. Look at it first: %s\n", a.Name, c.line(a.Look()))
			if yes || !named {
				failed = plain(a.Name + " has another server named semper, so Semper left it as it is.")
				continue
			}
		}
		fmt.Fprintf(c.out, "Take Semper out of %s? This runs:\n", a.Name)
		c.what(argv)
		if !c.ask() {
			fmt.Fprintln(c.out, "Left as it is.")
			continue
		}
		if said, err := c.run(ctx, path, argv); err != nil {
			fmt.Fprintf(c.out, "%s did not do it (%v). It said:\n%s\n", a.Name, err, indent(said))
			failed = plain(a.Name + " still has Semper's tools: see above.")
			continue
		}
		fmt.Fprintf(c.out, "Done: Semper is out of %s.\n", a.Name)
	}
	switch {
	case here == 0 && !named:
		c.noAgent()
	case len(without) == 1:
		fmt.Fprintf(c.out, "%s has no Semper to take out.\n", without[0])
	case len(without) > 1:
		fmt.Fprintf(c.out, "%s have no Semper to take out.\n", inWords(without))
	}
	return failed
}

// inWords is "a, b and c".
func inWords(names []string) string {
	last := len(names) - 1
	if last < 1 {
		return strings.Join(names, "")
	}
	return strings.Join(names[:last], ", ") + " and " + names[last]
}
