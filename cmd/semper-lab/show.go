package main

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/dalton-hq/semper/internal/lab"
)

// The pulse's files in the lab's home (DECISIONS 250). None holds a secret:
// the pulse keeps its tokens, keys and the one-time codes in memory only.
const (
	pulsePID    = "pulse.pid"
	pulseLog    = "pulse.log"
	pulseStatus = "pulse.json"
)

// pulseState is what the pulse says about itself in pulse.json, for show.
type pulseState struct {
	PID   int       `json:"pid"`
	State string    `json:"state"` // starting, ready or failed
	Lines []string  `json:"lines"` // what it set up, one line each
	Beats int       `json:"beats"`
	At    time.Time `json:"at"`
}

// show is make lab-show: the lab with every platform's stand-in on and the
// pulse keeping them alive. It reuses a lab that answers, starts its Semper
// again in the showcase when it runs the plain lab, starts the pulse once,
// waits until the pulse has set everything up, then opens the lab's Semper
// signed in unless told not to.
func (l *labRun) show(ctx context.Context, open bool) error {
	if err := lab.CheckHome(l.home, l.userHome); err != nil {
		return err
	}
	l.scenario = "show"
	if err := l.labAnswers(ctx); err != nil {
		l.say("No lab answers here yet (%v). Making one: a few minutes the first time.", err)
		if err := l.up(ctx); err != nil {
			return err
		}
	} else {
		pid, cmdline := l.running("semper.pid")
		switch labScenario(cmdline) {
		case "show":
			l.say("The lab's Semper already runs the showcase (pid %d).", pid)
		case "lab":
			l.say("The lab is up. Starting its Semper again with every platform on.")
			l.stopPulse()
			if err := l.stopSemper(); err != nil {
				return err
			}
			if err := l.startSemper(ctx); err != nil {
				return err
			}
		default:
			l.say("The lab is up. Starting its Semper with every platform on.")
			l.stopPulse()
			if err := l.startSemper(ctx); err != nil {
				return err
			}
		}
	}
	pid, started, err := l.startPulse()
	if err != nil {
		return err
	}
	if started {
		l.say("Started the pulse (pid %d): it sets every platform up, then keeps the agents working. Its log: %s", pid, l.path(pulseLog))
	} else {
		l.say("The pulse already runs (pid %d).", pid)
	}
	if err := l.waitPulse(ctx, pid, 6*time.Minute); err != nil {
		return err
	}
	l.say("")
	l.say("The showcase is up: every platform on, through stand-ins on this computer only.")
	l.say("  Every 45 s the agents check in, work, report and ask; answer one and it reports back with your answer.")
	l.say("  Semper (lab mode): http://127.0.0.1:%d", appPort)
	l.say("  Stop it all: make lab-down")
	if !open {
		l.say("  Sign in: SEMPER_HOME=%s %s open", l.home, l.semper)
		return nil
	}
	return l.openApp(ctx)
}

// labAnswers says whether the lab here is up: its lab.json, Pebble, the
// relay and the mail server answer.
func (l *labRun) labAnswers(ctx context.Context) error {
	if !exists(l.path(lab.FileName)) {
		return errors.New("no lab.json")
	}
	b, err := os.ReadFile(l.path(lab.RootsName))
	if err != nil {
		return fmt.Errorf("no roots: %w", err)
	}
	pool := x509.NewCertPool()
	pool.AppendCertsFromPEM(b)
	if err := get(ctx, pool, acmeDir, nil); err != nil {
		return fmt.Errorf("the ACME directory (Pebble): %w", err)
	}
	if err := get(ctx, pool, "https://connect."+relayDomain+"/v1/health", nil); err != nil {
		return fmt.Errorf("the relay: %w", err)
	}
	c, err := tls.DialWithDialer(&net.Dialer{Timeout: 3 * time.Second}, "tcp", net.JoinHostPort(imapHost, strconv.Itoa(imapPort)), &tls.Config{RootCAs: pool, ServerName: imapHost})
	if err != nil {
		return fmt.Errorf("the mail server: %w", err)
	}
	c.Close()
	return nil
}

// startPulse starts the pulse in the background, its output in pulse.log
// and its pid in pulse.pid, the way the lab records Semper's. A pulse that
// already runs is kept: started is false.
func (l *labRun) startPulse() (pid int, started bool, err error) {
	if pid, cmdline := l.running(pulsePID); pid != 0 && isLabPulse(cmdline) && strings.Contains(cmdline, l.home) {
		return pid, false, nil
	}
	self := l.self
	if self == "" {
		if self, err = os.Executable(); err != nil {
			return 0, false, fmt.Errorf("find semper-lab itself: %w", err)
		}
	}
	logf, err := os.OpenFile(l.path(pulseLog), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return 0, false, err
	}
	defer logf.Close()
	semper, err := filepath.Abs(l.semper)
	if err != nil {
		return 0, false, err
	}
	_ = os.Remove(l.path(pulseStatus))
	c := exec.Command(self, "pulse", "-home", l.home, "-semper", semper)
	c.Stdout, c.Stderr = logf, logf
	c.SysProcAttr = detached()
	if err := c.Start(); err != nil {
		return 0, false, fmt.Errorf("start the pulse: %w", err)
	}
	go func() { _ = c.Wait() }()
	if err := os.WriteFile(l.path(pulsePID), []byte(strconv.Itoa(c.Process.Pid)), 0o600); err != nil {
		return 0, false, err
	}
	return c.Process.Pid, true, nil
}

// stopPulse ends the lab's pulse, and only it, and forgets its pid.
func (l *labRun) stopPulse() {
	pid, cmdline := l.running(pulsePID)
	if pid != 0 && isLabPulse(cmdline) && strings.Contains(cmdline, l.home) {
		l.say("Stopping the showcase's pulse (pid %d).", pid)
		end(pid)
	}
	_ = os.Remove(l.path(pulsePID))
	_ = os.Remove(l.path(pulseStatus))
}

// isLabPulse reports whether a command line is semper-lab's pulse.
func isLabPulse(cmdline string) bool {
	f := strings.Fields(cmdline)
	return len(f) >= 2 && strings.HasPrefix(filepath.Base(f[0]), "semper-lab") && f[1] == "pulse"
}

// waitPulse prints what the pulse sets up as it goes, until it is ready.
func (l *labRun) waitPulse(ctx context.Context, pid int, limit time.Duration) error {
	deadline := time.Now().Add(limit)
	shown := 0
	for {
		var st pulseState
		if b, err := os.ReadFile(l.path(pulseStatus)); err == nil && json.Unmarshal(b, &st) == nil && st.PID == pid {
			for ; shown < len(st.Lines); shown++ {
				l.say("  %s", st.Lines[shown])
			}
			switch st.State {
			case "ready":
				return nil
			case "failed":
				return fmt.Errorf("the pulse could not set the showcase up. Its log: %s", l.path(pulseLog))
			}
		}
		if p, _ := l.running(pulsePID); p != pid {
			return fmt.Errorf("the pulse stopped. Its log: %s", l.path(pulseLog))
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("the pulse was not ready within %v. Its log: %s", limit, l.path(pulseLog))
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(time.Second):
		}
	}
}

// openApp opens the lab's Semper in the browser, signed in, with semper
// open on the lab's home. Its one-time link stays in memory: semper open's
// output, which holds it, is never shown.
func (l *labRun) openApp(ctx context.Context) error {
	c := exec.CommandContext(ctx, l.semper, "open")
	c.Env = l.semperEnv()
	c.Stdout = io.Discard
	var errb bytes.Buffer
	c.Stderr = &errb
	if err := c.Run(); err != nil {
		why := strings.TrimSpace(errb.String())
		if strings.Contains(why, "://") {
			why = "it said something with a link in it, not shown"
		}
		return fmt.Errorf("semper open: %v: %s", err, why)
	}
	l.say("Opened the lab's Semper in your browser, signed in.")
	return nil
}
