package main

import (
	"bytes"
	"context"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/dalton-hq/semper/internal/lab"
)

// fakePulseEnv makes this test binary play the pulse when show starts it:
// it waits for its signal and does nothing else.
const fakePulseEnv = "SEMPER_LAB_TEST_FAKE_PULSE"

func TestMain(m *testing.M) {
	if os.Getenv(fakePulseEnv) == "1" {
		ch := make(chan os.Signal, 1)
		signal.Notify(ch, syscall.SIGTERM, os.Interrupt)
		<-ch
		os.Exit(0)
	}
	os.Exit(m.Run())
}

// fakeLab is a lab home with lab.json, and a labRun on it whose docker and
// keychain calls go nowhere.
func fakeLab(t *testing.T) (*labRun, *bytes.Buffer) {
	t.Helper()
	user := t.TempDir()
	home := filepath.Join(user, ".semper-lab")
	if err := os.MkdirAll(home, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, lab.FileName), []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	return &labRun{home: home, userHome: user, out: &out, getenv: envOf(nil), docker: "true",
		keychain: func(context.Context, string, ...string) error { return os.ErrNotExist }}, &out
}

func alive(pid int) bool {
	p, err := os.FindProcess(pid)
	return err == nil && p.Signal(syscall.Signal(0)) == nil
}

// show starts one pulse and records its pid the way the lab records
// Semper's; a second show finds it and starts no other; stopping it ends
// the process and forgets the pid.
func TestThePulseStartsOnceAndStops(t *testing.T) {
	t.Setenv(fakePulseEnv, "1")
	l, _ := fakeLab(t)
	pid, started, err := l.startPulse()
	if err != nil || !started || pid <= 1 {
		t.Fatalf("startPulse = %d %v %v", pid, started, err)
	}
	b, err := os.ReadFile(l.path(pulsePID))
	if err != nil || strings.TrimSpace(string(b)) != strconv.Itoa(pid) {
		t.Fatalf("%s = %q %v, want %d", pulsePID, b, err, pid)
	}
	again, started, err := l.startPulse()
	if err != nil || started || again != pid {
		t.Errorf("a second start = %d %v %v, want the same pulse", again, started, err)
	}
	l.stopPulse()
	deadline := time.Now().Add(5 * time.Second)
	for alive(pid) && time.Now().Before(deadline) {
		time.Sleep(50 * time.Millisecond)
	}
	if alive(pid) {
		t.Error("the pulse still runs after stopPulse")
	}
	if _, err := os.Stat(l.path(pulsePID)); err == nil {
		t.Error("the pulse's pid file is still there")
	}
}

// make lab-down stops the pulse before it removes the lab.
func TestDownStopsThePulse(t *testing.T) {
	t.Setenv(fakePulseEnv, "1")
	l, _ := fakeLab(t)
	pid, _, err := l.startPulse()
	if err != nil {
		t.Fatal(err)
	}
	if err := l.down(context.Background()); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for alive(pid) && time.Now().Before(deadline) {
		time.Sleep(50 * time.Millisecond)
	}
	if alive(pid) {
		t.Error("the pulse still runs after down")
	}
	if _, err := os.Stat(l.home); err == nil {
		t.Error("down left the lab's home")
	}
}

// Down stops only the lab's pulse: a pid that now belongs to something
// else is left alone.
func TestDownStopsOnlyThePulse(t *testing.T) {
	for cmd, want := range map[string]bool{
		"/repo/bin/semper-lab pulse -home /Users/a/.semper-lab":              true,
		"/tmp/go-build1/b001/semper-lab.test pulse -home /tmp/x/.semper-lab": true,
		"/repo/bin/semper-lab show -home /Users/a/.semper-lab":               false,
		"/usr/bin/pulseaudio -home /x":                                       false,
		"vim pulse -home":                                                    false,
	} {
		if got := isLabPulse(cmd); got != want {
			t.Errorf("isLabPulse(%q) = %v", cmd, got)
		}
	}
}

// The scenario the lab's Semper runs, read from its command line.
func TestTheLabSempersScenario(t *testing.T) {
	for cmd, want := range map[string]string{
		"/repo/bin/semper serve --provider mock --scenario lab --port 17724 --device-port 17726":  "lab",
		"/repo/bin/semper serve --provider mock --scenario show --port 17724 --device-port 17726": "show",
		"/Applications/Semper.app/Contents/MacOS/semper serve":                                    "",
		"bin/semper serve --provider mock --scenario demo":                                        "",
	} {
		if got := labScenario(cmd); got != want {
			t.Errorf("labScenario(%q) = %q, want %q", cmd, got, want)
		}
	}
}

// Opening the lab's Semper goes through semper open, whose one-time link
// stays in memory: it is never printed.
func TestOpeningNeverPrintsTheLink(t *testing.T) {
	l, out := fakeLab(t)
	bin := filepath.Join(t.TempDir(), "semper")
	script := "#!/bin/sh\necho \"Opening http://127.0.0.1:17724/signin?t=one-time-secret\"\necho \"$SEMPER_HOME\" > \"$(dirname \"$0\")/home\"\n"
	if err := os.WriteFile(bin, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	l.semper = bin
	if err := l.openApp(context.Background()); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out.String(), "one-time-secret") || strings.Contains(out.String(), "signin?") {
		t.Errorf("opening printed the link: %q", out.String())
	}
	got, _ := os.ReadFile(filepath.Join(filepath.Dir(bin), "home"))
	if strings.TrimSpace(string(got)) != l.home {
		t.Errorf("semper open ran with SEMPER_HOME %q, want the lab's %q", got, l.home)
	}
}

// show and pulse refuse the real home like every other command.
func TestShowAndPulseNeverTouchTheRealHome(t *testing.T) {
	user := t.TempDir()
	real := filepath.Join(user, ".semper")
	if err := os.MkdirAll(real, 0o700); err != nil {
		t.Fatal(err)
	}
	for _, cmd := range []string{"show", "pulse"} {
		var out, errOut bytes.Buffer
		code := run(context.Background(), []string{cmd, "-home", real, "-no-open"}, envOf(map[string]string{"HOME": user}), &out, &errOut)
		if code == 0 || !strings.Contains(errOut.String(), "SEMPER_HOME") {
			t.Errorf("%s -home %s = %d %q, want the home guard", cmd, real, code, errOut.String())
		}
	}
}
