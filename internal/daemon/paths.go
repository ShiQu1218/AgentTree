package daemon

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
)

// DefaultDataDir is %APPDATA%\AgentTree on Windows and ~/.config/agenttree elsewhere.
func DefaultDataDir() (string, error) {
	base, err := os.UserConfigDir()
	if err != nil {
		return "", fmt.Errorf("find the settings folder: %w", err)
	}
	if runtime.GOOS == "windows" {
		return filepath.Join(base, "AgentTree"), nil
	}
	return filepath.Join(base, "agenttree"), nil
}
