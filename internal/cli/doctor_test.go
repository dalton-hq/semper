package cli

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	semperv1 "github.com/dalton-hq/semper/gen/semper/v1"

	"github.com/dalton-hq/semper/internal/config"
	"github.com/dalton-hq/semper/internal/engine"
	"github.com/dalton-hq/semper/internal/store"
)

// doctor runs semper doctor in home.
func doctor(t *testing.T, home string) (string, error) {
	t.Helper()
	r := newCLIRun()
	err := Execute(context.Background(), []string{"doctor"}, r.deps(home))
	return r.out.String(), err
}

func TestDoctorWhenAllIsWell(t *testing.T) {
	home := shortHome(t)
	seedDatabase(t, home)
	out, err := doctor(t, home)
	if err != nil {
		t.Fatalf("doctor: %v\n%s", err, out)
	}
	for _, want := range []string{"ok    The Semper home is private", "ok    The database is current", "info  Semper is not running"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in:\n%s", want, out)
		}
	}
}

// A new user has no home, no database and nothing connected: that is no
// problem, and doctor says what makes each.
func TestDoctorBeforeTheFirstStart(t *testing.T) {
	out, err := doctor(t, shortHome(t))
	if err != nil {
		t.Errorf("err = %v, want no problem", err)
	}
	for _, want := range []string{"info  Semper has no home yet", "info  No database yet. semper serve makes one."} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in:\n%s", want, out)
		}
	}
}

func TestDoctorSaysWhatIsWrongAndHowToFixIt(t *testing.T) {
	home := shortHome(t)
	seedDatabase(t, home)
	if err := os.WriteFile(config.File(home), []byte("[hermes\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	out, err := doctor(t, home)
	if err == nil || err.Error() != "Doctor found 1 problem." || !strings.Contains(out, "fail  ") || !strings.Contains(out, "config.toml") {
		t.Errorf("err = %v, want one problem that names config.toml in:\n%s", err, out)
	}
}

func TestDoctorWarnsAboutAnOpenHome(t *testing.T) {
	home := shortHome(t)
	if err := os.MkdirAll(home, 0o755); err != nil {
		t.Fatal(err)
	}
	out, err := doctor(t, home)
	if err != nil {
		t.Fatalf("warnings are not failures: %v\n%s", err, out)
	}
	if !strings.Contains(out, "warn  The Semper home is readable by others") {
		t.Errorf("missing the warning in:\n%s", out)
	}
}

func TestDoctorChecksTheDatabaseVersions(t *testing.T) {
	home := shortHome(t)
	seedDatabase(t, home)
	db, err := store.Open(context.Background(), filepath.Join(home, "semper.db"), store.Options{NormalizeVersion: engine.NormalizerVersion})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.SetMeta(context.Background(), db.Writer(), store.MetaNormalizeVersion, "0"); err != nil {
		t.Fatal(err)
	}
	db.Close()
	out, _ := doctor(t, home)
	if !strings.Contains(out, "warn  The history was built by an older normalizer. semper serve rebuilds it on start.") {
		t.Errorf("missing the rebuild warning in:\n%s", out)
	}
}

// Windows reports every folder as 0777 and has no chmod: doctor must not
// tell a Windows user to run one.
func TestDoctorOnWindowsGivesNoChmodAdvice(t *testing.T) {
	home := t.TempDir()
	if err := os.Chmod(home, 0o755); err != nil {
		t.Fatal(err)
	}
	var out strings.Builder
	c := &checkup{out: &out}
	checkHome(c, home, "windows")
	got := out.String()
	if strings.Contains(got, "chmod") || c.problems != 0 {
		t.Errorf("Windows home check = %q (%d problems), want no chmod advice", got, c.problems)
	}
	if want := "info  The Semper home is " + home + ". Doctor checks who can read it only on macOS and Linux."; !strings.Contains(got, want) {
		t.Errorf("Windows home check = %q, want %q", got, want)
	}
}

// While Semper runs, doctor says for each platform that is on whether its
// agents report, or where the way stops and what to do (DECISIONS 388).
func TestDoctorSaysWhereAPlatformsWayStops(t *testing.T) {
	home := shortHome(t) // a socket's path is short
	if out, _ := doctor(t, home); strings.Contains(out, "Claude Duet") {
		t.Errorf("Semper is closed, and doctor speaks of its connections:\n%s", out)
	}
	serveMock(t, home, "--scenario", "demo")
	out, err := doctor(t, home)
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	has(t, "doctor on the demo", out, "ok    Claude Duet: 1 agent reports to Semper.", "ok    Rakazo: 1 agent reports to Semper.")
	if strings.Contains(out, "Another MCP agent") {
		t.Errorf("it speaks of a platform that is off and that nothing called:\n%s", out)
	}
}

func TestDoctorsLineForAPlatform(t *testing.T) {
	at := func(at string) *semperv1.ConnectorSetup {
		return &semperv1.ConnectorSetup{Available: true, Stop: &semperv1.ConnectorStop{At: at, Words: "Do this."}}
	}
	for _, c := range []struct {
		st       *semperv1.ConnectorSetup
		want     string
		problems int
	}{
		{nil, "", 0}, // an older Semper runs
		{&semperv1.ConnectorSetup{WhyNot: "Not here."}, "", 0},
		{at("off"), "", 0},
		{at("called"), "warn  Muse: Do this.\n", 0},
		{at("door"), "fail  Muse: Do this.\n", 1},
		{at("allow"), "warn  Muse: Do this.\n", 0},
		{at("add"), "info  Muse: Do this.\n", 0},
		{at("something newer"), "info  Muse: Do this.\n", 0},
		{&semperv1.ConnectorSetup{Available: true, Agents: make([]*semperv1.ConnectorAgent, 2)}, "ok    Muse: 2 agents report to Semper.\n", 0},
	} {
		var out strings.Builder
		k := &checkup{out: &out}
		if connectorLine(k, "Muse", c.st); out.String() != c.want || k.problems != c.problems {
			t.Errorf("%v: %q with %d problems, want %q with %d", c.st, out.String(), k.problems, c.want, c.problems)
		}
	}
}
