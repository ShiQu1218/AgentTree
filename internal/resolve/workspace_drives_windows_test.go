package resolve

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/ShiQu1218/AgentTree/internal/graph"
	"golang.org/x/sys/windows"
)

func TestDrives(t *testing.T) {
	raw, err := (&workspaceRuntime{}).Call(context.Background(), graph.Node{}, "browse", json.RawMessage(`{"path":""}`))
	var folder folderListing
	if err != nil {
		t.Fatal(err)
	}
	if err = json.Unmarshal(raw, &folder); err != nil || folder.Path != "/" || len(folder.Entries) == 0 {
		t.Fatal(string(raw), err)
	}
}

func TestHiddenWindowsFolder(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "hidden-folder")
	if err := os.Mkdir(path, 0700); err != nil {
		t.Fatal(err)
	}
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		t.Fatal(err)
	}
	if err = windows.SetFileAttributes(p, windows.FILE_ATTRIBUTE_HIDDEN|windows.FILE_ATTRIBUTE_DIRECTORY); err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(map[string]string{"path": dir})
	out, err := (&workspaceRuntime{}).Call(context.Background(), graph.Node{}, "browse", raw)
	var folder folderListing
	if err != nil {
		t.Fatal(err)
	}
	if err = json.Unmarshal(out, &folder); err != nil || len(folder.Entries) != 0 {
		t.Fatal(string(out), err)
	}
}
