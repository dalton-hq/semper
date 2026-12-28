// Command semper-lab runs the local lab (docs/LAB.md, DECISIONS 235 to
// 237). up brings up a stand-in on this computer for every outside party
// Semper talks to (lab/compose.yaml) and a scratch Semper in lab mode; test
// runs the end-to-end script through real binaries, sockets, TLS and ACME,
// one plain line a step; show turns every platform's stand-in on and starts
// the pulse, which keeps them working and asking (DECISIONS 250); down
// removes it all, keychain items included.
//
// It never touches the real Semper: its home, its ports (7724 to 7727) or
// its keychain service. It never calls a real platform, and it never
// answers an agent's approval.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
)

// The lab's names and ports. Every port is on 127.0.0.1.
const (
	relayDomain = "relay.localhost"
	appPort     = 17724
	doorPort    = 17725
	devicePort  = 17726
	hooksPort   = 17727
	acmeDir     = "https://localhost:14000/dir"
	pebbleRoots = "https://localhost:15000/roots/0"
	smtpAddr    = "127.0.0.1:13025"
	imapHost    = "localhost"
	imapPort    = 13993
	mailAddress = "lab@lab.localhost"
	project     = "semper-lab"
	composeFile = "lab/compose.yaml"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	code := run(ctx, os.Args[1:], os.Getenv, os.Stdout, os.Stderr)
	stop()
	os.Exit(code)
}

func run(ctx context.Context, args []string, getenv func(string) string, out, errOut io.Writer) int {
	if len(args) == 0 {
		fmt.Fprintln(errOut, "usage: semper-lab up|test|show|down [-home DIR] [-semper PATH] [-no-open]")
		return 2
	}
	cmd := args[0]
	fs := flag.NewFlagSet("semper-lab "+cmd, flag.ContinueOnError)
	fs.SetOutput(errOut)
	userHome := getenv("HOME")
	if userHome == "" {
		userHome, _ = os.UserHomeDir()
	}
	defHome := getenv("SEMPER_LAB_HOME")
	if defHome == "" {
		defHome = filepath.Join(userHome, ".semper-lab")
	}
	home := fs.String("home", defHome, "the lab's Semper home (SEMPER_LAB_HOME); never ~/.semper")
	semper := fs.String("semper", "bin/semper", "the semper binary the lab runs")
	noOpen := fs.Bool("no-open", false, "show: leave the browser closed (sign in later with semper open)")
	if err := fs.Parse(args[1:]); err != nil {
		return 2
	}
	abs, err := filepath.Abs(*home)
	if err != nil {
		fmt.Fprintln(errOut, "semper-lab:", err)
		return 1
	}
	l := &labRun{home: filepath.Clean(abs), userHome: userHome, semper: *semper, out: out, getenv: getenv}
	switch cmd {
	case "up":
		err = l.up(ctx)
	case "down":
		err = l.down(ctx)
	case "show":
		err = l.show(ctx, !*noOpen)
	case "pulse":
		// show starts it; it runs until make lab-down stops it.
		err = l.pulse(ctx)
	case "test":
		var failed bool
		failed, err = l.test(ctx)
		if err == nil && failed {
			return 1
		}
	default:
		err = errors.New("unknown command " + cmd + ": use up, test, show or down")
	}
	if err != nil {
		fmt.Fprintln(errOut, "semper-lab:", err)
		return 1
	}
	return 0
}

// labRun is one command on one lab home.
type labRun struct {
	home, userHome, semper string
	out                    io.Writer
	getenv                 func(string) string
	// scenario is what the lab's Semper plays: lab (make lab) or show (make
	// lab-show). "" is lab.
	scenario string
	// docker and keychain run the lab's outside commands. "" and nil: the
	// docker command and runCmd. Tests replace them.
	docker   string
	keychain runner
	// self is this program, which show starts again as the pulse. "": the
	// running executable.
	self string
}

func (l *labRun) path(parts ...string) string {
	return filepath.Join(append([]string{l.home}, parts...)...)
}

func (l *labRun) say(format string, a ...any) { fmt.Fprintf(l.out, format+"\n", a...) }
