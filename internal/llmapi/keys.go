// Package llmapi serves an OpenAI-compatible endpoint in front of the LLMs wired to an llm-api node.
package llmapi

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"sync"
)

const (
	keyFile   = "llm-api-keys.json"
	keyPrefix = "at_"
	keyBytes  = 32
)

// KeyStore keeps one API key per llm-api node. Keys live only in a 0600 file under the
// data directory; they are never part of node fields or published state.
type KeyStore struct {
	path string
	mu   sync.Mutex
	keys map[string]string
}

// LoadKeys reads the key file in dir. A missing file is an empty store; on Unix a file
// that other users can read is refused.
func LoadKeys(dir string) (*KeyStore, error) {
	return loadStore(dir, keyFile)
}

// loadStore reads a 0600 string map file; the key file and the loaded-model record share it.
func loadStore(dir, file string) (*KeyStore, error) {
	ks := &KeyStore{path: filepath.Join(dir, file), keys: map[string]string{}}
	info, err := os.Stat(ks.path)
	if errors.Is(err, fs.ErrNotExist) {
		return ks, nil
	}
	if err != nil {
		return nil, err
	}
	if runtime.GOOS != "windows" && info.Mode().Perm()&0o077 != 0 {
		return nil, fmt.Errorf("llmapi: %s has unsafe permissions %v; run chmod 600 on it", ks.path, info.Mode().Perm())
	}
	raw, err := os.ReadFile(ks.path)
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(raw, &ks.keys); err != nil {
		return nil, fmt.Errorf("llmapi: %s is unreadable: %w", ks.path, err)
	}
	if ks.keys == nil {
		ks.keys = map[string]string{}
	}
	return ks, nil
}

// Ensure returns the node's key, creating one when it has none.
func (ks *KeyStore) Ensure(nodeID string) (string, error) {
	ks.mu.Lock()
	defer ks.mu.Unlock()
	if key, ok := ks.keys[nodeID]; ok {
		return key, nil
	}
	return ks.setLocked(nodeID)
}

// Regenerate replaces the node's key; the old one stops verifying.
func (ks *KeyStore) Regenerate(nodeID string) (string, error) {
	ks.mu.Lock()
	defer ks.mu.Unlock()
	return ks.setLocked(nodeID)
}

// Delete forgets the node's key. A node without a key is not an error.
func (ks *KeyStore) Delete(nodeID string) error {
	ks.mu.Lock()
	defer ks.mu.Unlock()
	if _, ok := ks.keys[nodeID]; !ok {
		return nil
	}
	next := maps.Clone(ks.keys)
	delete(next, nodeID)
	if err := ks.write(next); err != nil {
		return err
	}
	ks.keys = next
	return nil
}

// get returns the stored value of id, "" when there is none.
func (ks *KeyStore) get(id string) string {
	ks.mu.Lock()
	defer ks.mu.Unlock()
	return ks.keys[id]
}

// set stores value under id.
func (ks *KeyStore) set(id, value string) error {
	ks.mu.Lock()
	defer ks.mu.Unlock()
	next := maps.Clone(ks.keys)
	next[id] = value
	if err := ks.write(next); err != nil {
		return err
	}
	ks.keys = next
	return nil
}

// Verify reports whether token is the node's current key, in constant time.
func (ks *KeyStore) Verify(nodeID, token string) bool {
	ks.mu.Lock()
	key, ok := ks.keys[nodeID]
	ks.mu.Unlock()
	return ok && token != "" && subtle.ConstantTimeCompare([]byte(key), []byte(token)) == 1
}

func (ks *KeyStore) setLocked(nodeID string) (string, error) {
	var b [keyBytes]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	key := keyPrefix + hex.EncodeToString(b[:])
	next := maps.Clone(ks.keys)
	next[nodeID] = key
	if err := ks.write(next); err != nil {
		return "", err
	}
	ks.keys = next
	return key, nil
}

// write replaces the file atomically so a crash never leaves half a key file.
func (ks *KeyStore) write(keys map[string]string) error {
	raw, err := json.Marshal(keys)
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(ks.path), filepath.Base(ks.path)+".*.tmp")
	if err != nil {
		return err
	}
	done := false
	defer func() {
		if !done {
			_ = tmp.Close()
			_ = os.Remove(tmp.Name())
		}
	}()
	// Windows has no Unix modes; Chmod there only toggles read-only and may fail harmlessly.
	if err := tmp.Chmod(0o600); err != nil && runtime.GOOS != "windows" {
		return err
	}
	if _, err := tmp.Write(raw); err != nil {
		return err
	}
	if err := tmp.Sync(); err != nil {
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmp.Name(), ks.path); err != nil {
		return err
	}
	done = true
	return nil
}
