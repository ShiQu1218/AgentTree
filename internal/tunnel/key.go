package tunnel

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
)

const keyFile = "tunnel.key"

// LoadKey returns this machine's provider-ID secret, creating it on first use.
// A stable secret keeps published tunnel URLs valid across daemon restarts. A corrupt or empty key file (for example
// after a crash during the first write) is replaced rather than refused, so an unattended machine can still start.
func LoadKey(dir string) ([]byte, error) {
	path := filepath.Join(dir, keyFile)
	raw, err := os.ReadFile(path)
	switch {
	case err == nil:
		if key, ok := decodeKey(raw); ok {
			return key, nil
		}
		log.Printf("tunnel: %s is corrupt; creating a new key (published tunnel URLs change once)", keyFile)
	case !errors.Is(err, os.ErrNotExist):
		return nil, fmt.Errorf("read tunnel key: %w", err)
	}
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		return nil, fmt.Errorf("create tunnel key: %w", err)
	}
	if err := writeKeyAtomically(dir, path, key); err != nil {
		return nil, fmt.Errorf("write tunnel key: %w", err)
	}
	return key, nil
}

// writeKeyAtomically writes key to a private temp file in dir and renames it into place, so a crash never leaves a
// partially written key file behind.
func writeKeyAtomically(dir, path string, key []byte) error {
	f, err := os.CreateTemp(dir, keyFile+".tmp*")
	if err != nil {
		return err
	}
	tmp := f.Name()
	_, err = f.WriteString(hex.EncodeToString(key))
	err = errors.Join(err, f.Sync(), f.Close())
	if err == nil {
		err = os.Rename(tmp, path)
	}
	if err != nil {
		_ = os.Remove(tmp)
	}
	return err
}

func decodeKey(raw []byte) ([]byte, bool) {
	key, err := hex.DecodeString(strings.TrimSpace(string(raw)))
	return key, err == nil && len(key) == 32
}

// providerID derives a stable, unguessable ID for one node's target, or a random one without a key.
func (m *Manager) providerID(node, target string) string {
	if len(m.ProviderKey) == 0 {
		return newID()
	}
	mac := hmac.New(sha256.New, m.ProviderKey)
	mac.Write([]byte(node + "\x00" + target))
	return hex.EncodeToString(mac.Sum(nil)[:16])
}
