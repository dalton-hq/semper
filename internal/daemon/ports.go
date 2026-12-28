package daemon

import (
	"context"
	"errors"
	"fmt"
	"net"
	"strconv"
	"syscall"

	"github.com/dalton-hq/semper/internal/portholder"
)

// portHolder says who listens on a port; tests replace it.
type portHolder func(context.Context, int) portholder.Holder

// takenPort is a port Semper wanted and another program has. The zero value
// is a port that is not taken.
type takenPort struct {
	port   int
	err    error
	holder portholder.Holder
}

// listenLocal listens on port on this computer: on 127.0.0.1, and beside it
// on ::1 where the computer has it, so an address that says localhost leads
// to Semper too and never to a program that took the other one (DECISIONS
// 374). six is nil without one, with why in sixErr.
func listenLocal(port int) (four, six net.Listener, sixErr, err error) {
	four, err = net.Listen("tcp4", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
	if err != nil {
		return nil, nil, nil, err
	}
	six, sixErr = net.Listen("tcp6", net.JoinHostPort("::1", strconv.Itoa(four.Addr().(*net.TCPAddr).Port)))
	if sixErr != nil {
		six = nil
	}
	return four, six, sixErr, nil
}

// whoHas asks who has a port that could not be opened, for err.
func (f portHolder) whoHas(ctx context.Context, port int, err error) takenPort {
	t := takenPort{port: port, err: err}
	if errors.Is(err, syscall.EADDRINUSE) {
		if f == nil {
			f = portholder.Of
		}
		t.holder = f(ctx, port)
	}
	return t
}

// other reports whether somebody other than this user has it.
func (t takenPort) other() bool { return t.holder.Other() }

// who names the holder, as the start of a sentence that goes on with "has".
func (t takenPort) who() string {
	switch h := t.holder; {
	case h.Other() && h.User != "":
		return "Another user of this computer (" + h.User + ")"
	case h.Other():
		return "Another user of this computer, or the system,"
	case h.Known && h.Program != "":
		return fmt.Sprintf("%s (pid %d)", h.Program, h.Pid)
	case h.Known:
		return "A program of yours"
	}
	return "Another program"
}

// startError is why Semper cannot start on its own port. When somebody else
// has it, a page there can look like Semper's: say so first.
func (t takenPort) startError() error {
	switch {
	case t.other():
		return fmt.Errorf("listen on 127.0.0.1:%d: %w. %s has this port, so a page at http://127.0.0.1:%d is not Semper's: "+
			"close it and type nothing there. Every browser was signed out of Semper. Ask them to free the port, or start Semper on another one with --port", t.port, t.err, t.who(), t.port)
	case t.holder.Known:
		return fmt.Errorf("listen on 127.0.0.1:%d: %w (is Semper already running? %s has the port: quit it, or try --port)", t.port, t.err, t.who())
	}
	return fmt.Errorf("listen on 127.0.0.1:%d: %w (is Semper already running? try --port)", t.port, t.err)
}

// doorWords is why agents cannot reach the door on its port, "" while it is
// Semper's. off is how to turn off what sends calls there, and then what
// makes the keys those calls carried worthless.
func (t takenPort) doorWords(off, then string) string {
	switch {
	case t.err == nil:
		return ""
	case t.other():
		return fmt.Sprintf("%s has port %d, so your agents' calls reach them and not Semper. %s Then %s, so what they were sent stops working.", t.who(), t.port, off, then)
	case t.holder.Known:
		return fmt.Sprintf("%s has port %d on this computer, so agents cannot reach Semper. Quit it, then turn the connection off and on.", t.who(), t.port)
	}
	return fmt.Sprintf("Port %d on this computer is taken, so agents cannot reach Semper. Quit what uses it, then turn the connection off and on.", t.port)
}
