//go:build !windows

package codexapp

import "syscall"

// ownGroup puts Codex in a process group of its own, so that all it starts
// ends with it.
func ownGroup() *syscall.SysProcAttr { return &syscall.SysProcAttr{Setpgid: true} }

func killGroup(pid int) { _ = syscall.Kill(-pid, syscall.SIGKILL) }

// killRest ends what Codex started and left behind when it ended itself.
func killRest(pid int) { killGroup(pid) }
