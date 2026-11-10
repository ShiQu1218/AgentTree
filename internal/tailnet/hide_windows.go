package tailnet

import (
	"os/exec"
	"syscall"
)

// hideWindow stops a console window from flashing when the daemon has none.
func hideWindow(cmd *exec.Cmd) { cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true} }
