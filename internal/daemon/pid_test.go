package daemon

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"testing"
)

func TestCheckPID(t *testing.T) {
	for _, tt := range []struct {
		raw, exe    string
		alive, want bool
	}{
		{"123", "/bin/agenttree", true, true},
		{"123", `C:\Apps\agenttree.exe`, true, true},
		{"123", "/bin/other", true, false},
		{"123", "/bin/agenttree", false, false},
		{"bad", "/bin/agenttree", true, false},
		{"-1", "/bin/agenttree", true, false},
	} {
		err := checkPID([]byte(tt.raw), func(pid int32) (string, error) {
			if pid != 123 {
				t.Fatalf("unexpected pid %d", pid)
			}
			if !tt.alive {
				return "", errors.New("dead")
			}
			return tt.exe, nil
		})
		if (err == nil) != tt.want {
			t.Errorf("%+v: %v", tt, err)
		}
	}
}

func TestPIDFileLifecycle(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "agenttree.pid.tmp"), []byte("stale"), 0644); err != nil {
		t.Fatal(err)
	}
	cleanup, err := writePID(dir)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "agenttree.pid")
	raw, err := os.ReadFile(path)
	if err != nil || string(raw) != strconv.Itoa(os.Getpid()) {
		t.Fatalf("pid %q: %v", raw, err)
	}
	if runtime.GOOS != "windows" {
		info, err := os.Stat(path)
		if err != nil || info.Mode().Perm() != 0600 {
			t.Fatalf("PID permissions: %v %v", info, err)
		}
	}
	cleanup()
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("PID file remains: %v", err)
	}
}
