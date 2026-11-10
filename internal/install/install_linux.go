package install

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
)

const unitName = "agenttree.service"

func target() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("find the home folder: %w", err)
	}
	return filepath.Join(home, ".local", "bin", "agenttree"), nil
}

func unitPath() (string, error) {
	config, err := os.UserConfigDir()
	if err != nil {
		return "", fmt.Errorf("find the settings folder: %w", err)
	}
	return filepath.Join(config, "systemd", "user", unitName), nil
}

func systemctl(args ...string) error {
	out, err := exec.Command("systemctl", append([]string{"--user"}, args...)...).CombinedOutput()
	if err != nil {
		return fmt.Errorf("systemctl --user %s: %w: %s", strings.Join(args, " "), err, strings.TrimSpace(string(out)))
	}
	return nil
}

func register(path string) error {
	unit, err := unitPath()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(unit), 0o755); err != nil {
		return fmt.Errorf("create %s: %w", filepath.Dir(unit), err)
	}
	if err := os.WriteFile(unit, []byte(unitFile(path)), 0o644); err != nil {
		return fmt.Errorf("write %s: %w", unit, err)
	}
	if err := systemctl("daemon-reload"); err != nil {
		return serviceHelp(err, path)
	}
	if err := systemctl("enable", "--now", unitName); err != nil {
		return serviceHelp(err, path)
	}
	return nil
}

func unregister() error {
	unit, err := unitPath()
	if err != nil {
		return err
	}
	if _, err := os.Stat(unit); errors.Is(err, os.ErrNotExist) {
		return nil
	}
	_ = systemctl("disable", "--now", unitName) // already stopped is fine
	if err := os.Remove(unit); err != nil {
		return fmt.Errorf("remove %s: %w", unit, err)
	}
	return systemctl("daemon-reload")
}

// StartDetached starts "<exe> run" in its own session and returns at once.
func StartDetached(exe string) error {
	cmd := exec.Command(exe, "run")
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("start AgentTree: %w", err)
	}
	return cmd.Process.Release()
}

func stopRunning(string) { _ = systemctl("stop", unitName) } // not installed yet is fine

func replace(tmp, dst string) error { return os.Rename(tmp, dst) }

func removeBinary(installed string) error {
	if err := os.Remove(installed); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}
