//go:build !windows

package tunnel

import (
	"errors"
	"syscall"
)

func ownGroup() *syscall.SysProcAttr { return &syscall.SysProcAttr{Setpgid: true} }

// Alive reports whether pid runs and is this user's.
func (ExecRunner) Alive(pid int) bool {
	return pid > 0 && syscall.Kill(pid, 0) == nil
}

// terminate sends SIGTERM to pid's group, which Semper made with it as its
// leader, or to pid alone when it leads none.
func terminate(pid int) error {
	err := syscall.Kill(-pid, syscall.SIGTERM)
	if errors.Is(err, syscall.ESRCH) {
		err = syscall.Kill(pid, syscall.SIGTERM)
	}
	return err
}

func kill(pid int) error {
	err := syscall.Kill(-pid, syscall.SIGKILL)
	if errors.Is(err, syscall.ESRCH) {
		err = syscall.Kill(pid, syscall.SIGKILL)
	}
	if errors.Is(err, syscall.ESRCH) {
		return nil // it ended
	}
	return err
}
