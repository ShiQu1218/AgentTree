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
	if err := copyFile(src, dst, nil); err != nil {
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
	if err := copyFile(path, path, nil); err != nil {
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
	if err := copyFile(src, filepath.Join(dir, "a", "b", "agenttree"), nil); err != nil {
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

func TestFailedCopyDoesNotStopDaemon(t *testing.T) {
	stopped := false
	dst := filepath.Join(t.TempDir(), "agenttree")
	if err := copyFile("missing-source", dst, func() { stopped = true }); err == nil {
		t.Fatal("expected failure")
	}
	if stopped {
		t.Fatal("stopped before staging succeeded")
	}
}

func TestStopsOnlyAfterStaging(t *testing.T) {
	dir := t.TempDir()
	src, dst := filepath.Join(dir, "source"), filepath.Join(dir, "agenttree")
	os.WriteFile(src, []byte("new"), 0700)
	os.WriteFile(dst, []byte("old"), 0700)
	stopped := false
	err := copyFile(src, dst, func() {
		staged, _ := os.ReadFile(dst + ".new")
		old, _ := os.ReadFile(dst)
		if string(staged) != "new" || string(old) != "old" {
			t.Fatal("not safely staged")
		}
		stopped = true
	})
	if err != nil || !stopped {
		t.Fatalf("err=%v stopped=%v", err, stopped)
	}
}
