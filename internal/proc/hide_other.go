//go:build !windows

// Package proc holds small helpers for running child programs.
package proc

import "os/exec"

// HideWindow does nothing outside Windows.
func HideWindow(*exec.Cmd) {}
