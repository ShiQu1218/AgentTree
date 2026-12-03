package resolve

import (
	"context"
	"encoding/json"
	"github.com/ShiQu1218/AgentTree/internal/graph"
	"os"
	"path/filepath"
	"testing"
)

func TestWorkspace(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{"folder", ".hidden"} {
		if err := os.Mkdir(filepath.Join(dir, name), 0700); err != nil {
			t.Fatal(err)
		}
	}
	file := filepath.Join(dir, "file")
	if err := os.WriteFile(file, []byte("private"), 0600); err != nil {
		t.Fatal(err)
	}
	rt := &workspaceRuntime{Self: "A"}
	result, err := rt.Resolve(context.Background(), Request{Node: graph.Node{Fields: map[string]any{"path": dir}}})
	if err != nil || len(result.Outputs["workspace"]) == 0 {
		t.Fatal(result, err)
	}
	if _, err = rt.Resolve(context.Background(), Request{Node: graph.Node{Fields: map[string]any{"path": file}}}); err == nil {
		t.Fatal("accepted file")
	}
	raw, _ := json.Marshal(map[string]string{"path": dir})
	out, err := rt.Call(context.Background(), graph.Node{}, "browse", raw)
	if err != nil {
		t.Fatal(err)
	}
	var folder FolderListing
	if err = json.Unmarshal(out, &folder); err != nil || len(folder.Entries) != 1 || folder.Entries[0].Name != "folder" {
		t.Fatal(string(out), err)
	}
	raw, _ = json.Marshal(map[string]string{"path": file})
	if _, err = rt.Call(context.Background(), graph.Node{}, "browse", raw); err == nil {
		t.Fatal("browsed file")
	}
}
