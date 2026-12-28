package cli

import (
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	connectrpc "connectrpc.com/connect"
	"github.com/spf13/cobra"

	semperv1 "github.com/dalton-hq/semper/gen/semper/v1"
	"github.com/dalton-hq/semper/gen/semper/v1/semperv1connect"
	"github.com/dalton-hq/semper/internal/config"
	"github.com/dalton-hq/semper/internal/daemon"
	"github.com/dalton-hq/semper/internal/secrets"
)

// hooksStore keeps hooks' settings (DECISIONS 218): mailboxes in config.toml
// under [hooks], and in the OS keychain only, each mailbox's app password,
// each webhook hook's secret and the boundary key.
type hooksStore struct {
	home string
	kc   *secrets.Keychain
}

func newHooksStore(d Deps) hooksStore {
	return hooksStore{home: config.ResolveHome(d.Getenv, d.UserHome), kc: keychainFor(d)}
}

var _ daemon.HooksStore = hooksStore{}

func (s hooksStore) Mailboxes() ([]config.Mailbox, error) {
	c, err := config.Load(config.File(s.home))
	if err != nil {
		return nil, err
	}
	return c.Hooks.Mailboxes, nil
}

func (s hooksStore) SaveMailboxes(b []config.Mailbox) error {
	path := config.File(s.home)
	c, err := config.Load(path)
	if err != nil {
		return err
	}
	c.Hooks.Mailboxes = b
	return config.Save(path, c)
}

func (s hooksStore) Secret(item string) (string, error) {
	v, err := s.kc.Get(item)
	if errors.Is(err, secrets.ErrNotFound) {
		return "", nil
	}
	return v, err
}

func (s hooksStore) SetSecret(item, value string) error {
	if value == "" {
		if err := s.kc.Delete(item); err != nil && !errors.Is(err, secrets.ErrNotFound) {
			return err
		}
		return nil
	}
	return s.kc.Set(item, value)
}

// semper hook lists, adds, pauses and removes hooks through the running
// daemon's control socket. A hook is added off: it is turned on in the app,
// where the consent line shows what the person agrees to (DECISIONS 218).

func newHookCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "hook",
		Short: "List, add, pause and remove hooks",
		Long: "A hook sends what a rule matches, an email or a webhook delivery, to one agent. " +
			"Hooks start off; turn one on in Semper's app. These commands talk to the running Semper (semper serve).",
	}
	cmd.AddCommand(newHookListCmd(), newHookAddCmd(), newHookPauseCmd(), newHookRmCmd())
	return cmd
}

func newHookListCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "list",
		Short: "List hooks, in the order the first match wins",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			c, err := dutyClient(cmd)
			if err != nil {
				return err
			}
			res, err := c.ListHooks(cmd.Context(), connectrpc.NewRequest(&semperv1.ListHooksRequest{}))
			if err != nil {
				return fromDaemon(err)
			}
			out := cmd.OutOrStdout()
			if len(res.Msg.Hooks) == 0 {
				fmt.Fprintln(out, "No hooks yet. Add one with semper hook add.")
				return nil
			}
			now := depsFrom(cmd.Context()).Now()
			for i, h := range res.Msg.Hooks {
				if i > 0 {
					fmt.Fprintln(out)
				}
				printHook(out, h, now)
			}
			return nil
		},
	}
}

var hookStateWords = map[semperv1.HookState]string{
	semperv1.HookState_HOOK_STATE_OFF: "off", semperv1.HookState_HOOK_STATE_ON: "on", semperv1.HookState_HOOK_STATE_PAUSED: "paused",
}

func printHook(out io.Writer, h *semperv1.Hook, now time.Time) {
	state := hookStateWords[h.State]
	if h.State == semperv1.HookState_HOOK_STATE_PAUSED && h.PausedReason != "" && h.PausedReason != "person" {
		state += " (" + map[string]string{"all": "all hooks paused", "burst": "too many at once", "failures": "sends failed"}[h.PausedReason] + ")"
	}
	fmt.Fprintf(out, "%s: %s, %s\n", h.Id, h.Name, state)
	fmt.Fprintf(out, "  %s to %s.\n", hookRuleWords(h), h.BotKey)
	last := "Never fired."
	if h.LastFiredAt != nil {
		last = "Last fired " + ago(now, h.LastFiredAt.AsTime()) + "."
	}
	extra := ""
	if h.ConfirmationsLeft > 0 {
		extra = fmt.Sprintf(" The next %d matches wait for your click.", h.ConfirmationsLeft)
	}
	if h.Waiting > 0 {
		extra += fmt.Sprintf(" %d wait in the Inbox.", h.Waiting)
	}
	fmt.Fprintf(out, "  %s%s\n", last, extra)
	if h.Url != "" {
		fmt.Fprintf(out, "  Posts go to %s\n", h.Url)
	}
}

func hookRuleWords(h *semperv1.Hook) string {
	r := h.Rule
	var b strings.Builder
	if h.Kind == semperv1.HookKind_HOOK_KIND_WEBHOOK {
		b.WriteString("Webhook deliveries")
	} else {
		b.WriteString("Email")
		if h.MailboxAddress != "" {
			b.WriteString(" to " + h.MailboxAddress)
		}
		if len(r.GetFrom()) > 0 {
			b.WriteString(" from " + strings.Join(r.GetFrom(), " or "))
		}
		if r.GetFolder() != "" {
			b.WriteString(" in " + r.GetFolder())
		}
	}
	if len(r.GetWords()) > 0 {
		b.WriteString(` that say "` + strings.Join(r.GetWords(), `" or "`) + `"`)
	}
	if len(r.GetExcept()) > 0 {
		b.WriteString(", except " + strings.Join(r.GetExcept(), " and "))
	}
	return b.String()
}

func ago(now, t time.Time) string {
	d := now.Sub(t)
	switch {
	case d < time.Minute:
		return "just now"
	case d < time.Hour:
		return fmt.Sprintf("%d minutes ago", int(d.Minutes()))
	case d < 48*time.Hour:
		return fmt.Sprintf("%d hours ago", int(d.Hours()))
	}
	return fmt.Sprintf("%d days ago", int(d.Hours()/24))
}

type hookFlags struct {
	agent, name, mailbox, folder, note, include string
	from, words, except                         []string
	webhook                                     bool
}

func newHookAddCmd() *cobra.Command {
	var f hookFlags
	cmd := &cobra.Command{
		Use:   "add --name NAME --agent ID (--mailbox ADDRESS --from SENDER | --webhook)",
		Short: "Add a hook, off: turn it on in the app",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if strings.TrimSpace(f.name) == "" {
				return plain("Give the hook a name with --name.")
			}
			if f.agent == "" {
				return plain("Say which agent it sends to with --agent, like hermes:hermes-agent.")
			}
			if f.webhook == (f.mailbox != "") {
				return plain("Say what it listens to: --mailbox ADDRESS for email, or --webhook.")
			}
			include, ok := map[string]semperv1.HookInclude{"": semperv1.HookInclude_HOOK_INCLUDE_FIRST_LINES,
				"first_lines": semperv1.HookInclude_HOOK_INCLUDE_FIRST_LINES, "whole": semperv1.HookInclude_HOOK_INCLUDE_WHOLE,
				"who_and_what": semperv1.HookInclude_HOOK_INCLUDE_WHO_AND_WHAT}[f.include]
			if !ok {
				return plain("--include is first_lines, whole or who_and_what.")
			}
			key, err := botKey(f.agent)
			if err != nil {
				return err
			}
			c, err := dutyClient(cmd)
			if err != nil {
				return err
			}
			h := &semperv1.Hook{Name: f.name, BotKey: key, Note: f.note, Include: include,
				Rule: &semperv1.HookRule{From: f.from, Words: f.words, Except: f.except, Folder: f.folder}}
			if f.webhook {
				h.Kind = semperv1.HookKind_HOOK_KIND_WEBHOOK
			} else {
				h.Kind = semperv1.HookKind_HOOK_KIND_EMAIL
				if h.SourceId, err = findMailbox(cmd, c, f.mailbox); err != nil {
					return err
				}
			}
			res, err := c.SaveHook(cmd.Context(), connectrpc.NewRequest(&semperv1.SaveHookRequest{Hook: h}))
			if err != nil {
				return fromDaemon(err)
			}
			out := cmd.OutOrStdout()
			fmt.Fprintf(out, "Added the hook %s (%s). It is off: turn it on in Semper's app, where it shows what you agree to.\n", res.Msg.Hook.Name, res.Msg.Hook.Id)
			if res.Msg.Secret != "" {
				fmt.Fprintf(out, "Paste these into the service that posts to it. The secret shows only this once.\n  URL: %s\n  Secret: %s\n", res.Msg.Hook.Url, res.Msg.Secret)
			}
			return nil
		},
	}
	fs := cmd.Flags()
	fs.StringVar(&f.name, "name", "", "the hook's name, like Customer email")
	fs.StringVar(&f.agent, "agent", "", "the id of the agent it sends to, like hermes:hermes-agent")
	fs.StringVar(&f.mailbox, "mailbox", "", "the mailbox's address, as Settings, Mailboxes shows it")
	fs.BoolVar(&f.webhook, "webhook", false, "listen to a webhook: a URL and a secret to paste into a service")
	fs.StringSliceVar(&f.from, "from", nil, "senders it matches: full addresses or domains, comma separated")
	fs.StringSliceVar(&f.words, "words", nil, "words in the subject or body, any of them, comma separated")
	fs.StringSliceVar(&f.except, "except", nil, "senders it never matches")
	fs.StringVar(&f.folder, "folder", "", "a folder or Gmail label instead of the inbox")
	fs.StringVar(&f.note, "note", "", "what the agent should do with it")
	fs.StringVar(&f.include, "include", "", "what it sends: first_lines (default), whole or who_and_what")
	return cmd
}

func findMailbox(cmd *cobra.Command, c semperv1connect.SemperServiceClient, address string) (string, error) {
	res, err := c.ListMailboxes(cmd.Context(), connectrpc.NewRequest(&semperv1.ListMailboxesRequest{}))
	if err != nil {
		return "", fromDaemon(err)
	}
	for _, m := range res.Msg.Mailboxes {
		if strings.EqualFold(m.Address, address) || m.Id == address {
			return m.Id, nil
		}
	}
	return "", plain("There is no mailbox " + address + ". Connect it in Semper's app, in Settings, Mailboxes.")
}

func findHook(cmd *cobra.Command, c semperv1connect.SemperServiceClient, idOrName string) (*semperv1.Hook, error) {
	res, err := c.ListHooks(cmd.Context(), connectrpc.NewRequest(&semperv1.ListHooksRequest{}))
	if err != nil {
		return nil, fromDaemon(err)
	}
	for _, h := range res.Msg.Hooks {
		if h.Id == idOrName || strings.EqualFold(h.Name, idOrName) {
			return h, nil
		}
	}
	return nil, plain("There is no hook " + idOrName + ". See them with semper hook list.")
}

func newHookPauseCmd() *cobra.Command {
	var all bool
	cmd := &cobra.Command{
		Use:   "pause (ID | NAME | --all)",
		Short: "Pause a hook, or every hook at once",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if all == (len(args) == 1) {
				return plain("Name one hook, or pause them all with --all.")
			}
			c, err := dutyClient(cmd)
			if err != nil {
				return err
			}
			if all {
				if _, err := c.SetHookState(cmd.Context(), connectrpc.NewRequest(&semperv1.SetHookStateRequest{All: true})); err != nil {
					return fromDaemon(err)
				}
				fmt.Fprintln(cmd.OutOrStdout(), "Paused every hook. Turn each on again in Semper's app.")
				return nil
			}
			h, err := findHook(cmd, c, args[0])
			if err != nil {
				return err
			}
			if _, err := c.SetHookState(cmd.Context(), connectrpc.NewRequest(&semperv1.SetHookStateRequest{HookId: h.Id,
				State: semperv1.HookState_HOOK_STATE_PAUSED})); err != nil {
				return fromDaemon(err)
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Paused %s. Turn it on again in Semper's app.\n", h.Name)
			return nil
		},
	}
	cmd.Flags().BoolVar(&all, "all", false, "pause every hook that is on")
	return cmd
}

func newHookRmCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "rm (ID | NAME)",
		Short: "Remove a hook; what waits for it is dropped, its log stays",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := dutyClient(cmd)
			if err != nil {
				return err
			}
			h, err := findHook(cmd, c, args[0])
			if err != nil {
				return err
			}
			if _, err := c.RemoveHook(cmd.Context(), connectrpc.NewRequest(&semperv1.RemoveHookRequest{HookId: h.Id})); err != nil {
				return fromDaemon(err)
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Removed the hook %s.\n", h.Name)
			return nil
		},
	}
}
