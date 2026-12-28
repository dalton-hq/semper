package cli

import (
	"path/filepath"

	"github.com/dalton-hq/semper/internal/config"
	"github.com/dalton-hq/semper/internal/ident"
	"github.com/dalton-hq/semper/internal/siteicon"
)

// whyNoIconsDemo is what the demo says instead of fetching: --provider mock
// contacts nothing outside this computer, so its links show the glyph.
const whyNoIconsDemo = "The demo shows no site icons: it asks no site for anything."

// siteIcons is the daemon's site icon fetcher (DECISIONS 195): on unless
// config.toml turned it off, its cache in the home folder, its switch kept in
// config.toml. The demo never fetches.
func siteIcons(d Deps, home string, demo bool) (*siteicon.Service, error) {
	o := siteicon.Options{
		Dir:       filepath.Join(home, siteicon.DirName),
		Enabled:   true,
		UserAgent: ident.UserAgent(version),
		Now:       d.Now,
		Logger:    d.logger(),
	}
	if demo {
		o.NoFetch = whyNoIconsDemo
		o.Dir = ""
		return siteicon.New(o), nil
	}
	path := config.File(home)
	cfg, err := config.Load(path)
	if err != nil {
		return nil, err
	}
	o.Enabled = cfg.SiteIcons.On()
	o.Save = func(on bool) error {
		cfg, err := config.Load(path)
		if err != nil {
			return err
		}
		cfg.SiteIcons.Off = !on
		return config.Save(path, cfg)
	}
	return siteicon.New(o), nil
}
