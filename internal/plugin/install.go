package plugin

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"
	"unicode"

	"github.com/ShiQu1218/AgentTree/internal/proc"
	"gopkg.in/yaml.v3"
)

type Source struct {
	URL    string `json:"url"`
	Commit string `json:"commit"`
}

var commitPattern = regexp.MustCompile(`^[0-9a-fA-F]{40}$|^[0-9a-fA-F]{64}$`)

func (h *Host) Install(ctx context.Context, url, commit string) (Info, error) {
	return h.install(ctx, url, commit, false, false)
}

// Update explicitly authorizes replacing an installed plugin with the same name.
func (h *Host) Update(ctx context.Context, url, commit string) (Info, error) {
	return h.install(ctx, url, commit, true, false)
}

func validateSource(raw, commit string, allowFile bool) error {
	u, err := url.Parse(raw)
	if err != nil || strings.HasPrefix(raw, "-") || strings.ContainsFunc(raw, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }) {
		return fmt.Errorf("Use an HTTPS git URL without credentials or whitespace.")
	}
	if u.User != nil || u.Fragment != "" || u.Opaque != "" || (u.Scheme != "https" || u.Hostname() == "") && !(allowFile && u.Scheme == "file") {
		return fmt.Errorf("Use an HTTPS git URL without credentials or whitespace.")
	}
	if commit != "" && !commitPattern.MatchString(commit) {
		return fmt.Errorf("The commit must be a full git commit hash.")
	}
	return nil
}

// allowFile is used only by package tests and is never exposed through the API.
func (h *Host) install(ctx context.Context, rawURL, commit string, replace, allowFile bool) (Info, error) {
	if err := validateSource(rawURL, commit, allowFile); err != nil {
		return Info{}, err
	}
	git, err := proc.LookPath("git")
	if err != nil {
		return Info{}, fmt.Errorf("Install git to add plugins: https://git-scm.com/downloads")
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	if err := os.MkdirAll(h.dir, 0700); err != nil {
		return Info{}, err
	}
	tmp, err := os.MkdirTemp(h.dir, ".tmp-")
	if err != nil {
		return Info{}, err
	}
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.RemoveAll(tmp)
		}
	}()
	run := func(dir string, args ...string) (string, error) {
		config := []string{"-c", "protocol.allow=never", "-c", "protocol.https.allow=always", "-c", "protocol.file.allow=never", "-c", "core.symlinks=false", "-c", "core.hooksPath=" + os.DevNull, "-c", "http.followRedirects=false"}
		if allowFile {
			config = append(config, "-c", "protocol.file.allow=always")
		}
		cmd := exec.CommandContext(ctx, git, append(config, args...)...)
		cmd.WaitDelay = time.Second // bound pipes inherited by git transport helpers
		cmd.Dir = dir
		for _, env := range os.Environ() {
			if !strings.HasPrefix(strings.ToUpper(env), "GIT_") {
				cmd.Env = append(cmd.Env, env)
			}
		}
		cmd.Env = append(cmd.Env, "GIT_TERMINAL_PROMPT=0", "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL="+os.DevNull)
		proc.HideWindow(cmd)
		if err := configureGitCancellation(cmd); err != nil {
			return "", err
		}
		out, err := cmd.Output()
		if err != nil {
			if ctx.Err() != nil {
				return "", fmt.Errorf("Plugin download stopped: %w", ctx.Err())
			}
			return "", fmt.Errorf("Git could not download or check the plugin. Check the URL, commit and network connection: %w", err)
		}
		return strings.TrimSpace(string(out)), nil
	}
	repo := filepath.Join(tmp, "repo")
	if _, err := run(tmp, "clone", "--no-recurse-submodules", "--depth", "1", "--no-checkout", "--", rawURL, repo); err != nil {
		return Info{}, err
	}
	if commit != "" {
		if _, err := run(repo, "fetch", "--no-recurse-submodules", "--depth", "1", "origin", commit); err != nil {
			return Info{}, err
		}
	} else {
		commit = "HEAD"
	}
	resolved, err := run(repo, "rev-parse", "--verify", commit+"^{commit}")
	if err != nil {
		return Info{}, err
	}
	if !commitPattern.MatchString(resolved) {
		return Info{}, fmt.Errorf("Git returned an invalid commit hash.")
	}
	if _, err := run(repo, "checkout", "--detach", resolved, "--"); err != nil {
		return Info{}, err
	}
	tracked, err := run(repo, "ls-files", "--stage", "-z")
	if err != nil {
		return Info{}, err
	}
	for _, entry := range strings.Split(tracked, "\x00") {
		if strings.HasPrefix(entry, "120000 ") || strings.HasPrefix(entry, "160000 ") {
			return Info{}, fmt.Errorf("Plugins cannot contain symlinks or submodules.")
		}
	}
	if err := validateTree(repo); err != nil {
		return Info{}, err
	}
	manifest, err := os.ReadFile(filepath.Join(repo, "plugin.yaml"))
	if err != nil {
		return Info{}, err
	}
	if len(manifest) > 256<<10 {
		return Info{}, fmt.Errorf("manifest exceeds 256 KiB")
	}
	var header struct{ Name string }
	if err := yaml.Unmarshal(manifest, &header); err != nil {
		return Info{}, err
	}
	if !namePattern.MatchString(header.Name) {
		return Info{}, fmt.Errorf("The plugin name is invalid.")
	}
	staged := filepath.Join(tmp, header.Name)
	// Keep the manifest folder-name contract while validating inside the staging directory.
	if staged != repo {
		if err := os.Rename(repo, staged); err != nil {
			return Info{}, err
		}
	}
	if _, err := Load(staged); err != nil {
		return Info{}, err
	}
	source, err := json.Marshal(Source{URL: rawURL, Commit: resolved})
	if err != nil {
		return Info{}, err
	}
	if err := os.WriteFile(filepath.Join(staged, ".agenttree-source.json"), source, 0600); err != nil {
		return Info{}, err
	}
	if err := ctx.Err(); err != nil {
		return Info{}, err
	}

	h.mu.Lock()
	defer h.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return Info{}, err
	}
	target := filepath.Join(h.dir, header.Name)
	old, hadInfo := h.plugins[header.Name]
	backup := filepath.Join(tmp, ".previous")
	hadFolder := false
	if stat, err := os.Lstat(target); err == nil {
		if !replace {
			return Info{}, fmt.Errorf("Plugin %q is already installed. Choose Update to replace it.", header.Name)
		}
		if !stat.IsDir() || stat.Mode()&os.ModeSymlink != 0 {
			return Info{}, fmt.Errorf("The installed plugin folder is unsafe.")
		}
		// Stop the old code before moving its folder: a running backend keeps it open on Windows.
		h.stopRuntimesLocked(header.Name)
		if err := os.Rename(target, backup); err != nil {
			return Info{}, errors.Join(err, h.reload(header.Name))
		}
		hadFolder = true
	} else if !errors.Is(err, os.ErrNotExist) {
		return Info{}, err
	}
	if err := os.Rename(staged, target); err != nil {
		if hadFolder {
			if rollback := os.Rename(backup, target); rollback != nil {
				cleanup = false
				err = errors.Join(err, fmt.Errorf("Previous plugin preserved at %s: %w", backup, rollback))
			} else {
				err = errors.Join(err, h.reload(header.Name))
			}
		}
		return Info{}, err
	}
	if err := h.reload(header.Name); err != nil {
		rollback := os.Rename(target, staged)
		if rollback == nil && hadFolder {
			rollback = os.Rename(backup, target)
		}
		if rollback != nil {
			cleanup = false
			rollback = fmt.Errorf("Plugin recovery files preserved at %s: %w", tmp, rollback)
		}
		if hadInfo {
			h.plugins[header.Name] = old
		} else {
			delete(h.plugins, header.Name)
		}
		if rollback == nil && hadFolder {
			// Restart the restored version; its runtimes were stopped before the swap.
			_ = h.reload(header.Name)
		}
		return Info{}, errors.Join(err, rollback)
	}
	info := h.plugins[header.Name]
	info.Types = append([]string{}, info.Types...)
	if info.Source != nil {
		source := *info.Source
		info.Source = &source
	}
	return info, nil
}

func validateTree(dir string) error {
	var size int64
	return filepath.WalkDir(dir, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.Type()&os.ModeSymlink != 0 {
			return fmt.Errorf("Plugins cannot contain symlinks.")
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		if !info.IsDir() && !info.Mode().IsRegular() {
			return fmt.Errorf("Plugins can contain only regular files and directories.")
		}
		size += info.Size()
		if size > 50<<20 {
			return fmt.Errorf("Plugin exceeds 50 MiB.")
		}
		return nil
	})
}

func (h *Host) Uninstall(name string) error {
	if !namePattern.MatchString(name) {
		return fmt.Errorf("The plugin name is invalid.")
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	// Rename first so a failed filesystem operation keeps the active plugin intact.
	tmp, err := os.MkdirTemp(h.dir, ".tmp-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	// Stop the plugin first: its nodes become plugin-missing, so nothing else would stop it.
	_, installed := h.plugins[name]
	if installed {
		h.stopRuntimesLocked(name)
	}
	if err := os.Rename(filepath.Join(h.dir, name), filepath.Join(tmp, name)); err != nil {
		if installed {
			err = errors.Join(err, h.reload(name))
		}
		return err
	}
	for _, typ := range h.plugins[name].Types {
		h.unregister(name, typ)
	}
	delete(h.plugins, name)
	return nil
}
