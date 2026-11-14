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

func TestDesktopFileEscapesSpecialCharacters(t *testing.T) {
	entry := desktopFile(`/home/a$b/x"y/agenttree`)
	if want := `Exec="/home/a\\$b/x\\"y/agenttree" open`; !strings.Contains(entry, want) {
		t.Errorf("desktop file missing %s:\n%s", want, entry)
	}
}
