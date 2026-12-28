//go:build !windows

package main

import "syscall"

// detached runs the lab's Semper in its own session: it outlives make and
// the terminal, and no hangup from either reaches it.
func detached() *syscall.SysProcAttr { return &syscall.SysProcAttr{Setsid: true} }
