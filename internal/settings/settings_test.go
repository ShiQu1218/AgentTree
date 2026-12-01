package settings

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"testing"
)

func TestConcurrentWritersPreserveFields(t *testing.T) {
	dir := t.TempDir()
	var wg sync.WaitGroup
	for key, raw := range map[string]json.RawMessage{"machine": json.RawMessage(`"B"`), "allowAccess": json.RawMessage(`"off"`)} {
		wg.Go(func() {
			if err := Update(dir, map[string]json.RawMessage{key: raw}); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	raw, err := os.ReadFile(filepath.Join(dir, "settings.json"))
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]string
	if json.Unmarshal(raw, &got) != nil || got["machine"] != "B" || got["allowAccess"] != "off" {
		t.Fatal("settings field lost")
	}
}

func TestUpdateReplacesLeftoverTempFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "settings.json")
	// A crash between writing and renaming leaves this behind, possibly with a wider mode.
	if err := os.WriteFile(path+".tmp", []byte("partial"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := Update(dir, map[string]json.RawMessage{"machine": json.RawMessage(`"A"`)}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path + ".tmp"); !os.IsNotExist(err) {
		t.Fatalf("temp file left behind: %v", err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
		t.Fatalf("mode = %v, want 0600", info.Mode().Perm())
	}
}
