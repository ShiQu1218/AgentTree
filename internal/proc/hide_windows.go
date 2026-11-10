// Package proc holds small helpers for running child programs.
package proc

import (
	"os/exec"
	"syscall"
)

// HideWindow stops a console window from flashing when the daemon has none.
func HideWindow(cmd *exec.Cmd) { cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true} }
