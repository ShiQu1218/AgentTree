package proc

import (
	"fmt"
	"path/filepath"

	"golang.org/x/sys/windows"
)

// Elevated reports whether this process runs with administrator rights.
func Elevated() bool { return windows.GetCurrentProcessToken().IsElevated() }

// AdminDir is the folder for code that runs with administrator rights: %ProgramFiles%\AgentTree,
// which only administrators may change. Its location comes from the system's known-folder
// registry, not the environment, which any program running as the user can change.
func AdminDir() (string, error) {
	base, err := windows.KnownFolderPath(windows.FOLDERID_ProgramFiles, 0)
	if err != nil {
		return "", fmt.Errorf("find the Program Files folder: %w", err)
	}
	return filepath.Join(base, "AgentTree"), nil
}
