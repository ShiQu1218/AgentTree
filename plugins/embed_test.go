package plugins

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ShiQu1218/AgentTree/internal/plugin"
)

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
