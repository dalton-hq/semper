package cli

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"io"
	"strings"
	"time"

	connectrpc "connectrpc.com/connect"
	"github.com/spf13/cobra"

	semperv1 "github.com/dalton-hq/semper/gen/semper/v1"
)

// semper stop --all stops every agent working now, through the running
// daemon's control socket (DECISIONS 204, 208). It shows the review first:
// each working agent and what Semper can do for it. A typed yes and the
// Undo window later, it stops exactly that list, never "all from now on".

// stopHold is the Undo window, as the app's (web/src/lib/pending.ts).
var stopHold = 5 * time.Second

func newStopCmd() *cobra.Command {
	var all, pauseRoutines bool
	cmd := &cobra.Command{
		Use:   "stop --all [--pause-routines]",
		Short: "Stop every agent working now, after a review",
		Long: "Lists every agent working now and what Semper can do for each, then stops exactly that list once you type yes " +
			"and the Undo window passes. An agent that starts later is not stopped. Semper cannot stop some agents: it says so, and where to go. " +
			"With --pause-routines it also pauses the routines it lists. This talks to the running Semper (semper serve).",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if !all {
				return plain("Say --all: semper stop --all reviews every agent working now. Stop one agent from the Semper app.")
			}
			c, err := dutyClient(cmd)
			if err != nil {
				return err
			}
			return stopAll(cmd.Context(), c, cmd.InOrStdin(), cmd.OutOrStdout(), pauseRoutines)
		},
	}
	cmd.Flags().BoolVar(&all, "all", false, "every agent working now, as the review lists them")
	cmd.Flags().BoolVar(&pauseRoutines, "pause-routines", false, "also pause the routines the review lists")
	return cmd
}

// stopAller is the part of the API semper stop --all uses.
type stopAller interface {
	PreviewStopAll(context.Context, *connectrpc.Request[semperv1.PreviewStopAllRequest]) (*connectrpc.Response[semperv1.PreviewStopAllResponse], error)
	StopAgents(context.Context, *connectrpc.Request[semperv1.StopAgentsRequest]) (*connectrpc.Response[semperv1.StopAgentsResponse], error)
}

// stopAll reviews, asks for a typed yes, waits out the Undo window and
// stops exactly the agents it listed.
func stopAll(ctx context.Context, c stopAller, in io.Reader, out io.Writer, pauseRoutines bool) error {
	review, err := c.PreviewStopAll(ctx, connectrpc.NewRequest(&semperv1.PreviewStopAllRequest{}))
	if err != nil {
		return fromDaemon(err)
	}
	targets := review.Msg.Targets
	if len(targets) == 0 {
		fmt.Fprintln(out, "No agent is working now. Nothing to stop.")
		return nil
	}
	agents, stops, pauses := printStopReview(out, targets, pauseRoutines)
	if len(agents) == 0 {
		fmt.Fprintln(out, "Semper cannot stop any of them. Stop them in their own apps.")
		return nil
	}
	fmt.Fprintf(out, "Type yes to %s: ", stopWhat(stops, pauses))
	line, _ := bufio.NewReader(in).ReadString('\n')
	if !strings.EqualFold(strings.TrimSpace(line), "yes") {
		fmt.Fprintln(out, "Nothing was stopped.")
		return nil
	}
	fmt.Fprintf(out, "Stopping in %s. Press Ctrl+C to undo.\n", holdWords(stopHold))
	select {
	case <-ctx.Done():
		fmt.Fprintln(out, "Undone. Nothing was stopped.")
		return nil
	case <-time.After(stopHold):
	}
	res, err := c.StopAgents(ctx, connectrpc.NewRequest(&semperv1.StopAgentsRequest{Agents: agents, ClientRequestId: stopRequestID(),
		Client: semperv1.Client_CLIENT_CLI}))
	if err != nil {
		return fromDaemon(err)
	}
	printStopResults(out, targets, res.Msg.Results)
	return nil
}

func holdWords(d time.Duration) string {
	if d < time.Second {
		return "a moment"
	}
	return fmt.Sprintf("%d s", int(d/time.Second))
}

// printStopReview prints each working agent and what Semper will do, and
// returns the request that does exactly that.
func printStopReview(out io.Writer, targets []*semperv1.StopTarget, pauseRoutines bool) (agents []*semperv1.StopAgent, stops, pauses int) {
	fmt.Fprintln(out, "Working now:")
	for _, t := range targets {
		line := "  " + targetName(t)
		if t.Doing != "" {
			line += ": " + t.Doing
		}
		fmt.Fprintln(out, line)
		a := &semperv1.StopAgent{BotKey: t.BotKey, RunId: t.RunId}
		if t.CanStop {
			fmt.Fprintln(out, "    Semper will stop it.")
			stops++
		} else {
			fmt.Fprintln(out, "    "+t.WhyNot)
			if t.OpenUrl != "" {
				fmt.Fprintln(out, "    "+t.OpenUrl)
			}
		}
		for _, r := range t.Routines {
			what := "Routine " + r.Name
			if r.Schedule != "" {
				what += " (" + r.Schedule + ")"
			}
			if pauseRoutines {
				fmt.Fprintln(out, "    "+what+": Semper will pause it.")
				a.PauseRoutineIds = append(a.PauseRoutineIds, r.RoutineId)
				pauses++
			} else {
				fmt.Fprintln(out, "    "+what+": stays on. Add --pause-routines to pause it too.")
			}
		}
		if t.CanStop || len(a.PauseRoutineIds) > 0 {
			agents = append(agents, a)
		}
	}
	return agents, stops, pauses
}

func stopWhat(stops, pauses int) string {
	var parts []string
	if stops > 0 {
		parts = append(parts, "stop "+countOf(stops, "agent", "agents"))
	}
	if pauses > 0 {
		parts = append(parts, "pause "+countOf(pauses, "routine", "routines"))
	}
	return strings.Join(parts, " and ")
}

func countOf(n int, one, many string) string {
	if n == 1 {
		return "1 " + one
	}
	return fmt.Sprintf("%d %s", n, many)
}

func targetName(t *semperv1.StopTarget) string {
	name := t.Name
	if name == "" {
		name = t.BotKey
	}
	if t.AppName != "" {
		name += " (" + t.AppName + ")"
	}
	return name
}

// printStopResults says what happened to each agent, honestly: a stop
// Semper queued is asked for, not done, until the provider says so.
func printStopResults(out io.Writer, targets []*semperv1.StopTarget, results []*semperv1.StopResult) {
	byKey := map[string]*semperv1.StopResult{}
	for _, r := range results {
		byKey[r.BotKey] = r
	}
	for _, t := range targets {
		r := byKey[t.BotKey]
		switch {
		case !t.CanStop:
			fmt.Fprintf(out, "%s: %s\n", targetName(t), t.WhyNot)
		case r == nil || r.Stop == nil:
			fmt.Fprintf(out, "%s: not stopped.\n", targetName(t))
		case r.Stop.State == semperv1.ActionState_ACTION_STATE_REJECTED:
			fmt.Fprintf(out, "%s: not stopped. %s\n", targetName(t), r.Stop.Error)
		default:
			fmt.Fprintf(out, "%s: asked to stop. Waiting for %s.\n", targetName(t), t.AppName)
		}
		if r == nil {
			continue
		}
		for _, p := range r.Pauses {
			name := p.RoutineId
			for _, rt := range t.Routines {
				if rt.RoutineId == p.RoutineId {
					name = rt.Name
				}
			}
			if p.State == semperv1.ActionState_ACTION_STATE_REJECTED {
				fmt.Fprintf(out, "  Routine %s: not paused. %s\n", name, p.Error)
			} else {
				fmt.Fprintf(out, "  Routine %s: asked to pause.\n", name)
			}
		}
	}
	fmt.Fprintln(out, "See what happened in Semper, under History.")
}

// stopRequestID makes the same request twice the same stops.
func stopRequestID() string {
	b := make([]byte, 12)
	if _, err := rand.Read(b); err != nil {
		return ""
	}
	return "cli-" + hex.EncodeToString(b)
}
