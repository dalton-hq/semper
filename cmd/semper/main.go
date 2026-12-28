// Command semper is the Semper daemon and CLI.
package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/dalton-hq/semper/internal/cli"
	"github.com/dalton-hq/semper/internal/config"
)

func main() {
	// A variable under a former name is read under the current one when that
	// is not set (DECISIONS 070). Say so, so it gets renamed.
	adopted, err := config.AdoptFormerEnv(os.Environ(), os.LookupEnv, os.Setenv)
	for _, a := range adopted {
		fmt.Fprintf(os.Stderr, "%s is the old name of %s. %s reads it for now: rename it.\n", a.Old, a.New, config.Name)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "semper:", err)
		os.Exit(1)
	}
	ctx, stop := signal.NotifyContext(context.Background(), stops()...)
	err = cli.Execute(ctx, os.Args[1:], cli.DefaultDeps())
	stop()
	var ended cli.Ended
	if errors.As(err, &ended) { // semper bot run: a signal ended the command
		endBy(ended.Signal)
		os.Exit(ended.ExitCode())
	}
	var exit cli.Exit
	if errors.As(err, &exit) { // semper bot run: the command's own exit code
		os.Exit(int(exit))
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "semper:", err)
		os.Exit(1)
	}
}

// stops are the signals that tell semper to stop. One it was started to
// ignore, as with nohup or in a script's background, stays ignored.
func stops() (out []os.Signal) {
	for _, sig := range []os.Signal{os.Interrupt, syscall.SIGTERM, syscall.SIGHUP} {
		if !signal.Ignored(sig) {
			out = append(out, sig)
		}
	}
	return out
}

// endBy ends this program with a signal, as the command it ran ended: a shell
// script stops at Ctrl-C only when it sees that. It returns when it cannot.
func endBy(sig syscall.Signal) {
	switch sig {
	case syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP, syscall.SIGPIPE, syscall.SIGKILL:
	default:
		return // Go prints what it was doing for the others
	}
	signal.Reset(sig)
	p, err := os.FindProcess(os.Getpid())
	if err != nil || p.Signal(sig) != nil {
		return
	}
	time.Sleep(200 * time.Millisecond) // it comes at once
}
