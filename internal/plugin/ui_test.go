package plugin

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestUIManifest(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "hello-ui")
	if err := os.MkdirAll(filepath.Join(dir, "ui"), 0700); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(filepath.Join("..", "..", "examples", "plugins", "hello-ui", "plugin.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "plugin.yaml"), raw, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(dir); err == nil {
		t.Fatal("accepted missing ui/index.html")
	}
	index := filepath.Join(dir, "ui", "index.html")
	if err := os.Mkdir(index, 0700); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(dir); err == nil {
		t.Fatal("accepted directory ui/index.html")
	}
	if err := os.Remove(index); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(index, []byte("hello"), 0600); err != nil {
		t.Fatal(err)
	}
	m, err := Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	if m.Nodes[0].Type.Face != "plugin-ui" {
		t.Fatalf("face = %q", m.Nodes[0].Type.Face)
	}
	// UI is opt-in, and the loader still refuses a hand-written face.
	for _, extra := range []string{"ui: false", "face: plugin-ui"} {
		body := "name: hello-ui\nnodes:\n  - type: hello-ui.hello\n    title: Hello\n    " + extra + "\n"
		if err := os.WriteFile(filepath.Join(dir, "plugin.yaml"), []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
		m, err := Load(dir)
		if extra == "ui: false" {
			if err != nil || m.Nodes[0].Type.Face != "" {
				t.Fatalf("opt-out: %+v, %v", m, err)
			}
		} else if err == nil {
			t.Fatal("accepted face in YAML")
		}
	}
}

func TestUIIndexCannotEscape(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "test")
	if err := os.MkdirAll(filepath.Join(dir, "ui"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "plugin.yaml"), []byte("name: test\nnodes:\n  - type: test.ui\n    title: UI\n    ui: true\n"), 0600); err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(t.TempDir(), "index.html")
	if err := os.WriteFile(outside, []byte("outside"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(dir, "ui", "index.html")); err != nil {
		if runtime.GOOS == "windows" {
			t.Skipf("file symlink privilege unavailable: %v", err)
		}
		t.Fatal(err)
	}
	if _, err := Load(dir); err == nil {
		t.Fatal("accepted an index symlink outside ui")
	}
}
