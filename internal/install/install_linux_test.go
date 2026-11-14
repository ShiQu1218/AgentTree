package install

import (
	"strings"
	"testing"
)

func TestDesktopFile(t *testing.T) {
	entry := desktopFile("/home/user name/.local/bin/agenttree")
	for _, want := range []string{
		"[Desktop Entry]",
		"Name=AgentTree",
		`Exec="/home/user name/.local/bin/agenttree" open`,
		"Terminal=false",
	} {
		if !strings.Contains(entry, want) {
			t.Errorf("desktop file missing %q:\n%s", want, entry)
		}
	}
}
