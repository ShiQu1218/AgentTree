// Package settings serializes updates to the daemon's shared settings file.
package settings

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sync"
)

var mu sync.Mutex

// rename is swapped in tests to make the final step fail.
var rename = os.Rename

func Update(dir string, values map[string]json.RawMessage) error {
	mu.Lock()
	defer mu.Unlock()
	path := filepath.Join(dir, "settings.json")
	all := map[string]json.RawMessage{}
	raw, err := os.ReadFile(path)
	if err == nil {
		if err := json.Unmarshal(raw, &all); err != nil {
			return err
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if all == nil {
		return errors.New("Invalid settings object.")
	}
	for key, value := range values {
		all[key] = value
	}
	raw, err = json.MarshalIndent(all, "", "  ")
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := writeSynced(tmp, raw); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	if err := rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

// writeSynced flushes to disk before the rename, so a power cut cannot leave an
// empty settings.json: it holds the machine ID and the access settings.
func writeSynced(path string, raw []byte) error {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	// A leftover file keeps its old mode, so set it again.
	if err := f.Chmod(0o600); err != nil {
		f.Close()
		return err
	}
	if _, err := f.Write(raw); err != nil {
		f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}
