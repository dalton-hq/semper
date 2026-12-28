package cli

import (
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

	"github.com/dalton-hq/semper/internal/api"
	"github.com/dalton-hq/semper/internal/askmodel/askmock"
	"github.com/dalton-hq/semper/internal/config"
	"github.com/dalton-hq/semper/internal/daemon"
	"github.com/dalton-hq/semper/internal/devices"
	"github.com/dalton-hq/semper/internal/provider"
	"github.com/dalton-hq/semper/internal/provider/claude"
	"github.com/dalton-hq/semper/internal/provider/claudedesktop"
	"github.com/dalton-hq/semper/internal/provider/connector"
	"github.com/dalton-hq/semper/internal/provider/hermes"
	"github.com/dalton-hq/semper/internal/provider/routines"
	"github.com/dalton-hq/semper/internal/usage"
)

// viteURL is where `make dev` runs the Vite dev server. "localhost", not
// 127.0.0.1: Vite may listen on IPv6 only.
const viteURL = "http://localhost:5173"

// scenarios are what --provider mock plays: "demo" is one agent
// from each of the connector's makers, Claude Duet, OpenAI dots, Meta Muse and
// Rakazo, a Grok Bot agent in official mode, a Hermes profile, Claude's agents
// and Claude Desktop's tasks, and the Semper side a person would have made (a
// deadline, a saved group, a star); "bots" is what Semper supports now, three
// Grok Bot agents in official mode, two Hermes profiles, a bot made in Semper
// and a script (DECISIONS 304, 405); "hermes" is the Hermes profile alone;
// "claude" is Claude Managed Agents with two Claude Code routines.
// "lab" is the local lab's scratch Semper (DECISIONS 235), and "show" the
// lab's showcase, whose other platforms the pulse plays from outside
// (DECISIONS 250), both only in lab mode.
var scenarios = map[string]bool{"demo": true, "hermes": true, "claude": true, "bots": true, "lab": true, "show": true}

func newServeCmd() *cobra.Command {
	var (
		providerName, scenario string
		// No provider is set up: serve starts anyway and says how to connect one.
		nothing bool
		port    int
		dev     bool
		// The demo's Ask Semper answers with the fake model (DECISIONS 159).
		askFake bool
		// The demo starts with no model, on a computer with a made-up Codex
		// (DECISIONS 395): found in one of daemon.CodexDemoStates.
		codexFake string
		// The device door's port (DECISIONS 222).
		devicePort int
	)
	cmd := &cobra.Command{
		Use:   "serve [--provider mock] [--scenario demo|bots|hermes|claude] [--port 7724] [--dev]",
		Short: "Run Semper and serve the app on 127.0.0.1",
		Long: "Serve runs the daemon: it reads your agents, keeps the history and serves the app. " +
			"It reads Hermes Agent and Claude once you connect them in Settings, or with " +
			"semper hermes connect, semper claude connect and semper claude routine add. " +
			"Claude Duet, OpenAI dots, Meta Muse and Grok Bot report to it once you set them up in Settings. " +
			"With --provider mock it runs a demo with fake agents and contacts no provider. " +
			"Run semper open to sign in to the app.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			d := depsFrom(cmd.Context())
			ctx := cmd.Context()
			if providerName != "" && providerName != "mock" {
				return plain(fmt.Sprintf("Unknown provider %q. Use mock for the demo, or leave --provider out.", providerName))
			}
			if scenario != "" && providerName != "mock" {
				return plain("--scenario works only with --provider mock.")
			}
			if askFake && providerName != "mock" {
				return plain("--ask-model-fake works only with --provider mock.")
			}
			if codexFake != "" {
				switch {
				case providerName != "mock":
					return plain("--codex-fake works only with --provider mock.")
				case askFake:
					return plain("Use --codex-fake or --ask-model-fake, not both.")
				case !slices.Contains(daemon.CodexDemoStates, codexFake):
					return plain(fmt.Sprintf("Unknown state %q for --codex-fake. Use %s.", codexFake, strings.Join(daemon.CodexDemoStates, ", ")))
				}
			}
			if scenario == "" {
				scenario = "demo"
			}
			if !scenarios[scenario] {
				return plain(fmt.Sprintf("Unknown scenario %q. Use demo, bots, hermes or claude.", scenario))
			}
			lm, err := labMode(d, providerName, scenario)
			if err != nil {
				return err
			}

			home := config.ResolveHome(d.Getenv, d.UserHome)
			o := daemon.Options{
				DBPath: filepath.Join(home, "semper.db"), SocketPath: filepath.Join(home, "semper.sock"),
				Port: port, Logger: d.logger(), Version: Version(),
				// Phones pair with semper pair or Settings, Devices. The door's
				// key is made at the first pairing (DECISIONS 222).
				Devices: &daemon.DeviceOptions{KeyPath: filepath.Join(home, "device-door.key"), Port: devicePort},
			}
			o.OwnBots = ownBots(home, d.UserHome, os.Executable, d.logger())
			if d.devicesOnLoopback {
				o.Devices.Host = "127.0.0.1"
				o.Devices.Addresses = func(port int) []string { return []string{fmt.Sprintf("127.0.0.1:%d", port)} }
			}
			if dev {
				o.DevURL = viteURL
			}

			if lm != nil {
				done, err := labOptions(ctx, d, home, lm, &o, devicePort, scenario)
				if err != nil {
					return err
				}
				defer done()
			} else if providerName == "mock" {
				// The demo gets a throwaway database: fake agents never mix with real history.
				tmp, err := os.MkdirTemp("", "semper-demo")
				if err != nil {
					return err
				}
				defer os.RemoveAll(tmp)
				o.DBPath = filepath.Join(tmp, "semper.db")
				o.Devices.KeyPath = filepath.Join(tmp, "device-door.key")
				o.Demo = true
				// The demo has no key: its Ask Semper answers by rules and says a
				// model answers once set up, or uses the fake model when asked.
				o.AskModels = demoAskModels{}
				if askFake {
					fake := askmock.New()
					defer fake.Close()
					o.AskModels = fakeAskModels{url: fake.URL(), reg: d.Registry}
				}
				// Bots of your own, with a made-up model and tracker (DECISIONS 339).
				own, closeOwn, err := daemon.SemperBotsDemo(personZone(d.Getenv, os.Readlink), scenario == "bots" && codexFake == "")
				if err != nil {
					return err
				}
				defer closeOwn()
				if codexFake != "" {
					demo := daemon.NewCodexDemo(codexFake)
					o.AskModels, own.Models, own.Note = demo, demo, daemon.CodexDemoNote
				}
				o.SemperBots = own
				// Hooks with a made-up mailbox on this computer (DECISIONS 218).
				hooks, closeHooks, err := daemon.HooksDemo()
				if err != nil {
					return err
				}
				defer closeHooks()
				o.Hooks = hooks
				if scenario == "demo" {
					// Official mode with a made-up key and scout, an agent that
					// reports through Semper's MCP server (DECISIONS 175).
					o.Official = daemon.OfficialDemo(ctx, d.logger())
					o.Seed = daemon.DemoSeed(d.Now, personZone(d.Getenv, os.Readlink))
				}
				if scenario == "bots" {
					o.Official = daemon.BotsDemo(ctx, d.logger())
					o.Seed = daemon.BotsSeed()
				}
				if scenario == "claude" || scenario == "demo" {
					c, cm, err := daemon.NewClaudeMock(ctx, d.Now())
					if err != nil {
						return fmt.Errorf("start the Claude mock: %w", err)
					}
					defer cm.Close()
					o.Providers = append(o.Providers, daemon.ProviderSpec{Provider: c, CredentialSource: "mock", Address: cm.URL()})
					// Claude Desktop's local tasks, from a fake Claude folder in the demo's temp dir.
					dir := filepath.Join(tmp, "claude")
					if err := claudedesktop.WriteDemo(dir, d.Now()); err != nil {
						return fmt.Errorf("write the Claude Desktop demo: %w", err)
					}
					o.Providers = append(o.Providers, daemon.ProviderSpec{
						Provider: claudedesktop.New(claudedesktop.Options{FS: os.DirFS(dir), Dir: dir}), CredentialSource: "mock", Address: dir})
				}
				if scenario == "claude" {
					r, rm, err := daemon.NewRoutinesMock()
					if err != nil {
						return fmt.Errorf("start the routines mock: %w", err)
					}
					defer rm.Close()
					o.Providers = append(o.Providers, daemon.ProviderSpec{Provider: r, CredentialSource: "mock", Address: rm.URL()})
				} else {
					mock := daemon.NewHermesMock
					if scenario == "bots" {
						mock = daemon.NewHermesBotsMock
					}
					h, hm, err := mock(ctx, d.Now())
					if err != nil {
						return fmt.Errorf("start the Hermes mock: %w", err)
					}
					defer hm.Close()
					o.Providers = append(o.Providers, daemon.ProviderSpec{Provider: h, CredentialSource: "mock", Address: hm.URL()})
				}
			} else {
				run, later := savedPlatforms(ctx, d)
				o.Providers = append(o.Providers, run...)
				o.Pending = append(o.Pending, later...)
				// Nothing connected yet: start anyway, so Settings can connect a provider.
				off, err := newOfficialStore(d).Load()
				if err != nil {
					return err
				}
				conn, err := newConnectorStore(d).Load()
				if err != nil {
					return err
				}
				nothing = len(o.Providers) == 0 && len(o.Pending) == 0 && !off.On && len(conn.On) == 0
				o.Connector = newConnectors(d)
				models := newAskModels(d)
				o.AskModels = models
				// The bots Semper runs itself think with the same model (DECISIONS 340).
				o.SemperBots = &daemon.SemperBotsOptions{Models: models, Secrets: keychainFor(d), Registry: d.Registry, Zone: personZone(d.Getenv, os.Readlink)}
				// Grok Bot's official mode, the one way to connect it (DECISIONS 175).
				// The Semper connector for Claude Duet, OpenAI dots, Meta Muse, Rakazo
				// and other MCP agents shares its door (DECISIONS 198), public through the Semper
				// relay by default, or the person's own Funnel (DECISIONS 228);
				// through Semper's own Cloudflare tunnel while the relay is not
				// live (DECISIONS 282).
				o.Official = &daemon.OfficialOptions{Store: newOfficialStore(d), Version: version,
					Connector: &daemon.MCPConnectorOptions{Store: newConnectorStore(d), Relay: &daemon.RelayOptions{},
						Tunnel: &daemon.TunnelOptions{Home: home}}}
				// Hooks (DECISIONS 218): mailboxes in config.toml, secrets in the keychain.
				cfg, err := config.Load(config.File(home))
				if err != nil {
					return err
				}
				o.Hooks = &daemon.HooksOptions{Store: newHooksStore(d), Port: cfg.Hooks.DoorPort()}
				o.SendAllowed = sendGuardrail(channel, d.Getenv)
			}

			// Whether a newer Semper is out (DECISIONS 157): the daemon asks,
			// so the app, the browser and semper doctor all know.
			vc, err := versionChecker(d, home, providerName == "mock")
			if err != nil {
				return err
			}
			o.Versions = vc

			// Links' site icons (DECISIONS 195): fetched by the daemon, kept in the home folder.
			icons, err := siteIcons(d, home, providerName == "mock")
			if err != nil {
				return err
			}
			o.SiteIcons = icons

			if err := os.MkdirAll(home, 0o700); err != nil {
				return fmt.Errorf("make the Semper home: %w", err)
			}
			if err := os.Chmod(home, 0o700); err != nil {
				return fmt.Errorf("make the Semper home private: %w", err)
			}
			o.UsageWhere = usageWhere(d, home, o.Providers, o.DBPath)
			out := cmd.OutOrStdout()
			o.Ready = func(base string) {
				for _, l := range readyLines(providerName, o.Lab, o.SendAllowed != nil, nothing, base) {
					fmt.Fprintln(out, l)
				}
			}
			o.Rebuilding = rebuildLines(out, d.Now)
			err = daemon.Run(ctx, o)
			switch {
			case errors.Is(err, daemon.ErrAlreadyRunning):
				return plain("Semper is already running. Run semper open to sign in.")
			case err != nil:
				return err
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&providerName, "provider", "", "mock runs the demo with fake agents; leave it out to run yours")
	cmd.Flags().StringVar(&scenario, "scenario", "", "the mock's script (with --provider mock): demo (one agent on each platform: Claude Duet, OpenAI dots, Meta Muse, Rakazo, Grok Bot, Hermes, Claude and Claude Desktop), bots (three Grok Bot agents, two Hermes ones, a bot made in Semper and a script), hermes, claude (Managed Agents, routines and Claude Desktop local tasks), lab (the local lab's scratch Semper, only in lab mode: make lab), or show (the lab with every platform's stand-in on, only in lab mode: make lab-show)")
	cmd.Flags().IntVar(&port, "port", daemon.DefaultPort, "the port on 127.0.0.1")
	cmd.Flags().IntVar(&devicePort, "device-port", devices.DefaultPort, "the port paired phones reach, on your home network and tailnet only; open only while a device is paired or a pairing is open")
	cmd.Flags().BoolVar(&dev, "dev", false, "serve pages from the Vite dev server on 5173")
	cmd.Flags().BoolVar(&askFake, "ask-model-fake", false, "with --provider mock: Ask Semper answers with a fake model on this computer, to see the whole path (no real model, no key)")
	cmd.Flags().StringVar(&codexFake, "codex-fake", "", "with --provider mock: start with no model, on a computer with a made-up Codex, to see how it is found and turned on: "+strings.Join(daemon.CodexDemoStates, ", ")+" (no real Codex, no account)")
	cmd.Flags().Lookup("codex-fake").NoOptDefVal = daemon.CodexDemoStates[0]
	return cmd
}

func newOpenCmd() *cobra.Command {
	var printOnly bool
	cmd := &cobra.Command{
		Use:   "open",
		Short: "Sign in to the running Semper in your browser",
		Long: "Open asks the running Semper for a one-time sign-in link (valid 60 s, once) and opens it. " +
			"With --print it writes only the link and opens nothing: the desktop app signs in this way on Windows.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			d := depsFrom(cmd.Context())
			home := config.ResolveHome(d.Getenv, d.UserHome)
			link, err := daemon.RequestSignIn(cmd.Context(), filepath.Join(home, "semper.sock"))
			if errors.Is(err, daemon.ErrNotRunning) {
				return plain("Semper is not running. Start it with semper serve.")
			}
			if err != nil {
				return err
			}
			if printOnly {
				_, err := fmt.Fprintln(cmd.OutOrStdout(), link)
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Opening %s\n", link)
			if err := d.OpenBrowser(link); err != nil {
				fmt.Fprintln(cmd.ErrOrStderr(), "Could not open a browser. Open the link above within 60 s.")
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&printOnly, "print", false, "write only the link, and open no browser")
	return cmd
}

// browserCommand is the command that opens url in the OS's default browser.
// On Windows it is rundll32, not cmd /c start, which would cut the link at
// its first &.
func browserCommand(goos, url string) (string, []string) {
	switch goos {
	case "darwin":
		return "open", []string{url}
	case "windows":
		return "rundll32", []string{"url.dll,FileProtocolHandler", url}
	default:
		return "xdg-open", []string{url}
	}
}

// openBrowser opens a URL with the OS's default browser.
func openBrowser(goos string) func(string) error {
	return func(url string) error {
		name, args := browserCommand(goos, url)
		c := exec.Command(name, args...)
		if err := c.Start(); err != nil {
			return err
		}
		go c.Wait()
		return nil
	}
}

// savedPlatforms are the platforms an earlier connection saved: those that can run, and those that cannot start now, because a key is
// gone from the keychain or the keychain says no. Each of the second kind
// says why in its own row and starts on Retry or a new key. One platform
// never keeps Semper from starting (DECISIONS 319).
func savedPlatforms(ctx context.Context, d Deps) (run []daemon.ProviderSpec, later []daemon.PendingSpec) {
	cc := newClaudeConnector(d)
	for _, p := range []struct {
		id     provider.ID
		source string
		load   func(context.Context) (*daemon.ProviderSpec, error)
	}{
		{hermes.ID, "keychain", func(ctx context.Context) (*daemon.ProviderSpec, error) { return loadHermes(ctx, d) }},
		{claude.ID, "keychain", cc.agentsSpec},
		{routines.ID, "keychain", func(context.Context) (*daemon.ProviderSpec, error) { return cc.routinesSpec() }},
		// Claude Desktop's local tasks, when the person turned them on.
		{claudedesktop.ID, "local-files", newDesktopConnector(d).spec},
	} {
		spec, err := p.load(ctx)
		switch {
		case err != nil:
			later = append(later, daemon.PendingSpec{ID: p.id, CredentialSource: p.source,
				Open: func(ctx context.Context) (daemon.ProviderSpec, error) {
					spec, err := p.load(ctx)
					if err != nil {
						return daemon.ProviderSpec{}, err
					}
					if spec == nil {
						return daemon.ProviderSpec{}, plain("It is not set up any more. Connect it again.")
					}
					return *spec, nil
				}})
		case spec != nil:
			run = append(run, *spec)
		}
	}
	return run, later
}

// readyLines is what serve prints once it listens. In a dev build that limits
// sends, it says how to allow an agent: the app's words leave that out.
func readyLines(providerName, lab string, guarded, nothing bool, base string) []string {
	var lines []string
	if nothing {
		lines = append(lines, "Nothing is connected yet. Connect your agents in Settings, or Hermes Agent and Claude with semper hermes connect and semper claude connect. Or make a bot of your own in the app.")
	}
	switch {
	case lab != "":
		lines = append(lines, lab)
	case providerName == "mock":
		lines = append(lines, "Demo mode: fake agents, nothing touches a real provider.")
	}
	if guarded {
		lines = append(lines, "Dev build: for agents on other platforms, sends and answers go only to those in SEMPER_DEV_SEND_BOTS (the part of an agent's id after the colon), or to all with SEMPER_ALLOW_SEND=1.")
	}
	return append(lines, fmt.Sprintf("Semper is running at %s. Run semper open in another terminal to sign in.", base))
}

// sendGuardrail is the dev guardrail (DECISIONS 016, 054). In a dev build, a
// send or an answer to a real agent goes through only when the agent is listed
// in SEMPER_DEV_SEND_BOTS, or when SEMPER_ALLOW_SEND=1: building and testing never
// message a real agent by accident. The bots that live in this Semper, your
// own scripts and those made in it, are left alone (368). A release build (the installed app) has no
// guardrail, nil: every send and answer still needs your click, with Undo.
//
// The refusal reaches the app as is, so it says what to do in plain words.
// How to allow an agent is in the daemon's log and in ARCHITECTURE.
func sendGuardrail(channel string, getenv func(string) string) func(provider.ID, string) error {
	if channel == "release" {
		return nil
	}
	return func(p provider.ID, botID string) error {
		if p == connector.LocalID || p == api.SemperProvider || getenv("SEMPER_ALLOW_SEND") == "1" {
			return nil
		}
		for _, id := range strings.Split(getenv("SEMPER_DEV_SEND_BOTS"), ",") {
			if id = strings.TrimSpace(id); id != "" && id == botID {
				return nil
			}
		}
		app := map[provider.ID]string{"hermes": "Hermes", "claude": "Claude", "claude-routines": "Claude Code",
			"grokbot-official": "Grok Bot", "claude-duet": "Claude Duet", "openai-dots": "ChatGPT", "meta-muse": "Muse", "rakazo": "Rakazo", "mcp-agent": "your agent's own app"}[p]
		if app == "" {
			app = "its own app"
		}
		return errors.New("this dev build sends only to the agents you allow. Send it from the Semper app or in " + app)
	}
}

// usageWhere is where this Semper keeps its things, for Settings, Usage to
// name them instead of the defaults (DECISIONS 272): its home, its keychain
// service (each home its own, DECISIONS 234), and Claude's folder: the one a
// running Claude Desktop reads, else config.toml's, CLAUDE_CONFIG_DIR's or
// ~/.claude; and the database's folder when it is not the home (the demo's).
// The hooks port the daemon takes from its hooks options.
func usageWhere(d Deps, home string, specs []daemon.ProviderSpec, dbPath string) usage.Where {
	cfg, err := config.Load(config.File(home))
	if err != nil {
		cfg = config.Config{} // a config serve cannot read names the defaults; serve says why elsewhere
	}
	claude := cfg.ClaudeDesktop.ClaudeDir(d.Getenv, d.UserHome)
	for _, s := range specs {
		if s.Provider != nil && s.Provider.ID() == claudedesktop.ID && s.Address != "" {
			claude = s.Address
		}
	}
	w := usage.Where{Home: tilde(home, d.UserHome), Keychain: config.KeychainServiceFor(home, d.UserHome), ClaudeDir: tilde(claude, d.UserHome)}
	if dir := filepath.Dir(dbPath); dbPath != "" && dir != filepath.Clean(home) {
		w.Data = tilde(dir, d.UserHome) // the demo's throwaway database
	}
	return w
}

// rebuildLines says how far the rebuild of the history is, at most once a
// second. The desktop app reads these lines in the log to say why it waits
// (apps/desktop/src/start.ts): change both together (DECISIONS 323).
func rebuildLines(out io.Writer, now func() time.Time) func(done, of int) {
	var last time.Time
	return func(done, of int) {
		if t := now(); done == 0 || done >= of || t.Sub(last) >= time.Second {
			last = t
			fmt.Fprintf(out, "Updating your history: %d of %d. This happens once after an update.\n", done, of)
		}
	}
}
