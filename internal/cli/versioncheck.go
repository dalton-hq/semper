package cli

import (
	"context"
	"fmt"
	"path/filepath"
	"time"

	connectrpc "connectrpc.com/connect"

	semperv1 "github.com/dalton-hq/semper/gen/semper/v1"
	"github.com/dalton-hq/semper/internal/config"
	"github.com/dalton-hq/semper/internal/daemon"
	"github.com/dalton-hq/semper/internal/versioncheck"
)

// whyNotDemo is what the demo says instead of checking: --provider mock
// contacts nothing outside this computer.
const whyNotDemo = "The demo does not check for new versions."

// versionChecker is the daemon's check for a newer Semper (DECISIONS 157): on
// unless config.toml turned it off, asking only GitHub's releases/latest for
// dalton-hq/semper, and keeping the switch in config.toml. A development
// build and the demo never ask.
func versionChecker(d Deps, home string, demo bool) (*versioncheck.Checker, error) {
	o := versioncheck.Options{Running: version, Enabled: true, UpdateCommand: whereIs(d).UpdateCommand(), Now: d.Now, Logger: d.logger()}
	if demo {
		o.NoCheck = whyNotDemo
		return versioncheck.New(o), nil
	}
	path := config.File(home)
	cfg, err := config.Load(path)
	if err != nil {
		return nil, err
	}
	o.Enabled = cfg.VersionCheck.On()
	client, err := versioncheck.NewClient(versioncheck.ClientOptions{UserAgent: versioncheck.UserAgent(version)})
	if err != nil {
		return nil, err
	}
	o.Fetch = client.Latest
	o.Save = func(on bool) error {
		cfg, err := config.Load(path)
		if err != nil {
			return err
		}
		cfg.VersionCheck.Off = !on
		return config.Save(path, cfg)
	}
	return versioncheck.New(o), nil
}

// checkVersion says which Semper runs and whether a newer one is out, from
// what the running daemon learned. Doctor never asks GitHub itself: the
// daemon is the one place that checks.
func checkVersion(ctx context.Context, c *checkup, d Deps, home string) {
	if client, err := daemon.SocketClient(filepath.Join(home, "semper.sock")); err == nil {
		if res, err := client.GetVersionStatus(ctx, connectrpc.NewRequest(&semperv1.GetVersionStatusRequest{})); err == nil && res.Msg.Status != nil {
			level, line := versionLine(res.Msg.Status, d.Now())
			c.line(level, "%s", line)
			return
		}
	}
	// Semper is not running (or is an older one): this binary's version.
	shown := versioncheck.Shown(version)
	switch cfg, err := config.Load(config.File(home)); {
	case !versioncheck.IsRelease(version):
		c.line("info", "Semper %s. %s", shown, versioncheck.WhyNotDev)
	case err == nil && !cfg.VersionCheck.On():
		c.line("info", "Semper %s. Checking for new versions is off in Settings.", shown)
	default:
		c.line("info", "Semper %s. It asks GitHub for a newer version once a day while it runs.", shown)
	}
}

// versionLine is doctor's line for what the daemon knows.
func versionLine(st *semperv1.VersionStatus, now time.Time) (level, line string) {
	switch {
	case st.WhyNot != "":
		return "info", fmt.Sprintf("Semper %s. %s", st.Version, st.WhyNot)
	case !st.CheckEnabled:
		return "info", fmt.Sprintf("Semper %s. Checking for new versions is off in Settings.", st.Version)
	case st.Newer != nil:
		n := st.Newer
		name := ""
		if n.Name != "" && n.Name != n.Version && n.Name != "v"+n.Version {
			name = " (" + n.Name + ")"
		}
		if st.UpdateCommand != "" {
			return "info", fmt.Sprintf("Semper %s is out%s. This is %s. Update it with: %s", n.Version, name, st.Version, st.UpdateCommand)
		}
		return "info", fmt.Sprintf("Semper %s is out%s. This is %s. Download it at %s", n.Version, name, st.Version, n.Url)
	case st.CheckedAt != nil:
		return "ok", fmt.Sprintf("Semper %s is the newest release. GitHub said so %s.", st.Version, at(st.CheckedAt.AsTime(), now))
	}
	return "info", fmt.Sprintf("Semper %s. GitHub has not said yet whether a newer one is out.", st.Version)
}

// at is a time as doctor says it: the clock today, else the day too.
func at(t, now time.Time) string {
	t = t.In(now.Location())
	y1, m1, d1 := t.Date()
	y2, m2, d2 := now.Date()
	if y1 == y2 && m1 == m2 && d1 == d2 {
		return "at " + t.Format("15:04")
	}
	return "on " + t.Format("2 Jan at 15:04")
}
