package cli

import (
	"context"
	"errors"
	"testing"

	"github.com/dalton-hq/semper/internal/config"
	"github.com/dalton-hq/semper/internal/siteicon"
)

func TestSiteIconsFollowTheConfig(t *testing.T) {
	home := t.TempDir()
	d := Deps{}.fill()
	icons, err := siteIcons(d, home, false)
	if err != nil {
		t.Fatal(err)
	}
	if s := icons.Status(); !s.Enabled || s.WhyNot != "" {
		t.Fatalf("a fresh home: %+v, want on", s)
	}
	if err := config.Save(config.File(home), config.Config{Claude: config.Claude{Connected: true}}); err != nil {
		t.Fatal(err)
	}
	if _, err := icons.SetEnabled(false); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Load(config.File(home))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.SiteIcons.On() || !cfg.Claude.Connected {
		t.Errorf("config after off = %+v", cfg)
	}
	again, err := siteIcons(d, home, false)
	if err != nil {
		t.Fatal(err)
	}
	if again.Status().Enabled {
		t.Error("a restart forgot the switch was off")
	}
	// Off: no site is asked.
	if _, err := again.Icon(context.Background(), "example.com"); !errors.Is(err, siteicon.ErrOff) {
		t.Errorf("err = %v, want ErrOff", err)
	}
}

func TestSiteIconsNeverFetchInTheDemo(t *testing.T) {
	icons, err := siteIcons(Deps{}.fill(), t.TempDir(), true)
	if err != nil {
		t.Fatal(err)
	}
	if s := icons.Status(); s.WhyNot != whyNoIconsDemo || !s.Enabled {
		t.Errorf("demo: %+v", s)
	}
	if _, err := icons.Icon(context.Background(), "example.com"); !errors.Is(err, siteicon.ErrOff) {
		t.Errorf("err = %v, want ErrOff", err)
	}
}
