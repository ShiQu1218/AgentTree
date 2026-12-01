package proc

import (
	"os"
	"path/filepath"
	"testing"
)

func TestMergePath(t *testing.T) {
	tests := []struct {
		name    string
		current string
		saved   []string
		want    string
	}{
		{"adds new folders", `C:\a`, []string{`C:\b;C:\c`}, `C:\a;C:\b;C:\c`},
		{"skips folders already present, ignoring case and trailing slash", `C:\a;C:\B`, []string{`c:\b\;C:\a`}, `C:\a;C:\B`},
		{"skips empty entries", `C:\a`, []string{`;;C:\b;`, ``}, `C:\a;C:\b`},
		{"keeps current order and drops duplicates across sources", ``, []string{`C:\b`, `C:\b;C:\a`}, `C:\b;C:\a`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := mergePath(tt.current, tt.saved...); got != tt.want {
				t.Fatalf("mergePath(%q, %q) = %q, want %q", tt.current, tt.saved, got, tt.want)
			}
		})
	}
}

func TestLookPathFindsProgramAddedToSavedPathAfterStart(t *testing.T) {
	installed := t.TempDir()
	if err := os.WriteFile(filepath.Join(installed, "agenttree-fake-tool.exe"), nil, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", t.TempDir())
	original := SavedPath
	SavedPath = func() []string { return []string{installed} }
	t.Cleanup(func() { SavedPath = original })

	got, err := LookPath("agenttree-fake-tool")
	if err != nil {
		t.Fatalf("LookPath: %v", err)
	}
	if want := filepath.Join(installed, "agenttree-fake-tool.exe"); got != want {
		t.Fatalf("LookPath = %q, want %q", got, want)
	}
}

func TestLookPathStillFailsForMissingProgram(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	original := SavedPath
	SavedPath = func() []string { return []string{t.TempDir()} }
	t.Cleanup(func() { SavedPath = original })

	if _, err := LookPath("agenttree-missing-tool"); err == nil {
		t.Fatal("LookPath found a program that does not exist")
	}
}
