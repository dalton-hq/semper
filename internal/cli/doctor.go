package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"sync"
	"time"

	connectrpc "connectrpc.com/connect"
	"github.com/spf13/cobra"

	semperv1 "github.com/dalton-hq/semper/gen/semper/v1"
	"github.com/dalton-hq/semper/internal/config"
	"github.com/dalton-hq/semper/internal/engine"
	"github.com/dalton-hq/semper/internal/provider/connector"
	"github.com/dalton-hq/semper/internal/provider/hermes"
	"github.com/dalton-hq/semper/internal/store"
)

// checkup prints one line per check and counts the failures. Warnings and
// notes are not failures.
type checkup struct {
	out      io.Writer
	problems int
}

func (c *checkup) line(level, format string, args ...any) {
	fmt.Fprintf(c.out, "%-5s %s\n", level, fmt.Sprintf(format, args...))
	if level == "fail" {
		c.problems++
	}
}

func newDoctorCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "doctor",
		Short: "Check that Semper can run: home, database, version, settings, connected platforms, Hermes",
		Long: "Doctor checks the Semper home, the database, whether Semper runs and whether a newer Semper is out (as the running Semper last " +
			"heard from GitHub; doctor does not ask), whether config.toml reads, where the way from each platform you connected stops (one call to Semper's own public address each), and where each connected Hermes is and whether it answers " +
			"(one read: /v1/models). It changes nothing.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			d := depsFrom(cmd.Context())
			ctx := cmd.Context()
			c := &checkup{out: cmd.OutOrStdout()}
			home := config.ResolveHome(d.Getenv, d.UserHome)

			checkHome(c, home, d.GOOS)
			checkDatabase(ctx, c, filepath.Join(home, "semper.db"))
			checkDaemon(c, filepath.Join(home, "semper.sock"))
			checkVersion(ctx, c, d, home)
			checkConnectors(cmd, c)
			checkHermes(ctx, c, d)

			switch c.problems {
			case 0:
				return nil
			case 1:
				return plain("Doctor found 1 problem.")
			default:
				return plain(fmt.Sprintf("Doctor found %d problems.", c.problems))
			}
		},
	}
}

func checkHome(c *checkup, home, goos string) {
	info, err := os.Stat(home)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		c.line("info", "Semper has no home yet. semper serve makes %s.", home)
		return
	case err != nil:
		c.line("fail", "Semper cannot read its home %s: %v", home, err)
		return
	case !info.IsDir():
		c.line("fail", "%s is a file, not a folder. Move it, then run semper serve.", home)
		return
	}
	probe, err := os.CreateTemp(home, ".doctor-*")
	if err != nil {
		c.line("fail", "Semper cannot write to %s: %v", home, err)
		return
	}
	probe.Close()
	os.Remove(probe.Name())
	if goos == "windows" {
		// Windows reports every folder as 0777 and has no chmod; its access
		// lists are not read here.
		c.line("info", "The Semper home is %s. Doctor checks who can read it only on macOS and Linux.", home)
		return
	}
	if info.Mode().Perm()&0o077 != 0 {
		c.line("warn", "The Semper home is readable by others. Run: chmod 700 %s", home)
		return
	}
	c.line("ok", "The Semper home is private: %s", home)
}

func checkDatabase(ctx context.Context, c *checkup, path string) {
	if _, err := os.Stat(path); errors.Is(err, fs.ErrNotExist) {
		c.line("info", "No database yet. semper serve makes one.")
		return
	}
	r, err := store.Inspect(ctx, path)
	if err != nil {
		c.line("fail", "The database does not open: %v", err)
		return
	}
	switch {
	case r.Applied > r.Known:
		c.line("fail", "The database is from a newer Semper. Update Semper.")
	case r.NormalizeVersion > engine.NormalizerVersion:
		c.line("fail", "The history was built by a newer Semper. Update Semper.")
	case r.Applied < r.Known:
		c.line("warn", "%d database updates wait. semper serve applies them on start.", r.Known-r.Applied)
	case r.NormalizeVersion < engine.NormalizerVersion:
		c.line("warn", "The history was built by an older normalizer. semper serve rebuilds it on start.")
	default:
		c.line("ok", "The database is current (%d updates, normalizer %d).", r.Applied, r.NormalizeVersion)
	}
}

func checkDaemon(c *checkup, sock string) {
	conn, err := net.DialTimeout("unix", sock, time.Second)
	if err != nil {
		c.line("info", "Semper is not running. Start it with semper serve.")
		return
	}
	conn.Close()
	c.line("ok", "Semper is running. Run semper open to sign in.")
}

// connectorLevels is how much each place the way can stop matters: a door that
// is shut stops everything, a step the person has not come to is no fault.
var connectorLevels = map[string]string{"door": "fail", "called": "warn", "switched_off": "warn", "address": "warn", "allow": "warn", "refused": "warn"}

// checkConnectors says, for each platform that is on, whether its agents
// report, else the first thing in the way (DECISIONS 388), as the running
// Semper finds it. It calls Semper's own public address once per platform.
func checkConnectors(cmd *cobra.Command, c *checkup) {
	client, err := socketClient(cmd, 30*time.Second)
	if err != nil {
		return // checkDaemon said that Semper is not running
	}
	platforms := connector.OAuthPlatforms()
	found := make([]*semperv1.ConnectorSetup, len(platforms))
	var wg sync.WaitGroup
	for i, p := range platforms {
		wg.Go(func() {
			ask := &semperv1.GetConnectorSetupRequest{Provider: string(p.ID)}
			for {
				res, err := client.GetConnectorSetup(cmd.Context(), connectrpc.NewRequest(ask))
				if err != nil {
					return // an older Semper runs, or one with no connector
				}
				found[i] = res.Msg.Setup
				if !found[i].GetOn() || ask.CheckDoor {
					return
				}
				ask.CheckDoor, ask.CheckFunnel = true, found[i].PublicDoor == "funnel"
			}
		})
	}
	wg.Wait()
	for i, st := range found {
		connectorLine(c, platforms[i].Name, st)
	}
}

// connectorLine says one platform's state. One that is off, and that nothing called, says nothing.
func connectorLine(c *checkup, name string, st *semperv1.ConnectorSetup) {
	stop := st.GetStop()
	switch {
	case !st.GetAvailable() || stop.GetAt() == "off":
	case stop == nil:
		c.line("ok", "%s: %s.", name, reporting(len(st.Agents)))
	default:
		level := connectorLevels[stop.At]
		if level == "" {
			level = "info"
		}
		c.line(level, "%s: %s", name, stop.Words)
	}
}

func reporting(n int) string {
	if n == 1 {
		return "1 agent reports to Semper"
	}
	return fmt.Sprintf("%d agents report to Semper", n)
}

// checkHermes says where each connected Hermes profile is and whether it
// answers, with one read each (GET /v1/models). A certificate problem on
// another machine is named, and the key is not sent (DECISIONS 109). Nothing
// is said when Hermes is not connected.
func checkHermes(ctx context.Context, c *checkup, d Deps) {
	hc := newHermesConnector(d)
	cfg, err := hc.load()
	if err != nil {
		c.line("fail", "%s", err.Error())
		return
	}
	for _, p := range cfg.Hermes.Profiles {
		hp, err := hc.profile(p)
		if err != nil {
			c.line("fail", "%s", err.Error())
			continue
		}
		start := time.Now()
		if _, err := hermes.Discover(ctx, hp.Endpoint, hp.Key, d.Registry); err != nil {
			c.line("fail", "%s", explainHermes(hp.Endpoint, err).Error())
			continue
		}
		c.line("ok", "Reads Hermes at %s: %s answers (%d ms).", hp.Endpoint, p.ID, time.Since(start).Milliseconds())
	}
}
