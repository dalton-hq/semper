package cli

import (
	"context"
	"fmt"
	"io"
	"strings"

	connectrpc "connectrpc.com/connect"
	"github.com/spf13/cobra"

	semperv1 "github.com/dalton-hq/semper/gen/semper/v1"
	"github.com/dalton-hq/semper/gen/semper/v1/semperv1connect"
)

// semper group manages saved groups through the running daemon's control
// socket (DECISIONS 064, 091): the daemon checks them as it does for the app.
// Sending to a group stays in the app, behind its review and Undo.

func newGroupCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "group",
		Short: "List, save, archive and restore groups of agents",
		Long: "A group is a name for up to 10 agents you message together, from any provider. " +
			"Send to a group from the Semper app, which shows who gets it first. These commands talk to the running Semper (semper serve).",
	}
	cmd.AddCommand(newGroupListCmd(), newGroupSaveCmd(), newGroupArchiveCmd(true), newGroupArchiveCmd(false))
	return cmd
}

func newGroupListCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "list",
		Short: "List groups with their agents",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			c, err := dutyClient(cmd)
			if err != nil {
				return err
			}
			gs, err := listGroups(cmd.Context(), c)
			if err != nil {
				return err
			}
			out := cmd.OutOrStdout()
			if len(gs) == 0 {
				fmt.Fprintln(out, "No groups yet. Save one with semper group save.")
				return nil
			}
			for i, g := range gs {
				if i > 0 {
					fmt.Fprintln(out)
				}
				printGroup(out, g)
			}
			return nil
		},
	}
}

func newGroupSaveCmd() *cobra.Command {
	var name, note string
	var agents []string
	cmd := &cobra.Command{
		Use:   "save [GROUP] --name NAME --agent ID [--agent ID ...] [--note TEXT]",
		Short: "Save a new group, or change one: only the flags you give change",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			changed := cmd.Flags().Changed
			if len(args) == 0 {
				if strings.TrimSpace(name) == "" {
					return plain("Give the group a name with --name.")
				}
				if len(agents) == 0 {
					return plain("Pick its agents with --agent, once per agent.")
				}
			}
			members, err := botKeys(agents)
			if err != nil {
				return err
			}
			c, err := dutyClient(cmd)
			if err != nil {
				return err
			}
			req := &semperv1.SaveGroupRequest{Name: name, MemberBotKeys: members, Note: note}
			if len(args) == 1 {
				cur, err := findGroup(cmd.Context(), c, args[0])
				if err != nil {
					return err
				}
				req.GroupId, req.BaseVersion, req.CopiedFrom = cur.Id, cur.Version, cur.CopiedFrom
				if !changed("name") {
					req.Name = cur.Name
				}
				if !changed("agent") {
					req.MemberBotKeys = nil
					for _, m := range cur.Members {
						req.MemberBotKeys = append(req.MemberBotKeys, m.BotKey)
					}
				}
				if !changed("note") {
					req.Note = cur.Note
				}
			}
			res, err := c.SaveGroup(cmd.Context(), connectrpc.NewRequest(req))
			if err != nil {
				return fromDaemon(err)
			}
			g := res.Msg.Group
			fmt.Fprintf(cmd.OutOrStdout(), "Saved the group %s (%s).\n", g.Name, agentCount(len(g.Members)))
			for _, m := range g.Members {
				if m.Why != "" && m.State != semperv1.MemberState_MEMBER_STATE_HIDDEN {
					fmt.Fprintf(cmd.OutOrStdout(), "  %s: %s\n", m.BotKey, m.Why)
				}
			}
			return nil
		},
	}
	fs := cmd.Flags()
	fs.StringVar(&name, "name", "", "the group's name, up to 60 characters")
	fs.StringArrayVar(&agents, "agent", nil, "an agent's id, like hermes:hermes-agent; once per agent, up to 10")
	fs.StringVar(&note, "note", "", "a note that goes above each message sent to the group")
	return cmd
}

func newGroupArchiveCmd(archive bool) *cobra.Command {
	use, short := "archive GROUP", "Archive a group: it leaves the sidebar, and past sends keep its name"
	if !archive {
		use, short = "restore GROUP", "Bring an archived group back"
	}
	return &cobra.Command{
		Use:   use,
		Short: short,
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := dutyClient(cmd)
			if err != nil {
				return err
			}
			cur, err := findGroup(cmd.Context(), c, args[0])
			if err != nil {
				return err
			}
			if _, err := c.ArchiveGroup(cmd.Context(), connectrpc.NewRequest(&semperv1.ArchiveGroupRequest{GroupId: cur.Id, Archived: archive})); err != nil {
				return fromDaemon(err)
			}
			if archive {
				fmt.Fprintf(cmd.OutOrStdout(), "Archived the group %s. Past sends keep its name.\n", cur.Name)
			} else {
				fmt.Fprintf(cmd.OutOrStdout(), "Restored the group %s.\n", cur.Name)
			}
			return nil
		},
	}
}

func listGroups(ctx context.Context, c semperv1connect.SemperServiceClient) ([]*semperv1.Group, error) {
	res, err := c.ListGroups(ctx, connectrpc.NewRequest(&semperv1.ListGroupsRequest{}))
	if err != nil {
		return nil, fromDaemon(err)
	}
	return res.Msg.Groups, nil
}

// findGroup finds a group by its id, or by its name whatever the case: one
// that is not archived first.
func findGroup(ctx context.Context, c semperv1connect.SemperServiceClient, ref string) (*semperv1.Group, error) {
	gs, err := listGroups(ctx, c)
	if err != nil {
		return nil, err
	}
	var archived *semperv1.Group
	for _, g := range gs {
		switch {
		case g.Id == ref:
			return g, nil
		case strings.EqualFold(g.Name, strings.TrimSpace(ref)) && !g.Archived:
			return g, nil
		case strings.EqualFold(g.Name, strings.TrimSpace(ref)) && archived == nil:
			archived = g
		}
	}
	if archived != nil {
		return archived, nil
	}
	return nil, plain("There is no group called " + ref + ".")
}

// botKey reads one agent's id as the app shows it: provider:id.
func botKey(ref string) (string, error) {
	ref = strings.TrimSpace(ref)
	if p, id, ok := strings.Cut(ref, ":"); !ok || p == "" || id == "" {
		return "", plain(fmt.Sprintf("Semper does not know which agent %q is. An agent's id names its provider first, like hermes:hermes-agent: it ends the address of the agent's page in the app.", ref))
	}
	return ref, nil
}

// botKeys reads several agents' ids.
func botKeys(agents []string) ([]string, error) {
	out := make([]string, 0, len(agents))
	for _, a := range agents {
		k, err := botKey(a)
		if err != nil {
			return nil, err
		}
		out = append(out, k)
	}
	return out, nil
}

func agentCount(n int) string {
	if n == 1 {
		return "1 agent"
	}
	return fmt.Sprintf("%d agents", n)
}

func printGroup(out io.Writer, g *semperv1.Group) {
	head := fmt.Sprintf("%s (%s), %s", g.Name, g.Id, agentCount(len(g.Members)))
	if g.LastUsedAt != nil {
		head += ", last used " + g.LastUsedAt.AsTime().Local().Format("2 Jan 15:04")
	}
	fmt.Fprintln(out, head)
	if g.Archived {
		fmt.Fprintln(out, "  Archived.")
	}
	for _, m := range g.Members {
		if m.Why != "" {
			fmt.Fprintf(out, "  %s: %s\n", m.BotKey, m.Why)
		} else {
			fmt.Fprintf(out, "  %s\n", m.BotKey)
		}
	}
	if g.Note != "" {
		fmt.Fprintf(out, "  Note: %s\n", g.Note)
	}
}
