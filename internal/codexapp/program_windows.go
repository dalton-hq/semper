//go:build windows

package codexapp

import (
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"syscall"
)

const noWindow = 0x08000000 // CREATE_NO_WINDOW

func ownGroup() *syscall.SysProcAttr {
	return &syscall.SysProcAttr{CreationFlags: syscall.CREATE_NEW_PROCESS_GROUP | noWindow, HideWindow: true}
}

// killGroup ends Codex and what it started: Windows has no signal for that,
// and its own taskkill does it.
func killGroup(pid int) {
	kill := exec.Command(filepath.Join(os.Getenv("SystemRoot"), "System32", "taskkill.exe"), "/T", "/F", "/PID", strconv.Itoa(pid))
	kill.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	_ = kill.Run()
}

// killRest does nothing: once Codex ended, its number may be another
// program's. What it started ends when its own pipes close.
func killRest(int) {}
