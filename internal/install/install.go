// Package install puts the binary in the user's profile and starts it at sign-in.
// Nothing here needs administrator rights.
package install

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// Install copies exe to its permanent place, registers start at sign-in and
// starts the daemon. It replaces a copy that is already installed and running.
func Install(exe string) (installed string, err error) {
	installed, err = target()
	if err != nil {
		return "", err
	}
	if err := copyFile(exe, installed, func() { stopRunning(installed) }); err != nil {
		return "", err
	}
	if err := register(installed); err != nil {
		return "", err
	}
	return installed, nil
}

// Uninstall stops the daemon and removes the registration and the binary. The data folder is kept.
func Uninstall() error {
	installed, err := target()
	if err != nil {
		return err
	}
	if err := unregister(); err != nil {
		return err
	}
	stopRunning(installed)
	if err := removeBinary(installed); err != nil {
		return fmt.Errorf("remove %s: %w", installed, err)
	}
	return nil
}

// copyFile replaces dst with src through a temporary file, so a failed copy leaves dst intact.
func copyFile(src, dst string, beforeReplace func()) error {
	if same, err := sameFile(src, dst); err != nil {
		return err
	} else if same {
		if beforeReplace != nil {
			beforeReplace()
		}
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return fmt.Errorf("create %s: %w", filepath.Dir(dst), err)
	}
	in, err := os.Open(src)
	if err != nil {
		return fmt.Errorf("open %s: %w", src, err)
	}
	defer in.Close()
	tmp := dst + ".new"
	out, err := os.OpenFile(tmp, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o755)
	if err != nil {
		return fmt.Errorf("create %s: %w", tmp, err)
	}
	_, copyErr := io.Copy(out, in)
	closeErr := out.Close()
	if copyErr == nil {
		copyErr = closeErr
	}
	if copyErr == nil {
		if beforeReplace != nil {
			beforeReplace()
		}
		copyErr = replace(tmp, dst)
	}
	if copyErr != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("install %s: %w", dst, copyErr)
	}
	return nil
}

func sameFile(a, b string) (bool, error) {
	infoA, err := os.Stat(a)
	if err != nil {
		return false, fmt.Errorf("open %s: %w", a, err)
	}
	infoB, err := os.Stat(b)
	if err != nil {
		return false, nil // the destination does not exist yet
	}
	return os.SameFile(infoA, infoB), nil
}

// serviceHelp turns a systemd failure into something the user can act on. A
// machine reached over SSH often has no systemd user session.
func serviceHelp(err error, installed string) error {
	return fmt.Errorf("%w\nAgentTree is installed but could not be set to start at sign-in.\n"+
		"Start it now with: %s start\n"+
		"To start it at boot on a computer with no screen, run once: loginctl enable-linger \"$USER\"", err, installed)
}

// unitFile is the systemd user unit that runs the daemon while the user is signed in.
func unitFile(exe string) string {
	exe = strings.ReplaceAll(exe, "%", "%%")
	if strings.ContainsAny(exe, " \t") {
		exe = `"` + exe + `"`
	}
	return `[Unit]
Description=AgentTree
After=network-online.target
Wants=network-online.target

[Service]
ExecStart=` + exe + ` run
Restart=on-failure
RestartSec=5

[Install]
WantedBy=default.target
`
}
