// Package plugins embeds the declarative agents shipped with AgentTree.
package plugins

import (
	"embed"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"
)

//go:embed */plugin.yaml
var files embed.FS

// Install updates shipped manifests only; git-managed folders always belong to the user.
func Install(dataDir string) error {
	entries, err := files.ReadDir(".")
	if err != nil {
		return err
	}
	for _, entry := range entries {
		name := entry.Name()
		raw, err := files.ReadFile(name + "/plugin.yaml")
		if err != nil {
			return err
		}
		dir := filepath.Join(dataDir, "plugins", name)
		if _, err = os.Stat(filepath.Join(dir, ".agenttree-source.json")); err == nil {
			continue
		} else if !os.IsNotExist(err) {
			return err
		}
		path := filepath.Join(dir, "plugin.yaml")
		old, err := os.ReadFile(path)
		if err == nil {
			newer, err := newerVersion(raw, old)
			if err != nil {
				return fmt.Errorf("%s: %w", path, err)
			}
			if !newer {
				continue
			}
		} else if !os.IsNotExist(err) {
			return err
		}
		if err = os.MkdirAll(dir, 0700); err != nil {
			return err
		}
		// Rename in the same directory so a failed update preserves the previous manifest.
		tmp, err := os.CreateTemp(dir, ".manifest-*")
		if err != nil {
			return err
		}
		tempName := tmp.Name()
		_, writeErr := tmp.Write(raw)
		closeErr := tmp.Close()
		if err = errors.Join(writeErr, closeErr); err == nil {
			err = os.Rename(tempName, path)
		}
		_ = os.Remove(tempName)
		if err != nil {
			return err
		}
	}
	return nil
}

// shortcut: shipped versions use major.minor.patch only; use semver ordering if prereleases are shipped.
func newerVersion(next, old []byte) (bool, error) {
	parse := func(raw []byte) ([3]int, error) {
		var header struct{ Version string }
		var version [3]int
		if err := yaml.Unmarshal(raw, &header); err != nil {
			return version, err
		}
		parts := strings.Split(header.Version, ".")
		if len(parts) != 3 {
			return version, fmt.Errorf("Shipped plugin version must be major.minor.patch")
		}
		for i, part := range parts {
			n, err := strconv.Atoi(part)
			if err != nil || n < 0 {
				return version, fmt.Errorf("Invalid shipped plugin version %q", header.Version)
			}
			version[i] = n
		}
		return version, nil
	}
	n, err := parse(next)
	if err != nil {
		return false, err
	}
	o, err := parse(old)
	if err != nil {
		return false, err
	}
	for i := range n {
		if n[i] != o[i] {
			return n[i] > o[i], nil
		}
	}
	return false, nil
}
