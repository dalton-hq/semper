package main

import "syscall"

// detached on Windows: the lab is built for macOS and Linux (docs/LAB.md),
// so this only keeps the package compiling.
func detached() *syscall.SysProcAttr { return &syscall.SysProcAttr{} }
