// Workspace publishes local folders and browses directory names only.
package resolve

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/ShiQu1218/AgentTree/internal/graph"
)

type workspaceRuntime struct{ Self string }
type folderEntry struct {
	Name string `json:"name"`
	Dir  bool   `json:"dir"`
}
type folderListing struct {
	Path    string        `json:"path"`
	Parent  *string       `json:"parent"`
	Entries []folderEntry `json:"entries"`
}

func (w *workspaceRuntime) Resolve(_ context.Context, r Request) (Result, error) {
	path, _ := r.Node.Fields["path"].(string)
	info, err := os.Stat(path)
	if err != nil {
		return Result{}, fmt.Errorf("Choose an existing workspace folder: %w", err)
	}
	if !info.IsDir() {
		return Result{}, fmt.Errorf("Workspace path must be a folder.")
	}
	path, err = filepath.Abs(path)
	if err != nil {
		return Result{}, err
	}
	raw, _ := json.Marshal(map[string]string{"machine": w.Self, "path": path})
	return Result{Outputs: map[string]json.RawMessage{"workspace": raw}}, nil
}

func (w *workspaceRuntime) Call(ctx context.Context, _ graph.Node, name string, args json.RawMessage) (json.RawMessage, error) {
	if name != "browse" {
		return nil, fmt.Errorf("Unknown workspace action %q", name)
	}
	var input struct {
		Path string `json:"path"`
	}
	if err := json.Unmarshal(args, &input); err != nil {
		return nil, err
	}
	folder := folderListing{Entries: []folderEntry{}}
	if (input.Path == "" || input.Path == "/") && runtime.GOOS == "windows" {
		folder.Path = "/"
		for drive := 'A'; drive <= 'Z'; drive++ {
			name := fmt.Sprintf("%c:", drive)
			if info, err := os.Stat(name + `\`); err == nil && info.IsDir() {
				folder.Entries = append(folder.Entries, folderEntry{name, true})
			}
		}
	} else {
		if input.Path == "" {
			input.Path = string(filepath.Separator)
		}
		path, err := filepath.Abs(input.Path)
		if err != nil {
			return nil, err
		}
		entries, err := os.ReadDir(path)
		if err != nil {
			return nil, fmt.Errorf("Cannot browse folder: %w", err)
		}
		folder.Path = path
		parent := filepath.Dir(path)
		if parent == path && runtime.GOOS == "windows" {
			parent = "/"
		}
		folder.Parent = &parent
		for _, entry := range entries {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			if strings.HasPrefix(entry.Name(), ".") || hidden(filepath.Join(path, entry.Name())) {
				continue
			}
			info, err := entry.Info()
			if err == nil && info.IsDir() {
				folder.Entries = append(folder.Entries, folderEntry{entry.Name(), true})
			}
		}
	}
	return json.Marshal(folder)
}
