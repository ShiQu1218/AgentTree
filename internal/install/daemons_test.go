package install

import (
	"strings"
	"testing"
)

func TestIsDaemonMatchesOnlyOtherRunProcesses(t *testing.T) {
	const installed = `/opt/agenttree/agenttree`
	same := func(a, b string) bool { return a == b }
	for _, tc := range []struct {
		name      string
		pid       int32
		exe       string
		args      []string
		installed string
		want      bool
	}{
		{"daemon", 10, installed, []string{installed, "run"}, installed, true},
		{"replaced daemon on Linux", 10, installed + " (deleted)", []string{installed, "run"}, installed, true},
		{"update command", 10, installed, []string{installed, "update"}, installed, false},
		{"no subcommand", 10, installed, []string{installed}, installed, false},
		{"other binary", 10, "/usr/bin/other", []string{"/usr/bin/other", "run"}, installed, false},
		{"self", 1, installed, []string{installed, "run"}, installed, false},
		{"parent", 2, installed, []string{installed, "run"}, installed, false},
	} {
		if got := isDaemon(tc.pid, 1, 2, tc.exe, tc.args, tc.installed, same); got != tc.want {
			t.Errorf("%s: got %v", tc.name, got)
		}
	}
	if !isDaemon(10, 1, 2, `C:\Users\A\AGENTTREE.EXE`, []string{"agenttree.exe", "run"}, `C:\Users\A\agenttree.exe`, strings.EqualFold) {
		t.Error("Windows paths must compare without case")
	}
}
