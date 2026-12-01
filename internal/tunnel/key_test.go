package tunnel

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/ShiQu1218/AgentTree/internal/resolve"
)

func publishedID(t *testing.T, m *Manager, node, target string) string {
	t.Helper()
	out := m.Publish(node, map[string]resolve.Output{"x": {Value: json.RawMessage(`{"$tunnel":"` + target + `"}`)}})
	var marker struct {
		Tunnel struct{ ID string } `json:"$tunnel"`
	}
	if err := json.Unmarshal(out["x"].Value, &marker); err != nil || !validID(marker.Tunnel.ID) {
		t.Fatalf("published %s: %v", out["x"].Value, err)
	}
	return marker.Tunnel.ID
}

func TestProviderIDSurvivesRestartWithSameKey(t *testing.T) {
	dir := t.TempDir()
	key, err := LoadKey(dir)
	if err != nil {
		t.Fatal(err)
	}
	before := New("B", testStore(t), "", nil)
	before.ProviderKey = key
	id := publishedID(t, before, "computer", "http://127.0.0.1:7717/api/v1/local/mcp")

	again, err := LoadKey(dir)
	if err != nil {
		t.Fatal(err)
	}
	after := New("B", testStore(t), "", nil)
	after.ProviderKey = again
	if got := publishedID(t, after, "computer", "http://127.0.0.1:7717/api/v1/local/mcp"); got != id {
		t.Fatalf("ID changed across restart: %s -> %s", id, got)
	}
	if other := publishedID(t, after, "computer", "http://127.0.0.1:1234/v1"); other == id {
		t.Fatal("different targets share an ID")
	}
	if other := publishedID(t, after, "engine", "http://127.0.0.1:7717/api/v1/local/mcp"); other == id {
		t.Fatal("different nodes share an ID")
	}
}

func TestProviderIDDiffersAcrossKeys(t *testing.T) {
	first, second := New("B", testStore(t), "", nil), New("B", testStore(t), "", nil)
	var err error
	if first.ProviderKey, err = LoadKey(t.TempDir()); err != nil {
		t.Fatal(err)
	}
	if second.ProviderKey, err = LoadKey(t.TempDir()); err != nil {
		t.Fatal(err)
	}
	if publishedID(t, first, "computer", "http://127.0.0.1:1/") == publishedID(t, second, "computer", "http://127.0.0.1:1/") {
		t.Fatal("IDs must depend on the machine's secret key")
	}
}

func TestLoadKeyReplacesCorruptFile(t *testing.T) {
	for name, content := range map[string]string{"short": "short", "empty": "", "not hex": strings.Repeat("zz", 32)} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			path := filepath.Join(dir, keyFile)
			if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
				t.Fatal(err)
			}
			key, err := LoadKey(dir)
			if err != nil {
				t.Fatalf("corrupt key file blocked startup: %v", err)
			}
			if len(key) != 32 {
				t.Fatalf("key length = %d, want 32", len(key))
			}
			again, err := LoadKey(dir)
			if err != nil || !bytes.Equal(again, key) {
				t.Fatalf("replacement key not persisted: %v", err)
			}
		})
	}
}

func TestLoadKeyLeavesNoTempFiles(t *testing.T) {
	dir := t.TempDir()
	if _, err := LoadKey(dir); err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Name() != keyFile {
		t.Fatalf("dir entries = %v, want only %s", entries, keyFile)
	}
}

func TestLoadKeyCreatesPrivateFile(t *testing.T) {
	dir := t.TempDir()
	if _, err := LoadKey(dir); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(filepath.Join(dir, keyFile))
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
		t.Fatalf("key file mode = %v, want 0600", info.Mode().Perm())
	}
}
