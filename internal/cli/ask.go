package cli

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	connectrpc "connectrpc.com/connect"
	"github.com/spf13/cobra"

	semperv1 "github.com/dalton-hq/semper/gen/semper/v1"
	"github.com/dalton-hq/semper/internal/config"
	"github.com/dalton-hq/semper/internal/daemon"
)

// semper ask answers from what Semper has seen, through the running daemon's
// socket (DECISIONS 092): with the model set up in Settings when
// there is one (DECISIONS 159), by rules otherwise. It records nothing and
// wakes no agent.

func newAskCmd() *cobra.Command {
	var tz string
	cmd := &cobra.Command{
		Use:   `ask "QUESTION"`,
		Short: "Answer from what Semper has seen, without waking any agent",
		Long: `Asks Semper, not your agents: "what needs me?", "who is stuck?", "what did blog do today?", ` +
			`"are we working on the launch?". The answer comes from Semper's own history, so nothing is sent to any agent. ` +
			`With a model set up in Settings, Ask Semper (your Anthropic API key, or a model server on this computer), ` +
			`a model answers in words and names the runs and messages it read; without one, Semper answers by rules.`,
		RunE: func(cmd *cobra.Command, args []string) error {
			text := strings.TrimSpace(strings.Join(args, " "))
			if text == "" {
				return plain(`Ask a question, such as semper ask "who is stuck?"`)
			}
			d := depsFrom(cmd.Context())
			if tz == "" {
				tz = localZone(d.Getenv, os.Readlink)
			}
			home := config.ResolveHome(d.Getenv, d.UserHome)
			// A model may read for up to 3 minutes (askmodel.TimeLimit), and the rules answer after.
			c, err := daemon.SocketClientFor(filepath.Join(home, "semper.sock"), 4*time.Minute)
			if errors.Is(err, daemon.ErrNotRunning) {
				return plain("Semper is not running. Start it with semper serve.")
			}
			if err != nil {
				return err
			}
			st, err := c.AskSemperStream(cmd.Context(), connectrpc.NewRequest(&semperv1.AskSemperStreamRequest{Text: text, TimeZone: tz}))
			if err != nil {
				return fromDaemon(err)
			}
			var answer *semperv1.ModelAnswer
			for st.Receive() {
				msg := st.Msg()
				if p := msg.GetProgress(); p != "" {
					fmt.Fprintln(cmd.ErrOrStderr(), p)
				}
				if a := msg.GetAnswer(); a != nil {
					answer = a
				}
			}
			if err := st.Err(); err != nil {
				return fromDaemon(err)
			}
			if answer == nil {
				return plain("Semper did not answer. Try again.")
			}
			printModelAnswer(cmd, answer)
			return nil
		},
	}
	cmd.Flags().StringVar(&tz, "tz", "", "the time zone for today and yesterday, such as Europe/London (default: this computer's)")
	return cmd
}

// printModelAnswer prints a model's answer and its sources, or the rules'
// answer with why no model answered (DECISIONS 159).
func printModelAnswer(cmd *cobra.Command, a *semperv1.ModelAnswer) {
	out := cmd.OutOrStdout()
	if a.Local != nil {
		if a.Fallback != "" {
			fmt.Fprintln(out, a.Fallback)
		}
		printAnswer(cmd, a.Local)
		if a.Fallback == "" {
			fmt.Fprintln(out, "Answers in words need a model: set one up in Settings, Ask Semper.")
		}
		return
	}
	fmt.Fprintln(out, a.Text)
	if len(a.Sources) > 0 {
		fmt.Fprintln(out)
		fmt.Fprintln(out, "From:")
		for _, r := range a.Sources {
			fmt.Fprintln(out, rowLine(r))
		}
	}
	fmt.Fprintln(out, a.Byline)
}

func printAnswer(cmd *cobra.Command, a *semperv1.LocalAnswer) {
	out := cmd.OutOrStdout()
	fmt.Fprintln(out, a.Title)
	if len(a.Rows) == 0 && a.Empty != "" {
		fmt.Fprintf(out, "  %s\n", a.Empty)
	}
	for _, r := range a.Rows {
		fmt.Fprintln(out, rowLine(r))
	}
	fmt.Fprintln(out, a.Coverage)
}

func rowLine(r *semperv1.AnswerRow) string {
	who := r.BotKey
	if i := strings.LastIndex(who, ":"); i >= 0 {
		who = who[i+1:]
	}
	who = strings.TrimPrefix(who, "demo-")
	line := fmt.Sprintf("  %s: %s", who, r.Text)
	if r.Count > 1 {
		line += fmt.Sprintf(" (%d like this)", r.Count)
	}
	if r.Url != "" {
		line += " " + r.Url
	}
	return line
}
