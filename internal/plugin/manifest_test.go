package plugin

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLoad(t *testing.T) {
	for _, tc := range []struct{ folder, want string }{
		{"lmstudio", ""}, {"invalid-name", "name"}, {"wrong-folder", "name"},
		{"foreign", "nodes[0].type"}, {"builtin", "nodes[0].type"},
		{"face", "face"}, {"unknown", "typo"}, {"port", "port"},
		{"default", "default"}, {"both", "process"}, {"duplicate", "type"},
		{"nested", "typo"}, {"backend", "command"}, {"documents", "document"},
		{"nonfinite", "fields"}, {"options", "fields"},
		{"backend-valid", ""}, {"pty-valid", ""},
	} {
		t.Run(tc.folder, func(t *testing.T) {
			m, err := Load(filepath.Join("testdata", tc.folder))
			if tc.want != "" {
				if err == nil || !strings.Contains(err.Error(), "plugin.yaml") || !strings.Contains(err.Error(), tc.want) {
					t.Fatalf("error = %v, want file and %q", err, tc.want)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if m.Name != tc.folder || m.Nodes[0].Type.Plugin != m.Name {
				t.Fatalf("manifest = %+v", m)
			}
			switch tc.folder {
			case "lmstudio":
				if m.Nodes[0].Process["start"] != "lms server start" {
					t.Fatalf("process = %+v", m.Nodes[0].Process)
				}
			case "backend-valid":
				if m.Backend == nil || len(m.Backend.Command) != 2 || m.Backend.Command[1] != "backend/main.py" {
					t.Fatalf("backend = %+v", m.Backend)
				}
			case "pty-valid":
				if m.Nodes[0].PTY["command"] != "claude" {
					t.Fatalf("pty = %+v", m.Nodes[0].PTY)
				}
			}
		})
	}
}

func TestLoadSizeLimit(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "test")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	for _, size := range []int{256 << 10, (256 << 10) + 1} {
		body := "name: test\nnodes: []\n#"
		body += strings.Repeat("x", size-len(body))
		if err := os.WriteFile(filepath.Join(dir, "plugin.yaml"), []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
		_, err := Load(dir)
		if size == 256<<10 {
			if err != nil {
				t.Fatal(err)
			}
		} else if err == nil || !strings.Contains(err.Error(), "256 KiB") {
			t.Fatalf("error = %v", err)
		}
	}
}
