package plugin

import (
	"strings"
	"testing"

	"github.com/ShiQu1218/AgentTree/internal/proc"
)

func TestMergeEnvironmentIncludesPathSavedAfterStart(t *testing.T) {
	installed := t.TempDir()
	t.Setenv("PATH", t.TempDir())
	original := proc.SavedPath
	proc.SavedPath = func() []string { return []string{installed} }
	t.Cleanup(func() { proc.SavedPath = original })

	for _, entry := range mergeEnvironment(nil) {
		if name, value, _ := strings.Cut(entry, "="); strings.EqualFold(name, "PATH") {
			if !strings.Contains(value, installed) {
				t.Fatalf("PATH %q lacks saved folder %q", value, installed)
			}
			return
		}
	}
	t.Fatal("environment has no PATH")
}
