package cli

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"google.golang.org/protobuf/types/known/timestamppb"

	semperv1 "github.com/dalton-hq/semper/gen/semper/v1"
	"github.com/dalton-hq/semper/internal/config"
	"github.com/dalton-hq/semper/internal/versioncheck"
)

// withVersion links a version into the binary for one test.
func withVersion(t *testing.T, v string) {
	t.Helper()
	old := version
	version = v
	t.Cleanup(func() { version = old })
}

func TestVersionCheckerFollowsTheConfig(t *testing.T) {
	withVersion(t, "0.1.0")
	home := t.TempDir()
	d := Deps{Executable: func() (string, error) { return "/opt/homebrew/Cellar/semper/0.1.0/bin/semper", nil }}.fill()

	vc, err := versionChecker(d, home, false)
	if err != nil {
		t.Fatal(err)
	}
	if s := vc.Status(); !s.Enabled || s.WhyNot != "" || s.Version != "0.1.0" || !s.Release || s.UpdateCommand != "brew upgrade semper" {
		t.Fatalf("a fresh home: %+v, want on, and Homebrew's line", s)
	}
	// The switch is kept in config.toml, beside what else is there.
	if err := config.Save(config.File(home), config.Config{Claude: config.Claude{Connected: true}}); err != nil {
		t.Fatal(err)
	}
	if _, err := vc.SetEnabled(false); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Load(config.File(home))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.VersionCheck.On() || !cfg.Claude.Connected {
		t.Errorf("config after off = %+v", cfg)
	}
	again, err := versionChecker(d, home, false)
	if err != nil {
		t.Fatal(err)
	}
	if again.Status().Enabled {
		t.Error("a restart forgot the switch was off")
	}
}

func TestVersionCheckerNeverAsksInTheDemo(t *testing.T) {
	withVersion(t, "0.1.0")
	vc, err := versionChecker(Deps{}.fill(), t.TempDir(), true)
	if err != nil {
		t.Fatal(err)
	}
	if s := vc.Status(); s.WhyNot != whyNotDemo {
		t.Errorf("demo: %+v", s)
	}
}

func TestVersionLine(t *testing.T) {
	now := time.Date(2026, 12, 15, 9, 0, 0, 0, time.Local)
	checked := timestamppb.New(time.Date(2026, 12, 15, 8, 0, 0, 0, time.Local))
	tests := []struct {
		name        string
		st          *semperv1.VersionStatus
		level, line string
	}{
		{"a newer release", &semperv1.VersionStatus{Version: "0.1.0", ReleaseBuild: true, CheckEnabled: true, CheckedAt: checked,
			Newer: &semperv1.NewRelease{Version: "0.1.1", Name: "Calmer Inbox", Url: versioncheck.ReleasePage}},
			"info", "Semper 0.1.1 is out (Calmer Inbox). This is 0.1.0. Download it at https://github.com/dalton-hq/semper/releases/latest"},
		{"a newer release named as its tag", &semperv1.VersionStatus{Version: "0.1.0", ReleaseBuild: true, CheckEnabled: true, CheckedAt: checked,
			Newer: &semperv1.NewRelease{Version: "0.1.1", Name: "v0.1.1", Url: versioncheck.ReleasePage}},
			"info", "Semper 0.1.1 is out. This is 0.1.0. Download it at https://github.com/dalton-hq/semper/releases/latest"},
		{"a newer release, and the line that installs it", &semperv1.VersionStatus{Version: "0.1.0", ReleaseBuild: true, CheckEnabled: true, CheckedAt: checked,
			Newer: &semperv1.NewRelease{Version: "0.1.1", Url: versioncheck.ReleasePage}, UpdateCommand: "semper update"},
			"info", "Semper 0.1.1 is out. This is 0.1.0. Update it with: semper update"},
		{"current", &semperv1.VersionStatus{Version: "0.1.1", ReleaseBuild: true, CheckEnabled: true, CheckedAt: checked},
			"ok", "Semper 0.1.1 is the newest release. GitHub said so at 08:00."},
		{"not heard yet", &semperv1.VersionStatus{Version: "0.1.0", ReleaseBuild: true, CheckEnabled: true},
			"info", "Semper 0.1.0. GitHub has not said yet whether a newer one is out."},
		{"switched off", &semperv1.VersionStatus{Version: "0.1.0", ReleaseBuild: true},
			"info", "Semper 0.1.0. Checking for new versions is off in Settings."},
		{"a dev build", &semperv1.VersionStatus{Version: "dev", CheckEnabled: true, WhyNot: versioncheck.WhyNotDev},
			"info", "Semper dev. A development build does not check for new versions."},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			level, line := versionLine(tt.st, now)
			if level != tt.level || line != tt.line {
				t.Errorf("versionLine = %s %q\nwant          %s %q", level, line, tt.level, tt.line)
			}
		})
	}
}

func TestDoctorSaysTheVersionWhileSemperRuns(t *testing.T) {
	home := shortHome(t)
	serveMock(t, home)
	r := newCLIRun()
	_ = Execute(context.Background(), []string{"doctor"}, r.deps(home))
	// Tests link no version: a development build, which never checks.
	if want := "info  Semper dev. A development build does not check for new versions."; !strings.Contains(r.out.String(), want) {
		t.Errorf("missing %q in:\n%s", want, r.out.String())
	}
}

func TestDoctorSaysTheVersionWhenSemperIsNotRunning(t *testing.T) {
	withVersion(t, "0.1.0")
	home := shortHome(t)
	run := func() string {
		r := newCLIRun()
		_ = Execute(context.Background(), []string{"doctor"}, r.deps(home))
		return r.out.String()
	}
	if want := "info  Semper 0.1.0. It asks GitHub for a newer version once a day while it runs."; !strings.Contains(run(), want) {
		t.Errorf("missing %q", want)
	}
	if err := config.Save(filepath.Join(home, "config.toml"), config.Config{VersionCheck: config.VersionCheck{Off: true}}); err != nil {
		t.Fatal(err)
	}
	if want := "info  Semper 0.1.0. Checking for new versions is off in Settings."; !strings.Contains(run(), want) {
		t.Errorf("missing %q", want)
	}
}
