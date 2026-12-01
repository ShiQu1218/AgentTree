package plugins

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ShiQu1218/AgentTree/internal/plugin"
)

func TestInstallAndLoad(t *testing.T) {
	dir := t.TempDir()
	if err := Install(dir); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"lmstudio", "strata"} {
		m, err := plugin.Load(filepath.Join(dir, "plugins", name))
		if err != nil {
			t.Fatal(err)
		}
		if m.Name != name || m.Version != map[string]string{"lmstudio": "0.2.1", "strata": "0.3.0"}[name] || len(m.Nodes) != 1 {
			t.Fatalf("manifest: %+v", m)
		}
		typ := m.Nodes[0].Type
		if p, ok := typ.Input("host"); !ok || p.Type != "host" || len(typ.Fields) != map[string]int{"lmstudio": 4, "strata": 3}[name] {
			t.Fatalf("type: %+v", typ)
		}
		for _, port := range []string{"llm", "status"} {
			if p, ok := typ.Output(port); !ok || p.Type != port {
				t.Fatalf("missing %s output", port)
			}
		}
	}
}

func TestInstallVersionRules(t *testing.T) {
	for _, tc := range []struct {
		name, version, marker string
		update                bool
	}{
		{"older", "0.0.9", "", true},
		{"same", "0.2.1", "", false},
		{"newer", "0.10.0", "", false},
		{"git source", "0.0.9", "{}", false},
		{"invalid source marker", "0.0.9", "invalid", false},
		{"empty source marker", "0.0.9", "empty", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			if err := Install(dir); err != nil {
				t.Fatal(err)
			}
			path := filepath.Join(dir, "plugins", "lmstudio", "plugin.yaml")
			raw, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			local := strings.Replace(string(raw), "version: 0.2.1", "version: "+tc.version, 1) + "\n# Local edit\n"
			if err := os.WriteFile(path, []byte(local), 0600); err != nil {
				t.Fatal(err)
			}
			if tc.marker != "" {
				marker := tc.marker
				if marker == "empty" {
					marker = ""
				}
				if err := os.WriteFile(filepath.Join(filepath.Dir(path), ".agenttree-source.json"), []byte(marker), 0600); err != nil {
					t.Fatal(err)
				}
			}
			if err := Install(dir); err != nil {
				t.Fatal(err)
			}
			got, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			want := local
			if tc.update {
				want = string(raw)
			}
			if string(got) != want {
				t.Fatalf("update=%v: %s", tc.update, got)
			}
		})
	}
}

func TestInstallPreservesUnknownVersion(t *testing.T) {
	dir := t.TempDir()
	if err := Install(dir); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "plugins", "lmstudio", "plugin.yaml")
	raw := []byte("name: lmstudio\nversion: custom\n")
	if err := os.WriteFile(path, raw, 0600); err != nil {
		t.Fatal(err)
	}
	if err := Install(dir); err == nil {
		t.Fatal("unknown version should be reported")
	}
	got, err := os.ReadFile(path)
	if err != nil || string(got) != string(raw) {
		t.Fatalf("custom plugin changed: %s, %v", got, err)
	}
}

func TestShippedPlugins(t *testing.T) {
	dir := t.TempDir()
	if err := Install(dir); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"claude-code", "opencode"} {
		path := filepath.Join(dir, "plugins", name)
		m, err := plugin.Load(path)
		if err != nil || len(m.Nodes) != 1 || m.Nodes[0].Type.Face != "agent" || m.Install == "" {
			t.Fatal(m, err)
		}
		if _, err = plugin.NewPTYs(nil, nil, "A").Runtime(m, m.Nodes[0], path); err != nil {
			t.Fatal(err)
		}
		raw, err := os.ReadFile(filepath.Join(path, "plugin.yaml"))
		if err != nil {
			t.Fatal(err)
		}
		edited := strings.Replace(string(raw), "version: "+m.Version, "version: 0.0.1", 1)
		if err = os.WriteFile(filepath.Join(path, "plugin.yaml"), []byte(edited), 0600); err != nil {
			t.Fatal(err)
		}
	}
	// Older shipped versions are replaced.
	if err := Install(dir); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "plugins", "claude-code", "plugin.yaml")
	raw, _ := os.ReadFile(path)
	if !strings.Contains(string(raw), "version: 1.0.2") {
		t.Fatal(string(raw))
	}
	// Same or newer versions preserve edits; git checkouts are never overwritten.
	for _, tc := range []struct {
		version string
		source  bool
	}{{"1.0.2", false}, {"2.0.0", false}, {"0.0.1", true}} {
		content := strings.Replace(string(raw), "version: 1.0.2", "version: "+tc.version, 1) + "\n# user edit\n"
		if err := os.WriteFile(path, []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
		if tc.source {
			if err := os.WriteFile(filepath.Join(filepath.Dir(path), ".agenttree-source.json"), []byte(`{}`), 0600); err != nil {
				t.Fatal(err)
			}
		}
		if err := Install(dir); err != nil {
			t.Fatal(err)
		}
		got, _ := os.ReadFile(path)
		if string(got) != content {
			t.Fatal("user version overwritten")
		}
	}
}
