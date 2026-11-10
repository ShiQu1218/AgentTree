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

	"github.com/shirou/gopsutil/v4/process"
	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

const (
	runKey      = `Software\Microsoft\Windows\CurrentVersion\Run`
	runValue    = "AgentTree"
	replaceWait = 5 * time.Second
)

func target() (string, error) {
	base := os.Getenv("LOCALAPPDATA")
	if base == "" {
		return "", errors.New("LOCALAPPDATA is not set")
	}
	return filepath.Join(base, "AgentTree", "agenttree.exe"), nil
}

func register(path string) error {
	if err := registerAs(runValue, path); err != nil {
		return err
	}
	return StartDetached(path)
}

func unregister() error { return unregisterAs(runValue) }

func registerAs(name, path string) error {
	key, _, err := registry.CreateKey(registry.CURRENT_USER, runKey, registry.SET_VALUE)
	if err != nil {
		return fmt.Errorf("open the start-at-sign-in list: %w", err)
	}
	defer key.Close()
	if err := key.SetStringValue(name, `"`+path+`" start`); err != nil {
		return fmt.Errorf("register start at sign-in: %w", err)
	}
	return nil
}

func unregisterAs(name string) error {
	key, err := registry.OpenKey(registry.CURRENT_USER, runKey, registry.SET_VALUE)
	if err != nil {
		return fmt.Errorf("open the start-at-sign-in list: %w", err)
	}
	defer key.Close()
	if err := key.DeleteValue(name); err != nil && !errors.Is(err, registry.ErrNotExist) {
		return fmt.Errorf("remove start at sign-in: %w", err)
	}
	return nil
}

// StartDetached starts "<exe> run" with no console window and returns at once.
func StartDetached(exe string) error {
	cmd := exec.Command(exe, "run")
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.CREATE_NO_WINDOW | windows.CREATE_NEW_PROCESS_GROUP, HideWindow: true}
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("start AgentTree: %w", err)
	}
	return cmd.Process.Release()
}

// stopRunning ends every process started from the installed binary; Windows
// will not replace or delete a program that is running.
func stopRunning(installed string) {
	procs, err := process.Processes()
	if err != nil {
		return
	}
	self := int32(os.Getpid())
	for _, p := range procs {
		if p.Pid == self {
			continue
		}
		if exe, err := p.Exe(); err == nil && strings.EqualFold(filepath.Clean(exe), filepath.Clean(installed)) {
			_ = p.Kill()
		}
	}
}

// replace retries because a process that was just ended holds its file for a moment.
func replace(tmp, dst string) error {
	deadline := time.Now().Add(replaceWait)
	for {
		err := os.Rename(tmp, dst)
		if err == nil || time.Now().After(deadline) {
			return err
		}
		time.Sleep(100 * time.Millisecond)
	}
}

func removeBinary(installed string) error {
	deadline := time.Now().Add(replaceWait)
	for {
		err := os.Remove(installed)
		if err == nil || errors.Is(err, os.ErrNotExist) {
			_ = os.Remove(filepath.Dir(installed)) // only succeeds when empty
			return nil
		}
		if time.Now().After(deadline) {
			return err
		}
		time.Sleep(100 * time.Millisecond)
	}
}
