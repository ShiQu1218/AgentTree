package proc

import "os/exec"

// SavedPath returns the PATH lists saved outside this process (the registry on Windows,
// nothing elsewhere). Tests that empty PATH replace it to stay isolated from the machine.
var SavedPath = savedPath

// LookPath is exec.LookPath that, on a miss, reloads PATH from the system's saved
// settings and tries again. The daemon runs for days and otherwise keeps the PATH it
// started with, so programs installed afterwards would stay invisible until a restart.
func LookPath(file string) (string, error) {
	path, err := exec.LookPath(file)
	if err == nil {
		return path, nil
	}
	// Retry even when this call added nothing: a concurrent miss may have just reloaded PATH.
	ReloadPath()
	return exec.LookPath(file)
}
