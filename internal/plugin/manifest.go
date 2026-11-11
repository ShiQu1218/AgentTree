// Package plugin loads node types from plugin folders.
package plugin

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/ShiQu1218/AgentTree/internal/graph"
	"gopkg.in/yaml.v3"
)

type Manifest struct {
	Name, Version string
	Install       string
	Backend       *BackendSpec
	Nodes         []NodeSpec
}

type BackendSpec struct{ Command []string }

type NodeSpec struct {
	Type    graph.Type
	Process map[string]any
	PTY     map[string]any
}

var namePattern = regexp.MustCompile(`^[a-z][a-z0-9-]{0,31}$`)

func Load(dir string) (Manifest, error) {
	file := filepath.Join(dir, "plugin.yaml")
	m, err := load(file, filepath.Base(filepath.Clean(dir)))
	if err != nil {
		return Manifest{}, fmt.Errorf("%s: %w", file, err)
	}
	return m, nil
}

func load(file, folder string) (Manifest, error) {
	f, err := os.Open(file)
	if err != nil {
		return Manifest{}, err
	}
	defer f.Close()
	const limit = 256 << 10
	raw, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil {
		return Manifest{}, err
	}
	if len(raw) > limit {
		return Manifest{}, fmt.Errorf("manifest exceeds 256 KiB")
	}
	var wire struct {
		Name    string
		Install string
		Version string
		Backend *BackendSpec
		Nodes   []struct {
			Type            string
			Title           string
			Inputs, Outputs []graph.Port
			Fields          []graph.Field
			Process, PTY    map[string]any
			UI              bool
		}
	}
	dec := yaml.NewDecoder(bytes.NewReader(raw))
	dec.KnownFields(true)
	if err := dec.Decode(&wire); err != nil {
		return Manifest{}, err
	}
	var extra any
	if err := dec.Decode(&extra); err != io.EOF {
		return Manifest{}, fmt.Errorf("expected one YAML document")
	}
	if !namePattern.MatchString(wire.Name) || wire.Name != folder {
		return Manifest{}, fmt.Errorf("name must match [a-z][a-z0-9-]{0,31} and folder %q", folder)
	}
	if wire.Backend != nil {
		if len(wire.Backend.Command) == 0 {
			return Manifest{}, fmt.Errorf("backend.command must contain a command")
		}
		if strings.TrimSpace(wire.Backend.Command[0]) == "" {
			return Manifest{}, fmt.Errorf("backend.command[0] must not be empty")
		}
	}
	m := Manifest{Name: wire.Name, Version: wire.Version, Install: wire.Install, Backend: wire.Backend}
	seen := map[string]bool{}
	for i, n := range wire.Nodes {
		if !strings.HasPrefix(n.Type, m.Name+".") || seen[n.Type] {
			return Manifest{}, fmt.Errorf("nodes[%d].type must be unique and start with %q", i, m.Name+".")
		}
		seen[n.Type] = true
		if n.Process != nil && n.PTY != nil {
			return Manifest{}, fmt.Errorf("nodes[%d]: use at most one of process and pty", i)
		}
		t := graph.Type{Name: n.Type, Title: n.Title, Plugin: m.Name, Inputs: n.Inputs, Outputs: n.Outputs, Fields: n.Fields}
		if n.PTY != nil {
			t.Face = "agent"
		}
		if n.UI {
			root, err := os.OpenRoot(filepath.Dir(file))
			if err != nil {
				return Manifest{}, err
			}
			ui, err := root.OpenRoot("ui")
			root.Close()
			if err != nil {
				return Manifest{}, fmt.Errorf("nodes[%d]: ui/index.html is required: %w", i, err)
			}
			info, err := ui.Stat("index.html")
			ui.Close()
			if err != nil || !info.Mode().IsRegular() {
				return Manifest{}, fmt.Errorf("nodes[%d]: ui/index.html must be a regular file", i)
			}
			t.Face = "plugin-ui"
		}
		if err := graph.ValidateType(t); err != nil {
			return Manifest{}, fmt.Errorf("nodes[%d]: %w", i, err)
		}
		if _, err := json.Marshal(t); err != nil {
			return Manifest{}, fmt.Errorf("nodes[%d].fields must contain JSON-compatible values: %w", i, err)
		}
		if n.Process != nil {
			if _, err := parseProcess(n.Process, t); err != nil {
				return Manifest{}, fmt.Errorf("nodes[%d].process: %w", i, err)
			}
		}
		m.Nodes = append(m.Nodes, NodeSpec{Type: t, Process: n.Process, PTY: n.PTY})
	}
	return m, nil
}
