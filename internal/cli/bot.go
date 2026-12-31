package cli

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/spf13/cobra"

	"github.com/dalton-hq/semper/internal/config"
	"github.com/dalton-hq/semper/internal/kept"
	"github.com/dalton-hq/semper/internal/localbot"
	"github.com/dalton-hq/semper/internal/provider/grokofficial/normalize"
)

// semper bot connects the person's own bots on this computer (DECISIONS 353):
// a script, a cron job, their own code, or any agent. It reaches the running
// Semper over the control socket, so there is no key and nothing to set up.

// Exit is an error that only sets the command's exit code: what there was to
// say has been said.
type Exit int

// Ended is how a command that semper bot ran ended, when a signal ended it:
// semper then ends the same way, so whoever started it sees no difference.
type Ended struct{ Signal syscall.Signal }

func (e Ended) Error() string { return fmt.Sprintf("ended by a signal: %v", e.Signal) }

// ExitCode is what a shell says of it.
func (e Ended) ExitCode() int { return 128 + int(e.Signal) }

func (e Exit) Error() string { return fmt.Sprintf("exit code %d", int(e)) }

// ExitNoAnswer is `semper bot ask`'s exit code when nobody answered in time.
const ExitNoAnswer = 3

func newBotCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "bot",
		Short: "Connect your own bots: a script, a cron job, your code, any agent",
		Long: `Connects your own bots on this computer to Semper. No key, no sign-in.

  semper bot run backup -- ./backup.sh
      Runs a command and reports it: started, done or failed, and what it printed.
      Put it in front of any script or cron job. It may run while Semper is closed.

  semper bot listen helper -- claude -p
      Your words to helper in Semper go to the command, and what it prints is its answer.

  answer=$(semper bot ask deploy "Ship version 12?" --option Yes --option No)
      Asks you in Semper, on your phone too, and waits for your answer.

  semper bot report blog "Posted the weekly update" --link https://example.com/weekly
      Says what happened, from anywhere.

  semper bot mcp
      Semper's tools for any agent that speaks MCP. For Claude Code, this adds
      them: semper connect claude`,
	}
	cmd.AddCommand(newBotRunCmd(), newBotListenCmd(), newBotAskCmd(), newBotReportCmd(), newBotAnswersCmd(), newBotTakeBackCmd(), newBotMCPCmd())
	return cmd
}

func botHome(cmd *cobra.Command) string {
	d := depsFrom(cmd.Context())
	return config.ResolveHome(d.Getenv, d.UserHome)
}

func botClient(cmd *cobra.Command) *localbot.Client {
	return localbot.New(filepath.Join(botHome(cmd), "semper.sock"))
}

// keptDir is where a report waits while Semper is closed.
func keptDir(cmd *cobra.Command) string { return filepath.Join(botHome(cmd), kept.Dir) }

// botWords turns what went wrong into one plain sentence.
func botWords(err error) error {
	var no localbot.Refused
	var lost localbot.NotKept
	switch {
	case err == nil:
		return nil
	case errors.As(err, &lost):
		return plain(lost.Error() + " Open Semper, then try again.")
	case errors.Is(err, localbot.ErrClosed):
		return plain("Semper is not running. Open Semper, then try again.")
	case errors.Is(err, localbot.ErrSlow):
		return plain("Semper did not answer in time. Try once more.")
	case errors.As(err, &no):
		return plain(string(no))
	}
	return err
}

// afterDash splits "NAME -- COMMAND".
func afterDash(cmd *cobra.Command, args []string) (name string, command []string, err error) {
	at := cmd.ArgsLenAtDash()
	if at != 1 || len(args) < 2 {
		return "", nil, plain(fmt.Sprintf("Give the bot a name, and put the command after two dashes: semper bot %s blog -- ./blog.sh", cmd.Name()))
	}
	return args[0], args[1:], botName(args[0])
}

func botName(name string) error {
	if _, err := normalize.AgentKey(name); err != nil {
		return plain(fmt.Sprintf("%q cannot be a bot's name. Use lowercase letters, digits and -, up to 48 characters, like blog.", name))
	}
	return nil
}

// nameAnd reads "[NAME] TEXT": inside semper bot run and listen the name is known.
func nameAnd(cmd *cobra.Command, args []string, what string) (name, text string, err error) {
	name = depsFrom(cmd.Context()).Getenv(localbot.EnvBot)
	switch {
	case len(args) == 2:
		name, text = args[0], args[1]
	case len(args) == 1 && name != "":
		text = args[0]
	default:
		return "", "", plain(fmt.Sprintf(`Give the bot's name and %s, in quotes: semper bot %s blog "..."`, what, cmd.Name()))
	}
	if strings.TrimSpace(text) == "" {
		return "", "", plain("Say " + what + ".")
	}
	return name, text, botName(name)
}

func newBotRunCmd() *cobra.Command {
	var job, deadline string
	var noOutput bool
	cmd := &cobra.Command{
		Use:   "run NAME -- COMMAND [ARGS]",
		Short: "Run a command and report how it went",
		Long: `Runs a command and tells Semper that it started and how it ended, with the end of what it printed. Put it in front of any script or cron job:

  0 3 * * * semper bot run backup -- /home/me/backup.sh

The command's output and exit code are its own, what you tell this to do (Ctrl-C, kill) goes on to it, and it runs the same while Semper is closed: Semper then shows the run when it opens, with the time it really ran. Semper reads along what it prints, so a program that draws in a terminal may print plainer: with --no-output it has the terminal to itself, and nothing it prints goes to Semper. A line that looks like a password or a key is left out of Semper.

The command can say more itself with semper bot report, and ask you with semper bot ask: inside, neither needs the name.`,
		RunE: func(cmd *cobra.Command, args []string) error {
			name, command, err := afterDash(cmd, args)
			if err != nil {
				return err
			}
			signals, stop := localbot.Signals()
			defer stop()
			end, err := botClient(cmd).Script().Run(cmd.Context(), localbot.RunOptions{Bot: strings.ToLower(name), Job: job, Deadline: deadline, Command: command, NoOutput: noOutput,
				Keep: keptDir(cmd), Terminal: localbot.Terminal(cmd.ErrOrStderr()),
				Stdin: cmd.InOrStdin(), Stdout: cmd.OutOrStdout(), Stderr: cmd.ErrOrStderr(), Env: os.Environ(), Signals: signals})
			if err != nil {
				fmt.Fprintln(cmd.ErrOrStderr(), "semper:", err)
			}
			switch {
			case end.Signal != 0:
				return Ended{end.Signal}
			case end.Code != 0:
				return Exit(end.Code)
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&job, "job", "", "what this work is called, the same every time (default: the command's name)")
	cmd.Flags().StringVar(&deadline, "deadline", "", "the id of the deadline in Semper that a good run meets")
	cmd.Flags().BoolVar(&noOutput, "no-output", false, "keep what the command prints out of Semper")
	return cmd
}

func newBotListenCmd() *cobra.Command {
	var remember bool
	cmd := &cobra.Command{
		Use:   "listen NAME -- COMMAND [ARGS]",
		Short: "Answer your messages with a command",
		Long: `Makes a command a bot you can write to in Semper. Each message runs the command, with your words on its input, and what it prints is the bot's answer:

  semper bot listen helper --remember -- claude -p
  semper bot listen local --remember -- ollama run llama3.2
  semper bot listen home -- ./home.py

One message at a time. The bot listens until you stop this with Ctrl-C, and waits when Semper closes. What you write while it is not running waits in Semper. One of these runs for each bot.

With --remember the command also reads the chat so far, for a program that keeps nothing between two runs. Its environment has SEMPER_BOT and SEMPER_CHAT, the chat's id. The command runs as you, in this folder, with all that it is allowed to do: you decide what that is.`,
		RunE: func(cmd *cobra.Command, args []string) error {
			name, command, err := afterDash(cmd, args)
			if err != nil {
				return err
			}
			signals, stop := localbot.Stops()
			defer stop()
			err = botClient(cmd).Listen(cmd.Context(), localbot.ListenOptions{Bot: strings.ToLower(name), Command: command, Remember: remember, Env: os.Environ(), Stderr: cmd.ErrOrStderr(), Signals: signals})
			if cmd.Context().Err() != nil {
				return nil // Ctrl-C is how it ends
			}
			return botWords(err)
		},
	}
	cmd.Flags().BoolVar(&remember, "remember", false, "give the command the chat so far, too")
	return cmd
}

func newBotAskCmd() *cobra.Command {
	var options []string
	var within time.Duration
	var urgent, noWait bool
	cmd := &cobra.Command{
		Use:   `ask [NAME] "QUESTION"`,
		Short: "Ask yourself something from a script, and wait for the answer",
		Long: `Asks you in Semper and prints your answer:

  answer=$(semper bot ask deploy "Ship version 12?" --option Yes --option No --within 1h)
  [ "$answer" = Yes ] && ./ship.sh

It waits as long as it takes, or as long as --within says. Then the question ends in Semper too, and the exit code is 3. It is also 3 when you dismiss the question. Stop the script, and its question is taken back.`,
		RunE: func(cmd *cobra.Command, args []string) error {
			name, question, err := nameAnd(cmd, args, "the question")
			if err != nil {
				return err
			}
			o := localbot.AskOptions{Bot: strings.ToLower(name), Chat: botChat(cmd, name), Question: question, Options: options, Within: within, NoWait: noWait, Stderr: cmd.ErrOrStderr()}
			if urgent {
				o.Urgency = "high"
			}
			ctx, stop := localbot.WhileWanted(cmd.Context(), cmd.OutOrStdout())
			defer stop()
			signals, done := localbot.Stops()
			defer done()
			answer, err := botClient(cmd).Script().Ask(ctx, o)
			switch {
			case errors.Is(err, localbot.ErrNoAnswer):
				fmt.Fprintln(cmd.ErrOrStderr(), "semper: nobody answered in time.")
				return Exit(ExitNoAnswer)
			case errors.Is(err, localbot.ErrDismissed), errors.Is(err, localbot.ErrOver):
				fmt.Fprintf(cmd.ErrOrStderr(), "semper: no answer: %v.\n", err)
				return Exit(ExitNoAnswer)
			case err != nil && ctx.Err() != nil:
				return Ended{localbot.StoppedBy(signals).Signal}
			case err != nil:
				return botWords(err)
			}
			fmt.Fprintln(cmd.OutOrStdout(), answer)
			return nil
		},
	}
	cmd.Flags().StringArrayVar(&options, "option", nil, "an answer you can pick, up to 10; you can always write your own")
	cmd.Flags().DurationVar(&within, "within", 0, "how long to wait, like 30m or 2h (default: as long as it takes)")
	cmd.Flags().BoolVar(&urgent, "urgent", false, "mark it as urgent")
	cmd.Flags().BoolVar(&noWait, "no-wait", false, "print the question's id and go on; semper bot answers has the answer later")
	return cmd
}

func newBotTakeBackCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "take-back [NAME] QUESTION-ID",
		Short: "Take back a question that needs no answer any more",
		Long: `Ends a question you asked with --no-wait, once it is decided somewhere else:

  id=$(semper bot ask shop "Refund the three orders?" --no-wait)
  semper bot take-back shop "$id"

It leaves your Inbox. An answer you gave before that still comes with semper bot answers.`,
		RunE: func(cmd *cobra.Command, args []string) error {
			name, id, err := nameAnd(cmd, args, "the question's id")
			if err != nil {
				return err
			}
			if err := botClient(cmd).Close(cmd.Context(), strings.ToLower(name), id); err != nil {
				return botWords(err)
			}
			return nil
		},
	}
}

// botChat is the chat of the run this command was started in, when it is the
// same bot's.
func botChat(cmd *cobra.Command, name string) string {
	d := depsFrom(cmd.Context())
	if !strings.EqualFold(d.Getenv(localbot.EnvBot), name) {
		return ""
	}
	return d.Getenv(localbot.EnvChat)
}

// botRun is the run this command was started in, when it is the same bot's.
// Started by semper bot listen it is only a chat.
func botRun(cmd *cobra.Command, name string) (r kept.Report, ok bool) {
	d := depsFrom(cmd.Context())
	if !strings.EqualFold(d.Getenv(localbot.EnvBot), name) {
		return r, false
	}
	chat := d.Getenv(localbot.EnvChat)
	if err := json.Unmarshal([]byte(d.Getenv(localbot.EnvRun)), &r); err == nil && kept.ID(r.Run) && r.Chat == chat && strings.EqualFold(r.Bot, name) {
		return r, true
	}
	return kept.Report{Chat: chat}, chat != ""
}

func newBotReportCmd() *cobra.Command {
	var failed, blocked, working bool
	var links []string
	var details, job, deadline string
	cmd := &cobra.Command{
		Use:   `report [NAME] "WHAT HAPPENED"`,
		Short: "Say what happened",
		Long: `Tells Semper what a bot did, in one line, with links and more words if you like:

  semper bot report blog "Posted the weekly update" --link https://example.com/weekly
  ./summary.sh | semper bot report blog "The week in numbers" --details -

It counts as done, unless you say --failed, --blocked (it needs you) or --working (it goes on). While Semper is closed the report waits, and Semper shows it when it opens, with the time you said it.`,
		RunE: func(cmd *cobra.Command, args []string) error {
			name, summary, err := nameAnd(cmd, args, "what happened")
			if err != nil {
				return err
			}
			status, n := normalize.StatusDone, 0
			for _, s := range []struct {
				on   bool
				name string
			}{{failed, normalize.StatusFailed}, {blocked, normalize.StatusBlocked}, {working, normalize.StatusWorking}} {
				if s.on {
					status, n = s.name, n+1
				}
			}
			if n > 1 {
				return plain("Say one of --failed, --blocked and --working.")
			}
			if details == "-" {
				b, err := io.ReadAll(io.LimitReader(cmd.InOrStdin(), 1<<20))
				if err != nil {
					return fmt.Errorf("read the details: %w", err)
				}
				details = string(b)
			}
			name = strings.ToLower(name)
			r, ofRun := botRun(cmd, name) // the run this command was started in
			if job != "" {
				r, ofRun = kept.Report{}, false
			}
			now := time.Now().UnixMilli()
			if !ofRun {
				r = kept.Report{Job: cmp.Or(job, "Reports"), StartedMS: now}
			}
			r.V, r.ID, r.Bot, r.AtMS = kept.Version, kept.NewID(), name, now
			r.Status, r.Summary, r.Details, r.Links, r.Deadline = status, strings.TrimSpace(summary), localbot.Fit(details), links, deadline
			waits, err := botClient(cmd).Script().SayOrKeep(cmd.Context(), keptDir(cmd), r)
			if err != nil {
				return botWords(err)
			}
			if waits != nil && localbot.Terminal(cmd.ErrOrStderr()) {
				fmt.Fprintln(cmd.ErrOrStderr(), "semper:", localbot.Waits(waits, "this report"))
			}
			if f := depsFrom(cmd.Context()).Getenv(localbot.EnvReported); f != "" && ofRun && status != normalize.StatusWorking {
				_ = os.WriteFile(f, []byte(status), 0o600) // semper bot run adds no second report
			}
			return nil
		},
	}
	f := cmd.Flags()
	f.BoolVar(&failed, "failed", false, "it went wrong")
	f.BoolVar(&blocked, "blocked", false, "it cannot go on without you")
	f.BoolVar(&working, "working", false, "it goes on: this is only where it is")
	f.StringArrayVar(&links, "link", nil, "something it made or changed: an https address, up to 20")
	f.StringVar(&details, "details", "", "more words, or - to read them from the input")
	f.StringVar(&job, "job", "", "what this work is called, the same every time")
	f.StringVar(&deadline, "deadline", "", "the id of the deadline in Semper that this meets")
	return cmd
}

func newBotAnswersCmd() *cobra.Command {
	var wait time.Duration
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "answers [NAME]",
		Short: "Get what you wrote to a bot",
		Long: `Prints your messages to a bot and your answers to its questions, the oldest first. Each is handed over once.

With --wait it waits for one to come. With --json each has its kind, its question and its chat.`,
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			name := depsFrom(cmd.Context()).Getenv(localbot.EnvBot)
			if len(args) == 1 {
				name = args[0]
			}
			if err := botName(name); err != nil {
				return err
			}
			// An app that is gone takes no answer with it: the next one gets it.
			ctx, stop := localbot.WhileWanted(cmd.Context(), cmd.OutOrStdout())
			defer stop()
			signals, done := localbot.Stops()
			defer done()
			items, err := botClient(cmd).WaitFor(ctx, strings.ToLower(name), botChat(cmd, name), wait, cmd.ErrOrStderr())
			if err != nil && len(items) == 0 {
				if ctx.Err() != nil {
					return Ended{localbot.StoppedBy(signals).Signal}
				}
				return botWords(err)
			}
			if err != nil { // what came was handed over once: it is printed first
				defer fmt.Fprintf(cmd.ErrOrStderr(), "semper: more may wait. %v\n", botWords(err))
			}
			out := cmd.OutOrStdout()
			if asJSON {
				if items == nil {
					items = []localbot.Item{}
				}
				enc := json.NewEncoder(out)
				enc.SetIndent("", "  ")
				return enc.Encode(items)
			}
			printAnswers(out, items)
			return nil
		},
	}
	cmd.Flags().DurationVar(&wait, "wait", 0, "how long to wait for one, like 10m")
	cmd.Flags().BoolVar(&asJSON, "json", false, "print them as JSON")
	return cmd
}

// printAnswers prints what the person wrote, each on lines of its own, with
// what an approval was for.
func printAnswers(out io.Writer, items []localbot.Item) {
	for _, it := range items {
		fmt.Fprintln(out, it.Text+it.DetailLines())
	}
}

func newBotMCPCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "mcp [NAME]",
		Short: "Semper's tools for any agent that speaks MCP",
		Long: `Runs Semper's connector over stdin and stdout, for an agent on this computer. The agent starts it, not you. For Claude Code, Codex and others, this adds it:

  semper connect            looks which agents are here, and asks for each one
  semper connect claude     only Claude Code

For any other, add an MCP server whose command is semper, with the arguments bot and mcp.

The agent picks its own name. To give it one, add it: semper bot mcp triage.`,
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			name := ""
			if len(args) == 1 {
				if err := botName(args[0]); err != nil {
					return err
				}
				name = strings.ToLower(args[0])
			}
			return botClient(cmd).ServeMCP(cmd.Context(), name, Version(), io.NopCloser(cmd.InOrStdin()), nopWriteCloser{cmd.OutOrStdout()})
		},
	}
}

type nopWriteCloser struct{ io.Writer }

func (nopWriteCloser) Close() error { return nil }
