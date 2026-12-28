package cli

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/spf13/cobra"

	"github.com/dalton-hq/semper/internal/api"
	"github.com/dalton-hq/semper/internal/config"
	"github.com/dalton-hq/semper/internal/daemon"
	"github.com/dalton-hq/semper/internal/provider"
	"github.com/dalton-hq/semper/internal/provider/claude"
	"github.com/dalton-hq/semper/internal/provider/claudeapi"
	"github.com/dalton-hq/semper/internal/provider/claudedesktop"
	"github.com/dalton-hq/semper/internal/provider/routines"
	"github.com/dalton-hq/semper/internal/secrets"
)

func newClaudeCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "claude",
		Short: "Connect Semper to Claude Managed Agents and Claude Code routines",
		Long: "Claude Managed Agents: Semper reads every agent in the workspace your Claude API key belongs to, talks to each in a " +
			"session of its own, and lets you allow or deny the tool calls that wait for you. Claude Code routines: Semper starts a " +
			"routine with what you type, and links to the session it made. See docs/CLAUDE_API.md.",
	}
	cmd.AddCommand(newClaudeConnectCmd(), newClaudeDisconnectCmd(), newClaudeStatusCmd(), newClaudeRoutineCmd())
	return cmd
}

// readSecret reads one line from standard input: keys and tokens are never
// flags, so they stay out of shell history.
func readSecret(in io.Reader) string {
	line, _ := bufio.NewReader(in).ReadString('\n')
	return strings.TrimSpace(line)
}

func newClaudeConnectCmd() *cobra.Command {
	var env, workspace string
	cmd := &cobra.Command{
		Use:   "connect [--environment env_...] [--workspace wrkspc_...]",
		Short: "Check a Claude API key and keep it in the keychain",
		Long: "Connect reads a Claude API key from standard input (Claude Console, Settings, API keys), checks it with " +
			"api.anthropic.com, and keeps it in the OS keychain. --environment is where Semper starts its conversation with an " +
			"agent that has no session yet; without it Semper uses the agent's newest session's environment, or your only one. " +
			"--workspace is the workspace the key belongs to, so Open in Claude lands there: its id from the Claude Console's " +
			"address bar, or the address itself. Leave it out for the Default workspace.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			d := depsFrom(cmd.Context())
			fmt.Fprintln(cmd.ErrOrStderr(), "Paste a Claude API key from the Claude Console (platform.claude.com, Settings, API keys), then press Enter:")
			got, err := newClaudeConnector(d).connect(cmd.Context(), readSecret(cmd.InOrStdin()), env, workspace)
			if err != nil {
				return err
			}
			agents := "agents"
			if got.agents == 1 {
				agents = "agent"
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Connected Claude Managed Agents. Semper sees %d %s. The key is in your keychain.\n", got.agents, agents)
			if got.workspace != "" {
				fmt.Fprintf(cmd.OutOrStdout(), "Console links open in the workspace %s.\n", got.workspace)
			}
			fmt.Fprintln(cmd.OutOrStdout(), "If Semper is running, restart it to start reading Claude, or connect from Settings instead.")
			return nil
		},
	}
	cmd.Flags().StringVar(&env, "environment", "", "where Semper starts its conversations (env_...)")
	cmd.Flags().StringVar(&workspace, "workspace", "", "the workspace the key belongs to (wrkspc_..., or a Claude Console address); empty is the Default workspace")
	return cmd
}

func newClaudeDisconnectCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "disconnect",
		Short: "Forget the Claude API key",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if _, err := newClaudeConnector(depsFrom(cmd.Context())).Disconnect(cmd.Context(), claude.ID, ""); err != nil {
				return err
			}
			fmt.Fprintln(cmd.OutOrStdout(), "Disconnected Claude Managed Agents. The key is gone from your keychain; what Semper read stays in its history.")
			return nil
		},
	}
}

func newClaudeStatusCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "status",
		Short: "Say whether Claude answers and which routines Semper can start",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			c := newClaudeConnector(depsFrom(cmd.Context()))
			cfg, err := c.load()
			if err != nil {
				return err
			}
			out := cmd.OutOrStdout()
			if !cfg.Claude.Configured() {
				fmt.Fprintln(out, "Claude Managed Agents is not connected. Run semper claude connect.")
			} else {
				a, err := c.adapter(cfg)
				if err == nil {
					var bots []provider.Bot
					if bots, err = a.ListBots(cmd.Context()); err == nil {
						fmt.Fprintf(out, "Claude Managed Agents: answers, %d agents.\n", len(bots))
					}
				}
				if err != nil {
					fmt.Fprintf(out, "Claude Managed Agents: %s\n", explainClaude(err).Error())
				}
				if ws := cfg.Claude.WorkspaceID; ws != "" {
					fmt.Fprintf(out, "Console links open in the workspace %s.\n", ws)
				}
			}
			n := len(cfg.ClaudeRoutines.Routines)
			switch n {
			case 0:
				fmt.Fprintln(out, "No Claude Code routines added. Add one with semper claude routine add.")
			default:
				fmt.Fprintf(out, "Claude Code routines: %d added. Semper can start them; it cannot read what they did.\n", n)
			}
			return nil
		},
	}
}

func newClaudeRoutineCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "routine",
		Short: "Add, remove or list the Claude Code routines Semper can start",
		Long: "A routine is added by its fire URL and its token, both from its API trigger at claude.ai/code/routines. " +
			"Claude shows the token once. Semper keeps it in your keychain. Semper can only start a routine: Claude Code has no " +
			"API to list routines or read what they did.",
	}
	var name string
	add := &cobra.Command{
		Use:   "add [--name NAME] FIRE_URL",
		Short: "Add a routine by its fire URL, with its token on standard input",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			fmt.Fprintln(cmd.ErrOrStderr(), "Paste the routine's token (shown once at claude.ai/code/routines when you generate it), then press Enter:")
			r, err := newClaudeConnector(depsFrom(cmd.Context())).addRoutine(args[0], name, readSecret(cmd.InOrStdin()))
			if err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Added %s (%s). The token is in your keychain.\n", r.Name, r.ID)
			fmt.Fprintln(cmd.OutOrStdout(), "Semper cannot check the token without starting the routine: the first message you send to it tells.")
			return nil
		},
	}
	add.Flags().StringVar(&name, "name", "", "what to call the routine in Semper")
	rm := &cobra.Command{
		Use:   "rm ROUTINE_ID|FIRE_URL",
		Short: "Remove a routine and forget its token",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			c := newClaudeConnector(depsFrom(cmd.Context()))
			id, err := claudeapi.ParseRoutine(args[0])
			if err != nil {
				return plain("Give the routine's id (trig_...) or its fire URL.")
			}
			r, err := c.removeRoutine(id)
			if err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Removed %s. Its token is gone from your keychain; what Semper recorded stays in its history.\n", r.Name)
			return nil
		},
	}
	list := &cobra.Command{
		Use:   "list",
		Short: "List the routines Semper can start",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			cfg, err := newClaudeConnector(depsFrom(cmd.Context())).load()
			if err != nil {
				return err
			}
			if !cfg.ClaudeRoutines.Configured() {
				fmt.Fprintln(cmd.OutOrStdout(), "No routines yet. Add one with semper claude routine add.")
			}
			for _, r := range cfg.ClaudeRoutines.Routines {
				fmt.Fprintf(cmd.OutOrStdout(), "%s  %s\n", r.ID, r.Name)
			}
			return nil
		},
	}
	cmd.AddCommand(add, rm, list)
	return cmd
}

// claudeConnector connects Claude Managed Agents and Claude Code routines: it
// keeps keys and tokens in the keychain and the choices in config.toml
// (DECISIONS 065 to 067). The daemon uses it for ConnectProvider, so Settings
// and the CLI do the same.
type claudeConnector struct {
	d    Deps
	home string
	kc   *secrets.Keychain
}

func newClaudeConnector(d Deps) claudeConnector {
	return claudeConnector{d: d, home: config.ResolveHome(d.Getenv, d.UserHome), kc: keychainFor(d)}
}

var _ daemon.Connector = claudeConnector{}

func (c claudeConnector) load() (config.Config, error) { return config.Load(config.File(c.home)) }

var envPattern = regexp.MustCompile(`^env_[A-Za-z0-9]{1,64}$`)

func (c claudeConnector) newAdapter(key string, cfg config.Claude) (*claude.Adapter, error) {
	return claude.New(key, claude.Options{BaseURL: c.d.AnthropicURL, Policy: c.d.AnthropicPolicy, Registry: c.d.Registry,
		EnvironmentID: cfg.EnvironmentID, Workspace: cfg.WorkspaceID})
}

// connected is what a connect found: how many agents the key sees, and the
// workspace Console links open in.
type connected struct {
	agents    int
	workspace string
}

// connect checks a key with Claude and saves it, with the environment and
// the workspace when given. A workspace that is not the key's is refused.
func (c claudeConnector) connect(ctx context.Context, key, env, workspace string) (connected, error) {
	env = strings.TrimSpace(env)
	switch {
	case key == "":
		return connected{}, plain("Paste a Claude API key from the Claude Console (platform.claude.com, Settings, API keys).")
	case strings.ContainsAny(key, " \t"):
		return connected{}, plain("That key has spaces in it. Copy only the key.")
	case env != "" && !envPattern.MatchString(env):
		return connected{}, plain("An environment id starts with env_, such as env_01abc. Leave it out to let Semper choose.")
	}
	ws, err := claudeapi.ParseWorkspace(workspace)
	if err != nil {
		return connected{}, plain("A workspace id starts with wrkspc_, such as wrkspc_01abc. Copy it from the Claude Console's address bar, " +
			"or paste the address. Leave it out for the Default workspace.")
	}
	choice := config.Claude{Connected: true, EnvironmentID: env, WorkspaceID: ws}
	a, err := c.newAdapter(key, choice)
	if err != nil {
		return connected{}, explainClaude(err)
	}
	if err := a.Connect(ctx); err != nil {
		return connected{}, explainClaude(err)
	}
	bots, err := a.ListBots(ctx)
	if err != nil {
		return connected{}, explainClaude(err)
	}
	cfg, err := c.load()
	if err != nil {
		return connected{}, err
	}
	if err := c.kc.Set(config.ClaudeKeyItem, key); err != nil {
		return connected{}, plain("Semper could not save the key in your keychain: " + c.d.Registry.Scrub(err.Error()))
	}
	cfg.Claude = choice
	return connected{agents: len(bots), workspace: ws}, config.Save(config.File(c.home), cfg)
}

// explainClaude says in one sentence why Claude could not be reached.
func explainClaude(err error) error {
	var ws *claude.WorkspaceError
	switch {
	case errors.As(err, &ws):
		return plain(fmt.Sprintf("This key belongs to the workspace %s, not %s. Use the id in the Claude Console's address bar "+
			"while you are in the key's workspace, or leave it out for the Default workspace.", ws.Key, ws.Given))
	case errors.Is(err, provider.ErrAuthExpired):
		return plain("Claude refused the key. Use an API key from the Claude Console (platform.claude.com, Settings, API keys).")
	case errors.Is(err, provider.ErrUnavailable), errors.Is(err, provider.ErrRateLimited):
		return plain("Semper cannot reach Claude at https://api.anthropic.com. Check your connection, then try again.")
	case errors.Is(err, claudeapi.ErrHostNotAllowed):
		return plain("Semper talks to Claude only at https://api.anthropic.com.")
	}
	return plain("Claude answered in a way Semper does not understand. Try again later.")
}

// adapter builds the Managed Agents adapter from the saved key.
func (c claudeConnector) adapter(cfg config.Config) (*claude.Adapter, error) {
	key, err := c.kc.Get(config.ClaudeKeyItem)
	if errors.Is(err, secrets.ErrNotFound) {
		return nil, plain("The Claude API key is not in your keychain. Connect Claude again.")
	}
	if err != nil {
		return nil, plain("Semper could not read the Claude API key from your keychain: " + c.d.Registry.Scrub(err.Error()))
	}
	return c.newAdapter(key, cfg.Claude)
}

// agentsSpec is Claude Managed Agents to run, or nil when it is not connected.
func (c claudeConnector) agentsSpec(ctx context.Context) (*daemon.ProviderSpec, error) {
	cfg, err := c.load()
	if err != nil || !cfg.Claude.Configured() {
		return nil, err
	}
	a, err := c.adapter(cfg)
	if err != nil {
		return nil, err
	}
	var ws *claude.WorkspaceError
	first, cancel := context.WithTimeout(ctx, c.d.firstAnswer())
	defer cancel()
	if err := a.Connect(first); errors.As(err, &ws) {
		// config.toml was edited by hand: Semper reads Claude anyway, only the Console links are off.
		c.d.logger().Warn("Claude says the key belongs to another workspace than the one in config.toml; Console links may not open",
			"key_workspace", ws.Key, "workspace", ws.Given)
	} else if err != nil {
		// Claude may be out of reach: Semper starts anyway and shows it as degraded.
		c.d.logger().Warn("Claude did not answer at start; Semper keeps trying", "err", err)
	}
	return &daemon.ProviderSpec{Provider: a, CredentialSource: "keychain", Address: claudeapi.BaseURL, Workspace: cfg.Claude.WorkspaceID}, nil
}

// addRoutine saves a routine by its fire URL (or id) and token. Nothing is
// sent: the only call a token allows starts the routine.
func (c claudeConnector) addRoutine(fireURL, name, token string) (config.ClaudeRoutine, error) {
	id, err := claudeapi.ParseRoutine(fireURL)
	if err != nil {
		return config.ClaudeRoutine{}, plain("Use the routine's fire URL from claude.ai/code/routines: https://api.anthropic.com/v1/claude_code/routines/trig_.../fire.")
	}
	switch {
	case token == "":
		return config.ClaudeRoutine{}, plain("Paste the routine's token. Claude shows it once, when you generate it at claude.ai/code/routines.")
	case strings.ContainsAny(token, " \t"):
		return config.ClaudeRoutine{}, plain("That token has spaces in it. Copy only the token.")
	}
	name = strings.Join(strings.Fields(name), " ")
	if name == "" {
		name = "Claude Code routine"
	}
	if utf8.RuneCountInString(name) > 80 {
		return config.ClaudeRoutine{}, plain("A routine's name is at most 80 characters.")
	}
	cfg, err := c.load()
	if err != nil {
		return config.ClaudeRoutine{}, err
	}
	if err := c.kc.Set(config.RoutineTokenPrefix+id, token); err != nil {
		return config.ClaudeRoutine{}, plain("Semper could not save the token in your keychain: " + c.d.Registry.Scrub(err.Error()))
	}
	r := config.ClaudeRoutine{ID: id, Name: name}
	var kept []config.ClaudeRoutine
	for _, old := range cfg.ClaudeRoutines.Routines {
		if old.ID != id {
			kept = append(kept, old)
		}
	}
	cfg.ClaudeRoutines.Routines = append(kept, r)
	return r, config.Save(config.File(c.home), cfg)
}

// removeRoutine forgets one routine and its token.
func (c claudeConnector) removeRoutine(id string) (config.ClaudeRoutine, error) {
	cfg, err := c.load()
	if err != nil {
		return config.ClaudeRoutine{}, err
	}
	var gone config.ClaudeRoutine
	var kept []config.ClaudeRoutine
	for _, r := range cfg.ClaudeRoutines.Routines {
		if r.ID == id {
			gone = r
		} else {
			kept = append(kept, r)
		}
	}
	if gone.ID == "" {
		return gone, plain(fmt.Sprintf("Semper has no routine %s. See semper claude routine list.", id))
	}
	if err := c.kc.Delete(config.RoutineTokenPrefix + id); err != nil && !errors.Is(err, secrets.ErrNotFound) {
		return gone, plain("Semper could not remove the routine's token from your keychain: " + c.d.Registry.Scrub(err.Error()))
	}
	cfg.ClaudeRoutines.Routines = kept
	return gone, config.Save(config.File(c.home), cfg)
}

// routinesSpec is every saved routine to run, or nil when there is none.
func (c claudeConnector) routinesSpec() (*daemon.ProviderSpec, error) {
	cfg, err := c.load()
	if err != nil || !cfg.ClaudeRoutines.Configured() {
		return nil, err
	}
	var rs []routines.Routine
	for _, r := range cfg.ClaudeRoutines.Routines {
		tok, err := c.kc.Get(config.RoutineTokenPrefix + r.ID)
		if errors.Is(err, secrets.ErrNotFound) {
			return nil, plain(fmt.Sprintf("The token for the routine %s is not in your keychain. Add the routine again.", r.Name))
		}
		if err != nil {
			return nil, plain("Semper could not read a routine's token from your keychain: " + c.d.Registry.Scrub(err.Error()))
		}
		rs = append(rs, routines.Routine{ID: r.ID, Name: r.Name, Token: tok})
	}
	a, err := routines.New(rs, routines.Options{BaseURL: c.d.AnthropicURL, Policy: c.d.AnthropicPolicy, Registry: c.d.Registry})
	if err != nil {
		return nil, explainClaude(err)
	}
	return &daemon.ProviderSpec{Provider: a, CredentialSource: "keychain", Address: claudeapi.BaseURL}, nil
}

// Connect is ConnectProvider for claude and claude-routines.
func (c claudeConnector) Connect(ctx context.Context, req api.ConnectRequest) (daemon.ProviderSpec, error) {
	var spec *daemon.ProviderSpec
	var err error
	switch req.Provider {
	case claude.ID:
		if _, err := c.connect(ctx, req.APIKey, req.EnvironmentID, req.WorkspaceID); err != nil {
			return daemon.ProviderSpec{}, err
		}
		spec, err = c.agentsSpec(ctx)
	case routines.ID:
		if _, err := c.addRoutine(req.BaseURL, req.Name, req.APIKey); err != nil {
			return daemon.ProviderSpec{}, err
		}
		spec, err = c.routinesSpec()
	default:
		return daemon.ProviderSpec{}, plain(fmt.Sprintf("Semper cannot connect %q this way.", req.Provider))
	}
	if err != nil {
		return daemon.ProviderSpec{}, err
	}
	if spec == nil {
		return daemon.ProviderSpec{}, plain("Semper saved it but could not start it. Restart Semper.")
	}
	return *spec, nil
}

// Disconnect forgets the Claude API key, or one routine (botID), or every
// routine. It returns the routines left to run.
func (c claudeConnector) Disconnect(_ context.Context, p provider.ID, botID string) (*daemon.ProviderSpec, error) {
	cfg, err := c.load()
	if err != nil {
		return nil, err
	}
	switch p {
	case claude.ID:
		if err := c.kc.Delete(config.ClaudeKeyItem); err != nil && !errors.Is(err, secrets.ErrNotFound) {
			return nil, plain("Semper could not remove the Claude API key from your keychain: " + c.d.Registry.Scrub(err.Error()))
		}
		cfg.Claude = config.Claude{}
		return nil, config.Save(config.File(c.home), cfg)
	case routines.ID:
		if botID != "" {
			if _, err := c.removeRoutine(botID); err != nil {
				return nil, err
			}
			return c.routinesSpec()
		}
		for _, r := range cfg.ClaudeRoutines.Routines {
			if _, err := c.removeRoutine(r.ID); err != nil {
				return nil, err
			}
		}
		return nil, nil
	}
	return nil, plain(fmt.Sprintf("Semper cannot disconnect %q this way.", p))
}

// connectors routes ConnectProvider to the connector of each provider.
type connectors map[provider.ID]daemon.Connector

func newConnectors(d Deps) connectors {
	c := newClaudeConnector(d)
	return connectors{"hermes": newHermesConnector(d), claude.ID: c, routines.ID: c, claudedesktop.ID: newDesktopConnector(d)}
}

func (cs connectors) Connect(ctx context.Context, req api.ConnectRequest) (daemon.ProviderSpec, error) {
	c, ok := cs[req.Provider]
	if !ok {
		return daemon.ProviderSpec{}, plain(fmt.Sprintf("Semper cannot connect %q this way.", req.Provider))
	}
	return c.Connect(ctx, req)
}

func (cs connectors) Disconnect(ctx context.Context, p provider.ID, botID string) (*daemon.ProviderSpec, error) {
	c, ok := cs[p]
	if !ok {
		return nil, plain(fmt.Sprintf("Semper cannot disconnect %q this way.", p))
	}
	return c.Disconnect(ctx, p, botID)
}
