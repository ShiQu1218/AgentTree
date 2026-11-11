package server

import (
	"os"
	"os/exec"
	"testing"

	"github.com/ShiQu1218/AgentTree/internal/proc"
)

func linkUIDirectory(t *testing.T, target, link string) {
	t.Helper()
	if err := os.Symlink(target, link); err == nil {
		return
	}
	// Junctions test directory reparse-point escapes without Windows symlink privileges.
	cmd := exec.Command("cmd", "/c", "mklink", "/J", link, target)
	proc.HideWindow(cmd)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("junction: %v: %s", err, out)
	}
}
