package install

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestUnitFile(t *testing.T) {
	unit := unitFile("/home/u/.local/bin/agenttree")
	for _, want := range []string{"ExecStart=/home/u/.local/bin/agenttree run", "Restart=on-failure", "WantedBy=default.target"} {
		if !strings.Contains(unit, want) {
			t.Errorf("unit file lacks %q:\n%s", want, unit)
		}
	}
}

func TestUnitFileQuotesPathsWithSpaces(t *testing.T) {
	if unit := unitFile("/home/a b/agenttree"); !strings.Contains(unit, `ExecStart="/home/a b/agenttree" run`) {
		t.Fatalf("unit file:\n%s", unit)
	}
}

func TestCopyReplacesExisting(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "new")
	dst := filepath.Join(dir, "sub", "agenttree")
	if err := os.WriteFile(src, []byte("new binary"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dst, []byte("old binary, longer than the new one"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := copyFile(src, dst); err != nil {
		t.Fatal(err)
	}
	raw, _ := os.ReadFile(dst)
	if string(raw) != "new binary" {
		t.Fatalf("content = %q", raw)
	}
	if runtime.GOOS != "windows" {
		info, _ := os.Stat(dst)
		if info.Mode().Perm()&0o100 == 0 {
			t.Fatalf("mode = %v, want executable", info.Mode().Perm())
		}
	}
	if leftovers, _ := filepath.Glob(dst + ".*"); len(leftovers) != 0 {
		t.Fatalf("temporary files left behind: %v", leftovers)
	}
}

func TestCopyOntoItselfKeepsFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "agenttree")
	if err := os.WriteFile(path, []byte("binary"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := copyFile(path, path); err != nil {
		t.Fatal(err)
	}
	if raw, _ := os.ReadFile(path); string(raw) != "binary" {
		t.Fatalf("content = %q", raw)
	}
}

func TestCopyCreatesFolder(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "new")
	if err := os.WriteFile(src, []byte("x"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := copyFile(src, filepath.Join(dir, "a", "b", "agenttree")); err != nil {
		t.Fatal(err)
	}
}

func TestServiceHelpExplainsWhatToDo(t *testing.T) {
	err := serviceHelp(errors.New("Failed to connect to bus"), "/home/u/.local/bin/agenttree")
	for _, want := range []string{"Failed to connect to bus", "/home/u/.local/bin/agenttree start", "loginctl enable-linger"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("message lacks %q: %v", want, err)
		}
	}
}

func TestUnitFileEscapesPercent(t *testing.T) {
	unit := unitFile("/home/100%/agenttree")
	for _, want := range []string{"ExecStart=/home/100%%/agenttree run", "Wants=network-online.target"} {
		if !strings.Contains(unit, want) {
			t.Fatalf("missing %q: %s", want, unit)
		}
	}
}
