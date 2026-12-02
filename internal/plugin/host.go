package plugin

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"

	"github.com/ShiQu1218/AgentTree/internal/graph"
	"github.com/ShiQu1218/AgentTree/internal/resolve"
)

// Kind builds runtimes for process, pty or backend nodes.
type Kind interface {
	Runtime(m Manifest, n NodeSpec, dir string) (resolve.Runtime, error)
}

type Info struct {
	Name    string   `json:"name"`
	Version string   `json:"version"`
	Types   []string `json:"types"`
	Error   string   `json:"error,omitempty"`
	Source  *Source  `json:"source,omitempty"`
}

type Host struct {
	mu       sync.Mutex
	registry *resolve.Registry
	dir      string
	kinds    map[string]Kind
	plugins  map[string]Info
}

func NewHost(registry *resolve.Registry, dataDir string, kinds map[string]Kind) *Host {
	return &Host{registry: registry, dir: filepath.Join(dataDir, "plugins"), kinds: kinds, plugins: map[string]Info{}}
}

func (h *Host) LoadAll() []error {
	entries, err := os.ReadDir(h.dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return []error{err}
	}
	var errs []error
	for _, e := range entries {
		if e.IsDir() && !strings.HasPrefix(e.Name(), ".tmp-") {
			if err := h.Reload(e.Name()); err != nil {
				errs = append(errs, err)
			}
		}
	}
	return errs
}

// Reload validates and builds the replacement before removing any working types.
func (h *Host) Reload(name string) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.reload(name)
}

func (h *Host) reload(name string) error {
	if !filepath.IsLocal(name) || filepath.Base(name) != name || name == "." {
		return fmt.Errorf("plugin name %q is not valid", name)
	}
	dir := filepath.Join(h.dir, name)
	m, err := Load(dir)
	info := Info{Name: name, Version: m.Version, Types: []string{}}
	if raw, readErr := os.ReadFile(filepath.Join(dir, ".agenttree-source.json")); readErr == nil {
		var source Source
		if json.Unmarshal(raw, &source) == nil {
			info.Source = &source
		}
	}
	var runtimes []resolve.Runtime
	if err == nil {
		for _, n := range m.Nodes {
			if old, ok := h.registry.Type(n.Type.Name); ok && old.Plugin != name {
				err = fmt.Errorf("%s: nodes.type %q is already provided by %q", filepath.Join(dir, "plugin.yaml"), n.Type.Name, old.Plugin)
				break
			}
			kind := "backend"
			if n.Process != nil {
				kind = "process"
			} else if n.PTY != nil {
				kind = "pty"
			}
			var rt resolve.Runtime
			if factory := h.kinds[kind]; factory != nil {
				rt, err = factory.Runtime(m, n, dir)
				if err == nil && rt == nil {
					err = fmt.Errorf("%s runtime is nil", kind)
				}
			} else {
				rt = resolve.RuntimeFunc(func(context.Context, resolve.Request) (resolve.Result, error) {
					return resolve.Result{}, fmt.Errorf("This node needs a newer AgentTree: %s plugins are not supported yet.", kind)
				})
			}
			if err != nil {
				break
			}
			runtimes = append(runtimes, rt)
			info.Types = append(info.Types, n.Type.Name)
		}
	}
	if err != nil {
		if backends, ok := h.kinds["backend"].(*Backends); ok {
			backends.discard(dir)
		}
		old := h.plugins[name]
		info.Version, info.Types = old.Version, old.Types
		if info.Types == nil {
			info.Types = []string{}
		}
		info.Error = err.Error()
		h.plugins[name] = info
		return err
	}
	// Register first so a refused replacement cannot remove a working type.
	types := make([]graph.Type, len(m.Nodes))
	kept := map[string]bool{}
	for i, n := range m.Nodes {
		types[i] = n.Type
		kept[n.Type.Name] = true
	}
	if err := h.registry.RegisterAll(types, runtimes); err != nil {
		if backends, ok := h.kinds["backend"].(*Backends); ok {
			backends.discard(dir)
		}
		return err
	}
	for _, old := range h.plugins[name].Types {
		if !kept[old] {
			h.unregister(name, old)
		}
	}
	if processes, ok := h.kinds["process"].(*Processes); ok {
		processes.retain(dir, runtimes)
	}
	if ptys, ok := h.kinds["pty"].(*PTYs); ok {
		ptys.retain(dir, runtimes)
	}
	if backends, ok := h.kinds["backend"].(*Backends); ok {
		backends.retain(dir, runtimes)
	}
	h.plugins[name] = info
	return nil
}

func (h *Host) unregister(plugin, name string) {
	if ptys, ok := h.kinds["pty"].(*PTYs); ok {
		ptys.removeType(filepath.Join(h.dir, plugin), name)
	}
	if t, ok := h.registry.Type(name); ok && t.Plugin == plugin {
		h.registry.Unregister(name)
	}
}

// stopCodeLocked stops a plugin's processes and backend, which run its own code from its
// folder; on Windows a running program's folder cannot be renamed. Agent terminals run an
// external command in the user's workspace, so an update keeps them, like a reload does.
func (h *Host) stopCodeLocked(name string) {
	dir := filepath.Join(h.dir, name)
	if processes, ok := h.kinds["process"].(*Processes); ok {
		processes.remove(dir)
	}
	if backends, ok := h.kinds["backend"].(*Backends); ok {
		backends.remove(dir)
	}
}

// stopRuntimesLocked also ends the plugin's terminals, for a plugin that goes away.
func (h *Host) stopRuntimesLocked(name string) {
	h.stopCodeLocked(name)
	if ptys, ok := h.kinds["pty"].(*PTYs); ok {
		ptys.retain(filepath.Join(h.dir, name), nil)
	}
}

// Remove drops a plugin and its types. Only tests call it (a test seam);
// the daemon removes plugins through Uninstall.
func (h *Host) Remove(name string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.stopRuntimesLocked(name)
	for _, typ := range h.plugins[name].Types {
		h.unregister(name, typ)
	}
	delete(h.plugins, name)
}

// Close stops runtimes and waits for their readers and processes.
func (h *Host) Close() error {
	h.mu.Lock()
	defer h.mu.Unlock()
	var errs []error
	for _, kind := range h.kinds {
		if closer, ok := kind.(interface{ Close() error }); ok {
			errs = append(errs, closer.Close())
		}

	}
	return errors.Join(errs...)
}

func (h *Host) Plugins() []Info {
	h.mu.Lock()
	defer h.mu.Unlock()
	list := make([]Info, 0, len(h.plugins))
	for _, info := range h.plugins {
		info.Types = append([]string{}, info.Types...)
		if info.Source != nil {
			source := *info.Source
			info.Source = &source
		}
		list = append(list, info)
	}
	sort.Slice(list, func(i, j int) bool { return list[i].Name < list[j].Name })
	return list
}
