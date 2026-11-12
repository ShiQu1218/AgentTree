package settings

import (
	"encoding/json"
	"os"
	"path/filepath"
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
