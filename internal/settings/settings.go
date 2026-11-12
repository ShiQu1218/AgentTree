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
	if err := os.WriteFile(path+".tmp", raw, 0600); err != nil {
		return err
	}
	if err := os.Chmod(path+".tmp", 0600); err != nil {
		return err
	}
	return os.Rename(path+".tmp", path)
}
