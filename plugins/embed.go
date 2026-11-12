// Package plugins installs the declarative engines shipped with AgentTree.
package plugins

import (
	"crypto/rand"
	"embed"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"
)

//go:embed */plugin.yaml
var manifests embed.FS

// Install adds missing bundled plugins and upgrades older, non-git copies.
func Install(dataDir string) error {
	dir := filepath.Join(dataDir, "plugins")
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer root.Close()
	entries, err := manifests.ReadDir(".")
	if err != nil {
		return err
	}
	var errs []error
	for _, entry := range entries {
		if err := install(root, entry.Name()); err != nil {
			errs = append(errs, fmt.Errorf("bundled plugin %s: %w", entry.Name(), err))
		}
	}
	return errors.Join(errs...)
}

func install(root *os.Root, name string) error {
	if _, err := root.Lstat(name + "/.agenttree-source.json"); err == nil {
		return nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	path := name + "/plugin.yaml"
	raw, err := manifests.ReadFile(path)
	if err != nil {
		return err
	}
	wanted, err := version(raw)
	if err != nil {
		return err
	}
	if current, err := root.ReadFile(path); err == nil {
		have, err := version(current)
		if err != nil {
			return err
		}
		if slices.Compare(wanted[:], have[:]) <= 0 {
			return nil
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if err := root.MkdirAll(name, 0700); err != nil {
		return err
	}
	tmp := name + "/.plugin-" + rand.Text() + ".tmp"
	f, err := root.OpenFile(tmp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	defer root.Remove(tmp)
	_, writeErr := f.Write(raw)
	if writeErr == nil {
		writeErr = f.Sync()
	}
	if err := f.Close(); err != nil && writeErr == nil {
		writeErr = err
	}
	if writeErr != nil {
		return writeErr
	}
	return root.Rename(tmp, path)
}

func version(raw []byte) ([3]uint64, error) {
	var header struct{ Version string }
	var result [3]uint64
	if err := yaml.Unmarshal(raw, &header); err != nil {
		return result, err
	}
	// shortcut: bundled releases use major.minor.patch; add prereleases when one ships.
	parts := strings.Split(header.Version, ".")
	if len(parts) == len(result) {
		for i, part := range parts {
			value, err := strconv.ParseUint(part, 10, 64)
			if err != nil {
				return result, fmt.Errorf("preserving unrecognized version %q", header.Version)
			}
			result[i] = value
		}
		return result, nil
	}
	return result, fmt.Errorf("preserving unrecognized version %q", header.Version)
}
