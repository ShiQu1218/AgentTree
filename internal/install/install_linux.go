package install

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"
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
	_ = createDesktopEntry(path)
	return nil
}

func unregister() error {
	_ = removeDesktopEntry()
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

func desktopPath() (string, error) {
	data := os.Getenv("XDG_DATA_HOME")
	if data == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		data = filepath.Join(home, ".local", "share")
	}
	return filepath.Join(data, "applications", "agenttree.desktop"), nil
}

func desktopFile(exe string) string {
	// Desktop Entry spec: inside quotes " ` $ \ need a backslash, and the string-value
	// unescape runs first, so each of those backslashes is itself doubled on disk.
	quoted := exe
	if strings.ContainsAny(quoted, " \t\"`$\\") {
		quoted = `"` + strings.NewReplacer(`\`, `\\\\`, `"`, `\\"`, "`", "\\\\`", `$`, `\\$`).Replace(quoted) + `"`
	}
	return "[Desktop Entry]\nType=Application\nName=AgentTree\nComment=Wire your computers, engines and agents together\nExec=" + quoted + " open\nTerminal=false\nCategories=Utility;Development;\n"
}

func createDesktopEntry(exe string) error {
	p, err := desktopPath()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return err
	}
	return os.WriteFile(p, []byte(desktopFile(exe)), 0o644)
}

func removeDesktopEntry() error {
	p, err := desktopPath()
	if err != nil {
		return err
	}
	if err := os.Remove(p); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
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

const stopWait = 3 * time.Second

// daemonProcess is what stopRunning needs from a running daemon; tests replace it.
type daemonProcess interface {
	SendSignal(syscall.Signal) error
	IsRunning() (bool, error)
}

var findDaemons = func(installed string) []daemonProcess {
	var list []daemonProcess
	for _, p := range daemonProcesses(installed, func(a, b string) bool { return a == b }) {
		list = append(list, p)
	}
	return list
}

// stopRunning stops the systemd unit first, so Restart=on-failure cannot revive it,
// then the daemons that "agenttree start" or "open" launched outside systemd.
func stopRunning(installed string) {
	_ = systemctl("stop", unitName) // not installed yet is fine
	stopDaemons(findDaemons(installed), stopWait)
}

func stopDaemons(daemons []daemonProcess, wait time.Duration) {
	for _, p := range daemons {
		_ = p.SendSignal(syscall.SIGTERM)
	}
	deadline := time.Now().Add(wait)
	for _, p := range daemons {
		for {
			running, err := p.IsRunning()
			if err != nil || !running {
				break
			}
			if time.Now().After(deadline) {
				_ = p.SendSignal(syscall.SIGKILL)
				break
			}
			time.Sleep(50 * time.Millisecond)
		}
	}
}

func replace(tmp, dst string) error { return os.Rename(tmp, dst) }

func removeBinary(installed string) error {
	if err := os.Remove(installed); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}
