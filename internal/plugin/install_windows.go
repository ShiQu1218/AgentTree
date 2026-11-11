package plugin

import (
	"context"
	"os/exec"
	"path/filepath"
	"strconv"
	"time"

	"github.com/ShiQu1218/AgentTree/internal/proc"
	"golang.org/x/sys/windows"
)

func configureGitCancellation(cmd *exec.Cmd) error {
	dir, err := windows.GetSystemDirectory()
	if err != nil {
		return err
	}
	cmd.Cancel = func() error {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		kill := exec.CommandContext(ctx, filepath.Join(dir, "taskkill.exe"), "/PID", strconv.Itoa(cmd.Process.Pid), "/T", "/F")
		proc.HideWindow(kill)
		if err := kill.Run(); err != nil {
			return cmd.Process.Kill()
		}
		return nil
	}
	return nil
}
