package cli

import (
	"context"
	"fmt"
	"os"

	"github.com/dalton-hq/semper/internal/api"
	"github.com/dalton-hq/semper/internal/config"
	"github.com/dalton-hq/semper/internal/daemon"
	"github.com/dalton-hq/semper/internal/provider"
	"github.com/dalton-hq/semper/internal/provider/appbundle"
	"github.com/dalton-hq/semper/internal/provider/claudedesktop"
)

// desktopConnector turns Claude Desktop's local tasks on and off (DECISIONS
// 087). Turning them on keeps nothing secret: config.toml says it is on and,
// when set, where Claude's folder is.
type desktopConnector struct {
	d    Deps
	home string
}

func newDesktopConnector(d Deps) desktopConnector {
	return desktopConnector{d: d, home: config.ResolveHome(d.Getenv, d.UserHome)}
}

var _ daemon.Connector = desktopConnector{}

// spec is the provider to run, or nil while it is off.
func (c desktopConnector) spec(ctx context.Context) (*daemon.ProviderSpec, error) {
	cfg, err := config.Load(config.File(c.home))
	if err != nil {
		return nil, err
	}
	if !cfg.ClaudeDesktop.Configured() {
		return nil, nil
	}
	return c.open(ctx, cfg.ClaudeDesktop)
}

func (c desktopConnector) open(ctx context.Context, cd config.ClaudeDesktop) (*daemon.ProviderSpec, error) {
	dir := cd.ClaudeDir(c.d.Getenv, c.d.UserHome)
	bundles := claudedesktop.DefaultAppBundles(c.d.GOOS, c.d.UserHome)
	a := claudedesktop.New(claudedesktop.Options{FS: os.DirFS(dir), Dir: dir, AppVersion: func() string { return appbundle.Version(bundles...) }})
	if err := a.Connect(ctx); err != nil {
		return nil, plain(fmt.Sprintf("Semper cannot read Claude's folder at %s. Is Claude Desktop installed? Set another folder as dir under [claude_desktop] in config.toml.", dir))
	}
	return &daemon.ProviderSpec{Provider: a, CredentialSource: "local-files", Address: dir}, nil
}

// Connect turns the local tasks on: Semper checks it can read the folder,
// then saves the choice.
func (c desktopConnector) Connect(ctx context.Context, req api.ConnectRequest) (daemon.ProviderSpec, error) {
	if req.Provider != claudedesktop.ID {
		return daemon.ProviderSpec{}, plain(fmt.Sprintf("Semper cannot connect %q this way.", req.Provider))
	}
	cfg, err := config.Load(config.File(c.home))
	if err != nil {
		return daemon.ProviderSpec{}, err
	}
	spec, err := c.open(ctx, cfg.ClaudeDesktop)
	if err != nil {
		return daemon.ProviderSpec{}, err
	}
	cfg.ClaudeDesktop.Enabled = true
	if err := config.Save(config.File(c.home), cfg); err != nil {
		return daemon.ProviderSpec{}, err
	}
	return *spec, nil
}

// Disconnect turns them off. What Semper read stays in its history.
func (c desktopConnector) Disconnect(_ context.Context, p provider.ID, _ string) (*daemon.ProviderSpec, error) {
	if p != claudedesktop.ID {
		return nil, plain(fmt.Sprintf("Semper cannot disconnect %q this way.", p))
	}
	cfg, err := config.Load(config.File(c.home))
	if err != nil {
		return nil, err
	}
	cfg.ClaudeDesktop.Enabled = false
	return nil, config.Save(config.File(c.home), cfg)
}
