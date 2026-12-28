//go:build windows

package tunnel

import (
	"os"
	"syscall"
)

// detachedProcess is DETACHED_PROCESS: no console of Semper's.
const detachedProcess = 0x00000008

// stillActive is STILL_ACTIVE, the exit code of a process that runs.
const stillActive = 259

func ownGroup() *syscall.SysProcAttr {
	return &syscall.SysProcAttr{CreationFlags: syscall.CREATE_NEW_PROCESS_GROUP | detachedProcess, HideWindow: true}
}

// Alive reports whether pid runs.
func (ExecRunner) Alive(pid int) bool {
	if pid <= 0 {
		return false
	}
	h, err := syscall.OpenProcess(syscall.PROCESS_QUERY_INFORMATION, false, uint32(pid))
	if err != nil {
		return false
	}
	defer syscall.CloseHandle(h)
	var code uint32
	if err := syscall.GetExitCodeProcess(h, &code); err != nil {
		return false
	}
	return code == stillActive
}

// terminate ends pid: Windows has no gentle signal for a detached process.
func terminate(pid int) error { return kill(pid) }

func kill(pid int) error {
	p, err := os.FindProcess(pid)
	if err != nil {
		return nil // it ended
	}
	return p.Kill()
}
