//go:build !windows

package localbot

import (
	"errors"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

// told are the signals a command gets in place of the program in front of it:
// the first three ask it to stop.
var told = []os.Signal{syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP, syscall.SIGQUIT, syscall.SIGUSR1, syscall.SIGUSR2}

// Signals is what this program is told from now on, for RunOptions.Signals and
// ListenOptions.Signals. A hangup or an interrupt that it was started to
// ignore, as with nohup or in a script's background, stays ignored, by the
// command too. Go does not tell of the others.
func Signals() (signals <-chan os.Signal, stop func()) { return hearSignals(told) }

// Stops is Signals for a program that has no command at work all the time:
// only what asks it to stop. Anything else would wait for the next command.
func Stops() (signals <-chan os.Signal, stop func()) { return hearSignals(told[:3]) }

func hearSignals(which []os.Signal) (<-chan os.Signal, func()) {
	ch := make(chan os.Signal, 16)
	for _, sig := range which {
		if !signal.Ignored(sig) {
			signal.Notify(ch, sig)
		}
	}
	return ch, func() { signal.Stop(ch) }
}

var interruptSignal os.Signal = syscall.SIGINT

func asksToStop(sig os.Signal) bool { return sig != syscall.SIGUSR1 && sig != syscall.SIGUSR2 }

// lookout tells who a signal is for. A program does not learn whether it got
// one alone, as from `kill 123`, or with everything beside it, as from Ctrl-C
// in a terminal, a service manager or timeout. So a small program stands
// beside the command, which any signal ends: when it ends too, the command
// has the signal already. Told twice, many programs stop at once.
type lookout struct {
	feed  io.Closer
	proc  *os.Process
	ended chan syscall.Signal
	last  syscall.Signal
	at    time.Time
}

// toldTime is how long the lookout gets to end of a signal.
const toldTime = 300 * time.Millisecond

func lookOut() *lookout {
	l := &lookout{}
	l.stand()
	return l
}

func (l *lookout) stand() {
	l.proc = nil
	cmd := exec.Command("cat") // reads until this program is gone, however it ends
	cmd.Dir = "/"
	feed, err := cmd.StdinPipe()
	if err != nil {
		return
	}
	if err := cmd.Start(); err != nil {
		feed.Close()
		return
	}
	ended := make(chan syscall.Signal, 1)
	go func() {
		_ = cmd.Wait()
		ended <- endingOf(cmd.ProcessState).Signal
	}()
	l.feed, l.proc, l.ended = feed, cmd.Process, ended
}

// heard reports whether the command got a signal by itself.
func (l *lookout) heard(sig os.Signal) bool {
	if l.proc == nil {
		return false
	}
	select {
	case l.last = <-l.ended:
		l.at = time.Now()
		l.feed.Close()
		l.stand()
	case <-time.After(toldTime):
	}
	return l.last == sig && time.Since(l.at) < time.Second
}

func (l *lookout) stop() {
	if l.proc != nil {
		l.feed.Close()
		_ = l.proc.Kill()
		<-l.ended
	}
}

// unreadOutput keeps this program going when nobody reads what it prints any
// more, as after `| head -1`: the command learns of it as it does alone, and
// its end is still told.
func unreadOutput() (stop func()) {
	ch := make(chan os.Signal, 1)
	signal.Notify(ch, syscall.SIGPIPE)
	return func() { signal.Stop(ch) }
}

// unread: the command ended because nobody read its output.
func unread(sig syscall.Signal) bool { return sig == syscall.SIGPIPE }

func endingOf(p *os.ProcessState) Ending {
	if ws, ok := p.Sys().(syscall.WaitStatus); ok && ws.Signaled() {
		return Ending{Code: 128 + int(ws.Signal()), Signal: ws.Signal()}
	}
	return Ending{Code: p.ExitCode()}
}

// orphaned reports whether nobody is left for what this program says: the
// script that reads it is gone, as in answer=$(...), or, when it does not say
// it to a program, whoever started this one. What goes to a file is read
// later, so then somebody is.
func orphaned(parent int, out any) bool {
	gone := os.Getppid() != parent
	f, ok := out.(*os.File)
	if !ok {
		return gone
	}
	st, err := f.Stat()
	switch {
	case err != nil:
		return errors.Is(err, os.ErrClosed)
	case st.Mode().IsRegular():
		return false
	case st.Mode()&(os.ModeNamedPipe|os.ModeSocket) == 0:
		return gone
	}
	p := []unix.PollFd{{Fd: int32(f.Fd()), Events: unix.POLLOUT}} // macOS says nothing without
	n, err := unix.Poll(p, 0)
	return err == nil && n > 0 && p[0].Revents&(unix.POLLERR|unix.POLLHUP) != 0
}
