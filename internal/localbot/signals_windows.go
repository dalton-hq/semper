package localbot

import (
	"os"
	"os/signal"
	"syscall"
)

// Signals is what this program is told from now on. Windows knows only
// Ctrl-C and Ctrl-Break, and tells everything in the window at once.
func Signals() (signals <-chan os.Signal, stop func()) {
	ch := make(chan os.Signal, 16)
	signal.Notify(ch, os.Interrupt, syscall.SIGTERM)
	return ch, func() { signal.Stop(ch) }
}

// Stops is Signals for a program that has no command at work all the time.
func Stops() (signals <-chan os.Signal, stop func()) { return Signals() }

var interruptSignal os.Signal = os.Kill // the only one Windows can send

func asksToStop(os.Signal) bool { return true }

// lookout: Windows tells the command by itself.
type lookout struct{}

func lookOut() lookout               { return lookout{} }
func (lookout) heard(os.Signal) bool { return true }
func (lookout) stop()                {}

func unreadOutput() (stop func()) { return func() {} }

func unread(syscall.Signal) bool { return false }

func endingOf(p *os.ProcessState) Ending { return Ending{Code: p.ExitCode()} }

func orphaned(int, any) bool { return false }
