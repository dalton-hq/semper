package cli

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/dalton-hq/semper/internal/api"
	"github.com/dalton-hq/semper/internal/config"
	"github.com/dalton-hq/semper/internal/daemon"
	"github.com/dalton-hq/semper/internal/provider"
	"github.com/dalton-hq/semper/internal/provider/endpoint"
	"github.com/dalton-hq/semper/internal/provider/hermes"
	"github.com/dalton-hq/semper/internal/secrets"
)

// keychainFor is this Semper home's keychain: config.KeychainService for the
// default home, its own service for any other (DECISIONS 234).
func keychainFor(d Deps) *secrets.Keychain {
	return secrets.NewKeychain(config.KeychainServiceFor(config.ResolveHome(d.Getenv, d.UserHome), d.UserHome), d.Registry)
}

func newHermesCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "hermes",
		Short: "Connect Semper to Hermes Agent, on this computer or another machine",
		Long: "Hermes Agent (Nous Research) runs with its API server on, on this computer or on another machine behind https. " +
			"Semper reads every session of a profile and talks to it in its own. See docs/HERMES_API.md.",
	}
	cmd.AddCommand(newHermesConnectCmd(), newHermesDisconnectCmd(), newHermesStatusCmd())
	return cmd
}

// maxApprovalTimeout is the longest approvals.timeout Semper takes.
const maxApprovalTimeout = 24 * time.Hour

func newHermesConnectCmd() *cobra.Command {
	var baseURL, approvalTimeout string
	cmd := &cobra.Command{
		Use:   "connect [--url http://127.0.0.1:8642] [--approval-timeout 5m]",
		Short: "Check a Hermes API key and keep it in the keychain",
		Long: "Connect reads the API key from standard input (API_SERVER_KEY in ~/.hermes/.env, or the profile's .env), " +
			"checks it with Hermes, keeps it in the OS keychain and the address in config.toml. " +
			"The key is never a flag, so it stays out of your shell history. Connect again to change it. " +
			"For a Hermes on another machine, give its https address, such as the one tailscale serve gives you: " +
			"plain http works only on this computer, and the certificate must be one this computer trusts. " +
			"If you changed approvals.timeout in Hermes's config.yaml, pass it with --approval-timeout: Hermes does not tell Semper.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			d := depsFrom(cmd.Context())
			var timeout time.Duration
			if approvalTimeout != "" {
				t, err := time.ParseDuration(approvalTimeout)
				if err != nil || t < time.Second || t > maxApprovalTimeout {
					return plain("The approval timeout must be 1s to 24h, such as 5m: approvals.timeout in Hermes's config.yaml.")
				}
				timeout = t
			}
			fmt.Fprintln(cmd.ErrOrStderr(), "Paste the API key for Hermes (API_SERVER_KEY in ~/.hermes/.env), then press Enter:")
			line, err := bufio.NewReader(cmd.InOrStdin()).ReadString('\n')
			if err != nil && line == "" {
				return plain("Paste the API key: API_SERVER_KEY in ~/.hermes/.env.")
			}
			p, err := newHermesConnector(d).add(cmd.Context(), baseURL, strings.TrimSpace(line), timeout)
			if err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Connected Hermes (%s) at %s. The key is in your keychain.\n", p.ID, p.BaseURL)
			fmt.Fprintln(cmd.OutOrStdout(), "If Semper is running, restart it to start reading Hermes, or connect from Settings instead.")
			return nil
		},
	}
	cmd.Flags().StringVar(&baseURL, "url", hermes.DefaultURL, "where Hermes's API server listens: on this computer, or an https address on another machine")
	cmd.Flags().StringVar(&approvalTimeout, "approval-timeout", "", "the profile's approvals.timeout, if you changed it (default 5m)")
	return cmd
}

func newHermesDisconnectCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "disconnect",
		Short: "Forget the Hermes keys and addresses",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if _, err := newHermesConnector(depsFrom(cmd.Context())).Disconnect(cmd.Context(), hermes.ID, ""); err != nil {
				return err
			}
			fmt.Fprintln(cmd.OutOrStdout(), "Disconnected Hermes. Its keys are gone from your keychain; what Semper read stays in its history.")
			return nil
		},
	}
}

func newHermesStatusCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "status",
		Short: "Say which Hermes profiles are connected and whether they answer",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			d := depsFrom(cmd.Context())
			c := newHermesConnector(d)
			cfg, err := c.load()
			if err != nil {
				return err
			}
			if !cfg.Hermes.Configured() {
				fmt.Fprintln(cmd.OutOrStdout(), "Hermes is not connected. Run semper hermes connect.")
				return nil
			}
			for _, p := range cfg.Hermes.Profiles {
				state := "answers"
				hp, err := c.profile(p)
				if err == nil {
					_, err = hermes.Discover(cmd.Context(), hp.Endpoint, hp.Key, d.Registry)
					if err != nil {
						err = explainHermes(hp.Endpoint, err)
					}
				}
				if err != nil {
					state = err.Error()
				}
				fmt.Fprintf(cmd.OutOrStdout(), "%s at %s: %s\n", p.ID, p.BaseURL, state)
			}
			return nil
		},
	}
}

// hermesConnector connects Hermes profiles: it checks the key with Hermes,
// keeps it in the keychain and the address in config.toml (DECISIONS 059).
// The daemon uses it for ConnectProvider, so Settings and the CLI do the same.
type hermesConnector struct {
	d    Deps
	home string
	kc   *secrets.Keychain
}

func newHermesConnector(d Deps) hermesConnector {
	return hermesConnector{d: d, home: config.ResolveHome(d.Getenv, d.UserHome), kc: keychainFor(d)}
}

var _ daemon.Connector = hermesConnector{}

func (c hermesConnector) load() (config.Config, error) {
	return config.Load(config.File(c.home))
}

// add checks one profile and saves it. A profile at the same address keeps
// its conversation and, unless timeout is set, its approval timeout; a new
// one gets its own conversation.
func (c hermesConnector) add(ctx context.Context, baseURL, key string, timeout time.Duration) (config.HermesProfile, error) {
	ep, err := c.d.hermesEndpoint(baseURL)
	if err != nil {
		return config.HermesProfile{}, plain(hermes.RefusedAddress(err))
	}
	if key == "" {
		return config.HermesProfile{}, plain("Paste the API key: API_SERVER_KEY in ~/.hermes/.env.")
	}
	id, err := hermes.Discover(ctx, ep, key, c.d.Registry)
	if err != nil {
		return config.HermesProfile{}, explainHermes(ep, err)
	}
	cfg, err := c.load()
	if err != nil {
		return config.HermesProfile{}, err
	}
	p := config.HermesProfile{ID: id, BaseURL: ep.String()}
	var kept []config.HermesProfile
	for _, old := range cfg.Hermes.Profiles {
		switch {
		case old.BaseURL == p.BaseURL:
			if old.ID == p.ID {
				p.SessionID, p.ApprovalTimeout = old.SessionID, old.ApprovalTimeout
			}
		case old.ID == p.ID:
			return config.HermesProfile{}, plain(fmt.Sprintf("A Hermes profile named %s is already connected at %s. Disconnect it first.", old.ID, old.BaseURL))
		default:
			kept = append(kept, old)
		}
	}
	if timeout > 0 {
		p.ApprovalTimeout = int(timeout / time.Second)
	}
	if p.SessionID == "" {
		b := make([]byte, 4)
		if _, err := rand.Read(b); err != nil {
			return config.HermesProfile{}, err
		}
		p.SessionID = "semper-" + hex.EncodeToString(b)
	}
	if err := c.kc.Set(config.HermesKeyPrefix+p.ID, key); err != nil {
		return config.HermesProfile{}, plain("Semper could not save the key in your keychain: " + c.d.Registry.Scrub(err.Error()))
	}
	cfg.Hermes.Profiles = append(kept, p)
	if err := config.Save(config.File(c.home), cfg); err != nil {
		return config.HermesProfile{}, err
	}
	return p, nil
}

// explainHermes says in one sentence why Hermes could not be connected, and
// what to do.
func explainHermes(ep endpoint.Endpoint, err error) error {
	var cert *provider.CertificateError
	switch {
	case errors.Is(err, provider.ErrAuthExpired):
		return plain("Hermes refused the key. Use API_SERVER_KEY from ~/.hermes/.env (or the profile's .env).")
	case errors.As(err, &cert):
		return plain(fmt.Sprintf("Semper did not send the key to Hermes at %s: %s. "+
			"Use a certificate this computer trusts, such as the one tailscale serve or Caddy gets for you.", ep, cert.Problem))
	case errors.Is(err, hermes.ErrRedirect):
		return plain(fmt.Sprintf("Hermes at %s answered with a redirect, which Semper never follows. Use the address of Hermes's API server itself.", ep))
	case (errors.Is(err, provider.ErrUnavailable) || errors.Is(err, provider.ErrRateLimited)) && ep.Remote():
		return plain(fmt.Sprintf("Semper cannot reach Hermes at %s. Check that the machine is up and that tailscale serve or your reverse proxy points at Hermes's API server.", ep))
	case errors.Is(err, provider.ErrUnavailable), errors.Is(err, provider.ErrRateLimited):
		return plain(fmt.Sprintf("Semper cannot reach Hermes at %s. Start it with hermes gateway, with API_SERVER_ENABLED=true in ~/.hermes/.env.", ep))
	}
	return plain(fmt.Sprintf("Hermes at %s answered in a way Semper does not understand. Check that it is Hermes's API server.", ep))
}

// profile reads one saved profile's key from the keychain.
func (c hermesConnector) profile(p config.HermesProfile) (hermes.Profile, error) {
	ep, err := c.d.hermesEndpoint(p.BaseURL)
	if err != nil {
		return hermes.Profile{}, plain(fmt.Sprintf("The Hermes address for %s in config.toml is not one Semper sends a key to. Connect Hermes again.", p.ID))
	}
	key, err := c.kc.Get(config.HermesKeyPrefix + p.ID)
	if errors.Is(err, secrets.ErrNotFound) {
		return hermes.Profile{}, plain(fmt.Sprintf("The key for %s is not in your keychain. Connect Hermes again.", p.ID))
	}
	if err != nil {
		return hermes.Profile{}, plain("Semper could not read the Hermes key from your keychain: " + c.d.Registry.Scrub(err.Error()))
	}
	return hermes.Profile{ID: p.ID, Endpoint: ep, Key: key, SessionID: p.SessionID,
		ApprovalTimeout: time.Duration(p.ApprovalTimeout) * time.Second}, nil
}

// spec builds the provider from every saved profile.
func (c hermesConnector) spec(ctx context.Context) (*daemon.ProviderSpec, error) {
	cfg, err := c.load()
	if err != nil {
		return nil, err
	}
	if !cfg.Hermes.Configured() {
		return nil, nil
	}
	var profiles []hermes.Profile
	for _, p := range cfg.Hermes.Profiles {
		hp, err := c.profile(p)
		if err != nil {
			return nil, err
		}
		profiles = append(profiles, hp)
	}
	a := hermes.New(profiles, hermes.Options{Registry: c.d.Registry, Logger: c.d.logger()})
	first, cancel := context.WithTimeout(ctx, c.d.firstAnswer())
	defer cancel()
	if err := a.Connect(first); err != nil {
		// Hermes may not be running yet: Semper starts anyway and shows it as degraded.
		c.d.logger().Warn("Hermes did not answer at start; Semper keeps trying", "err", err)
	}
	return &daemon.ProviderSpec{Provider: a, CredentialSource: "keychain", Address: cfg.Hermes.Profiles[0].BaseURL}, nil
}

// Connect is ConnectProvider: check and save the profile, then hand the
// daemon every profile to run.
func (c hermesConnector) Connect(ctx context.Context, req api.ConnectRequest) (daemon.ProviderSpec, error) {
	if req.Provider != hermes.ID {
		return daemon.ProviderSpec{}, plain(fmt.Sprintf("Semper cannot connect %q this way.", req.Provider))
	}
	if _, err := c.add(ctx, req.BaseURL, req.APIKey, 0); err != nil {
		return daemon.ProviderSpec{}, err
	}
	spec, err := c.spec(ctx)
	if err != nil {
		return daemon.ProviderSpec{}, err
	}
	return *spec, nil
}

// Disconnect forgets every Hermes profile's key and address. Nothing of
// Hermes is left to run.
func (c hermesConnector) Disconnect(_ context.Context, p provider.ID, _ string) (*daemon.ProviderSpec, error) {
	if p != hermes.ID {
		return nil, plain(fmt.Sprintf("Semper cannot disconnect %q this way.", p))
	}
	cfg, err := c.load()
	if err != nil {
		return nil, err
	}
	for _, hp := range cfg.Hermes.Profiles {
		if err := c.kc.Delete(config.HermesKeyPrefix + hp.ID); err != nil && !errors.Is(err, secrets.ErrNotFound) {
			return nil, plain("Semper could not remove the Hermes key from your keychain: " + c.d.Registry.Scrub(err.Error()))
		}
	}
	cfg.Hermes = config.Hermes{}
	return nil, config.Save(config.File(c.home), cfg)
}

// loadHermes returns the connected Hermes as a provider to run, or nil when
// Hermes is not connected.
func loadHermes(ctx context.Context, d Deps) (*daemon.ProviderSpec, error) {
	return newHermesConnector(d).spec(ctx)
}
