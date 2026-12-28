package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/dalton-hq/semper/internal/config"
	"github.com/dalton-hq/semper/internal/lab"
)

// down stops the lab's Semper, removes the stand-ins and their volumes,
// deletes the keychain items of the lab's own service, and removes the
// lab's home. It refuses a home that is not a lab's.
func (l *labRun) down(ctx context.Context) error {
	if err := lab.CheckHome(l.home, l.userHome); err != nil {
		return err
	}
	_, statErr := os.Stat(l.home)
	isLab := statErr == nil && exists(l.path(lab.FileName)) || exists(l.path(secretsFile))
	if statErr == nil && !isLab {
		if entries, _ := os.ReadDir(l.home); len(entries) > 0 {
			return fmt.Errorf("%s is not a lab's home (no %s), so the lab leaves it alone", l.home, lab.FileName)
		}
	}
	l.stopPulse()
	if err := l.stopSemper(); err != nil {
		return err
	}
	l.say("Removing the stand-ins and their volumes.")
	if out, err := l.composeOutput(ctx, "down", "-v", "--remove-orphans"); err != nil {
		return fmt.Errorf("docker compose down: %w: %s", err, out)
	}
	run := l.keychain
	if run == nil {
		run = runCmd
	}
	n, err := deleteKeychain(ctx, config.KeychainServiceFor(l.home, l.userHome), runtime.GOOS, run)
	if err != nil {
		return err
	}
	l.say("Deleted %d keychain items of the service %s.", n, config.KeychainServiceFor(l.home, l.userHome))
	if statErr == nil {
		if err := os.RemoveAll(l.home); err != nil {
			return fmt.Errorf("remove %s: %w", l.home, err)
		}
		l.say("Removed %s.", l.home)
	}
	l.say("The lab is down.")
	return nil
}

func exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

// stopSemper ends the lab's Semper, and only it: the pid must be a semper
// serve in the lab's scenario or the showcase's.
func (l *labRun) stopSemper() error {
	pid, cmdline := l.running("semper.pid")
	if pid == 0 || !isLabSemper(cmdline) {
		return nil // gone, or the number now belongs to something else
	}
	l.say("Stopping the lab's Semper (pid %d).", pid)
	end(pid)
	return nil
}

// running reads a pid file in the lab's home and the command line that pid
// runs now: 0 and "" when there is none.
func (l *labRun) running(pidFile string) (int, string) {
	b, err := os.ReadFile(l.path(pidFile))
	if err != nil {
		return 0, ""
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(b)))
	if err != nil || pid <= 1 {
		return 0, ""
	}
	cmdline, err := exec.Command("ps", "-p", strconv.Itoa(pid), "-o", "command=").Output()
	if err != nil {
		return 0, ""
	}
	return pid, strings.TrimSpace(string(cmdline))
}

// end stops a process: SIGTERM, then SIGKILL after 10 s.
func end(pid int) {
	p, err := os.FindProcess(pid)
	if err != nil {
		return
	}
	_ = p.Signal(syscall.SIGTERM)
	for range 100 {
		if p.Signal(syscall.Signal(0)) != nil {
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
	_ = p.Signal(syscall.SIGKILL)
}

// isLabSemper reports whether a command line is the lab's Semper.
func isLabSemper(cmdline string) bool {
	return labScenario(cmdline) != ""
}

// labScenario is the scenario a lab Semper's command line runs: lab, show,
// or "" when it is not the lab's Semper.
func labScenario(cmdline string) string {
	if !strings.Contains(cmdline, " serve ") {
		return ""
	}
	f := strings.Fields(cmdline)
	for i := 0; i+1 < len(f); i++ {
		if f[i] == "--scenario" && (f[i+1] == "lab" || f[i+1] == "show") {
			return f[i+1]
		}
	}
	return ""
}

type runner func(ctx context.Context, name string, args ...string) error

func runCmd(ctx context.Context, name string, args ...string) error {
	return exec.CommandContext(ctx, name, args...).Run()
}

// deleteKeychain deletes every item of one keychain service: the lab's
// own, semper@<lab home>. It refuses the real Semper's service and any name
// not of that form.
func deleteKeychain(ctx context.Context, service, goos string, run runner) (int, error) {
	if service == config.KeychainService || !strings.HasPrefix(service, config.KeychainService+"@") {
		return 0, fmt.Errorf("the lab deletes only its own keychain service, not %q", service)
	}
	for _, former := range config.FormerKeychainServices {
		if service == former {
			return 0, fmt.Errorf("the lab deletes only its own keychain service, not %q", service)
		}
	}
	switch goos {
	case "darwin":
		// One item a call; the call fails once none is left.
		n := 0
		for n < 1000 {
			if err := run(ctx, "security", "delete-generic-password", "-s", service); err != nil {
				return n, nil
			}
			n++
		}
		return n, errors.New("more than 1000 keychain items: stopped")
	case "linux":
		if err := run(ctx, "secret-tool", "clear", "service", service); err != nil {
			return 0, nil // none, or no secret service: nothing to delete
		}
		return 1, nil
	}
	return 0, fmt.Errorf("the lab cleans the keychain on macOS and Linux only; delete the items of %q by hand", service)
}
